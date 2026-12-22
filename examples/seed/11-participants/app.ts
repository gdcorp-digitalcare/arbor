// Seed 11, participants: a one-agent chat (seed 03's front), now with two humans in one
// conversation. A customer opens the session; a staff member (an employee) is
// invited into it. The front agent admits both roles, so the model reads who
// said each message: "[customer] …", "[staff Sam] …".
import { agent, bundle } from '@arbor/sdk';

const front = agent('front', {
  instructions:
    'You are the assistant of a small bookshop, in a conversation with a customer and, at times, a shop staff. ' +
    'Each message starts with who said it in brackets: [customer], or [staff <name>] for a staff member. ' +
    'Answer the customer plainly; when a staff member speaks, follow their lead and address them by name. ' +
    'Never write a bracketed prefix yourself.',
})
  .wake('chat')
  // New: the roles that talk to this root. With more than one, every user
  // message the model reads names its speaker.
  .participants(['customer', 'staff'])
  // New: it acts for the customer who opened the session (its principal,
  // docs/scripting.md "Principals"): its replies are hers unless it says
  // { for: 'everyone' }, and a connection she authorized is hers alone.
  .principal('opener')
  // Joins and leaves arrive as client events, so the agent can greet a staff member
  // who arrives.
  .clientEvents({ subtypes: ['participant_joined', 'participant_left'] })
  .hooks({
    beforeTurn: (ctx) => {
      ctx.log('info', 'participants present', { count: ctx.participants.length, roles: ctx.participants.map((p) => p.role).join(',') });
    },
  });

export default bundle({
  app: 'seed-participants',
  roots: [front],
  // New: the app's roles. The customer is the principal (turns run as them);
  // a staff member joins only by invitation, at most two at once, and may invite
  // another (session.grant: POST /v1/apps/{app}/sessions/{id}/participants). The front
  // is the one exposed root; its gate (.participants above) takes both roles,
  // so an operator who opens a session to try it comes in as the staff member (the
  // first role the settings' role map admits them to).
  session: {
    roles: {
      customer: { max: 1, principal: true },
      staff: { max: 2, join: 'invite', may: ['session.grant'] },
    },
    exposed: [front],
  },
});
