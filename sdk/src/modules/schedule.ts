import type { JsonObject, Module } from '../types';

/**
 * Gives the model a `schedule` tool that stages a self-addressed wake. Hooks
 * do not need this module: `ctx.wake` is always available.
 */
export function schedule(): Module {
  return {
    name: 'schedule',
    delivers: ['wake'],
    tools: [
      {
        name: 'schedule',
        description: 'Schedule a wake-up for yourself after a delay. You receive a `wake` message carrying the note.',
        params: {
          type: 'object',
          properties: {
            in: { type: 'string', description: 'Delay as a duration string, e.g. "30s", "5m", "1h"' },
            note: { type: 'string', description: 'Why you scheduled this; returned to you in the wake message' },
          },
          required: ['in'],
        },
        handler: (args: JsonObject, ctx) => {
          ctx.wake({ in: String(args['in']), kind: 'wake', payload: { note: args['note'] ?? null } });
          return { scheduled: true };
        },
      },
    ],
  };
}
