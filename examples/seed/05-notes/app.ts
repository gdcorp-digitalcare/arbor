// Seed 05, notes: memory plus declared notes, short keyed texts agents leave
// outside any transcript.
import { agent, bundle } from '@arbor/sdk';

const instructions = [
  'You are the assistant of a small bookshop. Answer briefly and plainly.',
  'When the customer says they want to buy a book, call set_label with key sale_captured and value true, then confirm the order.',
  'When the customer tells you something worth keeping (their name, what they like to read, an order), call remember with a short key and one sentence.',
  'When asked about something said earlier that you no longer see, call recall before answering.',
  'Follow the notes you are shown; never write house_style, the staff own it. To change how you talk when asked, write the tone note with remember.',
].join(' ');

const front = agent('front', { instructions, state: { turns: 0 } })
  .wake('chat')
  .labels({ sale_captured: { type: 'boolean', mutable: true } })
  .context({ maxInputTokens: 4000 })
  .hooks({
    beforeTurn: (ctx) => {
      ctx.setState((s) => ({ ...s, turns: ((s['turns'] as number) ?? 0) + 1 }));
      const last = ctx.messages[ctx.messages.length - 1];
      const text = last?.kind === 'user_msg' ? last.payload.text.trim().toLowerCase() : '';
      if (text === 'ping') return ctx.answer('pong');
    },
    afterTurn: (ctx, { answered, streamed, reply }) => {
      ctx.event('seed.turn_done', { answered, streamed, chars: reply?.length ?? 0 });
      ctx.log('info', 'turn done', { answered, streamed });
    },
    terminate: (ctx) => ctx.log('info', 'front closing', { turns: ctx.agent.state['turns'] ?? 0 }),
  });

// New: declared notes. `tone` is shared with the writer's spawn group (this
// session); `house_style` is app-wide and durable, read by every session. A
// declared key is always written at its declared scope; the model writes one
// with remember. Every agent of the app may write a declared key, so the
// instructions keep the agent off house_style.
export default bundle({
  app: 'seed-notes',
  roots: [front],
  session: { exposed: [front] },
  uses: {
    memory: {
      notes: {
        tone: { across: 'session', among: 'subtree', description: 'how to talk to this customer' },
        house_style: { across: 'app', description: "the shop's standing guidance; the staff write it" },
      },
    },
  },
});
