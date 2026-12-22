// Seed 19, a typed reply (docs/scripting.md "A typed reply"; docs/model.md
// §3.3 "A typed final reply"): a support desk whose agent answers not in prose but with one JSON
// object the app can act on. The agent declares its reply's JSON Schema with
// .reply(); Arbor asks the model for it, checks every final reply against
// it, and asks again when one does not match. The hook after the turn reads
// the checked value and routes the ticket to a plain actor's queue by its
// category. A ticket that needs a person closes the desk to the customer
// (ctx.refuse, docs/model.md §2.2 "The inbox control") while the session
// stays open for the employee who takes it over, who reopens it with
// /reopen. The seed builds on a one-agent chat and on 17-router (a peer
// edge to a plain actor).
import { actor, agent, bundle, type AnyMessage } from '@arbor/sdk';

const triage = {
  type: 'object',
  properties: {
    category: { enum: ['billing', 'bug', 'account', 'other'] },
    urgency: { enum: ['low', 'normal', 'high'] },
    summary: { type: 'string', maxLength: 200 },
    needs_human: { type: 'boolean' },
  },
  required: ['category', 'urgency', 'summary', 'needs_human'],
  additionalProperties: false,
};

type Triage = {
  category: 'billing' | 'bug' | 'account' | 'other';
  urgency: 'low' | 'normal' | 'high';
  summary: string;
  needs_human: boolean;
};

// A plain actor: no model. It keeps a queue per category and hands a ticket
// that needs a person to the outside (an outbox entry a console or a
// service reads).
const queues = actor('queues', { state: { billing: 0, bug: 0, account: 0, other: 0, handed_off: 0 } })
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (m.type !== 'ticket') continue;
      const t = m.body as Triage;
      ctx.state[t.category] += 1;
      if (t.needs_human) {
        ctx.state.handed_off += 1;
        ctx.emit('handoff', { category: t.category, urgency: t.urgency, summary: t.summary });
      }
    }
  });

// An employee's /reopen: the desk takes the customer's messages again.
const reopens = (ms: AnyMessage[]): boolean =>
  ms.some((m) => m.kind === 'user_msg' && m.speaker?.role === 'employee' && m.payload.text.trim() === '/reopen');

const desk = agent('desk', {
  instructions:
    'You triage messages from customers of a small web host. Read the message and classify it: ' +
    'category (billing, bug, account or other), urgency (low, normal or high), a one-sentence summary ' +
    'in your own words, and whether a person must handle it (needs_human: true for a refund, a legal ' +
    'question, or anyone who is angry). Reply with the classification only.',
})
  .reply<Triage>(triage, { retries: 2 })
  .wake('chat')
  .participants(['customer', 'employee'])
  .hooks({
    // New: the employee who took a ticket over reopens the desk to the
    // customer. No model call: the hook answers with a value of the schema.
    beforeTurn: (ctx) => {
      if (!reopens(ctx.messages)) return;
      ctx.accept(['customer']);
      return ctx.answer({ category: 'other', urgency: 'low', summary: 'Reopened for the customer.', needs_human: false });
    },
    // The value is checked against the schema before this runs: the
    // category is one of four, so the route below never meets a fifth.
    afterTurn: (ctx, result) => {
      if (!result.value || reopens(ctx.messages)) return;
      ctx.send('queues', 'ticket', result.value);
      // New: a ticket a person must handle closes the desk to the customer
      // while the session stays open: the queue's handoff goes on, an
      // employee writes here, and the customer's next message is refused
      // with these words (conflict.inbox_refused) until the desk reopens.
      if (result.value.needs_human && !ctx.agent.inbox.refuse.includes('customer')) {
        ctx.refuse(['customer'], { reason: 'handed off', message: 'A person from our team has your ticket and will write to you here.' });
      }
    },
  });

export default bundle({
  app: 'seed-typed-reply',
  roots: [desk, queues],
  // Two roles: the customer opens the session, employees join it. The outside
  // talks to the desk; the queues are internal.
  session: { roles: { customer: { max: 1, principal: true }, employee: { max: 3 } }, exposed: [desk] },
  peers: [{ from: desk, to: queues }],
});

