# 16 artifacts

Seed 13's campaign table with what the narrator keeps on paper, through the
node's **artifacts module** (docs/2026-10-04-design-resource.md §4). It builds on
`13-campaign`: the campaign is the partition every evening shares; one root
(`table`) is enough here.

What is new:

- `bundle({ uses: { artifacts: { kinds: { sheet, handout } } } })` declares
  that the app uses the module, with two **kinds**. `sheet` is structured: a
  JSON Schema (name, hp 0–30, stats, inventory), kept across the campaign
  (`across: 'partition'`). `handout` is markdown, searchable
  (`search: 'lexical'`). Every instance may have an owner: whoever creates
  it, or the player the table names when it writes one (`artifact_write`
  with `owner`); an owner reads its own whatever its role is granted.
- Who may do what is granted on the roles: `gm` may `artifacts.read`
  (every kind); `player` may `artifacts.read:handout` and
  `artifacts.create:sheet` (each player makes their own sheet, owns it,
  and writes the sheets they own, never another's).
- `.artifacts(['sheet', 'handout'], { write: [...], maxPins: 2 })` on the
  table: the model gets `artifact_list`, `artifact_write`, `artifact_patch`,
  `artifact_delete`, `artifact_pin`/`artifact_unpin`, `read` and `search`.
- Settings `artifacts: { sheet: { max_bytes, max_count } }`: the caps.

Try it (as an operator, open an evening of a campaign; players join with
`POST …/participants {role: "player", name}`). The module's routes are
under `/v1/apps/seed-artifacts/m/artifacts`, scoped by `?session=` or
`?partition=`:

1. "Ana joins the party: make her sheet (she is p2), and hand out the map of
   the vale." The table writes `sheet/Ana` (owner p2) and
   `handout/map-of-the-vale`.
2. "A goblin hits Ana for 5." It patches `{ "hp": 7 }` (version 2) and pins
   the sheet: from the next call on, the window carries
   `[artifact: sheet/Ana@2]` and the sheet itself (the pin is the table's
   own state, `state.artifacts.pinned`).
3. "Where is the old mill?" It searches the handouts and answers from the
   section it found.
4. As Ana: `GET …/m/artifacts/items/sheet/Ana?session={id}` reads her sheet,
   `PATCH` with `{"inventory": ["rope", "lantern"]}` and `If-Match: 2` writes
   version 3 (she owns it, and her role is granted `artifacts.create:sheet`).
   As another player the same `GET` is a 404 (not theirs, and no read grant
   on sheets), and a `PATCH` is a 403. A player may `PUT` a new sheet of
   their own, which they own.
5. Open a second evening of the same campaign: the table reads `sheet/Ana`.
   An evening of another campaign does not.
6. As a player: `GET …/m/artifacts/search?q=old+mill&session={id}`
   searches the handouts (only what you may read: never someone else's
   sheet); `GET …/items?mine=1&session={id}` lists what you own.
7. End the first evening, then, as Ana, between evenings: a write through
   the closed evening is refused (409 `conflict.session_closing`) only for a
   session-wide kind; the sheet is the campaign's, so
   `PATCH …/m/artifacts/items/sheet/Ana?partition={campaign}` with
   `{"hp": 8}` takes it. Ana's standing is the newest evening she sat at;
   `GET …/items/sheet/Ana/versions?partition={campaign}` shows the new
   version with `by_you`, `by_role: "player"`, no `session_id` and its
   `patch`. A route's write lands in no ledger.

Where to look:

- **App page, Artifacts tab** (the module's tab): the instances by scope, a
  viewer, the version history with who wrote each and its patch.
- **Ledger**: `artifact_written` entries on the table's outbox, for no
  member (the patch rides in them: `"patch": {"hp": 7}`); a `read` result is
  journaled as a placeholder (`{"kind": "artifact", "artifact":
  "sheet/Ana@2", …}`), the content was the model's for that turn only.
- **Exchange drawer**: the pinned sheet and the index of names in the tail.
