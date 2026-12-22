// The Node APIs the design test calls: it reads the CSS sources from disk
// (Vitest stubs a CSS import even with ?raw) and runs the contrast check as a
// process. The web package has no @types/node, so this declares only these.
declare module 'node:child_process' {
  export function execFileSync(file: string, args: string[], options: { cwd: string; encoding: 'utf8'; stdio?: Array<'pipe' | 'ignore' | 'inherit'> }): string;
}
declare module 'node:fs' {
  export function readFileSync(path: string, encoding: 'utf8'): string;
}
