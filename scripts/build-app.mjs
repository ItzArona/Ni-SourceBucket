import { spawn, spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptsDir = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(scriptsDir, '..');
const webDir = path.join(rootDir, 'web');
const keepPath = path.join(webDir, 'dist', '.keep');
const indexPath = path.join(webDir, 'dist', 'index.html');
const checkDistScript = path.join(scriptsDir, 'check-dist.mjs');

function parseArgs(argv) {
  const opts = {
    webOnly: false,
    serverOnly: false,
    preview: false,
    rebuild: false,
    targetOS: process.env.GOOS || '',
    targetArch: process.env.GOARCH || '',
    passThrough: [],
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--') {
      opts.passThrough.push(...argv.slice(i + 1));
      break;
    }
    if (arg === '--web-only') opts.webOnly = true;
    else if (arg === '--server-only') opts.serverOnly = true;
    else if (arg === '--preview') opts.preview = true;
    else if (arg === '--rebuild') opts.rebuild = true;
    else if (arg === '--os' && argv[i + 1]) opts.targetOS = argv[++i];
    else if (arg === '--arch' && argv[i + 1]) opts.targetArch = argv[++i];
    else if (opts.preview) opts.passThrough.push(arg);
    else throw new Error(`Unknown argument: ${arg}`);
  }
  if (opts.webOnly && opts.serverOnly) {
    throw new Error('Cannot combine --web-only and --server-only.');
  }
  return opts;
}

function getPnpmInvocation(args) {
  const execPath = process.env.npm_execpath;
  if (execPath && /pnpm\.(?:c?js|mjs)$/i.test(path.basename(execPath)) && existsSync(execPath)) {
    return { command: process.execPath, args: [execPath, ...args] };
  }
  if (process.platform === 'win32') {
    return { command: process.env.ComSpec || 'cmd.exe', args: ['/d', '/s', '/c', 'pnpm', ...args] };
  }
  return { command: 'pnpm', args };
}

function runChecked(command, args, options = {}) {
  const display = `${path.basename(command)} ${args.join(' ')}`.trim();
  console.log(`> ${display}`);
  const result = spawnSync(command, args, {
    cwd: options.cwd || rootDir,
    env: options.env || process.env,
    stdio: 'inherit',
  });
  if (result.error) {
    throw result.error;
  }
  if (result.status !== 0) {
    throw new Error(`Command failed with exit code ${result.status}: ${display}`);
  }
}

function goEnvValue(name) {
  const result = spawnSync('go', ['env', name], {
    cwd: rootDir,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    throw new Error(`Cannot determine Go ${name}: ${(result.stderr || '').trim()}`);
  }
  return result.stdout.trim();
}

function buildWeb() {
  if (!existsSync(keepPath)) {
    throw new Error('Missing tracked web/dist/.keep; restore the placeholder before building.');
  }
  const keepContent = readFileSync(keepPath, 'utf8');
  const pnpm = getPnpmInvocation(['run', 'build']);
  try {
    runChecked(pnpm.command, pnpm.args, { cwd: webDir });
  } finally {
    mkdirSync(path.dirname(keepPath), { recursive: true });
    writeFileSync(keepPath, keepContent, 'utf8');
  }
  runChecked(process.execPath, [checkDistScript], { cwd: rootDir });
}

function resolveBinaryPath(targetOS, targetArch) {
  const osName = targetOS || goEnvValue('GOHOSTOS');
  const archName = targetArch || goEnvValue('GOHOSTARCH');
  if (!/^[a-z0-9]+$/.test(osName) || !/^[a-z0-9]+$/.test(archName)) {
    throw new Error(`Invalid Go target: ${osName}/${archName}`);
  }
  const ext = osName === 'windows' ? '.exe' : '';
  return {
    osName,
    archName,
    output: path.join(rootDir, 'bin', `ni-sourcebucket-${osName}-${archName}${ext}`),
  };
}

function buildServer(targetOS, targetArch) {
  if (!existsSync(indexPath)) {
    throw new Error('Missing web/dist/index.html. Run "pnpm build" or "pnpm build:web" first.');
  }
  const { osName, archName, output } = resolveBinaryPath(targetOS, targetArch);
  mkdirSync(path.dirname(output), { recursive: true });
  const env = {
    ...process.env,
    CGO_ENABLED: '0',
    GOWORK: 'off',
    GOOS: osName,
    GOARCH: archName,
  };
  runChecked('go', ['build', '-mod=readonly', '-trimpath', '-ldflags=-s -w', '-o', output, './cmd/sourcebucket'], {
    cwd: rootDir,
    env,
  });
  console.log(`Built self-contained binary: ${output}`);
  return output;
}

function runPreview(binaryPath, passThrough) {
  console.log(`Starting production preview: ${binaryPath}`);
  const child = spawn(binaryPath, passThrough, {
    cwd: rootDir,
    env: process.env,
    stdio: 'inherit',
  });
  const forwardSignal = (signal) => {
    if (!child.killed) {
      try {
        child.kill(signal);
      } catch {
        // Ignore if already exited.
      }
    }
  };
  process.on('SIGINT', () => forwardSignal('SIGINT'));
  process.on('SIGTERM', () => forwardSignal('SIGTERM'));
  child.on('exit', (code, signal) => {
    if (signal) {
      process.exitCode = 1;
      return;
    }
    process.exitCode = code ?? 0;
  });
  child.on('error', (error) => {
    console.error(`Failed to start preview binary: ${error.message}`);
    process.exitCode = 1;
  });
}

try {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.preview) {
    const { output } = resolveBinaryPath('', '');
    if (opts.rebuild || !existsSync(indexPath) || !existsSync(output)) {
      buildWeb();
      buildServer('', '');
    }
    runPreview(output, opts.passThrough);
  } else if (opts.webOnly) {
    buildWeb();
  } else if (opts.serverOnly) {
    buildServer(opts.targetOS, opts.targetArch);
  } else {
    buildWeb();
    buildServer(opts.targetOS, opts.targetArch);
  }
} catch (error) {
  console.error(error instanceof Error ? error.message : String(error));
  process.exitCode = 1;
}
