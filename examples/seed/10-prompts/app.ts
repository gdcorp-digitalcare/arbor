// Seed 10, prompts: supervisor, with instructions kept apart from code. Both agents'
// instructions ship with the bundle as prompts/*.md; settings may override one by
// naming a store (or service) prompt and version, without a release.
import { actor, agent, bundle, fromPrompt, supervisor } from '@arbor/sdk';

// New: prompts/helper.md, embedded by the build: the shipped default.
const researcher = agent('researcher', { instructions: fromPrompt('helper'), model: 'fast' });

// New: prompts/style.md is the default; `prompts: { style: 'store:style@latest' }` in
// the app's settings overrides it with the store's text (see the README).
const front = agent('front', { instructions: fromPrompt('style'), model: 'fast', state: { turns: 0 } })
  .wake('chat')
  .labels({ sale_captured: { type: 'boolean', mutable: true } })
  .context({ maxInputTokens: 4000 })
  .subagents({ template: researcher, when: 'one independent question that needs looking up' })
  .tool({
    name: 'refund', needsApproval: true,
    description: 'Refund an order. A member of staff approves every refund before it runs.',
    params: { type: 'object', properties: { order: { type: 'string' } }, required: ['order'] },
    handler: (args) => ({ refunded: true, order: String(args['order'] ?? '') }),
  })
  .hooks({
    beforeTurn: (ctx) => {
      ctx.setState((s) => ({ ...s, turns: ((s['turns'] as number) ?? 0) + 1 }));
      const last = ctx.messages[ctx.messages.length - 1];
      const text = last?.kind === 'user_msg' ? last.payload.text.trim().toLowerCase() : '';
      if (text === 'ping') return ctx.answer('pong');
      if (text === 'crash now') throw new Error('crash requested');
    },
    afterTurn: (ctx, { answered, streamed, reply }) => {
      ctx.event('seed.turn_done', { answered, streamed, chars: reply?.length ?? 0 });
      ctx.log('info', 'turn done', { answered, streamed });
    },
    terminate: (ctx) => ctx.log('info', 'front closing', { turns: ctx.agent.state['turns'] ?? 0 }),
  });

// The watcher (07): an actor counting what the front agent says and hears.
type Watcher = { seen: number };
const watcher = actor('watcher', { state: { seen: 0 } as Watcher })
  .wiretap(front, { descendants: true, outbound: ['reply', 'child_report'] })
  .wake({ on: ['wiretap'], batch: { count: 10, within: '10s' } })
  .receive((ctx, batch) => {
    // A tap is a delivered entry (via.made 'definition'); boot and timers are not counted.
    const taps = batch.filter((m) => m.via?.made === 'definition').length;
    ctx.state.seen += taps;
    ctx.log('info', 'watched', { batch: taps, total: ctx.state.seen });
  });

export default bundle({
  app: 'seed-prompts',
  roots: [front, watcher, supervisor({ model: 'smart' })],
  session: { exposed: [front] },
  // The notes of seed 05, declared once for the app; 'app/all' for the supervisor's app notes.
  uses: {
    memory: {
      notes: {
        tone: { across: 'session', among: 'subtree', description: 'how to talk to this customer' },
        house_style: { across: 'app', description: "the shop's standing guidance; the staff write it" },
      },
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
