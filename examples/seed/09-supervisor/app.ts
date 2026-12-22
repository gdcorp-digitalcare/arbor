// Seed 09, supervisor: guarded plus the forest's supervisor, and a way to crash.
import { actor, agent, bundle, supervisor } from '@arbor/sdk';

const researcher = agent('researcher', { model: 'fast', instructions: 'You research one question about books for a bookshop. ' +
  'Call set_status with what you are checking, then answer accurately in under 120 words, or say what you would need to find out.' });

const instructions = [
  'You are the assistant of a small bookshop. Answer briefly and plainly.',
  'When the customer says they want to buy a book, call set_label with key sale_captured and value true, then confirm the order.',
  'When the customer tells you something worth keeping (their name, what they like to read, an order), call remember with a short key and one sentence.',
  'When asked about something said earlier that you no longer see, call recall before answering.',
  'Follow the notes you are shown; never write house_style, the staff own it. To change how you talk when asked, write the tone note with remember.',
  'When asked several independent questions at once, call spawn once per question with template researcher and a short name for each (e.g. tolstoy-dates),',
  'then call join with all their names and stop. When the reports arrive, answer with a combined summary and call close on the researchers.',
  'When the customer asks for a refund, call refund with the order number and tell them whether it went through.',
].join(' ');

const front = agent('front', { instructions, model: 'fast', state: { turns: 0 } })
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
      if (text === 'crash now') throw new Error('crash requested'); // New: a deliberate failure for the supervisor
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

// New: supervisor() is a root that sleeps until an agent parks, crashes or runs out
// of budget, then inspects it and writes a diagnosis. Its durable notes are
// app-wide memory notes, so the app lists 'app/all' in uses.memory.scopes.
export default bundle({
  app: 'seed-supervisor',
  roots: [front, watcher, supervisor({ model: 'smart' })],
  // The outside talks to front; the watcher and the supervisor are internal.
  session: { exposed: [front] },
  // The notes of seed 05, declared once for the app (uses.memory).
  uses: {
    memory: {
      notes: {
        tone: { across: 'session', among: 'subtree', description: 'how to talk to this customer' },
        house_style: { across: 'app', description: "the shop's standing guidance; the staff write it" },
      },
      scopes: ['app/all'], // the supervisor's app notes (supervisor.note)
    },
  },
  // Model roles: the bundle names roles, never endpoints or vendor model ids. Settings map them
  // (`models: { fast: {...}, smart: {...} }`); a role nobody maps runs on the node's base model.
  models: {
    fast: { description: 'cheap, quick replies' },
    smart: { description: 'careful reasoning over evidence', default: 'fast' },
  },
});
