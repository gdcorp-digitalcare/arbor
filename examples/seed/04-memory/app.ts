// Seed 04, memory: labels plus durable working memory.
import { agent, bundle } from '@arbor/sdk';

const front = agent('front', {
  instructions:
    'You are the assistant of a small bookshop. Answer briefly and plainly. ' +
    'When the customer says they want to buy a book, call set_label with key sale_captured and value true, then confirm the order. ' +
    'When the customer tells you something worth keeping (their name, what they like to read, an order), call remember with a short key and one sentence. ' +
    'When asked about something said earlier that you no longer see, call recall before answering.',
  state: { turns: 0 },
})
  .wake('chat')
  .labels({ sale_captured: { type: 'boolean', mutable: true } })
  // New: the context module: past 4000 input tokens the window folds into a
  // summary. The memory module (`uses: { memory: {} }` below) gives the model
  // `remember` for facts it chooses to keep, `recall` to bring them back, and
  // `forget`.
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

// New: the app uses the node's memory module. `{}` is working memory alone:
// each agent's own notes (session/actor), written with remember.
export default bundle({ app: 'seed-memory', roots: [front], session: { exposed: [front] }, uses: { memory: {} } });
