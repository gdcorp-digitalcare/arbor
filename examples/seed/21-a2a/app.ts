// Seed 21, an Agent2Agent agent (docs/2026-11-07-design-a2a.md; docs/scripting.md "Agent2Agent"): a small
// concierge an A2A client talks to through an ingress of kind a2a. The app opts into the protocol
// as a composition of two roots the a2a() builder wires: the concierge, the context agent (one per
// conversation), which keeps a log of the conversation's tasks from the task_event messages each
// task sends it; and the trip, the task actor, one instance per task, opened by the edge with the
// message that starts it. The trip asks one question, then completes with an itinerary it stores
// as an artifact of the artifacts module; it rejects a request that names something it does not
// book; it honours a cancel. Neither calls a model: the seed runs on any node. It builds on
// 12-instances (a root with an instance per key) and 16-artifacts (named documents).
import { a2a, actor, bundle, isMessage } from '@arbor/sdk';

// The conversation: what each of its tasks did, as the task_event messages told it.
const concierge = actor('concierge', { state: { tasks: {} as Record<string, string> } })
  .participants(['customer'])
  .describe({
    summary: 'Trip concierge',
    description: 'Books a trip: say where you want to go, answer one question about the date, and get an itinerary back.',
    tags: ['travel', 'booking'],
    examples: ['Book me a trip to Lisbon', 'I want to go to Kyoto in spring'],
  })
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (m.type !== 'task_event') continue;
      const ev = m.body as { task: string; state: string };
      (ctx.state.tasks as Record<string, string>)[ev.task] = ev.state;
    }
    return { tasks: Object.keys(ctx.state.tasks as Record<string, string>).length };
  });

// Words the trip does not book: a request naming one is rejected in the task's first step.
const refused = ['submarine', 'moon'];

// One task: the first message is the request, the second the date.
const trip = actor('trip', { state: { request: '' } })
  .artifacts(['itinerary'], { write: ['itinerary'] })
  .a2aTask({ onCancel: () => true })
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      const text = m.body.text ?? '';
      if (ctx.task.state !== 'working') continue;
      if (ctx.state.request === '') {
        if (refused.some((w) => text.toLowerCase().includes(w))) {
          ctx.task.reject(`I do not book trips by ${refused.find((w) => text.toLowerCase().includes(w))}.`);
          return;
        }
        ctx.state.request = text;
        ctx.task.needInput('Which date would you like to travel?');
        continue;
      }
      await ctx.task.complete([{ kind: 'itinerary', name: `itinerary-${ctx.self.split('.').pop()}`, content: `# Itinerary\n\n${ctx.state.request}, on ${text}.` }]);
    }
  });

const desk = a2a({ context: concierge, task: trip });

export default bundle({
  app: 'seed-a2a',
  roots: [...desk.roots],
  session: { roles: { customer: { max: 1, principal: true, may: ['artifacts.read'] } }, exposed: [...desk.exposed] },
  uses: { artifacts: { kinds: { itinerary: { description: 'A booked trip', mime: 'text/markdown' } } } },
});
