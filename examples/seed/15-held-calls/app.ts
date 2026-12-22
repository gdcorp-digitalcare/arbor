// Seed 15, held calls: the participants app of seed 11, now with tool calls
// that cannot finish on their own. A call's outcome is a status: completed,
// or held, waiting on a person's approval, on the client, or on external
// work (docs/model.md §3.1 "Held calls"). Each kind is one tool:
//
//   refund              runs under $100 and asks for approval over it
//   pick_delivery_slot  a client tool: the customer's screen answers it
//   start_export        starts a job and returns pending; a service completes it
//   ask_signature       a client tool addressed per call: its `for` argument
//                       names who answers (a participant's name or id)
import { agent, bundle, clientTool } from '@arbor/sdk';

const front = agent('front', {
  instructions:
    'You are the assistant of a small bookshop, in a conversation with a customer and, at times, a shop staff or a friend of the customer. ' +
    'Each message starts with who said it in brackets. Never write a bracketed prefix yourself. ' +
    'When the customer asks for a refund, call refund with the order number and the amount, then say whether it went through. ' +
    'When the customer wants an order delivered, call pick_delivery_slot with the day they name; it asks them to pick a slot on their screen. ' +
    'If it fails or times out, say so and offer to arrange delivery by phone. ' +
    'When the customer asks for an export of their orders, call start_export and tell them where to download it once it is done. ' +
    'When the customer asks someone in the conversation to sign for an order, call ask_signature with that person\'s name.',
})
  // A wake batch: customer messages are gathered for a moment before a turn.
  // An answer to a held call is never batched: the turn ended to wait for
  // exactly it, so it wakes the agent at once. `immediate` names other
  // client events that skip the batch the same way.
  .wake({ debounce: '300ms', debounceInitial: '0ms', debounceAfterTurns: 1, mergeMidTurn: true, maxSteps: 25,
    on: ['user_msg'], batch: { count: 2, within: '5s' }, immediate: ['end_visit'] })
  .participants(['customer', 'staff', 'friend'])
  .clientEvents({ subtypes: ['participant_joined', 'participant_left', 'end_visit'] })
  // New: a refund that asks for approval only when it needs one. Under $100
  // it just runs; over it, the handler returns ctx.needsApproval(reason) and
  // the call waits. On approve the handler runs again with ctx.approved set.
  .tool({
    name: 'refund',
    description: 'Refund an order. Refunds over $100 wait for a member of staff to approve them.',
    params: { type: 'object', properties: { order: { type: 'string' }, amount: { type: 'number' } }, required: ['order', 'amount'] },
    handler: (args, ctx) => {
      const amount = Number(args['amount'] ?? 0);
      if (amount > 100 && !ctx.approved) return ctx.needsApproval(`a refund of $${amount} is over $100`);
      return { refunded: true, order: String(args['order'] ?? ''), amount, approved_by: ctx.approved?.by ?? null };
    },
  })
  // New: a client tool. The model sees an ordinary tool; the platform never
  // runs it. The call goes to the speaker who woke the turn, and what they
  // answer is the call's result. Ten minutes, then it fails with a timeout.
  .tool(clientTool({
    name: 'pick_delivery_slot',
    description: 'Ask the customer to pick a delivery slot on their screen. Returns the slot they picked.',
    params: { type: 'object', properties: { day: { type: 'string', description: 'the day to offer slots on' } }, required: ['day'] },
    timeout: '10m',
  }))
  // New: a client tool addressed per call. `to: { arg: 'for' }` makes the
  // call's own `for` argument name who answers it: a participant's display
  // name or id, resolved against the people present when the call is held.
  // A name that matches nobody (or two people) fails the call with an error
  // listing who is present, so the model can ask again. Only that person (or
  // a service acting as them, ?as=<participant>) may answer.
  .tool(clientTool({
    name: 'ask_signature',
    description: 'Ask a person in the conversation, by name, to sign for an order on their screen. Returns their signature.',
    params: {
      type: 'object',
      properties: { for: { type: 'string', description: 'the name of the person who signs' }, order: { type: 'string' } },
      required: ['for', 'order'],
    },
    to: { arg: 'for' },
    timeout: '10m',
  }))
  // New: long-running external work. The handler starts the job and returns
  // ctx.pending({ correlation }); the call waits until a service (or whoever
  // holds ctx.completionToken(), handed to the job) completes it.
  .tool({
    name: 'start_export',
    description: 'Start an export of the customer\'s orders. The result arrives when the export is done.',
    params: { type: 'object', properties: { format: { type: 'string', enum: ['csv', 'json'] } } },
    handler: (args, ctx) => ctx.pending({ correlation: `export-${String(args['format'] ?? 'csv')}-${ctx.agent.id.slice(0, 8)}`, timeout: '1h' }),
  });

export default bundle({
  app: 'seed-held-calls',
  roots: [front],
  session: {
    roles: {
      customer: { max: 1, principal: true },
      // a staff member may invite another (session.grant)
      staff: { max: 2, join: 'invite', may: ['session.grant'] },
      // New: a friend of the customer who joins the conversation; a client
      // call addressed to the customer is not theirs to answer.
      friend: { max: 1 },
    },
    exposed: [front],
  },
});
