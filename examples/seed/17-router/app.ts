// Seed 17, a router (docs/model.md §2.1 "Peer edges"; docs/scripting.md
// "Outbound HTTP"): a plain actor at the exposed root asks an outside service
// which cohort a conversation belongs to, keeps the answer in its state and
// a session label, and forwards every user message to the agent for that
// cohort over a peer edge. The service's answer is a recorded call, so a
// resumed turn reads the record instead of asking again. The seed builds on
// 01-echo (a plain actor) and 03-labels (a session label).
import { actor, agent, bundle, isMessage } from '@arbor/sdk';
import { endpoint } from 'arbor:http';

const quick = agent('quick', { instructions: 'Answer in one short sentence.' }).wake('chat');
const careful = agent('careful', { instructions: 'Give two short reasons, then the answer.' }).wake('chat');

// A plain actor: ordinary code, no model. It decides once which agent
// serves this conversation, remembers the decision, and routes by that decision.
const router = actor('router', { state: { cohort: '', routed: 0 } })
  .labels({ cohort: { type: 'string', mutable: true } })
  .wake('chat')
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (m.type === 'check_in') {
        ctx.log('info', 'conversation still open', { routed: ctx.state.routed });
        continue;
      }
      if (!isMessage(m, 'user_msg')) continue;

      if (!ctx.state.cohort) {
        // A slow, costly call to another system. Arbor records the answer
        // before the next line runs. If the node dies after this point,
        // the turn starts again and this line returns the recorded answer
        // without calling the service a second time.
        const res = await endpoint('experiments').get('/cohort', { query: { session: ctx.session.id } });
        ctx.state.cohort = (res.json as { cohort: string }).cohort;
        ctx.setLabel('cohort', ctx.state.cohort);
        ctx.send(ctx.self, 'check_in', {}, { in: '10m' });   // a timer: a message to the same actor, later
      }

      // Every later message takes this path. The state was saved with the
      // step that set the cohort, so any node can pick the conversation up.
      ctx.state.routed += 1;
      ctx.send(ctx.state.cohort === 'b' ? careful : quick, 'user_msg', m.body);
    }
  });

export default bundle({
  app: 'seed-router',
  roots: [router, quick, careful],
  // The outside talks to the router; quick and careful are internal, reached
  // only through the router's peer edges.
  session: { exposed: [router] },
  peers: [{ from: router, to: quick }, { from: router, to: careful }],
  http: { experiments: { url: 'https://experiments.example', methods: ['GET'] } },
});
