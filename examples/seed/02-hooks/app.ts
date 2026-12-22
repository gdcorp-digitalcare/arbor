// Seed 02, state and a recorded call: echo plus state the actor keeps, a
// model call recorded so a crash never repeats it, and a var with a default.
import { actor, bundle, isMessage } from '@arbor/sdk';

const instructions = 'You are the assistant of a small bookshop. Answer briefly and plainly.';

const front = actor('front', { state: { turns: 0 } })
  .wake('chat')
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (m.type === 'terminate') ctx.log('info', 'front closing', { turns: ctx.state.turns });
      if (!isMessage(m, 'user_msg')) continue;
      // New: state. Whatever ctx.state holds when receive returns is committed
      // with the step; the next batch starts from it, on whichever node.
      ctx.state.turns += 1;
      const text = m.body.text.trim();
      if (text.toLowerCase() === 'ping') {
        // New: a var with a default (declared below). Settings may override it.
        const pong = String(ctx.session.vars['PING_REPLY'] ?? 'pong');
        ctx.emit('reply', { text: pong });
        ctx.emit('turn_done', { model: false, chars: pong.length });
        continue;
      }
      // New: a recorded call. Its result is committed before the actor goes
      // on, so a node that crashes after it resumes with the answer instead
      // of asking the model again. One name per message: a resumed turn
      // matches recorded calls by name, in order.
      const answer = await ctx.call(`answer:${m.id}`, () => ctx.llm.text(`${instructions}\n\nCustomer: ${text}`));
      ctx.emit('reply', { text: answer });
      ctx.emit('turn_done', { model: true, chars: answer.length });
      ctx.log('info', 'turn done', { turns: ctx.state.turns });
    }
  });

export default bundle({
  app: 'seed-hooks',
  roots: [front],
  session: { exposed: [front] },
  // A var with a default is optional: settings `vars: { PING_REPLY: '...' }` override it.
  // A var without one (`PING_REPLY: 'string'`) would be required: the app could not
  // publish a revision or open a session until settings set it.
  vars: { PING_REPLY: { type: 'string', default: 'pong', description: 'what the actor answers to ping' } },
});
