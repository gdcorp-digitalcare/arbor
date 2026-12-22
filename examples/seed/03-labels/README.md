# 03 labels

The first agent, and a label. An agent is an actor whose function is the
model loop: `agent('front', { instructions })` replaces seed 02's own
`receive`, and its hooks (`beforeTurn` counting turns and answering `ping`,
`afterTurn` recording a `seed.turn_done` event, `terminate`) run at fixed
moments around the loop. A label is a typed, searchable tag on a
session. `.labels({ sale_captured: { type: 'boolean', mutable: true } })`
declares one; because it is mutable, the model is offered the platform's
`set_label` tool, and the instructions tell it to set `sale_captured` to true
when the customer wants to buy.

Ask about a book, then say "I'd like to buy it". The agent calls `set_label`
and confirms the order. The label badge appears at the top of the session
page.

The Ledger shows the `set_label` call and the label change committed with it.
On the Sessions page, type `sale_captured=true` in the "label k=v" filter to
list only the sessions that captured a sale; that is the point of a label: it
lets you find conversations without reading them.
