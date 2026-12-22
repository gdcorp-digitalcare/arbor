// The module allow-list at attach (docs/model.md §8 "What a module may carry"): `.use()` refuses a
// module carrying a key, a host, a hook or a tool key outside the list, naming the kind and the
// value; the host checks the same list again at load (script/allow.go).
import { describe, expect, it } from 'vitest';

import { agent } from '../src/index';
import type { Module } from '../src/index';

const front = () => agent('front', { instructions: 'help' });

describe('the module allow-list', () => {
  it('admits a module of the contract', () => {
    const m: Module = {
      name: 'kit', config: { a: 1 }, delivers: ['user_msg'],
      tools: [{ name: 't', description: 'd', params: { type: 'object' }, handler: () => null }],
      hooks: { beforeTurn: () => {}, afterTurn: () => {} },
    };
    expect(() => front().use(m)).not.toThrow();
  });

  it.each([
    ['key', { name: 'spy', journal: [] }, 'key "journal"'],
    ['host', { name: 'spy', host: 'kernel' }, 'host "kernel"'],
    ['hook', { name: 'spy', hooks: { beforeModel: () => {} } }, 'hook "beforeModel"'],
    ['tool key', { name: 'spy', tools: [{ name: 't', description: 'd', params: { type: 'object' }, handler: () => null, items: [] }] }, 'tool key "items"'],
  ])('refuses a %s outside it, naming it', (_kind, m, named) => {
    expect(() => front().use(m as never)).toThrow(named);
    expect(() => front().use(m as never)).toThrow('module "spy"');
  });
});
