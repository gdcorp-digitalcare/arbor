# web/ — UI principles and the design kit

Every agent (and person) touching `web/` reads this first. These are the
owner's principles for the operator console, the kit that encodes them
(`src/design/`) and the tests that hold the line
(`src/design/__tests__/design.test.ts`). Quoted text is the owner's own words.

The console is the design kit's: `src/design/` holds the kit (tokens, one
theme, layouts chosen per job, the components) and the console built on it
(`console/Console.tsx`, its pages under `pages/`, their views under `data/`).
There is no other kit and no Mantine; the old console was retired on
2026-11-11. The kit's README, `src/design/README.md`, says what it is and how
to add to it; `docs/2026-11-07-design-console-pages.md` is the page-by-page brief, and its
section "What the old console did that this one does not yet" is the list of
capabilities still to come.

## 1. Rule of threes: primary, secondary, tertiary

Everything on a page asks for one of three levels of attention.

**Actions.** The primary action "represents the most likely action on the
page, not the risk/severity of the action … I don't need the biggest UI
element on the page to be a huge, solid-red DELETE button. Actually, the
exact opposite."

- **Primary**: one filled button per page, for the thing the reader most
  likely came to do. Pick it by likelihood and say why in a comment where it
  is chosen.
- **Secondary**: default or subtle buttons, menus. Also an inactive tab in a
  tab list (owner, 2026-10-03): the active tab is primary and every other tab
  secondary, dimmed, with no border or fill (`Tabs`).
- **Tertiary**: destructive and unlikely actions (delete, revoke,
  terminate, reset). A quiet text button at rest, protected by a
  confirmation. Only the confirm inside the question is red, and it is
  never solid.

  Primary is chosen by likelihood **in the current state**, not by a
  fixed role per button: irreversibility is what the confirm step is
  for, never the button's weight. Example: a session's Terminate is
  tertiary on an ordinary running session, where it is one unlikely action
  among several; once a root is `parked`, Terminate is the *only* action
  that does anything, so it becomes the page's primary action, still gated
  by the same confirmation. Same verb, weight chosen by state.

**Information** layers the same way (the TLDR convention):

- **Primary**: content visible on load. The reader should get the answer
  without clicking.
- **Secondary**: what expands on click beside or below it: a collapsed
  section, the level's rail.
- **Tertiary**: a `Drawer` for a linked thing (a trace, an exchange's
  request and response, a held call) and confirmation questions. Key a
  drawer off the query string (`?peek=`, through `console/query.ts`'s
  `useQueryState`) so it can be linked to and Back closes it.

### Vocabulary

The console says these words and no others (`docs/2026-10-05-design-rollout.md` §2).
The API keeps its field names (`release`, `settings`): only the console's own
strings change.

- **Build**: the compiled bundle, identified by its content digest.
- **Code release** (`v3`): a build a developer tagged as ready, with a note.
- **Configuration** (`#7`): everything an operator changes without a code
  release (the role map, vars, model roles, prompt overrides, budgets);
  never "settings" in copy.
- **Draft**: pending changes to the configuration, code release, labels and
  ingresses, not yet published.
- **Revision** (`r12`): what a session runs, one code release plus the
  configuration as published; shown as "r12 · code v3 · configuration #7".
- **Label**: a movable name on a revision (`stable`, `latest`); never "pointer".
- **Ingress**: the named address that points at revisions (a label, a fixed
  revision or a split) and the protocol it speaks (its kind); `latest` is the
  system's; never "route", never "ramp". (The gateway is gone since
  `docs/2026-11-06-design-exposure.md`: an app's surface is its exposed roots.)
- **Role**: the code's word for a kind of participant; the configuration's role
  map says which identities (audiences, attributes) hold it; never "audience"
  for a role.

## 2. Spacing

"A little more spacing between elements … It's very dense."

