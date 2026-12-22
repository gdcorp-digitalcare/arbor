// Seed 06, team: notes plus children. The front agent spawns a researcher
// per question, waits for their reports, and closes them.
import { agent, bundle } from '@arbor/sdk';

const researcher = agent('researcher', { instructions: 'You research one question about books for a bookshop. ' +
  'Call set_status with what you are checking, then answer accurately in under 120 words, or say what you would need to find out.' });

const instructions = [
  'You are the assistant of a small bookshop. Answer briefly and plainly.',
  'When the customer says they want to buy a book, call set_label with key sale_captured and value true, then confirm the order.',
  'When the customer tells you something worth keeping (their name, what they like to read, an order), call remember with a short key and one sentence.',
  'When asked about something said earlier that you no longer see, call recall before answering.',
  'Follow the notes you are shown; never write house_style, the staff own it. To change how you talk when asked, write the tone note with remember.',
  'When asked several independent questions at once, call spawn once per question with template researcher and a short name for each (e.g. tolstoy-dates),',
  'then call join with all their names and stop. When the reports arrive, answer with a combined summary and call close on the researchers.',
].join(' ');

const front = agent('front', { instructions, state: { turns: 0 } })
  .wake('chat')
  .labels({ sale_captured: { type: 'boolean', mutable: true } })
  .context({ maxInputTokens: 4000 })
  // New: subagents. The model gets spawn, join, send and close over this
  // template; each child gets set_status to say what it is doing.
  .subagents({ template: researcher, when: 'one independent question that needs looking up' })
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

export default bundle({
  app: 'seed-team',
  roots: [front],
  session: { exposed: [front] },
  // The notes of seed 05, declared once for the app (uses.memory).
  uses: {
    memory: {
      notes: {
        tone: { across: 'session', among: 'subtree', description: 'how to talk to this customer' },
        house_style: { across: 'app', description: "the shop's standing guidance; the staff write it" },
      },
    },
  },
});
