# How the model got here

One page of the decisions behind `docs/model.md`, kept so nobody reopens them
without knowing why they were made. The design documents that made them
(`docs/core-model.md`, `docs/2026-10-04-design-kernel.md`, `docs/2026-10-04-design-resource.md`,
`docs/2026-10-04-design-agent.md`, `docs/2026-10-04-design-access.md`, `docs/2026-10-04-design-catalog.md`)
keep the long form; `docs/2026-10-04-note-core-model-mapping.md` is the inventory of the code
before the change.

## The first model (September 2026)

Arbor began as a durable agent runtime in the Orleans and Temporal family: an
agent is a row, nothing runs between turns, a node claims the row, runs one
turn in steps, commits each step and lets go. The decisions that still stand
from that period:

- **The step is the unit of commit**, never the turn. Immediate spawns,
  mid-turn merges and resume from the last committed step all follow from it.
  The last piece, "nothing is deferred to the turn's final commit", was taken on
  2026-10-03 when the lifecycle diagrams showed how many states deferral had
  grown.
- **One ledger per session in causal order**, positions allocated inside the
  commit; no channel between agents the ledger cannot see.
- **The loop is Go and ours.** App code declares and decorates; it never writes
  a model loop. The first adapter drove another framework's runner and had to
  fight it at the step boundary, so the engine was written here.
- **Providers on the vendors' official SDKs**, constructed hermetically, held to
  one conformance suite; the gateway, not a provider, retries, breaks circuits,
  falls over and prices. The neutral item format is the OpenAI Agents SDK's.
- **Cost per call, from the first call**, in micro-dollars, with unpriced never
  silently zero; the model never sees a number it could optimize against.
- **Payloads behind placeholders in a blob store**, a third storage abstraction
  beside the coordination store and the ephemeral store.
- **One binary, two profiles** (SQLite in-process; Postgres with Redis and S3),
  made safe by one contract suite per abstraction. SQLite is a port of the
  in-memory store's Go logic, not of the plpgsql.
- **Framework and flavors**: Arbor is vendor-neutral; company-specific pieces
  implement exported seams in their own modules. One URL layout, `/arbor/…`
  for the node, the rest for a flavor. The RPG flavor was retired on 2026-10-18
  (kept at the tag `rpg-flavor-final`) in favour of a service above Arbor, its own
  process and repo reaching a node through the API and `@arbor/client`, with one
  binary, `arbor`.
- **A tenant is a separate cluster.** Inside one: app, partition, session,
  actor. A partition is one optional immutable key on a session.
- **Builds, releases, revisions**: a build is a content digest, a release tags
  one, a revision publishes a release with a settings snapshot; sessions pin a
  revision. The bundle ships its defaults and settings override by name
  (prompts included), because "the bundle should always work, even when
  wrong". Migrations between releases are deferred until the product is nearly
  complete.

## Why the model changed (2026-10-04)

By early October the kernel knew too much. The step commit had 21 fields; the
store interface had 73 methods, among them notes and named artifacts; the agent
loop's ideas (phase, task status, held calls, join, loaded skills, pins) sat in
the kernel as columns, events and wake-policy special cases; memory had three
write paths and a snapshot machinery built only to bound their rebuild; about 30
helpers each answered part of "who is this caller"; a participant read a
filtered ledger.

The owner and Claude agreed a smaller mental model, written as
`docs/core-model.md`: an actor is an inbox, a ledger, a `receive` and an
outbox; it advances only by committed steps; a step commits exactly four things
(messages consumed, the result of one recorded call, messages sent, new state);
bindings carry outboxes to inboxes; an agent is an actor whose `receive` is the
LLM loop; resources with more than one writer are modules with storage of their
own; access is coarse in the core and fine in the bundle's code. Seven tensions
were settled on the way:

| Tension | Settled as |
|---|---|
| Budgets need exact accounting but middleware owns no kernel state | The meter is the kernel's and exact; pricing and policy stay outside |
| Session labels | The kernel's; an actor may update them from a step |
| Memory loses its free rebuild from the ledger | Accepted: it brings its own storage and a fork rule |
| Events as inbox messages: fan-out, order, resumption | Bindings, with the Gateway as the outside listener's stream |
| `receive` gets the ledger | A reader that starts at any index, with each actor's own sequence |
| Kernel rules in Postgres procedures | Allowed for kernel operations, proven by the contract suite; never for a feature |
| The RPG feed reads ledger rows | Rewritten on the outbox read |

Decisions taken during the build, each in its design document's "Decided"
section: caps are configurable thresholds with `notify`, `refuse` or `stop`
at actor, subtree and session scope; bindings filter on type only; the names
are `Behavior`, `Receive`, `Step`, `Send`, `Binding`, `Gateway`, and "actor"
for the basic unit with "agent" kept for the LLM case; waiting on several
things is the behavior's decision, not the wake policy's; status is a
projection the step commits; the loop's event kinds are recorded entries the
kernel ignores; a participant reads the outbox, never the ledger; delegation is
the authentication middleware's, as one identity for the person; "participant"
everywhere, never "member".

## After the rewrite (2026-10-04)

- **The catalog and the directory are planes beside the kernel**, each with a store
  of its own in the same database and no code that assumes a catalog or directory
  write shares a transaction with a kernel write. A session carries its pinned
  definition (`domain.Definition`) and the engine reads code by build digest, so
  nothing in the kernel, the runtime or the loop asks the catalog anything while a
  session runs.
- **No backwards compatibility** (owner): Arbor is pre-release and keeps no data
  worth migrating, so a changed schema or stored shape is created fresh and a renamed
  name is renamed everywhere at once, with no alias kept.
- **A closed session is archived, not deleted** (owner, 2026-10-04; built
  2026-10-05, docs/2026-10-04-design-archive.md): its rows leave the kernel's tables for one
  archive file in its blob home and its row stays, archived; purging (the row, the
  blobs, the file) is always explicit, an operator's or an app's `purge_after`. The
  first build (5e) deleted a closed session outright, with no archive.
- **A turn is a trace; a session never is** (owner): a long conversation would make a
  trace too large for a trace backend. Each turn starts its own root span and links
  to the messages that woke it, and the `session.id` facet joins a session's turns.
- **A fork is taken only at the end of a write** (owner, 2026-10-05). A fork could be
  taken at any row of the ledger, the middle of a commit included, and nearly every
  fork defect the stress test found lived there: a consumption kept without the step
  that made it, a close read from rows that followed it, a send cut from its spawn,
  a child left closing because the fork cut its closing commit, an outcome derived
  for a session forked between its last close and the outcome. Each was fixed with a
  rule of its own. A fork in the middle of a write is a state the system was never
  in, and a developer retrying a turn wants a step boundary anyway, so the stores now
  record where every write ends, the ledger read marks those rows, and any other
  position is refused with the nearest ones named. The rules that existed only for a
  fork inside a write were deleted with it.
- **A fork shares its origin's bytes** (owner, 2026-10-21). A fork was a full copy:
  every ledger row, with every actor id inside every document rewritten at copy time,
  and step entries were about nine tenths of a ledger's bytes. Git's trick is content
  addressing, not parent pointers: a fork that pointed at its origin's rows would make
  every read walk a chain and tie the fork's life to its origin's, while a row that
  names its bytes by their hash lets any number of sessions hold the same bytes and
  lets each be purged on its own. So step entries and outbox payloads moved to a
  content-addressed `ledger_blob` table, a fork copies the skinny rows, and the id
  rewrite moved from copy to read (the bytes cannot be shared if each copy rewrites
  them); the small, mutable or hot columns (messages, facts, actor state) stay inline
  and are still re-keyed at copy.
- **A trial is a session kind, not a label** (owner, 2026-10-21). A trial was a
  session carrying the reserved labels `arbor.trial` and `arbor.fork_at`, and every
  rule that treated it differently asked for the label: the listing, the stats, the
  retention sweep. The owner's rule is that a type discriminator is what changes the
  engine's behavior, and a label is the app's data: it can be set by a commit, it does
  not reach a metric, and a filter on it is a JSON probe. So the kind became a column
  (`live`, `trial`) set at creation or fork and never changed, a store-side filter, and a
  facet (`session.kind`) on the trial's telemetry, which closed the gap the label left:
  the metric-backed stats now leave a trial out too.
- **A tool's handler is the unit a mock stands in for** (the evals brief, 2026-10-21;
  `docs/2026-10-21-design-eval.md` §5.6). Evals answer a tool's call without running it (a stub, a
  generated answer, a replay), and a tool that kept its state in its handler lost it
  whenever something answered in the handler's place. So a tool gained `before` and
  `after` hooks that run around whatever answers, the handler's result became the unit
  of record (kept beside what `after` returned, so a replay runs the hook again over it),
  and `output`, a JSON Schema every result is held to, made the real tool and its
  stand-ins one contract. A tool with `output` and no handler is a mock the model
  answers in JSON mode; the environment, not the bundle, decides whether a node may run
  one (`tools.mock`), as it decides a capability, so a prototype's mocks cannot reach
  production.
- **A variant is an overlay on the pin, not a catalog revision** (2026-10-21,
  `docs/2026-10-21-design-eval.md` §5.2). An eval compares variants of an app: another prompt's
  text, a tool described otherwise, another model. Publishing each as a revision would
  write the catalog once per variant (a staged change, a publish, a label) for what is
  thrown away after a run, and a hundred variants would be a hundred revisions in the
  app's history. The session already pins its definition, so the variant is an input to
  that pin: an overlay applied before the session is written, recorded on it
  (`params.fork.overlay`, `params.overlay`), and nothing written anywhere else.
  Promoting a variant is the catalog's existing path. The manifest stays the build's
  bytes (the overlay goes into the params the engine reads), so nothing keyed by the
  build's digest serves a stale tree. How far a trial runs is a cap for the same reason:
  the kernel already stops an actor at a cap, so an until is one stop on `steps` and no
  new mechanism.
- **One table of intercepts, not a mode per thing** (the evals brief, 2026-10-21; built
  the same day). A fork had two fields with two vocabularies for who answers its calls
  (`tools` recorded, live or stubbed with `stubs`; `model` live or recorded with
  `strict`), and every new thing a trial wanted to stand in for (an http call, a module
  method, a fault, a generated answer) would have been a third. But a behavior reaches
  the model, its tools, the modules and the outside world only through recorded calls,
  so every recorded call is a cutpoint by construction, and an override is one policy
  on who answers one: a row of a cutpoint and a mode, recorded on the session
  (`params.intercepts`). The fields went under the no-compatibility rule; a replay is
  the fork with the model's row recorded. A tolerant replay needed a point the
  tolerance holds to that is not always the fork's (a replay from the start onto a
  changed prompt), so the row carries `through`. The seed is keyed by the case, never
  the session, so two trials of one case under one seed draw alike.

- **Import is the inverse of archive, not a second format** (2026-10-21,
  `docs/2026-10-21-design-eval.md` §5.5). A case is a point in a session; forking it needs the
  session's rows on the node that forks, and a CI node has no production session. A
  case could have been its own record (a list of messages to replay), but the archive
  already holds a session whole in the shape every read serves, written by the code
  that reads it back. So a case's prefix is an archive cut at its point, and importing
  it writes the rows a fork at that point would have copied: the import plan is the fork
  plan over the file's rows, so the id and position rules stay one piece of code. A
  transcript from outside is the same file written by someone else. The file gained what
  the ledger's rows alone do not say (each actor's own ledger, which a trial's agent
  reads its history from) and the header names the definition by reference, so an
  import onto another revision runs the fork's compatibility check.

- **A check reads compare's reading, and a state path the state the actor ended with**
  (2026-10-21, `docs/2026-10-21-design-eval.md` §7). A check written against one trial must read
  the same against another, which is what compare's canonical form already guarantees;
  a second reading would drift from it, so compare's moved to domain and both use it.
  A step keeps only the state's hash (the state is a snapshot on the actor row), so a
  path's value exists only where the actor ended: journaling the state per step would
  have been a kernel change for one feature, against the rule that a feature is derived
  from the ledger. A state path is a check on the outcome, and the hash compares it whole
  with the baseline's.
- **Evals are the operator's module, always on** (2026-10-21, `docs/2026-10-21-design-eval.md`
  §8, `docs/2026-10-04-design-resource.md` §7). Every other module is the app's: a bundle declares
  it under `uses` and its routes resolve that declaration. A case, a variant and a run
  are the operator's experiments on an app, not something the app's author opts into,
  so the module takes no declaration and its routes name a scope of their own
  (`Needs: operator`): the app scope with nothing declared to resolve and no
  participant, so an operator's routes stay closed to every role whatever a bundle
  grants. A prefix is a content-addressed file under the module's home rather than a
  row, so it survives the purge of the session it was cut from, and its count is
  derived from the cases rather than kept beside them.
