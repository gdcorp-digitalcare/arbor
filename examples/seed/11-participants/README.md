# 11 participants

Same bookshop assistant as the first agent (seed 03), with two humans in the conversation
(model.md §4.3 "Participants, roles and seats"). The bundle declares two roles: `customer`
(the principal, one at a time, joins by opening the session) and `staff` (up
to two, joined only by invitation). The front agent admits both with
`.participants(['customer', 'staff'])`, so every user message the model reads
starts with who said it. The settings' role map says who may hold each role
(anonymous callers and customers are customers, employees are staff), and
the bundle what each role may do beyond posting where its gate admits it
(`session: { roles: { staff: { may: ['session.grant'] } } }`).

1. Open a session as the customer (the UI's New session, or
   `POST /v1/apps/seed-participants/ingress/latest/sessions`) and ask "Do you have any books
   about gardening?". The session's participants list `p1`, role
   `customer`; the `user_msg` row in the ledger carries
   `speaker: {participant: "p1", role: "customer"}`.
2. Invite yourself as a staff member, as an operator (an employee holds
   `session.grant` here):

   ```
   POST /v1/apps/{app}/sessions/{id}/participants
   {"role": "staff", "subject": "<your subject>", "name": "Sam"}
   ```

   The ledger shows a `participant_joined` event (`{participant: "p2",
   role: "staff", …}`), and the front agent wakes on the `client_event` of
   the same name: it may greet Sam.
3. Post as the staff member ("Sam here: we just got a new one on herb gardens.") and
   again as the customer. Open the Exchange drawer of the front agent's
   step: the request reads `[customer] Do you have …` and
   `[staff Sam] Sam here: …`. A message from someone who is no participant (an
   operator posting without joining) reads `[operator] …`.
4. `DELETE /v1/apps/{app}/sessions/{id}/participants/p2` removes the staff member:
   `participant_left` in the ledger, and `ctx.participants` (logged by the
   `beforeTurn` hook as `participants present`) drops back to one.

An agent that admits a single role (every other seed app) reads messages
exactly as before: no prefix, byte for byte.

The front agent declares `.principal('opener')`: it acts for the customer
whose arrival created the session (`p1`), fixed on its row
(`principal: {kind: "participant", participant: "p1"}` in the session read).
Its replies are for her unless it says `{ for: 'everyone' }`; a staff member who is
an operator reads them anyway (an operator reads the journal), a staff member who is
not reads only what is said to everyone. A participant's connection, once the
connections module lands, is used only by an actor that acts for that
participant (docs/scripting.md "Principals", and what it does not do).

## Your own audiences: the RPG mapping

`customer` and `employee` are conventional names, nothing more (model.md §4.1 "Identity and the
caller", §4.3 "Participants, roles and seats"). An
audience is any id your authenticator produces (`^[a-z][a-z0-9_-]{0,31}$`);
only `anonymous` and `service` are reserved. A tabletop RPG has a DM and
players, so its deployment names those, and admits the DM by an attribute the
authenticator exposes rather than by audience:

```
arbor serve --operator-audiences dm,service \
  --audience-scopes player=sessions:create+sessions:read+sessions:write
```

`--operator-audiences` lists who holds the operator scopes
(`sessions:read_all`: read any session; `admin:read`); the default is
`employee,service`. `--audience-scopes` maps any other audience to its coarse
scopes; an audience with no row gets `sessions:create`, `sessions:read` and
`sessions:write`. The settings then map audiences and attributes to the
bundle's roles (with roles `dm` and `player` declared in `app.ts`):

```yaml
roles:
  dm: [{attrs: {groups: rpg-dm}}]   # any identity whose groups list holds rpg-dm
  player: [anonymous, player]
```

and the bundle says what the dm may do beyond posting where its gate
admits it (`session: { roles: { dm: { max: 1, principal: true, may:
['session.grant', 'session.terminate'] } } }`).

Invite the DM as a managed identity carrying the attribute (People → Invite,
audience `player`, attributes `groups=rpg-dm`), or from the session's Tiles
view: "+ Invite as tile" on the `dm` role offers `groups=rpg-dm`, asks for the
invitee's audience (the role names none), and gives the new identity that
attribute. An identity's attribute may list several values, space- or
comma-separated (`players rpg-dm`); any member matches.
