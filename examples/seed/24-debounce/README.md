# 24 debounce

Two actors, no model, each a timer an actor takes back (`ctx.withdraw`).

`desk` waits for a pause. Type three short messages one after the other
("I want", "a book", "about bees"). Each message sets a wake ten seconds out
with `ctx.send(ctx.self, 'settled', {}, { in: '10s' })`, which returns the
message's id, and withdraws the wake the message before it set. Ten seconds
after the last one, the one wake left arrives and desk answers once: "Got 3
messages: I want / a book / about bees".

`ticker` is a recurring timer. Say "start": it sends itself a tick a minute
out, and on each tick says "tick n" and sets the next. Say "stop": it
withdraws the pending tick (`{ withdrawn: true }`) and no tick comes again; a second "stop" finds none ("not ticking").

In the session page's Ledger tab, each withdrawn wake keeps its row, and the
step that took it back shows it under withdrawn; no step ever consumes it.
