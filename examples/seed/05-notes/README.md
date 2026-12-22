# 05 notes

Adds declared notes to the memory app. A note is a short keyed text an agent
sees outside its transcript; the bundle declares each key once, under
`uses: { memory: { notes } }`, with where it lives and who sees it. `tone` is
`{ across: 'session', among: 'subtree' }` (this session's agents), so the
model writes it with `remember` when the customer asks it to talk
differently. `house_style` is `{ across: 'app' }`: it is durable and every
session of the app reads it, so it is the place for standing guidance from
the shop's staff.

Write the app note first. On the app page (Apps, then `seed-notes`), add a
note in the memory tab with key `house_style` and a text such as "Sign
every reply with '-- The Bookshop'". Or with the memory module's route:

    curl -X PUT $ARBOR/v1/apps/seed-notes/m/memory/notes/house_style \
      -H "Authorization: Bearer $TOKEN" -d '{"text": "Sign every reply with -- The Bookshop"}'

Then open a session: every reply follows the house style. Say "please be more
formal from now on" and the agent writes the `tone` note. The session's
Memory tab lists the `tone` note with its scope and writer (the app note stays
on the app page); the `remember` call is a row in the Ledger, and the Exchange
drawer shows both notes rendered into the request the model saw.
