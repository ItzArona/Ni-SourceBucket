import { spawn, spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptsDir = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(scriptsDir, '..');
const webDir = path.join(rootDir, 'web');
const devBinDir = path.join(rootDir, '.snow', 'dev-bin');

function parseDotEnv(filePath) {
  const result = {};
  if (!existsSync(filePath)) return result;
  const content = readFileSync(filePath, 'utf8');
  for (const rawLine of content.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    const eq = line.indexOf('=');
    if (eq <= 0) continue;
    const key = line.slice(0, eq).trim();
    let value = line.slice(eq + 1).trim();
    if ((value.startsWith('"') && value.endsWith('"')) || (value.startsWith("'") && value.endsWith("'"))) {
      value = value.slice(1, -1);
    }
    result[key] = value;
  }
  return result;
}

function getSetting(fileEnv, key, fallback) {
  if (Object.prototype.hasOwnProperty.call(process.env, key)) {
    const v = (process.env[key] || '').trim();
    return v || fallback;
  }
  if (Object.prototype.hasOwnProperty.call(fileEnv, key)) {
    const v = (fileEnv[key] || '').trim();
    return v || fallback;
  }
  return fallback;
}

function formatHostForUrl(host) {
  if (host === '0.0.0.0' || host === '::' || host === '[::]') return '127.0.0.1';
  if (host.includes(':') && !host.startsWith('[')) return `[${host}]`;
  return host;
}

function safeOrigin(urlText, fallback) {
  try {
    return new URL(urlText).origin;
  } catch {
    return fallback;
  }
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

function pipePrefixed(stream, prefix, target) {
  let buffer = '';
  stream.on('data', (chunk) => {
    buffer += chunk.toString('utf8');
    const lines = buffer.split(/\r?\n/);
    buffer = lines.pop() ?? '';
    for (const line of lines) {
      target.write(`${prefix} ${line}\n`);
    }
  });
  stream.on('end', () => {
    if (buffer.length > 0) {
      target.write(`${prefix} ${buffer}\n`);
    }
  });
}

async function waitForHealth(healthUrl, serverChild, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (serverChild.exitCode !== null) return false;
    try {
      const response = await fetch(healthUrl, { signal: AbortSignal.timeout(1000) });
      if (response.ok) return true;
    } catch {
      // Backend is still starting.
    }
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  return false;
}

function terminateChild(child) {
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  if (process.platform === 'win32' && child.pid) {
    spawnSync('taskkill', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore' });
    return;
  }
  try {
    child.kill('SIGTERM');
  } catch {
    // Ignore if already exited.
  }
}

function buildDevServer() {
  mkdirSync(devBinDir, { recursive: true });
  const ext = process.platform === 'win32' ? '.exe' : '';
  const binPath = path.join(devBinDir, `ni-sourcebucket-dev${ext}`);
  console.log('[dev] Building Go backend for development...');
  const result = spawnSync('go', ['build', '-mod=readonly', '-o', binPath, './cmd/sourcebucket'], {
    cwd: rootDir,
    env: {
      ...process.env,
      CGO_ENABLED: '0',
      GOWORK: 'off',
    },
    stdio: 'inherit',
  });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    throw new Error(`Go build failed with exit code ${result.status}`);
  }
  return binPath;
}

async function main() {
  const envFile = path.resolve(rootDir, process.env.NSB_CONFIG || '.env');
  const fileEnv = parseDotEnv(envFile);
  const host = getSetting(fileEnv, 'NSB_HOST', '127.0.0.1');
  const port = getSetting(fileEnv, 'NSB_PORT', '8480');
  const defaultApiTarget = `http://${formatHostForUrl(host)}:${port}`;
  const apiProxy = process.env.NSB_API_PROXY || defaultApiTarget;
  const publicUrl = getSetting(fileEnv, 'NSB_PUBLIC_URL', defaultApiTarget);
  const apiOrigin = process.env.NSB_API_ORIGIN || safeOrigin(publicUrl, safeOrigin(apiProxy, defaultApiTarget));

  const devBinary = buildDevServer();
  const children = [];
  let shuttingDown = false;

  const shutdown = (exitCode = 0) => {
    if (shuttingDown) return;
    shuttingDown = true;
    for (const child of children) {
      terminateChild(child);
    }
    process.exitCode = exitCode;
  };

  process.on('SIGINT', () => {
    console.log('\n[dev] Shutting down...');
    shutdown(0);
  });
  process.on('SIGTERM', () => {
    shutdown(0);
  });
  if (process.env.NSB_DEV_STOP_ON_EOF === '1') {
    process.stdin.resume();
    process.stdin.on('end', () => shutdown(0));
  }

  console.log(`[dev] Starting Go backend (${apiProxy})...`);
  const serverChild = spawn(devBinary, [], {
    cwd: rootDir,
    env: process.env,
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  children.push(serverChild);
  pipePrefixed(serverChild.stdout, '[server]', process.stdout);
  pipePrefixed(serverChild.stderr, '[server]', process.stderr);

  serverChild.on('exit', (code, signal) => {
    if (!shuttingDown) {
      console.error(`[dev] Backend exited unexpectedly (${signal || `code ${code}`}).`);
      shutdown(code || 1);
    }
  });

  const healthy = await waitForHealth(`${apiProxy}/healthz`, serverChild);
  if (shuttingDown) return;
  if (!healthy) {
    console.warn(`[dev] Backend did not answer ${apiProxy}/healthz within 15s; starting Vite anyway.`);
  }

  const extraViteArgs = process.argv.slice(2);
  const pnpmArgs = extraViteArgs.length > 0 ? ['run', 'dev', ...extraViteArgs] : ['run', 'dev'];
  const pnpm = getPnpmInvocation(pnpmArgs);
  console.log(`[dev] Starting Vite frontend (proxying /api -> ${apiProxy})...`);
  const webChild = spawn(pnpm.command, pnpm.args, {
    cwd: webDir,
    env: {
      ...process.env,
      NSB_API_PROXY: apiProxy,
      NSB_API_ORIGIN: apiOrigin,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  children.push(webChild);
  pipePrefixed(webChild.stdout, '[web]   ', process.stdout);
  pipePrefixed(webChild.stderr, '[web]   ', process.stderr);

  webChild.on('exit', (code, signal) => {
    if (!shuttingDown) {
      console.error(`[dev] Frontend exited unexpectedly (${signal || `code ${code}`}).`);
      shutdown(code || 1);
    }
  });
}

main().catch((error) => {
  console.error(`[dev] ${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
});
