// Seed 01, echo: the plainest app. One root actor, `front`: a function over
// its state and a batch of messages. It answers every message with what it
// was sent. No model, no loop: an agent (seed 03 on) is an actor whose
// function is the model loop.
import { actor, bundle, isMessage } from '@arbor/sdk';

const front = actor('front', {
  receive(ctx, batch) {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: m.body.text });
    }
  },
}).wake('chat');

export default bundle({ app: 'seed-echo', roots: [front], session: { exposed: [front] } });
