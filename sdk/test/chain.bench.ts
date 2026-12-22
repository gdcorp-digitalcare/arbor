import { bench, describe } from 'vitest';

import { agent } from '../src/index';

// A chain of ten builder calls. Run: pnpm vitest bench --run test/chain.bench.ts
describe('builder chain', () => {
  bench('agent + ten chained calls', () => {
    agent('a', { instructions: 'x' })
      .tool({ name: 't1', description: 'd', params: { type: 'object', properties: {} }, handler: () => ({}) })
      .tool({ name: 't2', description: 'd', params: { type: 'object', properties: {} }, handler: () => ({}) })
      .hooks({ beforeTurn: () => {} })
      .hooks({ afterTurn: () => {} })
      .prompts('store:one')
      .participants(['staff'])
      .instance('participant')
      .principal('opener')
      .describe({ summary: 'hi' });
  });
});
