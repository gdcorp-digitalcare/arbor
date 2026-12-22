#!/usr/bin/env node
// arbor-build <app-dir> [--entry app.ts] [--out dist] [--no-typecheck]
//
// 1. typechecks the app with tsc (its own tsconfig.json),
// 2. bundles the entry with esbuild into one IIFE that defines the global
//    __arbor_app (the module namespace; `.default` is the Bundle),
// 3. evaluates the bundle in a bare `node:vm` context (no ambient globals,
//    like the Sobek host) and asks the Bundle for its manifest,
// 4. writes manifest.json, bundle.js, and bundle.sha256 to <app-dir>/<out>.
//
// The output is for local inspection only: Arbor accepts bundle sources, never
// prebuilt code (docs/model.md §6). A node builds every version itself, from
// the .ts files `arbor admin publish --dir <app-dir>` sends or `--app
// <app-dir>` names at boot, and stores them with a source map.
//
// The Go side (`arbor admin build`) does the same with the esbuild Go API and
// Sobek; both must agree, so keep this script and script/build in step.

import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, resolve } from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';

const require = createRequire(import.meta.url);
const esbuild = require('esbuild');

function usage(msg) {
  if (msg) console.error(`arbor-build: ${msg}`);
  console.error('usage: arbor-build <app-dir> [--entry app.ts] [--out dist] [--no-typecheck]');
  process.exit(2);
}

const args = process.argv.slice(2);
let dir;
let entry = 'app.ts';
let out = 'dist';
let typecheck = true;
for (let i = 0; i < args.length; i++) {
  const a = args[i];
  if (a === '--entry') entry = args[++i] ?? usage('--entry needs a value');
  else if (a === '--out') out = args[++i] ?? usage('--out needs a value');
  else if (a === '--no-typecheck') typecheck = false;
  else if (a.startsWith('-')) usage(`unknown flag ${a}`);
  else if (dir === undefined) dir = a;
  else usage('one app directory only');
}
if (!dir) usage('app directory is required');
dir = resolve(dir);
const entryPath = resolve(dir, entry);
const outDir = resolve(dir, out);

if (typecheck) {
  const tsc = resolve(dirname(require.resolve('typescript/package.json')), 'bin/tsc');
  const r = spawnSync(process.execPath, [tsc, '--noEmit', '-p', resolve(dir, 'tsconfig.json')], { stdio: 'inherit' });
  if (r.status !== 0) {
    console.error('arbor-build: typecheck failed');
    process.exit(1);
  }
}

const result = esbuild.buildSync({
  entryPoints: [entryPath],
  bundle: true,
  write: false,
  format: 'iife',
  external: ['arbor:*'], // host modules the sandbox resolves at load (script.ModulePrefix)
  globalName: '__arbor_app',
  platform: 'neutral',
  target: 'es2020',
  mainFields: ['module', 'main'],
  logLevel: 'error',
  absWorkingDir: dir,
  metafile: true, // the bundle's host-module imports, recorded in the manifest
});
const output = result.outputFiles[0];
if (!output) {
  console.error('arbor-build: esbuild produced no output');
  process.exit(1);
}
const bundle = output.text;

// Evaluate with nothing ambient, as the runtime will. Host modules (arbor:*)
// resolve to stand-ins whose functions throw: the build runs no session, as
// the Go build's loader does not (script.loadHost).
const context = vm.createContext(Object.create(null));
context.require = (name) => new Proxy({}, { get: (_t, k) => () => { throw new Error(`${name}: ${String(k)} is unavailable while the bundle loads`); } });
vm.runInContext(bundle, context, { filename: 'bundle.js' });
const ns = vm.runInContext('__arbor_app', context);
const app = ns && ns.default ? ns.default : ns;
if (!app || typeof app.manifest !== 'function') {
  console.error('arbor-build: the entry must `export default bundle({...})`');
  process.exit(1);
}
// The host modules (arbor:*) any file imports, bundle-level, sorted: what
// app settings must grant (script/build/imports.go does the same).
const imports = [...new Set(Object.values(result.metafile.inputs).flatMap((i) => i.imports.filter((x) => x.external && x.path.startsWith('arbor:')).map((x) => x.path)))].sort();
const { imports: _claimed, prompt_files: _claimedFiles, ...declared } = app.manifest();
// prompts/<id>.md, directly under the app's prompts/ directory, ship as
// prompt_files and are declared {id, source: 'file'} when the bundle did not
// declare them (script/build/prompts.go does the same).
const promptFiles = {};
const promptsDir = resolve(dir, 'prompts');
if (existsSync(promptsDir)) {
  for (const name of readdirSync(promptsDir).sort()) {
    if (!name.endsWith('.md') || !statSync(resolve(promptsDir, name)).isFile()) continue;
    const id = name.slice(0, -3);
    if (!/^[a-z][a-z0-9_-]{0,63}$/.test(id)) {
      console.error(`arbor-build: prompts/${name}: ${JSON.stringify(id)} is not a prompt id (a lower-case letter, then up to 63 of a-z, 0-9, '_' or '-'); rename the file`);
      process.exit(1);
    }
    promptFiles[id] = readFileSync(resolve(promptsDir, name), 'utf8');
  }
}
const shaped = imports.length ? { ...declared, imports } : { ...declared };
if (Object.keys(promptFiles).length) {
  const prompts = [...(shaped.prompts ?? [])];
  for (const id of Object.keys(promptFiles)) {
    if (!prompts.some((p) => p.source === 'file' && p.id === id)) prompts.push({ id, source: 'file' });
  }
  shaped.prompts = prompts;
  shaped.prompt_files = promptFiles;
}
const manifest = JSON.stringify(shaped, null, 2) + '\n';
const sha = createHash('sha256').update(bundle).digest('hex');

mkdirSync(outDir, { recursive: true });
writeFileSync(resolve(outDir, 'bundle.js'), bundle);
writeFileSync(resolve(outDir, 'manifest.json'), manifest);
writeFileSync(resolve(outDir, 'bundle.sha256'), sha + '\n');
console.log(`built ${JSON.parse(manifest).app}: ${outDir} (bundle ${bundle.length} bytes, sha256 ${sha.slice(0, 12)}...)`);
