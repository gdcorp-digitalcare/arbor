import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  resolve: {
    // Host modules are the node's (script/modules.go); tests get fakes with the same contract.
    alias: { 'arbor:prompt': fileURLToPath(new URL('./test/fakes/prompt.ts', import.meta.url)) },
  },
  test: {
    include: ['test/**/*.test.ts'],
  },
});
