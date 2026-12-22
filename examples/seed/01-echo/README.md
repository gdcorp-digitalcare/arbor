# 01 echo

The plainest app: one root actor, `front`. An actor is a function over its
state and a batch of messages (`receive(ctx, batch)`); this one answers every
user message with the text it was sent, through its outbox
(`ctx.emit('reply', { text })`). `.wake('chat')` wakes it on every user
message. No model is called: an agent, from seed 03 on, is an actor whose
function is the model loop. Every later seed app starts from this one and
adds a single capability.

Open a session and type anything, for example "Do you have any books about
gardening?". The reply is your own words back.

In the session page, the Chat tab shows the conversation. The Ledger tab shows
every row the session wrote: the user message, the step that consumed it, and
the reply. There is no model exchange to open.
