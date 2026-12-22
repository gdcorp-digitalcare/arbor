// Seed 03, labels: the first agent (an actor whose function is the model
// loop), with hooks around the loop, plus a session label the model may set.
import { agent, bundle } from '@arbor/sdk';

const front = agent('front', {
  instructions:
    'You are the assistant of a small bookshop. Answer briefly and plainly. ' +
    'When the customer says they want to buy a book, call set_label with key sale_captured and value true, then confirm the order.',
  state: { turns: 0 },
})
  .wake('chat')
  // New: a label. Mutable, so the model gets the platform's set_label tool;
  // labels are searchable tags on the session.
  .labels({ sale_captured: { type: 'boolean', mutable: true } })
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

export default bundle({ app: 'seed-labels', roots: [front], session: { exposed: [front] } });
