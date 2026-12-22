import { describe, expect, it } from 'vitest';
import type { Hooks, ToolDef } from '../src/index';

// `ctx.idempotencyKey` is a string in a tool handler (the call's id) and null in a hook, and the
// types say so: the one-liner `headers: { 'Idempotency-Key': ctx.idempotencyKey }` type-checks.
const send = (key: string): string => key;

describe('ctx.idempotencyKey typing', () => {
  it('is a string in a tool handler', () => {
    const tool: ToolDef = {
      name: 'charge',
      description: 'Charges.',
      params: { type: 'object' },
      handler: (_args, ctx) => ({ key: send(ctx.idempotencyKey) }),
    };
    expect(tool.handler).toBeTypeOf('function');
  });

  it('is string | null in a hook', () => {
    const hooks: Hooks = {
      // @ts-expect-error a hook has no call: the key is null there
      beforeTurn: (ctx) => { send(ctx.idempotencyKey); },
      afterTurn: (ctx) => { send(ctx.idempotencyKey ?? ''); },
    };
    expect(Object.keys(hooks)).toHaveLength(2);
  });
});