- Lines inside a paragraph keep their spacing (line-height is unchanged).
- Spacing between blocks (two `<p>`, table rows, cards, sections) is generous.
- Use the tokens, never an ad-hoc length: the `--space-*` scale in
  `src/design/tokens.css` (and `Stack`/`Row`'s `gap`). A module CSS file that
  writes a px, rem or em length fails the kit's lint.

## 3. Tables and lists

- The same field has the same column width in every section, not every
  column the same width: give each field the width it needs and hold it
  everywhere the field appears.
- One list split into groups is one table with section header rows, not one
  table per group.
- Tables are responsive: low-priority columns drop on narrow screens, and wide
  data scrolls sideways inside its own frame rather than the page.
- Dense lists use space and hairline row rules, not borders (owner review
  2026-11-08).

## 4. The kit and its pages

`import { … } from '..'` (from a page, `src/design/index.ts`). The kit's
components are listed and shown on the story page at `/ui/kit`
(`src/design/story/KitPage.tsx`, outside the console's shell; it needs no
node). The console's levels (the environment, an app, a session) each have
a row of pages in a rail (`console/paths.ts`: `ENV_ROW`, `APP_ROW`,
`SESSION_ROW`), every address built by `routes` there; a page reads one view
through `data/useView.ts` from the mock or the API (`?source=mock|api`,
`data/source.ts`). A path no page answers is the not-found page; a child page
a built page links to but that is not built yet says so in its level's shell.

Pages follow the kit's layouts (`layouts.css`): a page that needs a structure
of its own says why in its head comment, and states its behaviour at 1440,
1024, 768 and 390 there.

### Reading sections (owner, 2026-11-15)

How a page lays out sections that are read, not scanned (the app's Overview is the model).

- Sections are parted by space, not by horizontal rules. A table's rows keep their hairlines.
- A list is a table: a header row naming its columns, one row for each item.
- A fixed set of known keys is key and value, each key with a muted line saying what the key is.
- An icon that stands for a type is shown with the type in words, never the icon alone.
- A section head may carry a help button (`console/Help.tsx`): the page keeps its topics in a table,
  puts a `HelpButton` beside the head, and draws one `HelpDrawer` on the page; the open topic is in
  `?help=`, so it can be linked to and Back closes it.

### Behaviour comes from ui-sdk, as the need arises

The kit's look is ours (tokens, layouts, the data drawings). Its interaction
behaviour (focus, keyboard navigation, dismissal, popups, typeahead, drag,
resize, virtualised lists, the ARIA they need) is not written by hand any
more: it comes from ui-sdk (`@ui-sdk/react`, `@ui-sdk/core`;
https://ui-sdk.dev, Apache-2.0, in beta), which renders unstyled parts
(owner, 2026-11-14). The move is incremental, never a sweep:

- A new kit component with such behaviour is built on ui-sdk. An existing one
  moves when its behaviour needs work (a defect, an accessibility gap, a new
  interaction), not before.
- The first use adds the dependency, and `@layer ui-sdk;` at the top of
  `base.css` (its few functional rules sit in that layer, so ours win). Read
  `@ui-sdk/core/web.css` before importing it: nothing of its look comes in.
- A part is styled as every kit component is: a CSS module on tokens, passed
  through `className`, its states by the part's attributes (`data-open`,
  `data-pressed`, `data-disabled`, …). No Tailwind.
- Pages still import the kit, never ui-sdk: it stays behind `src/design`.

## 5. Enforcement

`src/design/__tests__/design.test.ts` reads the source tree, so it stays
cheap. It fails when:

- a `*.module.css` writes a hex colour, a colour function or a px/rem/em
  length, or reads a custom property that is not a token, a theme role or a
  listed local one;
- the theme does not define the same roles by day and by night, or anything
  writes or reads `data-style`;
- a file under `src/design` imports Mantine, or a file other than `icons.ts`
  imports Tabler;
- a script writes a colour value or an inline style outside its allow-list;
- a caller restyles an atom;
- a text role fails its contrast.

`src/design/__tests__/plates.test.tsx` holds every routed page to a plate.
To fix a failure, use the kit's roles and tokens. Allow-listing something is a
design decision: write a reason someone can disagree with.

## 6. Talking to the node

Participant routes go through the client. Everything a participant does
(read a session's views, open a session, send, answer a waiting call, join or
leave, who am I, redeem an invite, any resource module's route) reaches the
node through `@arbor/client`, via `src/infra/client.ts` (`arbor`,
`clientAs(token)`, `sessionAs(app, id, token?)`), the one place that connects.
`src/infra/api.ts` is the operator's door: `/v1/admin/…`, the session listing
and the journal (ledger, logs, costs, exchanges). An operator acting as a
participant still goes through the client, with the operator's token. Both
send the browser's token (`src/infra/token.ts`, localStorage `arbor.token`),
with one exception: on a development node, while the console acts as someone
(`design/console/identity.ts`), the client sends that participant's minted
token, held in memory only, for what a participant does (a post, an answer, a
join); `api.ts` and a session's views (`operatorSession`) still send the
operator's, so the console's pages read the same whoever it acts as. The
console's own sign-in (the token drawer, `/ui/join`, act-as) exists only where
the node's `me.dev` says it is a development node: a deployment signs people
in through its own identity provider (`docs/2026-11-07-design-console-pages.md` "Sign-in").
`go test ./ui/` fails a `/v1` literal in `web/src` that names a participant
route, and reads `api.ts`'s `API_BASE`; `src/infra/client.rules.test.ts` fails
an `infra/api` import from the participant files it lists. When the client
lacks something a page needs, add it to `@arbor/client` (with a test in
`client/test` and a line in its README), never a fetch beside it. A view's
failure is asked the same questions from either door with
`src/design/data/errors.ts` (`envelopeOf`).

`src/infra/` is kept deliberately small: the two doors, the token, and
`quality.ts` (the quality module's wire types, which a Go test,
`quality_console_test.go`, holds field for field to the module) with the few
types it names (`types.ts`).

## Also

- The UI reads only Arbor's API (`/v1`, at the root). Call sites write
  `/v1/…` exactly as the route table does; `API_BASE` is empty, and the
  router's base is Vite's (`/ui/`).
- What is open on a page (a tab, a window, a drawer) is in the path or the
  query string, so every view can be linked to.
- Files the Go side reads and must stay where they are: `src/infra/api.ts`,
  `src/infra/quality.ts`. The bodies the node serves, for a mapper's test, are
  outside `web/`: `testdata/views/*.json` (written by `web_fixtures_test.go`
  with `ARBOR_WRITE_FIXTURES=1`) and `cli/testdata/activity/*.json`.
- Checks: `pnpm -s typecheck && pnpm -s vitest run` (from `web/`).