- **The run is the one aggregate with a lifecycle, and its baseline runs first**
  (2026-10-21, task E2, `docs/2026-10-21-design-eval.md` §6). Everything else in evals is a
  value an operator writes and reads (a case, a set, a variant, a result); the run is
  the only thing that moves on its own, so it alone has states, a loop that owns it
  (the module's, a node service) and a hook into the kernel (`evals.Host`, the
  schedules module's poster is the pattern) through the same use cases the operator's
  routes expose. A cell's result is written the moment its trial stands, so the run's
  progress is in its rows and a node that boots again goes on with the same trials
  rather than starting them over. The baseline cell of a case runs before the case's
  others because two of the four things a result keeps are relative: the compare is
  against the baseline's trial and a state-hash check reads the baseline's side, so
  the others need it scored and still readable (archived, purged only once the case's
  cells are all in). The run acts as the evals service rather than as the operator who
  started it: an operator reaches a trial's actors only to read, a trial is posted to
  and terminated, and a resumed run has no one's token.

- **The cell view is the compare view, and re-run from here is the probe** (2026-10-21,
  task E4, `docs/2026-10-04-design-resource.md` §7 "The console"). A cell's question is "what did
  this variant change", and the compare against the baseline cell is that answer in
  the four slots a step commits, so the cell view reads the module's compare summary in
  the compare page's words and colours and opens the full compare page (each trial from
  its own point, the route's new `from_b`) rather than inventing a second reading of a
  diff; a purged trial keeps only the summary and the excerpt, which is why the run
  keeps them. "Re-run from here" is the probe and not a fork because a fork is a session
  to watch and a probe is a question with an answer: the trial runs to its until, is
  judged by checks and lands as a run of the app's evals, so it can be read later beside
  the regression runs, compared, and saved as a case. The two modals share their inputs
  (the base, the intercepts, the overlay) and differ in the submit and the result.

- **The evals build was verified from assumptions, not from the code** (2026-10-22,
  `docs/2026-10-22-report-eval-verification.md`). The owner asked for "really good unit and integ test
  coverage" and said to "start with assumptions around how things should work and then
  validate against the real code". A test written from the code proves the code does what
  it does; one written from the intended behaviour finds where the build drifted from the
  design. So 121 one-line assumptions were written from the brief before any test was
  read, and four provers found or wrote the test for each: 56 were already proven, 57
  gained a test, six were red and the code was wrong (a trial's delivery span without its
  kind, a mock tool's answer unsteered by the scenario, a sent check's audience on an
  entry no gateway carried, a broken cell's trial left running, a malformed `arbor eval`
  flag exiting as a failed check, a probe's refusal shown bare), one was red against a
  sentence that read either way and the owner decided it (compare does not show an
  overlaid prompt: it judges behaviour, not the request; compare stays, the sentence in
  model.md was reworded, and a test now says so), one is a documented gap. The coverage numbers barely moved, which is the
  point: the tasks had been built red-first, and the pass bought breadth and the
  confidence that the tests say what the design says.

- **A judge answers through a recorded call, and the shipped judges are one app**
  (2026-10-22, E5, `docs/2026-10-04-design-resource.md` §7 "The judges"). The brief asks for "a score
  and a reason as structured output". Parsing it out of a reply's prose would make the
  run's reading depend on how a model words a sentence, and a model's JSON mode is not
  every provider's. A tool call is already structured, already recorded in the step's
  calls slot (where compare and the checks read), and already held to a schema by the
  model's own tool use: so each judge has one tool, `score`, whose parameters are the
  answer and whose handler only acknowledges it, and the run reads the call's arguments
  from the trial's ledger. No SDK change was needed, and an app's own judge is any root
  with the same tool. The two shipped judges are one app (the evals app, `arbor-evals`
  since E6), rather than two: one build, one set of settings and budget, one boot publish
  beside the drafter's and one `--no-evals-app`, and a judge's trial is a session of the judge's app as §5.1 of the brief
  says; the preference judge and the rubric judge differ only in their prompt and their
  tool's schema, which is what roots of one app are for.

- **The simulated user is a trial of the shipped app, driven by the run, and its messages
  are given items** (2026-10-22, E6, `docs/2026-10-04-design-resource.md` §7 "The simulated user").
  The brief says "the simulated user is one more actor" in the subject's session. It cannot
  be: a trial is a session of the app under test, pinned to that app's bundle, and the run
  has no way to add an agent to someone else's bundle (an overlay changes prompts, tools and
  models, never the forest), nor should it, since an extra actor would show in the trial's
  forest, its compare and its checks as if the app had it. So the user is a trial of its
  own, a root of the app Arbor ships for its runs (the judges' app, renamed `arbor-evals`
  for the three roots it now holds), and the run is the wire between the two sessions, as
  it is for a judge: it reads each side's ledger and posts to the other. Its messages reach
  the subject as given items do (`Host.Post`, from the case's participant or as the
  service), because that is what a person's message is to the subject: a `user_msg`
  consumed by the entry root, so the checks, the excerpt and compare read a simulated
  conversation exactly as a given or a recorded one, and nothing in the kernel learns
  about simulation. The user ends the conversation through a recorded call, `done`, for
  the judges' reason: the run never parses prose. Every move is derived from the two
  ledgers rather than kept in the module's store, so a resumed run picks up mid-conversation
  with nothing more than the user trial's id.

- **The kernel's faults are a decorator in the root, and a `--dev` node's only**
  (2026-10-22, E9, `docs/2026-10-04-design-resource.md` §7 "Chaos"). The brief wires the
  `kernel:<fault>` cutpoints "to the stores' fault switches", but those switches are the
  memory stores' test hooks (`FailCommitWhen`, `Unavailable`, `FailNext`), global to the
  store and absent from SQLite and Postgres: a chaos run on a real node could not reach
  them, and one trial's fault would land on every session's calls. A fault that is a
  store feature would also be a feature in the kernel's store, which the layering forbids
  (a feature is derived from the ledger or lives in a module). So the faults are a
  decorator over whatever stores the node runs on, in the composition root, the one place
  allowed to hold the kernel's store whole: it maps each fault onto an error the kernel
  already answers (a commit refused is a crash the kernel retries; a lost lease is the
  lease let go and the commit refused as the fence refuses a stale epoch, so the next
  claim takes over at once, with no TTL to wait out; the ephemeral and artifact faults are
  the unavailable those stores already return), keys it by the trial's session, counts per
  actor, and is proven to change nothing for any other session by running the stores'
  contract suites through it on memory, SQLite and Postgres. It is composed only under
  `--dev`: a production node never runs a store call through it, and a kernel row
  anywhere else stays refused, so a fault cannot reach live traffic by a mistyped case.
  The kernel's own record of a fault (a crash marker, a park) is never faulted, or the
  ledger could not say what happened and a schedule of every call would leave an actor
  that can never park.

- **A repeated cell is one result holding its repeats, not a result per repeat**
  (2026-10-22, E8, `docs/2026-10-04-design-resource.md` §7 "Tuning"). A result is keyed by its
  cell (run, case, variant) in every store, every reader (the summary, the cell view,
  `arbor eval results`, the judges, the resume) and the console's grid; a repeat index in
  the key would have changed all of them for a rule whose answer is about the cell: did
  this case pass under this variant, how reliably, at what spread of cost. So the cell's
  own fields stay what every reader reads, now the aggregate (a check passes when it
  passed in every repeat, the mean score, the summed meter), and the repeats sit inside
  it with what the aggregate was made of; the one in flight is named by the cell's own
  session fields as a single trial is, so the resume is the one it was. The cost is a
  bigger row for a repeated cell, bounded by the twenty repeats a policy may ask for.

- **A tool overlay is not promoted** (2026-10-22, E8, §7 "Promote"). A revision is a
  release plus configuration (`docs/2026-10-05-design-rollout.md`): a prompt override, a model per
  agent, are settings a draft can carry. A tool's description and parameters are the
  bundle's code, declared in its scripts beside the handler that reads those parameters;
  the overlay puts them over the bundle's tool in a trial's pin, which is a test of the
  wording, not a change the catalog can hold. Writing it as a revision would mean a
  settings field that overrides code, which is the backdoor the catalog was built to
  close (a bundle never depends on anything outside itself). So the promote refuses it,
  and the winning definition goes to the author as a change to the bundle, published as
  a release.

- **The ingress is the address, and the gateway only the entrance** (2026-10-23 to
  2026-10-24, `docs/2026-10-23-design-ingress.md`, built I1 to I5 and verified in
  `docs/2026-10-23-report-ingress-verification.md`). The owner's question, after the evals' fourth wave,
  was "same app, two roots, each with their own gateway that point to different
  versions; one gateway might point to a revision that doesn't have the other root."
  The model's answer should have been that it cannot be expressed. Instead four ideas
  each picked a revision or a root in their own order: the gateway (in a revision's
  configuration, yet through its route deciding which revision runs, so a thing
  versioned with the code chose the version), the label (a git-tag name that a route
  could follow, which gave it traffic meaning through the back door), the entry root
  (a third address, used when no gateway was named) and the partition address (which
  read the gateway only when it opened a session). Two bugs followed, both read from the
  code and covered by no test: a customer routed through the customer gateway to a
  revision without the customer root was handed the support agent, labelled as if they
  had come through the customer gateway (the creation fallback to the entry root's
  gateway); and a partitioned post through gateway `b` that met a running session was
  delivered to the entry root, 202, no warning. The ingress moved the route's three
  target kinds (a label, a revision, a split) to a named, unversioned binding beside
  the revisions, with the gateways it exposes and whether it is public, its moves
  logged; a session is addressed as ingress then gateway and resolved in that order (the
  ingress, the revision, the gateway read out of that revision), so a gateway is read
  only from a revision that defines it and the fallback has nothing to fall back from;
  a partition post through a gateway the running revision lacks is refused
  (`conflict.partition_gateway`) instead of delivered elsewhere. The canary header went
  with the route: a tester's canary is a private ingress, and an operator who wants a
  revision outright opens it explicitly. The kernel still never learns about routing.

- **The draw is per gateway** (same brief, §3.4). An operator ramping `a` ten percent
  onto `r4` while `r4` also introduces gateway `b` has one ingress, one split, two
  entrances that do not exist on the same revisions. Refusing the split would force two
  ingresses for one rollout; drawing over every revision would hand `b`'s callers a
  revision with no `b`. Drawing only among the split's revisions that define the named
  gateway, weights renormalized, gives each gateway the part of the split that can
  exist: through `a` the declared 90/10, through `b` all of `r4`, and the reverse while a
  revision that removed a gateway is retired. A share that defines none of an ingress's
  gateways is dead weight, warned at publish, not blocked, and the console shows the
  effective split per gateway so the operator sees what each entrance will get.

- **The entry root is not an address** (same brief, §3.6). `Manifest.Entry` was the root
  a session "is opened to talk to" and quietly became the creator's grant target, the
  partition post's target and the fallback's, so a session opened through one gateway
  could be wired to another root. With gateways declared by the bundle, the first
  declared was the default a caller naming none came through (until I6, 2026-10-24: the
  owner made the path always name the gateway, and a schedule name its own), and every
  other use of
  "the entry" is the session's gateway root: `Session.EntryAgent` keeps its name and is
  set from the gateway in every open (`""` for an instanced root until an instance
  exists, since a definition's name is no agent id), the creator's post and tail are on
  it, and the exposure is keyed by gateway id so two gateways on one root keep their own
  surfaces. The kernel's reads of `EntryAgent` (the outcome on close, the steps cap's
  tell, the fork's remap) did not change and now mean the gateway's root.

- **The bundle declares its gateways, and the role map is data** (2026-10-23,
  `docs/2026-10-23-design-ingress.md` §3.1 as amended). The verification found a gateway's audiences
  never asked of the caller who opened through it, and the owner's rule for code against
  settings (the code knows the coarse kind of caller it serves, never the deployment's
  specifics) put the entrance, its root and the roles it serves in the bundle, like its
  roots, the configuration tuning a declared gateway and never adding one; who holds a
  role is then the deployment's, a list of admits per role once per app (`roles.{role}`:
  an audience, or `{audience?, attrs?}`, OR across the list and AND within one), because
  a list is all an operator's form, a check and an overlay need to read, where an
  expression would have to be parsed, linted and rendered, and `authenticated` joined
  `anonymous` and `service` as a reserved audience so "anyone signed in" needs no
  expression either.

## The layer names (2026-10-05)

- **Three layers: the kernel, the standard library, the application** (owner). The
  earlier "three tiers" table listed the kernel, capabilities and middleware as one
  stack, but middleware is not a layer: it sits at fixed interception points around
  the edges, as the catalog and the directory sit beside the kernel and a flavor is a
  packaging. The table also left out what the implementor writes. "Capabilities" was
  already the name of the node's capabilities document (`/v2/capabilities`), and
  "primary, secondary, tertiary" ranked what is a stack. The prior art is the Erlang
  VM and OTP: processes and mailboxes, a standard library of behaviors (the agent
  loop is one, as `gen_server` is), and the applications written on them. "Framework"
  is the casual word for the kernel and the library together.

## The capstone's build order (2026-10-10 to 11)

Moved here from the backlog on 2026-11-07, as it stood there: the ten items the
scenarios set, each with what its build left open at the time. What is still open
stands in `docs/tasks.md` as rows of its own; these paragraphs are the record.


The three scenarios in `docs/scenarios/` (the README is the view across them) set
the order; the capstone is the assistant in `docs/scenarios/arborclaw.md`, thinnest
slice first: one scheduled morning brief that fetches two sources, writes an
artifact, and a dashboard that shows it. Each item's spec is the scenario decision
it cites; a design document only where the README says so.

1. **`arbor:http`**: first cut built 2026-10-10 (`docs/2026-10-10-design-http.md` "Built").
   Left: forks (§3 of that design), `price_micros`, the exchange drawer and the
   inspector's event row, the per-endpoint rate, the two lint rules, the `HTTPCalled`
   latency metric and `HTTPExchange.Replayed` (the runtime-level test through
   `arbortest` with an injected transport is `http_runtime_test.go`). The sheet's `missing_env` probe reads the
   environment from the root (`http_module.go`) beside `secrets.Env`; one reader would
   be cleaner.
2. **Completion, declared on the actor.** A root may already terminate itself with
   an outcome and a session closes with its last actor; add the declaration (off by
   default, roots only, on the sheet), ending a session while other actors are live,
   and the agent tool. (rpg.md participant's chair; support.md developer's chair.)
3. **The client SDK and the per-app package** served by the node as an npm
   registry: generated types, the bound contract, dist-tags as labels.
   (`docs/scenarios/README.md`; the application-plane design document, to write.)
   The version and contract rules are built (2026-10-10, `docs/2026-10-10-design-application.md`
   §4 "Built"), the three settings documents with capabilities as code (§5
   "Built"), and the client SDK, `@arbor/client`, with the node's `contract_drift`
   warning on open (§9 "Built (2026-10-10)"), and the per-app package with the
   registry that serves it and `@arbor/client` at `/npm/` (§8 "Built (2026-10-10)"),
   and the CLI (`init`, `env`, `dev`, `deploy`, `release`, `settings`, `pull`, `npm
   setup`, `session`, `docs`; §3, §6, §7 "Built (2026-10-11)"), and the console on
   `@arbor/client` (§9 "Built (2026-10-11): the console on the client"). Done
   (2026-10-11) but for the gaps that follow.
   Left: `seed` as a project per example (it still
   publishes `examples/seed/NN-name` directories with their settings files); and
   `session open --as` (no role choice: the gaps below). Two gaps the
   client step found: a role choice at open (`sessions.open(..., {as})`: the role map
   and the gateway decide the creator's role today, the first role the gateway serves
   that the map admits the caller to, `domain.AppSettings.CreatorRole`, and the open
   takes none; the generated package wants the caller to choose among the roles the
   gateway serves) and CORS on the API (no headers today: a browser app on another
   origin cannot call the node).
4. **The filesystem workflow**: built 2026-10-11 with item 3's CLI (`arbor init`,
   `arbor dev watch`, environments by name, `arbor deploy`, `arbor label set`, `arbor
   settings`, `arbor pull`; `docs/2026-10-10-design-application.md` §3, §6, §7 "Built"). Left:
   a deploy clearing an override its pulled default now equals (§5); the scenario's
   `dev watch` test run (`test/` against recorded sessions) and `settings set` with no
   `--env` editing `arbor.yaml`; promotion carrying the origin's defaults as they were
   at release (it carries the origin's current defaults document); the toolchain
   recorded on a build (promotion compares digests only). The URL rename is built
   (2026-10-10, §9 "Built": `/v1`, `/ui/`, `/npm/`, no `/arbor` prefix).
5. **The actor as an operator unit**: built 2026-10-11. Stats by actor and by model
   (`by=actor|model`, metric-backed from the nodes' reflections, `arbor stats`, the
   overview's By actor and By model, the metrics page's grouping); a session's costs by
   actor carry the definition and its share, and the Costs tab rolls them up by
   definition; `agents.<name>.caps` on every actor of a definition (roots at creation,
   children at spawn, from the pinned definition); the per-actor model override proved
   to reach a spawned child; the actor view as the session's front page
   (`docs/model.md` "The console"). Left: the metric-backed rows reach back a day (a
   node reflects 24 h at most) and lose a node's account when it goes stale, so a week's
   spend by actor needs a store of its own (the spend record keyed by definition, or
   the meter's series kept longer); the flow on the actor view is over the ledger window
   the page loaded (the newest 1000 rows and the follow), not a chosen window; the
   operator's session list does not yet rank sessions by an actor's spend.
   (rpg.md operator's chair; arborclaw.md.)
6. **`arbor:node`**: Arbor's own API from actor code under a grant, native (the
   module calls the use cases in-process, never over HTTP), for a health monitor,
   a self-tuning app and a steward that changes another app's structure.
   (arborclaw.md operator's chair; README pattern 8.) Built 2026-10-11
   (docs/2026-10-11-design-node.md "Built"): `nodemod/`, the environment's policy
   (`capabilities["arbor:node"]`: scopes, apps), recorded and replayed calls, the
   answers as the API's views. Left: steward trials against recorded sessions
   (item 7); a tool handler's calls replayed on resume (they re-run with the
   handler); a lint rule for an import with no policy in the target environment;
   the console's ledger line for a node entry; routes, providers, config and
   identities from the module.
7. **The operator's loop**: replay against recorded exchanges with the first
   differing request as the branch point, fork in production as an isolated trial,
   fork onto a revision or label, compare. (rpg.md operator's chair.) Built 2026-10-11
   (`docs/model.md` §2.12 "Fork onto a revision", "Trials", "Replay", "Compare"):
   `ForkSessionCmd` Revision/Label (conflict.fork_incompatible from the declaration diff),
   Trial (a session kind since 2026-10-21, `Session.Kind`: out of `FindSessions` and the
   stats, archived by the retention sweep when it ends), Model recorded/Strict (the replay decorator in
   `loop/replay.go`, the branch point as a `replay_branched` fact), `FeedReplay`
   (`POST /v1/sessions/{id}/replay/next`), `CompareSessions`
   (`GET /v1/admin/sessions/{id}/compare`), the state hash as a step note, `arbor session
   fork|replay|compare`, the console's compare page and fork modal fields. Left: trial sets
   with a judge (a set of forks with the variant each ran and a judge's scores), the tuner
   app that proposes variants, a Node replay host (replaying outside a node). Found on the
   way: `FeedReplay` feeds posts and client events only (a held call's answer, a timer, a
   participant joining are not replayed). The replay reads the origin's exchanges whole once
   per activation (an index by definition, or a cache per fork, when sessions grow long). A
   fork onto another release keeps the origin's release in its actors' definition urns.
   `params.fork.branch` is filled on read from the fact, not written (no store write of
   params). The metric-backed stats (by actor, model) counted a trial until the kind
   (2026-10-21, eval-design K1) put `session.kind` on its series. The ledger import is done
   (2026-10-21, eval-design K4: `usecase.ImportSession`, `POST /v1/apps/{app}/sessions/import`,
   `arbor session import`, `arbor session archive --at`); what an archive does not keep (a
   message's due time, a binding's delivery record, the content of a node's blobs) an import
   reads as its default.
   Addendum 2026-10-21: a fork no longer copies its steps' entries or outbox payloads;
   they live once per content in the kernel's `ledger_blob` (SHA-256 key), the copied
   rows share the origin's refs, and the store re-keys them on read through the fork's
   `fork_ids`/`fork_end` (`domain.ForkRekey`, composed for a fork of a fork); a purge or
   an archive deletes the blobs no remaining row names (`docs/model.md` §2.12 "Fork").
   Left: Postgres re-keys on read with `_fork_rekey_json` (a regexp per id) on every
   copied row a read returns, so a long fork with many actors pays that per read; a
   cached or Go-side re-key if it shows.
8. **The outbound target**: a gateway's root's outbox pushed to a webhook, a queue
   or a stream, at least once, idempotent on the entry. (support.md "The layer
   above".) Built 2026-10-11 (docs/2026-10-04-design-resource.md §5): a module with its own
   store, not a kernel binding kind (the kernel's binding ends at the Gateway
   stream; `module/outbound` follows it from a cursor). `gateways[].outbound`
   (settings only; url, credential, headers environment-only and redacted), pinned
   as `uses.outbound`; one signed POST per entry with `Idempotency-Key
   <session>:<gateway>:<pos>`, retry with backoff on 5xx/429/network,
   dead-letter on another 4xx; cursors open before the kernel writes the session
   (`module.SessionOpener`) and drain on close; a lease per cursor; the address
   guard moved to `egress/`, shared with arbor:http; `GET
   /v1/admin/sessions/{id}/outbound`, `arbor admin session outbound`, the session page's
   line. Left: SQS, Kinesis and Kafka (validated, refused at use); batching; a
   per-receiver rate and `Retry-After`; an instanced root's gateway; entries the
   gateway's stream trimmed before the cursor read them are lost to the target
   (no catch-up from the ledger); a fork pushes nothing.
9. **The partition's borrowings**: partition addressing and partition mode, a
   successor session and a steps cap, a partition claim on a participant token,
   schedules as a declared noun, retry on a tool. (README "The partition".)
   **Built 2026-10-11, every part below.**
   Decided with the owner 2026-10-11, to build in this order:
   - *Addressing.* A session is addressed by its id, as today, and a partition is
     a second address: a post to a partition (`POST /v1/apps/{app}/partitions/{key}/messages`)
     reaches its running session or opens one, and every answer carries the
     session id. Only a running session is eligible; a closing one takes nothing.
   - *Mode*, declared in the bundle, three and no more (how many may run at once,
     and whether another may open after a close): `many` (the default and today's
     behaviour: any number running, every open and every post to the partition a
     new session, sessions addressed by id), `one` (at most one running: a post
     reaches it or opens it; a second open is refused with a conflict that names
     the running session; after it closes the next post or open starts the next,
     and a root may name its successor), `once` (one session ever: after it closes
     a post or open is refused with a conflict that names the closed session; no
     successor; an order, a reset, an invite, a game played once). Not modes:
     posting only to sessions opened on purpose (a gateway flag, if wanted);
     posting to the newest or to every running session under `many` (routes of
     their own, if wanted).
   - *Addressing and mode: built 2026-10-11* (docs/model.md §2.1). The bundle
     declares `partition: { by, mode }` (the string alone is `{ by }`, mode `many`);
     the manifest's `partition_mode`, in the contract when not `many`, pinned on the
     session (`Definition.PartitionMode`). `domain.PartitionRefusal` is the rule; each
     store applies it in the create's transaction (memory and SQLite under their
     locks, Postgres under an advisory lock on the app's partition,
     `_partition_admits`): `conflict.partition_running` / `conflict.partition_closed`
     with the session in a `session_id` detail; a `coordtest` scenario has eight
     concurrent opens yield one session. `POST /v1/apps/{app}/partitions/{key}/messages`
     (`usecase.PostToPartition`) reaches the running session or opens one, the
     answer carrying the session; `GET /v1/apps/{app}/partitions/{key}` its state;
     the operator's listing its mode and each partition's running session.
     `/client` `partitions.send`/`get` (and the generated package's), `arbor
     session send --partition`, the console's Partitions tab (mode, running
     session) and session page (the mode beside the partition). Left: a post that
     reaches a running session as a caller with no seat there is refused as any post
     would be (no join on the way in); forks neither count nor are reached (an
     operator's copy, by id); a purge forgets what a `once` partition held (the
     partition has no row); `GetPartition` counts from the app's whole partition
     listing; the successor below is where a session row will link to the next.
   - *A successor* (continue-as-new): a root ends its session naming a successor
     in the same partition, the rows linked, state carried through
     partition-scoped memory, the next post landing in the successor. A steps
     counter on the meter; at its cap the root is told, not refused, and parked
     if it does not end.
     **Built 2026-10-11** (`docs/model.md` §2.1 "The successor", §2.7 "The steps cap";
     `docs/scripting.md` "Partitions"): `ctx.endSession({ successor: { params?, labels? } })`
     and the `end_session` tool's `successor` (refused under `once`,
     `req.invalid.successor`); the outcome carries it; the write that closes the session
     owes a kernel lifecycle row `session_successor` (no module) in every store, which holds
     a `one`/`once` partition (`conflict.partition_continuing`, retryable) until the
     successor's create, which judges the link (`domain.SuccessorLinkRefusal`), sets
     `Session.Successor`/`Predecessor` (new columns, memory, SQLite, Postgres) and deletes the
     row in its own transaction (Postgres: the predecessor's row locked, then the partition's
     advisory lock); three `coordtest` scenarios (owed and linked, refusals, eight racing
     opens against the successor: it wins) and a runtime fault test (a lost close owes
     nothing; a node dead after the close leaves it owed and the next sweep opens it).
     `usecase.OpenSuccessor` (as the predecessor's creator, through its ingress and
     gateway since 2026-10-24, on the revision the ingress gives, with its present participants; a permanent refusal settles
     the row) made by the module host after the close and on every sweep, and by
     `PostToPartition` when it meets the hold. The steps cap: settings `steps: {cap,
     grace}` and the open's `steps` (default none; grace a tenth of the cap, at least 10),
     pinned as a session cap on `steps` with a new action `tell` at the cap (the entry root
     gets `cap_reached`; `isStepsCap` in the SDK, words for an agent) and a `stop` at cap +
     grace (every committing actor parked, `cap_reached`; an operator raises the cap or ends
     it). Reads: `successor`/`predecessor` on the session read and listing, `steps` beside
     the meter for a ledger reader, `predecessor` on a partition post's answer, a
     `successor` detail on a post to the closed predecessor; `@arbor/client`
     (`SessionView.successor/predecessor`, `OpenOptions.steps`,
     `PartitionPosted.predecessor`); `arbor session get`, `session open --steps-cap`,
     admin session get/sessions; the console's "continued from"/"continues as" badges and the
     costs pane's steps line. Archive format 6. Left: an archive or purge of the
     predecessor before the successor opened (the row survives an archive and links; a
     purge gives it up); an anonymous creator's successor (its token reaches no one); the
     partition post's open takes no steps cap; the Partitions tab shows a continuing
     partition as running nothing until the successor opens; the successor runs the
     routing's latest revision even when its predecessor's revision was pinned by an
     operator.
   - *A partition claim* on a minted participant token, read by a gateway source:
     the BFF decides once; the node refuses an open, a post or a partition-scoped
     read anywhere else (`auth.forbidden`). **Built 2026-10-11**
     (`docs/2026-10-04-design-access.md` §6, `docs/model.md` §4.1): the JWT claim `partition`
     (`auth.InPartition`, `arbor admin token --partition`), `domain.Identity.Partition`,
     the one rule `Identity.StandsIn` (no claim stands anywhere; no partition is outside
     every claim; an operator's claim binds it too; a delegated identity keeps the
     actor's), asked by `ResolvePartition`, `Callers.Session`/`Partition`/`Resolve`,
     `module.Serve`, `FindSessions` and `ListPartitions` (narrowed to the claim),
     `GetPartition` and `CompareSessions`; the gateway source `identity.partition`
     (no claim `auth.forbidden`, an input naming another `req.invalid.params`); `GET
     /v1/me`'s `partition`, the client's `Me.partition`, `arbor env login`, the
     console's token dialog. Left: the operator reads that name no session or
     partition (traces, metrics, views, stats, the catalog) are not narrowed; no
     route of the node mints a bound token (a BFF holds the secret and
     calls `auth.InPartition`); a managed identity's and an anonymous session's
     token carry none.
   - *Schedules*, declared in the bundle, the spec an environment setting, firing
     as a post to a partition; overlap `skip` (the default: a running session in
     the partition drops the firing) or `allow`; the operator sees the next run
     and may pause.
     **Built 2026-10-11** (`docs/2026-10-04-design-resource.md` §6, `docs/model.md` §2.1 "Schedules",
     `docs/scripting.md` "Schedules"): `bundle({ schedules: { <name>: { text | kind+payload,
     gateway, partition?, description? } } })` (the gateway required since 2026-10-24, I6) (`Manifest.Schedules`, checked at build and
     publish; `uses.schedules` refused) and the environment-only setting `schedules.<name>:
     {spec, partition, overlap, paused}`, read live (never a revision's snapshot): `spec` a
     five-field cron expression (lists, ranges, steps, names, macros) or `every <duration>`
     (whole minutes, aligned to the epoch), in UTC, `format.schedule` when it does not parse
     or never fires; `catalog.RequirementsOf` lists every declared schedule armed or not and
     why. `module/schedules` with its own store (`schedules_run`: the next tick, attempts and
     retry, the last firing, a lease; `schedules_firing`: the newest 50; memory, SQLite,
     Postgres, `storetest`, eight concurrent claims of one tick: one wins); its loop
     (`runtime.Deps.Services`) arms each run at the spec's next tick, claims a due tick (fenced
     on the tick), under `skip` asks whether the partition has a running session (no
     partition: the session the schedule last reached) and records `skipped`, else posts
     through the root's hook (`usecase.FireSchedule`: `PostToPartition` as `app:<app>`, the
     partition the schedule's whatever the gateway's source, the role map not asked; through
     the setting's `ingress`, default `latest`, since 2026-10-24); an app
     with no partition is `many`: every firing opens a session. A missed tick fires once; a
     paused tick passes (the next run still computed); a failure retries with backoff within
     its tick, never past the next, and a non-retryable refusal waits for the next tick; a
     node dying between its post and its record fires the tick again after the lease (at
     least once). `GET /v1/admin/apps/{app}/schedules`, `POST …/schedules/{name}/pause` and
     `/resume` (write `paused` in the environment document through `PutAppSettings`;
     `conflict.schedule_overridden` when the overrides decide it), `arbor schedules
     list|pause|resume`, the console's Schedules tab; span `arbor.schedules.fire`, metric
     `arbor.schedules.firings` by `schedule.outcome`. Left: a time zone per schedule (UTC
     only); seconds and jitter; an `every` not aligned to the epoch; making up missed ticks;
     exactly once across a node's death mid-firing; inputs or labels of the session a firing
     opens; a cap on how many sessions `allow` under `many` opens; the console shows no
     firing history beyond the last run (the route returns the newest ten); the console's tab
     shows for every app, with an empty state when it declares none.
   - *Retry on a tool*: attempts, backoff and a deadline declared beside the tool;
     attempts happen inside the one recorded call, before the step commits, and
     the call's result carries them (each with its error and time), shown under
     the call in the ledger view, a span per attempt; never an event per attempt.
     **Built 2026-10-11** (`docs/model.md` §3.1 "Retry on a tool", `docs/scripting.md`
     "Retry on a tool"): `ToolDef.retry {attempts, backoff: {initial, max, factor},
     deadline}` (manifest `agents[name].tool_retry`, checked at build; defaults 1 s ×2 to
     30 s, deadline 2 min), `LoopTool.Retry` for a Go tool, the SDK's `ToolError` for a
     retryable failure, the attempts on the result's item (`arbor.attempts`) and the
     ledger view's call, `arbor.tool.attempt` spans, the console's ledger pane and `arbor
     watch`. Left: no jitter on the backoff (the waits are deterministic); a script
     tool's staged effects (`ctx.send`, `ctx.spawn`, a module's state update) are not
     undone when an attempt fails, only the loop's own staging and the attempt's events
     are; the retry is code-only (no environment setting tunes it); not in the contract
     (`domain.ContractOf`: how a tool retries is not what a client binds to, so a change
     needs no major); a failed attempt's `<module>.exchange` event is dropped with its
     other events, so the ledger keeps its code and reason, not its exchange.
10. **Small**: built 2026-10-11 but for withdrawing a timer (README tables). Stats by
    provider and model came with item 5. The node's storage as a metric
    (`arbor.node.storage_bytes` by `storage.kind`, `docs/model.md` §7 "Metrics"; the
    nodes listing and the node page); `arbor admin clone` and `arbor dev clone`
    (`docs/model.md` "The CLI"; the SQLite store's lock beside its file says a node
    runs); a user message that references artifacts (`docs/model.md` §2.2); a fork that
    copies module state as of the position (`docs/2026-10-04-design-resource.md`, the memory and
    artifacts modules, `moduletest.Run`). Left: withdrawing a timer (the kernel note
    below); a clone across nodes over the API (the clone is offline, single-node, on
    one machine); the S3 artifact store and Postgres read zero in the storage gauge (the node
    does not hold them).

## One configuration document (2026-10-23 to 25)

The overlay program (`docs/2026-10-23-design-overlay.md`, verified first in
`docs/2026-10-24-report-overlay-verification.md`, built O1 to O5 between `09428cb` and the scenario's
`58b88e0`).

- **One document with flat keys** (owner, 2026-10-23). The parts of a forest that change
  without a release (prompts, models, tool text, vars, limits) came in by three doors:
  the revision's nested configuration (`prompts.<id>`, `agents.<name>.model`, `models` by
  role), the evals' overlay (`prompts` by id with text, `tools` by name, `models` by
  *agent*), and the prompt store's tag, which promote used to translate the second into
  the first. The verification found the doors disagreeing in exactly the way that matters:
  a value given as an overlay and as configuration ran the same request but pinned
  different records, the overlay patching a pin whose version and override had not chosen
  its text (B1); and the overlay's spelling of an agent's model, `models.front.model`, was
  itself a configuration key meaning the model of a *role* (B7). So the configuration
  became one JSON document whose leaves are dotted keys (`actor.support.model.model`,
  `prompt.support`, `tool.transfer_to_human.description`, `app.budget.session_micros`), the
  containers singular and keyed by name, and an overlay a sparse patch of the same keys
  (RFC 7386), restricted to `actor.`, `prompt.`, `tool.` and `var.` because a trial
  changes what an agent does, never who may enter or what it costs. The Go type stayed a
  struct so the checks and the schema stay typed; the JSON tags are the keys, and the
  console, the CLI (`arbor settings set key=value`), a draft's `PATCH`, the schema and the
  review all speak them. A key of the wrong kind became a block where it had been silent
  (B5: an agent's model on a plain actor), and the tool's text and its model-facing name
  became keys at last (B6), since a variant could change a tool's description and no
  revision could hold it.

- **Pointers resolve at creation, and a run resolves once** (owner, 2026-10-23; B4,
  B10). A value may point (`store:support@stable`, `file:prompts/support.md`) or be inline
  (`{text}`), and the pointer is resolved when a session is created, never when a revision
  is published, so a tag stays the prompts' movable layer, as a label is over revisions:
  two sessions of `r12` a day apart may run different text, chosen with eyes open, and the
  session's pin (`PinnedPrompt{text, from, version}`) is the record. One resolution path
  serves every door: the revision's document with the trial's overlay over it, resolved
  and pinned once (`Overlay.Effective`, `CreateSession.plan`), so B1 holds by construction.
  An evals run is the exception the comparison needs: its cells were each resolving the
  pointer at their own creation, so a tag moved mid-run split the run between versions
  (B4). A run now resolves every variant's pointers once at its start (`Run.Resolutions`,
  `Host.Resolve`) and hands each trial the answer (`TrialSpec.Resolutions`), so its
  variants are compared like with like and the summary says what they ran.

- **A variant is not a revision.** A revision is durable, numbered, reviewed and pinned by
  sessions for life; a variant is a base revision plus a patch, costs a row in the evals'
  store, and dies with its run unless promoted. A hundred variants are a hundred rows; one
  revision is a publish. Only what wins becomes a revision, and only through the draft the
  operator reviews.

- **Promote is a merge with a choice, not a refusal** (B2, B11, B12; owner, 2026-10-24).
  Promote translated an overlay: a prompt's text became a store version under a tag named
  for the variant and a `store:` pointer to it, a model went to `agents.<name>.model`, and
  a tool's text was refused outright (`conflict.evals_promote_tools`), since the
  configuration had no place for it (B2). The tag was movable and cut to 32 characters, so
  two variants could share one and a promoted revision followed whichever was promoted
  last (B11). And it staged the live configuration over the newest revision rather than
  the base the variant was tested on (B12). With the document holding every key a variant
  may patch, promote became `merge(draft, overlay)`, verbatim, publishing nothing. B12 was
  the owner's to decide, since the brief said both "merge into the draft" and "the revision
  pins what the trial ran": the owner chose both, as a choice. `from: latest` (the
  default) merges over the draft's base and answers the key-by-key diff of the tested base
  against it as the warning `base_moved`; `from: tested` stages the tested base's document
  plus the overlay, its reverts shown in the review. A moved base is never refused: the
  operator sees the diff and decides.

- **What was deleted** (§8 of the brief; no aliases). The nested settings fields
  (`gateways` as a list, `agents`, `prompts`, `vars`, `models`, `capabilities`,
  `schedules`, the app-wide fields at the top level), the overlay's record
  (`Overlay{Prompts, Tools, Models}`, `ToolOverlay`) and `domain.PinOverlay`, the pin's
  `{version, source, text, declared, override, overlaid}`, the `service` prompt source
  with `fromPromptService`, `catalog.PromptSource`, `WithPromptSource`,
  `Deps.PromptSources` and `CreateSession.Prompts` (no implementation existed, B9),
  promote's store version, its tag `evals-<id>` (`PromoteTag`) and
  `conflict.evals_promote_tools`, the variant's `promoted.revision`, and `arbor settings
  set <path> <value>` with `--no-publish`. Kept on purpose: the prompt store and its tags,
  the draft as a whole document, the pin at creation, the schema from the type, and a
  variant's base as a revision or a label.

## The agent's surface (2026-10-25)

The agent-CLI program (`docs/2026-10-25-design-agent-cli.md`, built A1 to A6 from `5a37e9f`; the
agent's page is `docs/agent.md`).

- **The console reviews; a coding agent in the app's repository makes the changes**
  (owner, 2026-10-25, after living with the console through the ingress and overlay
  programs). An app's configuration and its code are designed together, and only one
  party sees both: the coding agent sitting in the repository, which writes the bundle,
  reads the docs and stages the configuration to match. The drafter, Arbor's own agent
  for the job, saw the node and not the repo; it cost a model Arbor paid for; and its
  prompts quoted `docs/model.md` and broke whenever the docs moved (O5 hit exactly that).
  The console keeps its one-key edit, for a person fixing a model name, and grows no more
  editors, modals or guided flows.

- **The CLI, not MCP.** A coding agent has a shell. It discovers a CLI through `--help`
  as it needs it and pays nothing for the commands it does not use, where an MCP server
  puts every tool's schema in its context on every turn; a CLI composes with `jq`, runs
  in CI and is tested as the rest of Arbor is. MCP earns its place only for an agent with
  no shell, and nothing here is one: an Arbor app that wants to drive Arbor has
  `arbor:node` and the console module. So the output audit (A4) made every leaf an
  agent's: `--json` the route's body, the error envelope as JSON on stderr, `--limit` and
  `--after` with `next`, an example and a `jq` line in every help, nothing that prompts.

- **No publish gate: command shape carries the approval.** Approval already lives in the
  coding agent's permission system, which matches a command's prefix (Claude Code's
  `Bash(arbor settings set:*)`), and a published revision is one label move from undone
  (`arbor label set latest --revision <n>`). A gate in Arbor would duplicate the one
  the person has already configured. The rule that makes the agent's gate sound is that
  a write with a different blast radius is a different command, never a flag on a safe
  one: a rule allowing `settings set` must not let the agent publish by adding
  `--publish`. So `settings set` only stages, `settings override` is its own leaf,
  publishing is `arbor draft publish`, and the draft's commands moved from `admin draft`
  into the project group, where the rule an agent most often needs names them (A2). The
  recipe is on the agent's page and in the `AGENTS.md` that `arbor init` writes (A5).

- **What was removed** (no aliases): the drafter bundle `apps/drafter` and its creator
  root, their boot publish and `--no-drafter`/`ARBOR_NO_DRAFTER`, the console's "New app"
  page and the drafter pane, the session views' creation branch, `settings set
  --publish` and `--override`, and `arbor admin draft`. **What stayed**: the console
  module as the meta layer (an app may watch and mutate Arbor apps from inside Arbor;
  Arbor just ships none, and its overlap with `arbor:node` is open), the capability
  sheet, `arbor docs` (now carrying the agent's page), the draft as the one write path
  every agent stages into, and the evals app, the evals module's machinery. E7's tuner,
  never built as an agent of Arbor's, is the external agent over `arbor eval`.

## The defect pass and what followed (2026-11-04 to 07)

Moved here from the backlog on 2026-11-07, as it stood there.


`docs/2026-11-04-plan-defects.md`: every defect row that stood here on 2026-11-04 was fixed
with a test, or closed with its reason, in one pass (D1 the speaker rule, D2 kernel
small, D3 the loop, D4 modules, D5 the edge and the CLI, D6 the flakes and the console's
reconnect); its §6 holds each decision and its commits. What the pass found and did not
fix stands below as rows of its own. Added 2026-11-05: D7, the one stress failure the
pass left unexplained, was a message stored for an actor already closed; the stores
refuse it now. Built 2026-11-05 (`db983f1` to `7f620ce`): an actor's send to a closed
actor comes back to its sender as an `undeliverable` message, at the commit or at the
addressee's close, in the same write (after Erlang's monitors; `docs/model.md` §2.2
"The bounce"), so every message is consumed by a turn, refused to its caller, or
bounced to its sender; and creating an artifact takes a grant and its creator owns it
(`artifacts.create`, Resource modules below). Built the same evening (`17d1888` to
`a8ecf87`): a tool call's id is its idempotency key, read by a script tool
(`ctx.idempotencyKey`), a Go tool (`ToolCall.ID`) and an MCP server
(`_meta.idempotency_key`), with call ids made unique across the conversation and a
fork's replayed calls given ids of their own; the memory module's credential check
reads what is remembered and never its key; the console's Partitions tab asks the
artifacts module nothing for an app without it; and seed 17, a plain actor that routes
by a recorded decision. Built that night (`5804ddb` to `170f9a7`): a script tool
declares `readOnly`, `idempotent` or `destructive`, so the resume rule treats it as any
other tool; and the `run` tool (`docs/model.md` §3.3 "The run tool"): an agent that
declares `.run()` may answer with a short JavaScript program over its tools, every call
of which is a step of its own through the loop's stages, replayed from its record when a
turn resumes, with `now()` and `random()` recorded, a cap on calls and time, and seed 18.
A live run with a small model found that a program which defines `main` and never
returns from it came to nothing; a program now has the value of its last expression, or
its `main` is run. Built 2026-11-06 (`93387dc5` to `e98414bf`): a typed final reply
(`docs/model.md` §3.3 "A typed final reply"): an agent declares its reply's JSON Schema
(`agent(...).reply(schema, { retries })`), every model call of its turn asks for the
schema (the provider's structured output, or the instructions, by the candidate's
`structured`; the chat API prompts by default), the final reply is checked and asked for
again with a note naming each problem, and what leaves is `{text, value}`, held at the
emit so no hook sends an untyped one. A reply out of its retries parks the agent at once
(`invalid_reply`) unless `onModelFailure` answers with a value. Seed 19. Live, the
default open-weights model replied in shape six times of six, one of them on the retry.
Built the same day (`beb34d5a` to `10afbbc6`, about 440k Opus): the inbox control
(`docs/model.md` §2.2 "The inbox control"), designed with the owner first: a key of the
actor's own state projected as its status is, never a step field or a store method;
checked in the post use case beside the budget's refusal, not at the store's write; only
user messages refused, client events, a child's report and a peer's send land; sends
between actors untouched; `ctx.refuse(roles?, { reason, message })` and
`ctx.accept(roles?)` on both ctx kinds (the owner chose the verbs), with no roles every
declared role, expanded at the call; the getter `ctx.agent.inbox` / `ctx.actor.inbox`
reflecting a verb earlier in the same step; an operator's write as a platform message
(`inbox`) the host applies at the actor's next step with no model call, as a terminate
is; one `inbox` entry per step that changes it; `conflict.inbox_refused` with the actor's
words. The control works at the door only: a message already in the inbox can only be
ignored, since a step consumes its batch whole. Seed 19 closes the desk to the customer
on a handoff and an employee reopens it. Live: the refusal, the reopening and the
operator's leaf all behaved on the first run. Built that evening (`24b8c9b5` to
`ad4ce0c8`, about 500k Opus): the relay (`docs/model.md` §3.6 "The relay"), the second
shipped behavior over the actor beside the loop, designed with the owner: an actor whose
receive re-emits each message to the audience the message calls for (a kind's declared
audience, or the `audience` hook's), with `admit`, `present`, `onMessage`, `boot` and
`summary` hooks, readers (a wiretap each) and writers (a peer edge each), a member never
hearing its own words, a relay a parent spawns (exposed by default, its roles' posts
admitted, its summary reported on close), and the rule that a post to a relay is seen by
its poster alone until the relay re-emits it (the outside read; the owner's security
question). The name was the owner's choice after exchange (taken: a recorded model call),
channel (a medium) and room (a chat) were set aside; the word describes the behavior.
Seed 20. Live: texts, a staff note, a whisper and the coach's note reached exactly the
right readers, and a breakout took its members' posts and dropped a stranger's. Built
2026-11-07 (`3304df76` to `dffa417c`, about 700k Opus, one agent): the gateway's
removal (`docs/2026-11-06-design-exposure.md`, designed with the owner on 2026-11-06): the gate on
who may post is the actor's `participants` plus its inbox control; one session
declaration per app (`bundle({ session: { roles, partition: { by, mode, from },
exposed } })`); exposure the only surface the outside reaches (an internal root is
refused at the open, at a post by id or by name, and hidden from the session read, the
outbox read and the stream; Arbor's own machinery, the evals host and a schedule's
fire, reaches it through `Identity.Internal`, set by no token, and so does an operator
on a `--dev` node); roots addressed by name (`POST
/v1/apps/{app}/ingress/{ingress}/sessions` with `root` in the body, `POST
/v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages`); the
ingress carries the protocol (`kind: http`, the only kind) and the outbound target,
with the outbound cursor keyed by session and ingress; schedules and trials name a
root. Decisions the build took, accepted: operators and services hold `session.grant`
and a participant gets it through a role's `may`; post and tail grants come from the
gates, and an app without declared roles gives its implicit role both on every exposed
root; the partition's source is the app's; a partition post reaches the running
session first; stats by gateway are refused. Then the open's answer was made to list
the roots the caller sees (an internal root's id went out with the participant's open
while the session read hid its row). The console's gateway views still read fields
that no longer exist (they compile and pass): the console rewrite's. Next: Agent2Agent
as an ingress kind (Middleware), which needs a design. Built 2026-11-07 (`31c26483` to
`ec14cc77`, about 180k Opus): the private breakout. A relay's audience, from the hook or
a kind's declared `for`, may be a list of `{ role }` and `{ participant }`, and the relay
emits one outbox entry per member and none for the participant who said it (the echo
rule needed the emit-side skip: nothing on a participant reader's side drops an echo);
the kernel is unchanged; `relay/undeclared-role` also flags a role the relay's own
`roles` do not list; the default summary counts messages, not entries. Seed 20's
breakout answers its members as a list, so a participant who reads the desk reads
nothing of it. Left: a reader agent's wiretap hears a list-audience message once per
entry (dedupe on `message_id`); only a root relay can have readers today, so it cannot
happen yet.

## Still open

Whether the catalog's store may live in another database than the kernel's is the
owner's to decide (the recommendation, which the code follows: one database, and no
code that assumes one transaction). The backlog is `docs/tasks.md`.


## The backlog's triage (2026-11-08)

The backlog was triaged after the A2A build, every row marked with a priority and a
type (the header of `docs/tasks.md` says what they mean), and the rows that were not
work left it:

- Rollout and overlays were closed programs kept as rows; their records follow.
- The catalog's store living in another database than the kernel's was an open
  decision since `docs/2026-10-04-design-catalog.md` §4; decided: one database, and no code
  assumes a catalog or directory write shares a transaction with a kernel write, as the
  rules already say.
- The field report of 2026-10-28 was built the same day; its one open item, an operator
  terminating any session, was kept by design.
- "CI shares a laptop with local work" became a sentence in CLAUDE.md's testing section;
  the runners themselves move to work outside this repository (owner, 2026-11-08).

- **Rollout: closed.** The draft, labels in place of pointers, the revision view and
  the cost rollup by app were built (`docs/2026-10-05-design-rollout.md`, 2026-10-05, its
  integration `80aa1d5`); its gateway routes (follow, fixed, split), the canary header and the
  per-gateway ramp are replaced by the ingress (built 2026-10-24,
  `docs/2026-10-23-design-ingress.md`, verified in `docs/2026-10-23-report-ingress-verification.md`), and
  `docs/2026-10-05-design-rollout.md` §4, §6 and §7 are marked superseded.

- **Overlays: closed.** One configuration addressed by flat keys, the overlay a patch of
  them, pointers resolved at creation and once per evals run, promote a merge into the
  draft (`docs/2026-10-23-design-overlay.md`, 2026-10-23; verified first and closed in
  `docs/2026-10-24-report-overlay-verification.md`): O1 the document, the key map and the pin
  (`09428cb`, `940951e`, `671f68d`, `1d0f4f4`), O2 the one resolution path, the tool's
  model-facing name, the run's resolution and space, promote as a merge and `PatchDraft`
  (`684b3a5` to `190498e`), O3 `PATCH …/draft`, `arbor settings set key=value`, `arbor
  eval … --set`, `--space`, `promote --from`, the SDK without `fromPromptService`
  (`1fd7ae9` to `32a1500`), O5 the docs and the end-to-end scenario
  (`scnOverlayStory`, run as `TestScenarios*/OverlayStory`, `58b88e0`, `ad6096c`). O4, the console's key list, runs apart.

- **The field report (2026-10-28)** (`docs/2026-10-28-report-field-test.md`): eighteen findings
  from building a support-handoff app on a local node with the shipped binary, each read
  against the code (§1), three owner decisions (§2: absent cache rates bill at the input
  rate; a development node's console lets one person act as several participants; a peer
  edge may join instanced roots), the design of peer edges by definition (§3) and the
  program B1 to B6 (§4): B1 CLI hygiene (1, 7, 8), B2 evals (12 to 16), B3 peer edges by
  definition (18), B4 a joined child's report wakes its parent whatever `wake.on` says and
  who a join wakes (9, 11), B5 catalog and pricing (2 to 6), B6 the console on a
  development node (10). Built 2026-10-28 (`872ef15` B1, `e48efa5` B2, `b1898d5` B3,
  `3d3d185` B4, `0878c4a` B5, `d65e015` B6). Finding 9 reproduced (a root heard every
  role's join) and findings 2 and 3 did not (a restart empties the node's own metrics; the
  stray release came from the console editor's scope default). Still open from it: an
  operator terminating any session (kept by design).

## The P0 pass (2026-11-08)

The triage's three P0 rows, fixed the same day by one Opus agent (about 240k tokens),
each with a test that failed first; gate green; merged by the main session.

- **The evals result written without its session** (`d80ef9d8`). A real race in the
  evals module, not a flake: at boot the module lists the runs to resume; a listing that
  caught a run while it ran, where the run then finished before the resume launched it,
  executed the run a second time, which took the finished run for a cancel from another
  node and let its kept trial go, writing the result back without its session. `launch`
  reads the run again before starting it and skips one that has ended
  (`TestARunStartedDuringTheResumeRunsOnce`, 100 runs under `-race` at `-cpu 1,2,4`).
- **A retried tool's failed attempt** (`c5c4bdd1`). Wider than the backlog said: a script
  handler's sends, spawns, labels and module events were never dropped when an attempt
  failed, and the loop kept the attempt's change to a module's state key and its journal
  placeholder. Both are dropped before the next attempt, each effect undone by what it
  added or changed so another call's effects of the same response stay
  (`domain.DroppableCall`, the handle's `OnDropped`; `script/attempt.go`). Nothing on
  `Step` or the store changed. Tests at the node, the script host and the loop;
  `docs/model.md`'s retry paragraph says what is dropped.
- **The exchange sinks' kill switch** (`ff4a97c0`). The sinks `WithExchangeSink` adds now
  sit behind the same switch as the artifact and Langfuse sinks, so `--exchanges off` and
  the live knob reach every sink, as the comment and the model document said.

Seen and left to the backlog: a held handler's staged sends may land (P1, verify); a
script tool's sends commit with the turn's final step; a nil loop staging's events are
not per attempt.

## The review pass (2026-11-08)

The P1 program's first proof (R1, `docs/2026-11-08-plan-defects.md` §2) was a review of the whole
refactor against the kernel's documented promises, by one Opus agent and five readers (about
1.1M tokens), with probe tests run outside the tree where reasoning alone was not enough. The
report is `docs/2026-11-08-report-refactor-review.md`. What holds: the step commit is atomic in all three
stores, the fence and the consumed check agree everywhere, no crash point between a claim and
a commit loses or double-consumes a message, the planes share no transaction with the kernel,
and archive and purge clear every kernel table. What did not: fourteen findings broke a
documented promise, the worst three a refused commit re-running the turn forever (no marker,
so the next claim read `lease_lost`, which never counted), a re-hosted resident holding its
lease until a restart (an unbounded wait on a stuck turn, renewed all the while), and
`admin:read` alone reading whole ledgers through the compare and archive-file routes.

They became P0 rows the same day and were fixed the same day by one Opus agent (about 640k
tokens), one commit per finding, each with a test that failed first, the gate green over the
whole integration suite under race; the main session reviewed the diff and merged it. The
decisions are in `docs/2026-11-08-plan-defects.md` §4: a refused commit is a crash with its marker
and a refusal for good parks at once; a waiting re-host is never renewed; the ledger reader's
check sits in the use cases; Postgres reads every row for a limit of 0; admission at an
ingress reads its target; a purge records the spend first; an evals run pins each variant's
base; nothing fallible is left after an archive commits; one send-id rule in domain; a module
may hold an archive or a purge off (`SessionDrainer`); a fork reads its origin through its
own row; every session use case takes the caller, the entrance rules are the caller's, and
refusals go through it. Two follow-ups went to the backlog: a force for the operator's
archive and purge, and whether a total commit outage needs a bound.

The same day CI caught a loop bug the review had not: the team seed's researchers reported
while the front's turn still ran, the join found nothing to wait for, and the join tool ended
the turn without a reply, so nothing ever woke the front again. A join over children that
have all reported now continues the turn (`2203c0d3`).

## The P1 defect pass, Q1 to Q8 (2026-11-08)

The eight defect rows of the P1 program (`docs/2026-11-08-plan-defects.md` §1), fixed by one Opus
agent (about 560k tokens), one commit per row with a test that failed first, two gates over
the whole integration suite under race; the main session reviewed the diff and merged it on
top of the review pass. Three premises of the brief were wrong: the session listing had no
cursor at all (now a keyset on created time and id in every store, `after` and `next` on
the route); a schedule's post deduplicated on nothing (the kernel's insert is now idempotent
on the message id within its session, the pass's one contract change, and a firing's key
names both the session and the message); and the ephemeral store already reported a trimmed
stream, so the outbound catch-up needed only the root-handed outbox reader. Decided here: a
held script handler's effects are dropped at an approval's hold, as the loop already does,
and kept at a pending one, since the handler never runs again and a send that hands the
completion token to another actor is how it delegates (the owner's call: a dropped send
there was a footgun); a load after a run call in the same response is not applied; the
ranger's scope is a build diagnostic; a replay cannot advance a timer, so it waits for the
fork's own in real time, and whether the kernel gains an operation to move a wake is open.
The decisions are in `docs/2026-11-08-plan-defects.md` §4.

## Evals, second design: waves 1 and 2, and the catalog views (2026-11-08)

The owner: "we need to get this eval system resolved. It's a mess conceptually right now and I
don't want to carry the complexity forward until fixed." The second design (`docs/2026-11-08-design-eval-v2.md`,
agreed the same day and revised four times as the console's cards were stamped) puts the predicate
where the pointer was: an eval is a matcher over a ledger yielding grades, and the grade is the one
unit every reading sums. Wave 1 (one Opus agent, about 480k tokens; `4455cf24`) built the matcher as
a package with an incremental and a whole interpretation proved equal by a property test, the eval
and the grade in all three stores, grading a ledger with the judge answering named scores, and the
entity's routes and CLI; a step that sets labels now keeps them as a note, so "a label was set" is a
position in the ledger. Wave 2 (about 670k; `00431c38`) renamed the module quality and the session
kind `trial` to `replay`, retired sets, suites, variants, the rubric and preference judges and
checks on cases, and built experiments (immutable numbered candidates on the experiment's base,
the gather with its last run and skipped hits, the holdout run, the conclusion that promotes or
abandons), cases with exactly one owner copied between owners over a prefix shared by its hash,
benchmarks (the standing set with a note, bands and a score per revision), probes graded by every
eval that fires with keep and formalize, one run row for every owner with its arms, the grade's
source, the full loop proved through the routes alone and through the CLI, and the app-level views
`docs/2026-11-08-design-console-views.md` names, reached through one edge rule that serves a module's views under the
app's view segment. The suite was built and then retired mid-wave when the design changed; its cost
was a second pass over the stores and the module.

Decisions the owner made along the way: the CLI area is `arbor quality`, a three-level tree, and
the module took the same word; pending handlers keep their staging; a replay's timers need rules
of their own (a P1 row); the console is the console agent's, with `docs/console-handoff.md` as
the honest accounting of every wire change; projections live under a `view` segment and are
higher-order use cases over the domain's, never gathering in a handler or a store. The catalog
views the console asked for (the configuration tree per revision, drift, capabilities, releases
with their pins, the source tree, the file diff; about 310k; `20d2cb5f`) landed the same way, and
`docs/2026-11-08-design-console-views.md` then named the page-level views they are the bricks of.

The same evening (`57c07a24`): a parent's `report` hook now runs for a child report that arrives
while the parent's turn runs (the script host wraps the turn's drain and runs the hook over the
drained messages before the loop reads them; found by CI on the typed child's report test, the
same family as the morning's join bug), and "tests never sleep" is enforced by an AST check in
`internal/boundaries` with every wall-clock wait in the tree replaced by a hook, a fake timer, the
injected clock or a channel the code under test closes. Four time-ordered tests had broken on the
runners in one day; the loaded runners made the rule's value plain.

## Evals, second design: wave 3 (2026-11-09)

Monitors, the live reading and the remaining views (one Opus agent, about 600k tokens with its
corrections; `aed6a615`). A monitor is a policy: a filter, a sample and an hourly ceiling, the
evals it runs, and a trigger. A module no bundle declares follows the sessions its filters admit
by pinning itself on them (`module.SessionFollower`), so the session's opening, close, drain and
archive treat the quality module as a declared one; it reads each followed session's ledger from a
leased cursor through a root-handed reader and feeds the matchers as the rows come. The sample and
the ceiling decide after the match, so coverage is countable: matched, sampled out, clipped and due
per monitor per hour, read per day. `on_match` grades at once; `after` and `quiet` write due grades
with their reasons, fired by a node service under a lease as the schedules module fires a tick, and
a session's close pulls them forward. Finding matches is a module route over a prefilter on
columns and the matcher in Go; a hit is kept as a case into an experiment or a benchmark, or
skipped and remembered. The hub, the evals matrix, the eval's page, the monitors' pages, the
session's quality view and grades by revision for an ingress complete `docs/2026-11-08-design-console-views.md`
§4.1 and §5, under the app's `view/quality` segment.

Two corrections before the merge: the grade's key gained its source, since the design's own
example (an alerting monitor on the match and a quality monitor a day later, one eval) needs two
grades of one moment, and the workaround that had read a monitor's means from its match records
went; and `case keep` kept one spelling. The owner accepted the choices the design had left open: a
monitor follows only sessions opened while it is on and does not reach back; the sample is a
deterministic draw from the match's key; the ceiling counts the current clock hour; a due grade
that cannot be taken retries a minute later up to five times; "due pile growing" is a due grade
more than five minutes late; the spec's `14h` window reads as `14d`.

The same night the screen's linearity test moved from CPU time to bytes allocated, after the
runners showed the collector's work charged to whichever measurement was current; the steady
measure exposed one real copy per delta in the block filter (fixed, `2bcfdd71`) and one error in
the test's own input sizing (a generator quadratic in its parameter, read as a rescan).

## The hygiene pass (2026-11-09)

One Opus agent (about 360k tokens; `021b6d11`): the rules CLAUDE.md claimed are checked in
`internal/boundaries` (no wall clock or `uuid.New` outside the root, `cli`, `cmd` and the test
helpers; `math/rand` never in a tool; every package under `domain/` refuses `os` and `syscall`; the
layering table's holes closed; `module/console` listed), with the hits fixed rather than allowed: the
MCP tool source refuses a missing clock, the local blob store takes injected ids, the vendored
breaker requires its clock, and four test suites' `T0` became functions. The root package's race run
went from ten minutes to under four by moving its heaviest end-to-end tests into four test-only
packages under `tests/` with their shared helpers on `arbortest`. The scripting guide was read
against the SDK and the script host and corrected, its example the care app as it is. And a
replay's row keeps the transcript the judge read, cut at 64 KiB, so a run's cell shows both
transcripts after the replay's session is purged.

## The review's leftovers (2026-11-09)

The eleven P1 findings the review had left (one Opus agent, about 550k tokens with a second
round; `4f8eefb7`), every one real: the renewal judges only the residents it snapshotted;
`ClaimDue` claims in one total order in every store (unfinished turns, then the oldest due message,
then id), pinned in the contract suite; an actor's state and a step's recorded entries are read back
byte for byte in every store (Postgres keeps them as text, a fresh database), and an empty state
keeps the state everywhere; the routed store's re-pump deals its limit among the handles, rotates
its start and survives a failing handle; the memory store names the kernel's terminate message as
the others do; every session pins the sources its plan read (`SessionParams.Sources`: the settings
digest, the base model, the providers it named), so an overlay over the origin's revision plans
from those and not the live fleet, and an import whose revision runs other settings here is refused;
a purge that overtook an archive did leak the archive's file, and the archive now removes what it
wrote when the session is gone; a promote begun is recorded on the candidate (`promoting`) so a
retry finishes whatever the draft's note says, a new ranked run in between included; the memory
store models a call applied with its reply lost (`FailCommitAfterApply`, `FailNextAfterApply`) with
runtime tests for the commit and the claim, and the re-pump age is twice the lease TTL, about a
minute, down from six; the fleet reflection's write and removal have fault tests; the partition read
is judged on the caller the edge resolved. Found on the way: a re-host decided which previous host
to wait for only when its goroutine first ran, so under one CPU it could find none and enter the
behavior without the renewal that says whether the actor is still its own; it now records the
host at registration. The two boundary exceptions the hygiene pass had left are closed.

A monitor's pass could run between the follow's write and the kernel's write of the session,
find no session, take the creation as failed and delete the follow (CI, 2026-11-09, the live
monitor test); a pass now keeps a follow younger than `quality.FollowOrphanAge` (a minute), as the
outbound module keeps its cursors (`b8dc1575`). Reproduced under load with 48 busy shells beside
the race-built test; gone after the fix.

## The load test (2026-11-09)

R2 of the P1 program (one Opus agent, about 410k tokens; `c066640b`): `arbor soak --load` and the
`tests/load` harness under its own build tag, `make load`, run on the owner's laptop with nothing
else running, each configuration twice. One node on SQLite, one on embedded Postgres with
miniredis standing in for Redis, two nodes on one Postgres; the scripted model answering at once or
after a fixed 200 ms. Postgres peaked near 740 turns and 1,500 commits a second at 50 sessions and
fell to about 175 turns a second at 200; SQLite to 7; every commit stayed at a few milliseconds on
Postgres. The limit found is not the per-session commit ceiling (`TestCommitCeiling`, 10,400 a
second across 16 sessions, never approached) but the read of an actor's own ledger, whose query
scans the whole table on both stores: a P1 row. The node gained a step and a commit duration
histogram and the metrics route returns buckets, so percentiles can be read; `docs/model.md` §2.4
and the site say what was measured and what was not (a managed Postgres with replicas, real Redis,
more than two nodes). Two earlier full runs were discarded: one flagged the builder's own shell as
noise, one hit macOS's listen backlog with 200 clients connecting at once, after which the engine
caps concurrent opens. The builder reported using `pkill -f` once on a hung test binary of its own,
against the rules.

## The small features, F1 to F5 (2026-11-09)

One Opus agent (about 460k tokens; `7134f979`). CORS on the API (`--cors-origins`, `dev.cors`; `*`
on a dev node only; the preflight answered at the edge, the headers on every response including
the streams and the registry; the console's own origin always allowed). `identities:write`,
narrower than `admin:write`, for a service that mints invites, with a guard that a holder may only
hand out scopes it holds itself; `users` on the development secret is a node warning on the
reflection and on `/healthz` for an operator. The module allow-list: one list of what any module may
stage, checked by the SDK at attach and by the host at load, a breach `req.invalid`. `store/s3`,
the blob store on S3 (`--artifacts s3://bucket/prefix`, the AWS environment, an endpoint override
for MinIO), its contract suite against an in-process stand-in under the integration tag, the
archive files' conventions in `docs/2026-10-04-design-archive.md`. Erase by partition: every session of the
partition purged through the purge path, then the modules' partition state, refused while a
session runs; `POST …/partitions/{key}/erase`, `arbor admin partition erase`. Three small leftovers
are P3 rows. With this, every P1 of the program the owner did not hold back is built.

## The ledger read, fixed and remeasured (2026-11-09)

The load test's finding (one Opus agent, about 260k tokens; `f5122f87`, `6d88b64f`): the read
behind each actor's own ledger had two defects. SQLite read through two views that it would not
flatten on the right of a left join, so every read built every step and outbox row in the
database; the read now joins the tables and their blobs directly. On both stores the join to the
processed messages did not prove the partial index's condition, so no planner used it and Postgres
scanned the whole message table once per ledger entry; the join now states the condition. No
schema change. Pinned by a plan test on each store beside a hundred other sessions' rows (no
scan, nothing materialized, no table read beyond the actor's own), and a benchmark: one actor's
hundred entries beside a thousand sessions went from 207 ms to 0.4 ms on SQLite and from 121 ms to
0.7 ms on Postgres. The load test rerun on a quiet machine, every run alone: SQLite at 200 sessions
went from 7 to 298 turns a second, its commit p99 from 489 ms to 16 ms, its turn p50 from 26 s to
0.65 s; Postgres did not move, and the mutex profile says why: the test harness's clock bridge and
miniredis hold the locks now, not Arbor, a P2 row. One earlier claim fell: two nodes do not double
throughput at 200 sessions with a 200 ms model (170 against 135 on the clean rerun); the docs say
so. `docs/model.md` §2.4 carries the before and after tables, §2.5 the finding, and the site's
"The ceiling today" says what was measured.

The two-node stress test stopped coming to rest under one CPU (CI, 2026-11-09, on a docs-only
head): since the no-sleep pass its driver ran ahead of the kicks it issued, because the harness's
"in flight" check could not see a claim registered but not yet turned or a resident between its
turn's end and its idle hold, and with the memory store never blocking the driver the nodes'
goroutines starved. The harness now runs each memory-store seed under `testing/synctest` and settles
on `synctest.Wait()`, which returns only when every goroutine of the run is blocked on something the
run itself releases; the kernel left no actor stuck (`e1e34aad`).

## The bounded P2 pass (2026-11-09)

Eleven rows a user could hit, one Opus agent (about 540k tokens; `d9653d6a` at its head): a token
bound to a partition is refused on every operator route that names no session and no partition,
but for the four that narrow to its claim; a script tool's sends, spawns and closes commit with
the checkpoint that journals the call, as a Go tool's do; a cut model call and an extension's cost
outside a tool call are named on the step's calls; `ctx.call(name, fn)` hands `fn` its idempotency
key; a wiretap binding hears only the heard kinds it declared (`heard:<kind>`), in every store and
the stress model; `call_settled` closes `call_waiting` on the outbox, the follow, the tail and the
client; a spawn's first message is known by its place (`spawn:<child>`), not its kind; `--force`
on the operator's archive and purge drops what an outbound target still owes and records the drop;
a self-terminate leaves one terminate. One claim was false: since the exposure design no
participant reads a root that is not exposed, so a reader speaks to no one it should not; seed 20's
coach answers its own line. One stays, with its reason in the model: readers and writers of a relay
are roots, because a reader of a breakout relay spawned many times would hear every private
breakout; lifting it is the owner's call on scope.

## Console views: the session's, the environment's, the app's overview (2026-11-09)

The console agent's handoff of the day, built by one Opus agent (about 580k tokens with two rounds;
`009306cf`): the session's overview and topology views, the environment's home and attention (dead
letters across sessions from a new outbound store query, failing schedules counted back through
their firings, open breakers pushed into the node's reflection, node warnings with a first-seen
time, a store reachability probe per store on each reflect tick), the app's overview, and the eight
fields the session read lacked: the outcome once closed, the fork origin's step, the retry allowance,
the park's retry attempt and exhaustion, the pending join on the projection, a refused post counted
on the actor's state (one unconsumed record per actor, so a refused caller cannot make the actor
step at will), `on_exhausted` and the caps' thresholds named on the costs read. Where a mock's name
disagreed with main, main won and the views document says so. Found on the way: five of the six
catalog views of the day before were never wired into a real node; they are now, with a test. A timer
test that was flaky under race had assumed an ordering the fake timers do not promise; the test
now waits on the node's hooks, and the runtime option it exposed (an idle actor taking its due timer
turn itself) is a P3 row. The builder reported using `pkill -x` once on load processes of its own.


## The coding toolset, wave one (2026-11-09)

The owner asked for a coding toolset and did not want a naive one. A research pass over the
coding agents that do well (four Sonnet reports, `docs/research/coding-tools-2026-11-09/`,
about 700k tokens) settled the shape: few tools with exact semantics, an exact-string edit
whose first error carries the recovery, every result bounded, command allow-lists as approval
UX and never as a boundary, the OS sandbox and a domain-allowlist proxy as the boundary,
protected paths well beyond `.git`, credentials never in the sandbox, no index. The brief
(`docs/2026-11-09-design-coding-tools.md`) was revised the same day on two of the owner's calls: git is
the model (a workspace is a clone of a repository alias the environment declares, its work
commits on a session branch, its deliverable a pushed branch; a hidden side repository was
dropped as a pattern that fights a capability that exists), and the workspace is an actor the
agent spawns (several per agent), its state shown in its projection, its ledger the record of
every operation, exposable to participants; the agent sees typed `ws_<op>` tools only, each a
held call with a staged send the workspace answers, and the model composes no message. Wave one
was built by one Opus agent (about 0.9M tokens; merged as `115b8672`): the module and its
store, the git side (a bare mirror per remote, a worktree per workspace, commits dated by the
injected clock, credentials through an askpass helper for the one call), the path rules with
the symlink, case, no-follow and bare-repository refusals, the six file operations, the
workspace behavior in the SDK, the record with the repeat after a crash and the fork's re-open,
settings, flags, `arbor run`'s local workspace, the CLI verbs, seed 22. The review removed the
call's completion token from the message to the workspace (a ledger reader could have answered
the agent's call with it): the hold's correlation is the workspace's actor id and the module
answers as the coding service only for the workspace the call was sent to. Left honest: a
replay re-performs a workspace's operations because the loop answers only registry and bundle
tools from the record (a P2 row); a local workspace's push pushes nothing. Wave two is the
shell under the sandbox, the proxy, the process wait, push approval and the browser.

## Console views, third pass: the composed reads the console refused (2026-11-09)

The console agent's §6.1 named every page it would not compose from several reads; one Opus
agent (about 610k tokens; merged as `255a39df`) built all seventeen as the earlier views were
built, one use case composing existing reads behind a thin handler: the session's ledger, chat,
diagnostics (with one turn's spans) and quality; the actor's page through the client; the app's
sessions, deployments, spend, revisions, compare and settings; the environment's apps, nodes,
spend and settings; a quality cell's grades; and the served views' gaps (the environment's name,
with `--env-name` added at the merge; a held call's step; `may_answer` on the home's needs; the
sheet on the app's overview; `as_of` and the key's origin on the catalog views; json tags on
`CheckCounts` with a test for the next untagged view field). No store gained a query; what no
read gives was left out and named in the handoff. Two names differ from the proposal and say
why: the ledger's cursor is a position with the step count before it, and a post to a root is
`roots.post`.

## Console views, the fix pass; a renewal race; the configuration model (2026-11-10)

The console agent read the third pass against its pages and reported eight likely wire bugs and
seven missing fields; one Opus agent (about 445k tokens; merged as `30de69aa`) found every bug
real, the first the instructive one: a hold is a note on the step, never a ledger event row, so
every view looking for request rows missed it. Crashed turns read their real status, a turn the
node lost reads `lost`, empty lists are never dropped (a test fails the next `omitempty` on a list
field), the app spend's quality figure is `beside` the total since judges and replays run in
sessions of their own, and the missing fields landed where a read gives them: `env` everywhere, a
step read at `view/ledger/{step}`, case and run numbers, other actors' names, a turn's error
words, the fork step, peak resident memory on every Unix. A session's name and a state diff per
step stay missing, named. CI then failed once in a runtime test of the P1 program, the renewal
that judges the residents it snapshotted: the runtime was right and the test assumed the hibernate
notice meant the old host had returned, when the notice fires inside the hibernate; a fresh claim
in that gap is a re-host whose own renewal reached the spy first. The test now waits for the
host's return and a second test forces the re-host order (`d13182a0`, about 120k). Two CI-only
failures the same day were the runners, not the code: a case-fold test that flipped a flag after
open (Linux is case-sensitive), and the web suite's one-second async bound on runners three to
four times slower than a laptop; both fixed in the tests.

The owner asked, after the coding toolset's provider talk, to formalise configuration by scope.
`docs/configuration-model.md` (the same day, with his decisions): environment, app (pinned by a
revision), partition, participant, session; the most specific scope wins, homes the one
reservation; an `arbor` struct tag (`scope=env|app|actor|session`, `live`, `secret`) and one
function every writer asks, the schema generated from the walk; a module's `Settings()` face so
every component has one shape (the model gateway already had it: roles, providers, per-actor
overrides, which is why the LLM was never one per app); secrets by scope in one store under one
root key from outside, resolved through the chain most specific first, cached by version; the
cipher and the resolver as the two pluggable seams; envelope keys per scope so erase is key
destruction; a participant's OAuth secret acquired by a held call, never by the app's code. Three
waves, C1 to C3, ahead of the coding toolset's W2.

## The configuration model built, the connections module through its egress, the coding toolset's second wave (2026-11-10)

The owner's "build and ship it" ran the line in one day, one Opus builder per wave, at most two at
once in disjoint areas, each reviewed, gated on main and pushed under CI. The configuration model:
C1 (`b31911cc`) the `arbor` struct tag on every settings field, `KeyPolicy` and `Resolve`, the
schema generated from the walk, every writer asking the function, `--set` at a session's open; C2
(`e2e3a5aa`) the module `Settings()` face composed by the node into one walk, the coding section
moved into its module, per-actor overrides for tagged keys, `capability.arbor:<component>` the one
enablement, HTTP credentials as references, an unknown section refused; C3 (`558a5cc9`) the secret
plane on three stores under one root key from outside, the resolver chain by scope cached by version,
`domain.Cipher` with the identity and envelope ciphers and keys per scope, erase by key destruction.
Principals (N1, `f00f7aad`): an actor acts for at most one participant, declared `app` or `opener`,
on its row, inherited by a child unless the spawn's `for` says otherwise, a bound actor's outbox
private by default, `acted_for` on the call record; the review made a relay's declared audiences
immune to the inheritance. The connections module: N2 (`780295eb`) the recipe record with five
shipped recipes, `uses.connections` typed, the OAuth flow at the edge against an in-process provider,
tokens in the secret plane by holder, refresh under a lease (a lease bug of its own found and fixed);
N3 (`3fd9b346`) the credential seam with the holders in order, the bearer added at the egress and
never recorded, the hold on first use and `ctx.needConnection`, the A2A `auth-required`, one MCP
session per holder and the `mcp` recipe's discovery and registration, the two-participant proof.
The coding toolset's W2 (`c2a266a4`): the four sandbox strategies with no fallback, the per-workspace
proxy, the shell, processes with the held wait, approvals by a real parser, push under approval, the
browser through playwright-mcp with the one change below the module, a tool result that carries parts.
Found by CI on the day, each fixed in the test or the store and never by waiting: a concurrent create
in the Postgres secret store that updated instead of losing; a crash-recovery test that polled a
zombie; the Hyper-V runners unable to configure a network namespace for bubblewrap, so those tests
skip there with the probe's reason. The quality app went from 0.3.6 to 0.3.11 as the SDK moved in
five waves. About 4.3M Opus tokens in all. N4, the Atlassian live test, is prepared next and run with
the owner clicking connect.

## The Atlassian live test, the connections' loose ends, the new console on main (2026-11-10)

N4 prepared the live test without running anything (`cd4f8bd9`: Atlassian's facts confirmed from
its documentation, the recipe's URL moved to `/v2/mcp`, seed 23 with a shared desk, a worker per
person in participant mode with `.principal('opener')`, a schedule into the running session, the
runbook `docs/live/connections-atlassian-2026-11-10.md` and the verification script; about 330k
tokens). The run itself took half an hour with the owner clicking both links: discovery,
registration and PKCE worked first time against the real server, each worker held for its own
person, the callback resumed the call, each called the MCP tools as its person, the schedule-woken
turn asked both workers with no message from either, the revoke took at the provider and the next
Jira question held again. Two findings and one false positive: a connection declaring no scopes
got the provider's twenty defaults, write among them; the status could not say whether a refresh
token was held; the script's `Bearer ` marker hit the model configuration's header reference. The
session was purged, both keys destroyed, and nothing of it is in the repository. N5 closed the findings
(`3c88c7a1`, about 330k tokens): the publish warning `connections.<name>.scopes none` and seed 23's
declared read scopes, refresh exercised against the fake provider on the injected clock (and a late
claim found writing a stale status), `refresh` on the status, an operator's
`POST /v1/admin/sessions/{id}/terminate` and its CLI verb, the script exempting `${…}` and
`secret:` references with a Go test over fixtures, and the client's `declaredConnections(app)`,
`session.connections()` and `session.connect(name, {returnTo})` run end to end in Node. The
console session pushed the new console onto main the same morning (`6c8b5d37`); its own
`Connections` class in `@arbor/client` met N5's session methods in the merge, and two passes
(`13ff8f62`, `6ab5eb88`) left one `ConnectionStatus` type with the holder as the node spells it and
`refresh` optional. The coding toolset's W3 builds beside this.

## The coding toolset's third wave: patch, outline, the multi-edit, the workspace protocol and its providers (2026-11-10)

W3 (`8914ad2f`, about 660k Opus tokens) finished the brief's local toolset and opened the remote one.
The workspace row carries the session's partition, so every secret it resolves asks in app and
partition. `patch` is Codex's grammar verified whole before a byte is written, offered as `ws_patch`
in place of `ws_edit` and `ws_write` to the models that were trained on it (`coding.tool.patch.enabled`,
unset meaning by the family of the model the session pinned, read through one hook the root hands the
module). `outline` lists a file's or a tree's definitions by `go/parser` for Go and a declaration
scanner per language for the rest, not tree-sitter, which is cgo and this binary is pure Go. The
multi-edit locates every edit against the file as it was and applies or reports each. The workspace
protocol, `docs/workspace-protocol.md`, is the module's own operations over HTTP, so a provider
answers exactly what the node's module would: the Go contract, the remote client, a reference server
that is the module over a directory, and a conformance suite run in process and over the wire. A
provider is an environment record (`docker` or `cloudflare`, an endpoint, a credential by reference)
named by `coding.workspace.provider`; `arbor workspace-server` is the relay, the same binary in a
container. The review added one rule: a plain `http://` endpoint only on loopback, since the
references' values cross that wire. No Worker ships: the protocol's §10 says what Loa Edge Services
must serve. The line the owner asked for on the morning of the ninth, from the research to the remote
workspace, closed in two days.

## The console's follow-ups: what the views lacked, in three waves (2026-11-10)

The owner asked for the console handoff's follow-ups and doubted the list ("I thought we implemented
those"). He was right about its staleness and mostly wrong about its content: the "Left out" list
predated the fix pass, so the first builder audited every row against the code before building, and
one of thirteen was already served, while three that a search suggested were served were not (a
retry's due time is not a message's; an invite's expiry was stored and never read out; the price
sheet's author was stored and dropped). H1 (`a9b47620`, about 465k Opus tokens) served the reads that
needed no decision. The owner then decided the rest: state per step is stored, because a baseline
cannot be compared with a candidate without the data; bound, remembered and changed are computed at
the write, never rebuilt on a read; a purged session's spend is kept, "that money was real"; the
trace read is an abstraction of ours with implementations by use case, since OpenTelemetry
standardizes the write and a search backend had been a poor read store for traces elsewhere; metrics
are a component, a series of anything stored by name and dimensions; a session's name is the `name`
label by convention. H3 (`dfebd4ee`, about 420k) built the trace read (memory, or the fleet's on the
ephemeral store, so any node reads a turn another ran) and the metrics component. H2 (`9d83531a`,
about 460k) keeps the state once per distinct hash in the blob store, writes `arbor.bound` at the
commit and `memory.note` on the memory call, records spend by the hour it was spent, stamps each
staged key with its author, and reads a Mac node's resident set from `ps`. One decision the build
took against its brief: a state write that fails is lost and the step commits, because two standing
tests say a blob store that is down never fails a turn. No field went on `domain.Step` and no method
on the kernel's store. The intermittent crash-recovery test was explained on the way by the
diagnostics added the day before: a just-started process shows an empty command line for a moment,
and the test raced it.

## A replay's timers; the coding toolset run live; the trace store's privacy (2026-11-10)

Three things closed the day. The fleet's trace store, hours old, had opened two gaps against the data
rules, and H4 (about 200k Opus tokens) shut them: a purge erases the session's spans and logs, and
the shared store keeps a span's structure and drops exchange content unless a node flag says
otherwise, with one list of content attributes a test guards. The coding toolset ran live for the
first time, on the play node against a private scratch repository with a deploy key: the agent
cloned over ssh, edited, ran `go test` under Seatbelt, committed, and pushed once the owner approved
the held call; the extender used the patch tool; a background server was started, waited for,
fetched and stopped. The node's default open-weights model could not carry the loop (three empty
completions after its tool calls), Sonnet through the gateway did, and an agent that waited on the
workspace it spawned sat out the join timeout, since a workspace never reports. The replay's timers
(RT, about 350k) took the backlog row's first candidate over a clock per trial: `Inbox.MakeDue`, a
message's due time being the inbox's own, called by the replay where the origin took its timer, the
fork's timer matched as the n-th of its class as held calls already are. An hour-long wake, an
approval timeout and a join timeout now replay under a five-minute cell deadline with no clock
moved. The old console's apps page was found broken on the way (it reads the gateways the runtime
removed on the seventh) and the new one defaults to its mock story on main, which the owner met as a
PDF nobody had uploaded.

## A session's clock; the ledger read as a story; a step withdraws (2026-11-10)

The replay's timers stood for a few hours. The owner read `Inbox.MakeDue` as the wrong shape: a rule
engine he had used gave a test session a clock of its own to advance, and a call that makes one
message due is the same idea with the clock left out. The objection that due messages are found by
the store's time did not hold once read against the code, so SC (`b1cb2c15`) replaced it:
`Sessions.AdvanceClock` moves a session's pending due times earlier in one statement, records the
offset and a fact, and a replay spends the origin's gap between inputs. A behavior's own "now" is not
shifted; that has several seams and is in the backlog.

K1 (`7773ccdf`) answered the console's first asks: the ledger's rows carry previews, a call's results
on the row that recorded them, what woke a turn, who serves a hold, a step's own summary
(`ctx.summary`), and paging by steps. The owner then said what the ledger is for beyond the
mechanism: it is the best tool a person has to understand an agentic run, and the console's page was
inscrutable. Before building anything, five real sessions were printed as text by a throwaway script,
as activities (an actor's busy period, idle to idle) made of acts. He approved the shape on sight and
named it Activity (`docs/2026-11-10-design-activity.md`). The printouts also showed four defects that the raw
ledger and the console had both hidden: a join on children named by name never completed, an agent
waited two minutes on a workspace that never reports, a workspace's close woke its agent into a
second unasked reply, and every answered call left a timeout that fired later into an empty step. D8
(`a693784b`, about 305k Opus tokens) fixed the first three.

For the fourth the first recommendation was a workaround in the loop, to avoid touching the kernel.
The owner asked why, if the kernel change was the right one, and it was: WD (`3b1a57c6`, about 590k)
made withdrawal the fifth thing a step commits (`Step.Withdraw`, pending messages the actor sent
itself, by id), with `ctx.withdraw` in the SDK and a debounce seed as the model case. Live on the
play node afterwards, the team session answered in 7 seconds where it had taken 2m02s and the coding
session in 33 seconds with no idle wait. The CLI session's rename of the command tree merged the next
morning (`b9314ca4`), and the Activity build started on top of it.
