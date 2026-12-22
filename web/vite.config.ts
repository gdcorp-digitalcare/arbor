import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// The node serves the built app at /ui/ from its own origin (ui/ui.go
// embeds dist/; docs/model.md §16a "URL layout"). In development Vite serves
// it on 5173 at the same /ui/ (so the node's --ui-dev proxy passes
// paths through untouched) and proxies the API (/v1) and the health
// probe to a running node (ARBOR_API, default the local node on 8787).
const API = process.env.ARBOR_API ?? 'http://127.0.0.1:8787';

// The repo root: the editor's reference pane imports docs/scripting.md (?raw)
// at build time, and the dev server only serves files it is allowed to read.
const REPO_ROOT = fileURLToPath(new URL('..', import.meta.url));

// @arbor/client (the workspace package the console talks to the node
// through for everything a participant does) is read from its sources, so
// dev, tests and the build need no build of client/dist first; tsconfig's
// `paths` says the same to tsc.
const CLIENT_SRC = fileURLToPath(new URL('../client/src/index.ts', import.meta.url));

export default defineConfig({
  plugins: [react()],
  resolve: { alias: { '@arbor/client': CLIENT_SRC } },
  base: '/ui/',
  build: { outDir: '../ui/dist', emptyOutDir: true, target: 'es2022', sourcemap: true },
  server: { proxy: { '/v1': API, '/healthz': API }, fs: { allow: [REPO_ROOT] } },
  preview: { proxy: { '/v1': API } },
  // A test's time budget, not an assertion: the CI runners share one laptop with
  // whatever else it is building, and three tests that take about a second alone
  // took five to six under load and failed at vitest's default 5 s (2026-11-05).
  // On CI, four workers, not vitest's one per core less one: a hyperv runner has 16 cores and shares its host with
  // main's Go suite under -race, so fifteen jsdom workers starved one another (Activity.test.tsx, about 3 s alone,
  // took 79 s) and a worker's report to the main process went unanswered past vitest's fixed 60 s
  // (`Timeout calling "onTaskUpdate"`, PRs 249, 514 and 519, with every test passing).
  test: { environment: 'jsdom', setupFiles: ['./src/test/setup.ts'], testTimeout: 20_000, hookTimeout: 20_000, ...(process.env.CI ? { maxWorkers: 4 } : {}) },
});
