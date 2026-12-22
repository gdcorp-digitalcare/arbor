// The care app (docs/model.md §6): a front agent with host tools, a
// researcher it may spawn, an observer that wiretaps the front agent, and a
// supervisor that supervises the forest (wakes when an agent parks, crashes or
// exhausts its budget; `supervisor: { mode }` in settings says what it may do).
import { actor, agent, bundle, fromVar, supervisor } from '@arbor/sdk';

// The researcher keeps its working notes in scratch through one script tool:
// `.tool(def)` is `.use({ name: def.name, tools: [def] })` without the wrapper.
const researcher = agent('researcher', { instructions: fromVar('RESEARCHER_PROMPT'), model: 'fast' }).tool({
  name: 'note',
  description: 'Keep a note for the rest of this task; returns every note so far.',
  params: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
  handler: async (args, ctx) => {
    const notes = ((await ctx.scratch.get('notes')) as string[] | undefined) ?? [];
    notes.push(String(args['text'] ?? ''));
    await ctx.scratch.set('notes', notes, { ttl: '1h' });
    return { notes };
  },
});

const front = agent('front', { instructions: fromVar('FRONT_PROMPT'), model: 'fast', state: { turns: 0 } })
  .tools('dns.*', 'billing.lookup')
  .subagents(researcher)
  .labels({ sale_captured: { type: 'boolean', mutable: true } })
  .wake('chat')
  .hooks({
    boot: (ctx) => ctx.emit('reply', { text: `hello from ${ctx.agent.urn}` }),
    beforeTurn: (ctx) => {
      ctx.setState((s) => ({ ...s, turns: ((s['turns'] as number) ?? 0) + 1 }));
      const last = ctx.messages[ctx.messages.length - 1];
      if (last?.kind === 'user_msg' && last.payload.text === 'ping') return ctx.answer('pong');
    },
    afterTurn: (_ctx, result) => {
      if (!result.streamed && result.reply) result.reply = result.reply.trim();
    },
    terminate: (ctx) => ctx.log('info', 'front closing', { turns: ctx.agent.state['turns'] ?? 0 }),
  });

// An observer actor: no model, ever. It wakes on taps only, ten at a time or
// every ten seconds, and records them in its state.
type Observer = { notes: string[] };
const observer = actor('observer', { state: { notes: [] } as Observer })
  .wiretap(front, { descendants: true, outbound: ['reply'] })
  .wake({ on: ['wiretap'], batch: { count: 10, within: '10s' } })
  .receive((ctx, batch) => {
    for (const m of batch) if (m.via?.made === 'definition') ctx.state.notes.push(m.type);
    ctx.log('debug', 'observed', { notes: ctx.state.notes.length });
  });

export default bundle({
  app: 'care',
  roots: [front, observer, supervisor({ model: 'smart' })],
  // The outside talks to front; the observer and the supervisor are internal.
  session: { exposed: [front] },
  vars: { FRONT_PROMPT: 'string', RESEARCHER_PROMPT: 'string' },
  inputs: { customer_id: 'string' },
  // The memory module: tone, the tone the front agent settles on, shared
  // with its spawn group (session/subtree); the model writes it with
  // remember. 'app/all' is the supervisor's app notes.
  uses: {
    memory: {
      notes: { tone: { across: 'session', among: 'subtree', description: 'the tone this conversation settled on' } },
      scopes: ['app/all'],
    },
  },
  // Model roles: the bundle names roles, never endpoints or vendor model ids. Settings map them
  // (`models: { fast: {...}, smart: {...} }`); a role nobody maps runs on the node's base model.
  models: {
    fast: { description: 'cheap, quick replies' },
    smart: { description: 'careful reasoning over evidence', default: 'fast' },
  },
});
