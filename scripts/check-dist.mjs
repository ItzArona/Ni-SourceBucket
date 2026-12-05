import { lstatSync, readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const dist = fileURLToPath(new URL('../web/dist/', import.meta.url));
const files = new Set();
const deniedExtensions = new Set(['.map', '.pem', '.key', '.p12', '.pfx', '.db', '.sqlite', '.go']);
const deniedNames = new Set(['src', 'node_modules', 'credentials.json', 'tokens.json', 'secrets.json']);

function walk(directory, prefix = '') {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const relative = prefix + entry.name;
    const info = lstatSync(path.join(directory, entry.name));
    const lower = entry.name.toLowerCase();
    if (info.isSymbolicLink() || (!info.isDirectory() && !info.isFile())) {
      throw new Error(`Non-regular file in dist: ${relative}`);
    }
    if (relative !== '.keep' && (entry.name.startsWith('.') || deniedNames.has(lower) || deniedExtensions.has(path.extname(lower)))) {
      throw new Error(`Refusing to embed sensitive/source output: ${relative}`);
    }
    if (info.isDirectory()) walk(path.join(directory, entry.name), relative + '/');
    else files.add(relative);
  }
}

try {
  walk(dist);
  if (!files.has('.keep') || !files.has('index.html')) {
    throw new Error('dist must contain the tracked .keep and a production index.html.');
  }
  const html = readFileSync(path.join(dist, 'index.html'), 'utf8');
  if (!html.trim() || /(?:src|href)=["']\/?src\//i.test(html)) {
    throw new Error('index.html is empty or still references unbuilt frontend sources.');
  }
  const tags = [...html.matchAll(/<(?:script|link)\b[^>]*>/gi)].map(match => match[0]);
  const assets = [];
  for (const tag of tags) {
    if (tag.startsWith('<link') && !/\brel=["'](?:stylesheet|modulepreload)["']/i.test(tag)) continue;
    const reference = /\b(?:src|href)=["']([^"']+)["']/i.exec(tag)?.[1];
    if (!reference || !reference.startsWith('/assets/') || reference.includes('..') || reference.includes('\\') || reference.includes('%') || /[?#]/.test(reference)) {
      throw new Error('Production scripts/styles must reference local, canonical /assets/ files.');
    }
    if (!files.has(reference.slice(1))) throw new Error(`Missing production asset: ${reference}`);
    assets.push(reference);
  }
  if (!assets.some(asset => asset.endsWith('.js')) || !assets.some(asset => asset.endsWith('.css'))) {
    throw new Error('Production index must reference compiled JavaScript and CSS.');
  }
  console.log(`Verified dist: ${files.size} regular files, ${assets.length} referenced production assets; no source or secret paths.`);
} catch (error) {
  console.error(`Frontend output validation failed: ${error.message}`);
  process.exitCode = 1;
}
