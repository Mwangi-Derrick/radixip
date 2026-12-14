import { readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const packageDir = path.resolve(process.argv[2] || path.join(repoRoot, 'target/wasm-npm'));
const engineManifest = readFileSync(path.join(repoRoot, 'lib/rust/engine/Cargo.toml'), 'utf8');
const version = engineManifest.match(/^version\s*=\s*"([^"]+)"/m)?.[1];
if (!version) throw new Error('Could not read the RadixIP engine version');

const manifestPath = path.join(packageDir, 'package.json');
const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'));
manifest.name = 'radixip-wasm-playground';
manifest.version = version;
manifest.description = 'RadixIP compressed trie compiled to WebAssembly for browser lookup playgrounds';
manifest.license = 'MIT';
manifest.repository = {
  type: 'git',
  url: 'git+https://github.com/Mwangi-Derrick/radixip.git',
};
manifest.homepage = 'https://github.com/Mwangi-Derrick/radixip#readme';
manifest.main = 'radixip_playground.js';
manifest.module = 'radixip_playground.js';
manifest.exports = { '.': { import: './radixip_playground.js' } };
manifest.files = ['radixip_playground.js', 'radixip_playground_bg.wasm', 'LICENSE', 'README.md'];
manifest.keywords = ['radixip', 'webassembly', 'wasm', 'ip', 'longest-prefix-match'];
delete manifest.devDependencies;
writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`);
