# Arbor (actor harness v2)

A durable, event-sourced Go runtime for trees of **actors**. An actor is an inbox, a ledger, a function that handles the next messages (its behavior, `receive`) and an outbox; it advances only by committed steps, and nothing runs on a node between steps. An **agent** is an actor whose behavior is an LLM loop: say "actor" for the basic unit and "agent" only for the LLM case; a **node** is a running Arbor process. The model: `docs/core-model.md` (what Arbor is, the flow, what a step commits, sending and bindings, limits, the three layers, resource modules). `docs/model.md` is the detailed reference for the system as it is (the three layers, the catalog, deployment, observability, a glossary); the designs it came from are `docs/2026-10-04-design-kernel.md`, `docs/2026-10-04-design-resource.md`, `docs/2026-10-04-design-agent.md`, `docs/2026-10-04-design-access.md` and `docs/2026-10-04-design-catalog.md`, each ending in what its build left out; `docs/2026-10-21-design-eval.md` (2026-10-21) is the evals brief, built through its wave 4 but E7 (§9 marks each task: the judges, the simulated user, chaos, the run rules and promote landed 2026-10-22; the tuner agent, harvesting and the A/B admission are not built), its first three waves verified against its assumptions in `docs/2026-10-22-report-eval-verification.md` (2026-10-22); `docs/2026-10-23-design-ingress.md` (2026-10-23) is how an app meets the outside world (the ingress, a named binding beside the revisions; the role map), built through I5 and verified in `docs/2026-10-23-report-ingress-verification.md` (its gateway is gone since `docs/2026-11-06-design-exposure.md`, 2026-11-07: the exposed root is the surface and the protocol sits on the ingress as its kind); `docs/2026-10-23-design-overlay.md` (2026-10-23) is the overlays brief (one configuration of flat keys, an overlay a patch of them), built through O5 and verified in `docs/2026-10-24-report-overlay-verification.md`; `docs/2026-10-25-design-agent-cli.md` (2026-10-25) is the brief for the CLI as a coding agent's surface and the drafter's retirement, built through A6 (the agent's page is `docs/agent.md`); `docs/2026-11-10-proposal-cli-rename.md` (2026-11-10) is the command tree's rename (a group is a noun of the model, five record verbs, no alias; built the same day); `docs/2026-10-28-report-field-test.md` (2026-10-28) is the field report's brief (eighteen findings from a support-handoff app on a local node, read against the code; peer edges by definition `@root:<def>`; built through B6 the same day); `docs/2026-11-04-plan-defects.md` (2026-11-04) is the defect pass (every defect row of the backlog fixed with a test or closed with its reason, D1 to D7: the speaker rule, a message's speaker on a field and a turn running as who woke it; its §6 holds the decisions); `docs/2026-11-07-plan-defects.md` (2026-11-07) is the second pass's brief (P1 to P11); `docs/2026-11-08-plan-defects.md` (2026-11-08) is the P1 program after the backlog's triage (the defect pass Q1 to Q8, the proof R1 and R2, the small features F1 to F5); `docs/2026-11-07-design-placement.md` (2026-11-07) is the placement strategy (the partition as the tenant and the unit of scale; the store abstraction's guarantees and the routed memory store that proves them; built 2026-11-07, §7); `docs/2026-11-07-design-a2a.md` (2026-11-07) is Agent2Agent at the edge (the rule that every protocol is an ingress kind; one card per exposed root; an opt-in composition in TypeScript, a context root and a task root instanced by key with a declared lifecycle, never a state inferred from the ledger; an a2a ingress refuses an app without one; `describe` and `annotations`; built 2026-11-08, §8); `docs/2026-11-09-design-coding-tools.md` (2026-11-09) is the coding toolset (a workspace is an actor over a clone of a repository, the agent's `ws_` tools messages to it; built through W3, its §9 the decisions; its HTTP workspace protocol and the providers W3 built were retired 2026-11-12: Arbor has local workspaces only, until a Workspace daemon of `loaapp/workspace` serves `workspace/1` over MCP); `docs/2026-11-10-design-telemetry-read.md` (2026-11-10) is the telemetry read side (the trace read, memory or the fleet's on the ephemeral store; the metrics component, a series of any stored metric by name; built as H3); `docs/2026-11-10-design-activity.md` (2026-11-10) is the Activity view (the ledger read for people: activities, an actor's busy periods, told as acts the node writes; `view/activity`, the rows' `activity` link, `arbor session activity`; built 2026-11-11 as AV, its §8 what differs and what was left out); `docs/history.md` is why; the backlog is two documents, `docs/bugs.md` (every open defect, gap and hygiene row, by priority) and `docs/roadmap.md` (every open feature, design question and decision, the stability milestone included), with closed rows in `docs/tasks-history.md` (owner, 2026-11-20; `docs/tasks.md` is a pointer to the three, kept for the links that name it). Where any document disagrees with the code, the code wins. Original design notes are kept outside the repo.
Prototype, but built so it can shift to a team-owned production system without a rewrite.

## Layout (hexagonal, pragmatic DDD)

Arbor is a runtime (`docs/model.md` §6 "Applications above Arbor"): an application on it is a service above it, its own process and repo, reaching a node through the API and `@arbor/client`. There is one binary, `arbor`. Everything is exported; `internal/` holds only what is private to this binary.

```
cmd/arbor/            main: cli.Main(os.Args[1:], arbor.WithDocs(docs.FS())) (the only importer of docs/; one binary; arbor --help groups it: project init, env, dev, deploy,
                      release, label, ingress, revision, settings, draft, pull, npm, session, schedule, connection, quality, docs; node serve, node, run; operator admin, trace,
                      stats, soak, seed, build)
domain/               entities, abstractions, validation, identity/authz, contract suites (coordtest, ephemeraltest, artifacttest). Imports nothing of ours,
                      reads nothing of the process (no os) and has no exported package variable (a default is a function);
                      domain/check.go is the consistency checker's vocabulary (CheckFinding, the checks of one session's rows);
                      domain/coordtest/stress adds its checks to a sequential run by Budget.Consistency, off, set by no
                      environment variable
usecase/              use cases (commands and queries); imports domain, catalog, directory, telemetry (the metric samples) and jsonmerge (the step drawer's state diff);
                      usecase/check.go is the consistency checker (docs/2026-12-16-design-consistency-checker.md): a read-only
                      sweep, bounded by a budget of rows and resumed by a cursor, of closed and archived sessions against the
                      kernel's stores and the modules' rows (ModuleChecker), and the residue of an erase or a purge; one runs at
                      a time on a node, it reports and changes nothing
runtime/              the node: dispatch, claims, turns, commits, watchdog, pump; imports domain and telemetry only
module/               the resource module interface (docs/2026-10-04-design-resource.md): Module and its six faces, the Registry,
                      Serve (a route's action checked first); module/moduletest: Run (the checks every module's tests
                      call) and Counter (a reference module, tests only); module.SessionChecker is the optional face of a module
                      that checks the rows it keeps for sessions against the kernel (the outbound, quality and schedules modules
                      answer it; the root's check_modules.go hands the checker those that do). Imports domain only; the root wires it
module/memory/        the memory module (docs/2026-10-04-design-resource.md §3): notes on two axes (across × among), working memory
                      (session/actor), remember/recall/forget, the window's notes and index, routes, lifecycle. Its own
                      Store: store/memory, store/sqlite, store/postgres (its own memory_ tables and migration, on the
                      node's database handle: (*sqlite.Store).DB(), (*postgres.CoordinationStore).Pool()); the contract
                      suite in module/memory/storetest. A module imports domain and module only, its stores also their
                      module and the drivers; no module imports another; domain, usecase, runtime and loop reach a
                      module only through the module interface (the root wires it: memory_module.go)
module/artifacts/     the artifacts module (docs/2026-10-04-design-resource.md §4): named, versioned documents (uses.artifacts.kinds),
                      one set of operations for every caller (list, get, versions, write/patch/delete idempotent on the
                      call id, search over the kinds and the bundle's docs/), access by granted actions
                      (artifacts.read/write/create[:<kind>]; the creator owns what it creates), agent tools (artifact_*, read, search; pins in
                      the agent's state), routes, lifecycle. Its own Store (artifacts_version table) beside the kernel's
                      on the node's handle, store/memory|sqlite|postgres, storetest; content in the node's ArtifactStore
                      (a partition's or the app's under a home of the module's). The root wires it: artifacts_module.go
module/coding/        the coding module (docs/2026-11-09-design-coding-tools.md): a workspace is an actor over a git worktree,
                      its operations (read, write, edit and its multi-edit, patch in Codex's grammar, outline, list,
                      glob, grep, shell, process, status, diff, log, commit, checkout, push) the module's methods, the
                      agent's ws_ tools held calls with staged sends; the workspace engine is not a package here but the workspace
                      module's (github.com/loaapp/workspace, Loa's workspace project, imported in process): engine/ (a library with no
                      knowledge of the node, one engine one workspace's: built by engine.New over its Config (the tree, its state,
                      the strict policy, the branch, the author, the node's limiter, the hooks made for that workspace),
                      the operations, the shell and processes, Standing, Checkpoint, Close (no commit), Watch (one engine's tick,
                      the embedder ticks), extended by Register, told of through Config.Events (a wake; the read is
                      EventsAfter) and Output; it holds nobody's call and judges every command, running a held one only
                      under the key engine.Call.Approved names; it keeps no row: its state (processes, their output, kept
                      outputs and diffs) is files, engine/state/files, in a directory the module opens;
                      engine/gitws's Place, PlaceAt and Remove place and remove a tree and keep no row either);
                      the module is one caller of it and keeps what is Arbor's: the workspaces' rows, the trees' and
                      states' naming under --coding-home, the live engines (live.go: one per workspace in use, built on
                      demand under a per-actor lock, closed at the close, at the node's stop, brought back at its start for
                      a running process (engine.PeekRunning) or a held wait), the open (open.go: placed, then recorded;
                      an orphan tree removed and placed again, never adopted), the fork's tree, the final checkpoint, the
                      prune, the actor's methods, the ws_ tools, the approvals' holds, coding.* (its tagged settings types,
                      mapped to the policy the row keeps, Policy, whose Engine part the engine runs under) and the browser;
                      its one Store (coding.Store: coding_workspace, coding_approval, coding_wait; store/memory|sqlite|postgres,
                      storetest); module/coding/host is
                      what an embedder of the engine keeps around it (the agents' held waits on processes, in the module's Store,
                      answered by the workspace's notice from its engine's processes, timed out by the watcher's tick,
                      answered at a close; the reply's held and
                      answers and the notice's names, which the engine dropped; who asked for a shell command mapped to
                      Call.Approved, a participant's held command refused as theirs to confirm; Guide, the call that reads
                      what the engine kept, in the agent's tools' words); the embedder hands the engine what is Arbor's through Config, as
                      IsSecretRef: domain.IsSecretRef, since the engine decides nothing about a secret reference); engine/fault (the engine's own error, the same envelope as
                      domain.Error, each read by the other through the Envelope… methods); engine/files (the path rules),
                      engine/gitws, engine/sandbox (Seatbelt, bubblewrap), engine/proxy (the egress per workspace),
                      engine/state (the state of one workspace), and egress/ (the address guard). A workspace is local,
                      its tree on the node (a node that shares a fleet refuses one, conflict.coding_fleet), unless its
                      environment's coding.workspace.provisioner puts it on a host (below).
                      The place (place.go): where one workspace's tree and processes are, the one seam every operation of the
                      methods and the ws_ tools goes through (the module reaches an engine by no other way,
                      TestOnlyThePlaceReachesTheEngine); localPlace (place_local.go) is the node's own engines, remotePlace
                      (place_remote.go, place_remote_relay.go) a host's daemon, reached through the module's own Daemon interface
                      (daemon.go: Deps.Dial, which the root implements over tools/mcp; Deps.HostToken derives each host's bearer
                      token). A workspace on a host keeps its host's placement on its row (coding_workspace: backend, handle,
                      endpoint, state provisioning|open|stopped|lost|closed, generation, a version swapped by Store.SetHost) and the
                      environment's own id once in coding_environment (Store.Environment), which labels the hosts. Its life is
                      passes any node may run under the row's lease (Module.Run): remote_open.go and remote_advance.go (the
                      provisioner makes the host, the daemon is told its setup and long-polled to ready, the actor is told by
                      the coding.host notice), remote_process.go (a daemon never calls the node, so the node polls the
                      processes of a workspace with a held wait and posts the process notice a local engine's wake posts),
                      remote_save.go (the daemon commits and pushes the workspace's branch at a close and before an idle stop),
                      remote_life.go (the idle stop, the restart, the rebuild of a lost host from its saved branch),
                      remote_sweep.go (the orphan sweep: a listed host no row claims is destroyed after a grace), remote_env.go
                      (coding.env resolved on the node, sent with each command alone) and remote_version.go (a host whose daemon
                      is not the Workspace version the node links is not opened). A command is judged on the node before the
                      host is reached; the daemon runs what it is sent. The node's flags: --coding-docker-image,
                      --coding-docker-seccomp and --coding-docker-scope (the Docker backend, none built without an image),
                      --coding-host-max-cpus|max-memory-mib|max-pids (ceilings over coding.workspace.host.*),
                      --coding-host-deadline|reconcile|poll|idle-stop and --coding-host-allow-dev-build.
                      The actor (the SDK's workspace, sdk/src/workspace.ts, beside relay() and the A2A task): its methods
                      (open, close, checkpoint, answer, and read|write|edit|list|glob|grep|shell|process|browser|status|diff|log|
                      commit|checkout|push) are the workspace actor's recorded calls, a refusal a reply the agent reads; an agent
                      that lists the workspace among its subagents gets the ws_<op> tools (a call stages the send to the
                      workspace with {id, agent}, no token, and holds itself, Pending correlated to the workspace's id; ws_push
                      once a session and a ws_shell the approval rules hold (module/coding/host/approve.go: a bash parse, mvdan.cc/sh/v3/syntax,
                      the destructive set and coding.approve) ask a person first), answered by that workspace alone through
                      the root's hook (coding.Answerer: a call_answer posted as the coding service, after the module checked
                      the hold names the workspace). What the engine's packages do: engine/gitws: git as a subprocess with an environment built from
                      scratch (a bare mirror per remote under --coding-home, a git worktree per workspace on
                      arbor/<session>/<name>, the local clone's worktree under --coding-roots, commits dated by the clock,
                      a token handed to git down a pipe when it asks); engine/files: the path rules and the file operations;
                      engine/sandbox: the strategies every process runs under (seatbelt, bubblewrap with this binary as
                      its helper, sandbox-helper; none; auto), chosen per workspace from what the node detected and
                      --coding-sandbox allows, else unavailable.sandbox; engine/proxy: the node's egress proxy, an
                      endpoint per workspace (coding.network.allow, the egress guard, loopback only to its own bound ports).
                      The shell (the engine's: the environment from scratch, output head and tail, the whole in its state,
                      the group killed on a timeout or made a process), background processes and the held wait (module/coding/host:
                      the engine's wake posts the workspace a notice, the watcher's tick, Module.Run, one for a wait past its
                      deadline), the browser (browser.go: playwright-mcp per
                      workspace through the root's tools/mcp, a screenshot an image part).
                      The engines' states are under --coding-home; the policy is the environment's coding.* (module/coding.Config),
                      read at an open. Imports domain and module, its own control, provision and remote, and, of the workspace
                      module, engine, engine/fault, engine/files, engine/gitws, engine/proxy, engine/sandbox and
                      engine/state/files. The root wires it: coding_module.go, with coding_hosts.go (the Docker backend from the
                      flags, the host tokens derived from a key kept in the secret plane, the Workspace version a daemon must
                      report) and remote_dialer.go (the Daemon over tools/mcp/remote.go, every address through the egress guard)
module/coding/provision/ the coding module's seam to the machines a remote workspace runs on (docs/2026-12-15-design-remote-workspaces.md
                      §4): provision.Provisioner makes a host for one workspace, stops it keeping its disk, starts it, destroys
                      it with its disk, lists and describes hosts; it is consulted at an open, a stop, a restart and an end, never
                      on a tool call, and does not route or say when a daemon is ready (Status, Get and List read hosts). Memory is its in-memory
                      implementation with the backend's failures; provision/provisiontest is the one contract suite both run.
                      Imports domain only
module/coding/provision/docker/
                      the Docker backend of the provisioner, on Docker's own Go client (github.com/moby/moby/client): a
                      container per host with two named volumes (its tree and the daemon's data), a network per scope, every object labelled
                      (run.loa.arbor.workspace-host, scope, session, generation, environment), the daemon's address published on
                      loopback. The one package that imports the Docker client (TestDockerClientStaysApart); its tests ask
                      tooltest for Docker. Imports domain and provision (docs/docker-workspaces.md is the operator's page, and
                      scripts/workspace-image.sh builds the image from the Workspace version the node links)
module/coding/control/ the client of a Workspace daemon's control routes, beside its tools and behind the same bearer token: setup
                      (PUT /control/setup: the remote, branch, author, credential), status (GET /control/status, long-polled) and
                      save (POST /control/save: commit and push the workspace's branch); plain HTTP and JSON, a daemon's refusal
                      crossing as a domain.Error with its own code. control/controltest is its stand-in daemon. Imports domain only
module/coding/remote/ the translation between the workspace actor's operations and a daemon's workspace/1 tools, over the Daemon
                      the module hands it: Do maps one operation to the tools that make it (one table, table.go, and a test fails
                      when the module gains an operation the table does not decide) and returns the engine's own reply types, so
                      a remote workspace answers as a local one; the process table and CheckOutput serve the module's polling.
                      It decides nothing of the node's (the command's judgement, the policy, the row). Imports domain and, of
                      the workspace module, engine (its reply types)
module/coding/daemontest/
                      a stand-in Workspace daemon for tests (a path ending in test): the workspace module's own tool set over its
                      engine's test fixture behind its MCP binding, the control routes of controltest beside it, git_push
                      served for real against a bare repository it owns, the credential judged as the daemon does; the
                      conformance suite of workspace/1 runs against it. Imports controltest and tooltest and, of the
                      workspace module, the packages workspaceImports lists for it
module/outbound/       the outbound module (docs/2026-10-04-design-resource.md §5): an ingress's outbound target (Ingress.Outbound, written
                      through the draft) pushes the stream of the root a session opened through it talks to, to a webhook, one POST
                      per entry, at least once, Idempotency-Key <session>:<ingress>:<pos>, signed; a cursor per (session,
                      ingress) in its own Store (outbound_cursor, outbound_attempt; store/memory|sqlite|postgres, storetest),
                      read from the ephemeral stream it is handed, never the kernel's store; retries with backoff, dead-letters
                      a 4xx; opened before the kernel writes the session (module.SessionOpener), drained on close. A run-time
                      target (Module.AddTarget: an A2A push config) follows one actor's stream from the position it was
                      registered at, its URL and headers literals the module never resolves as secret references, formatted by
                      a Formatter the root hands it (Deps.Formats), done after the entry the formatter calls final. Imports
                      domain, module and the workspace module's egress (the address guard). The root wires it: outbound_module.go
module/schedules/     the schedules module (docs/2026-10-04-design-resource.md §6): the schedules a bundle declares (bundle({ schedules }),
                      Manifest.Schedules), armed by the environment's settings schedule.<name> (spec: cron or every, in UTC;
                      partition; overlap skip|allow; paused; ingress, default latest; the declaration's root, exposed or internal, required), never pinned on a session; a run per (app, schedule) in its
                      own Store (schedules_run, schedules_firing; store/memory|sqlite|postgres, storetest) with the next
                      tick and a lease, so one node fires a tick; a missed tick fires once; a failure retries with backoff
                      within its tick. Fires through a hook the root hands it (schedules.Poster: usecase.FireSchedule, a
                      post to the partition's root through the schedule's ingress as the app's service identity). Imports domain and module. The root wires it:
                      schedules_module.go
module/quality/       the quality module (docs/2026-10-04-design-resource.md §7, docs/2026-11-08-design-eval-v2.md): the operator's, always
                      on, never declared (routes Needs operator, domain.ModuleNeedsOperator: no declaration, no
                      participant); evals (a matcher, checks, a judge, versioned; module/quality/match) and grades
                      (each with its source: on_demand, a run of its kind, a probe, a monitor); cases (immutable but for their
                      marks, holdout and regression; one owner each, an experiment or a benchmark, a copy when kept into
                      another; a prefix captured from {session, at} through a hook the root hands it, quality.Archiver
                      over usecase.ArchiveFile, into the node's ArtifactStore under quality.Home(app), named by its
                      SHA-256, gone with the last case holding it); benchmarks (the standing owner: bands, a score per
                      revision); experiments (a base revision, candidates cN, proposed → run → dropped | promoted, a
                      gather, the deciding evals and an objective, a conclusion); runs, one row for every owner
                      (Run.Owner: probe, experiment, benchmark), a replay per case × arm; its own Store (quality_eval,
                      quality_grade, quality_case, quality_benchmark, quality_experiment, quality_run, quality_replay,
                      quality_monitor, quality_follow, quality_match, quality_counts; store/memory|sqlite|postgres,
                      storetest); actions quality.read|write|run. Monitors (monitor.go, live.go): a follower
                      (module.SessionFollower) pinning itself on the live sessions its monitors admit, its node
                      service (WatchMonitors) reading each from a leased cursor over quality.Sessions (the root's
                      ledger read) into match.Stream, matches sampled at grading time, due grades leased and
                      graded when their trigger says, counters per hour; finding matches (find.go: the sessions'
                      listing prefiltered, each matched in Go; the gather's run, skip, keeping a hit).
                      The run (run.go): planned → running → done|failed|cancelled, a goroutine per run owned by
                      Module.Run (a node service; resumes the node's own running runs), every arm's prompt pointers
                      resolved once at its start (Host.Resolve into Run.Resolutions, pinned by every replay) and the
                      app's eval versions pinned (Run.Evals), cells up to policy.parallel, the baseline arm first, each
                      replay driven through quality.Host (the hook the root hands it: qualityHost over the fork,
                      import, open, feed, post, terminate, read, compare, archive, purge use cases, as the quality
                      service identity), graded by every pinned eval whose matcher fires past its point (grade.go;
                      the grader of arbor-quality as the judge), purged unless kept; the probe (probe.go: a run the
                      probe owns, kept as a case or formalized as an experiment); the simulated user (simulate.go);
                      repeats (repeat.go); the summary (summary.go: per arm its score and per eval mean, count,
                      unfired; the objective's ranking); promote (promote.go: a candidate's overlay staged into the
                      app's draft through Host.Promote, from latest or tested, answering base_diff, publishing
                      nothing); the console's views under view/ (view.go, view_run.go, view_quality.go: each a
                      composition of the module's queries; read at /v1/admin/apps/{app}/view/quality/…, the
                      edge's rule; the hub at view/quality itself).
                      Imports domain, module and its check and match packages. The root wires it:
                      quality_module.go
module/connections/   the connections module (docs/2026-11-10-design-connections.md): a holder's (a participant by subject, the app,
                      a partition) authorization of a declared connection (uses.connections, domain.ConnectionDecl,
                      Manifest.Connections()), acquired by OAuth at the edge: Authorize (a state kept by its digest ten
                      minutes, a S256 verifier sealed by the node's cipher), the public callback (/v1/connections/callback:
                      the code exchanged, the token record {access, refresh?, expires_at, scopes, obtained_at} put or
                      rotated in the secret plane at the holder's scope under the connection's name), Refresh under the
                      status row's lease (one node refreshes; a refusal marks it expired), Expire, Revoke, Status; the
                      recipes are domain.ConnectionRecipe, the catalog's records (catalog_connection_recipe; the shipped
                      templates in module/connections/recipes, loaded at boot where the name has none); its own Store
                      (connections_state, connections_status; never a token; store/memory|sqlite|postgres, storetest);
                      the flow's routes are the edge's (httpapi/connections.go: /v1/apps/{app}/connections/…), the holder
                      decided by usecase.AuthorizeConnection and its siblings; module/connections/fakeprovider an OAuth 2.1
                      server in process for the tests. The credential seam (N3, Module.Credentials, domain.Credentials:
                      For, Live, Expire, Status over a domain.CallerOfRecord): the declaration's holders in order, the
                      first live token, else a hold for the first (the authorize URL minted; a tool call's wait kept in
                      connections_wait, answered by the callback through Deps.Answer as service:connections), else
                      auth.forbidden.connection_principal; used by arbor:http (auth: {connection}), the MCP source (a
                      session per server and holder, tools/mcp Options.Bind, the root's mcpBinder); an mcp recipe discovered and registered (discover.go: RFC 9728,
                      RFC 8414, RFC 7591; POST /v1/admin/recipes/{name}/register); module/connections/fakemcp an MCP
                      server and its authorization server in process. Imports domain and module. The root wires it:
                      connections_module.go
jsonmerge/ jsonschema/ textindex/  generic packages moved out of domain (they import nothing of ours): RFC 7386 merge
                      patch; the JSON Schema subset a structured kind is checked against; the BM25 index search uses
storeerr/             the one classifier of a store driver's errors every store's helper calls: a class (Internal, the zero;
                      Unavailable; Driver, the driver's own answer, handed back typed for the store to map); the classes
                      import nothing of ours, storeerr/sqliteerr (database/sql over modernc.org/sqlite), storeerr/pgerr
                      (pgx, pgxpool, by SQLSTATE) and storeerr/rediserr (go-redis, by the server's error reply; the Redis
                      store's) each its own driver alone; their tests produce every case for real
uplink/               the Uplink protocol, uplink/1 (docs/uplink-protocol.md): a reverse HTTP tunnel over a WebSocket a node
                      dials to an edge. uplink is the contract, no I/O (the ten frames, Encode/Decode, strict; the limits, the
                      close and reset codes, the subprotocol uplink.1 and the version uplink/1, the route rules and their
                      matcher, the path problems, a stream's state machine; uplink.Clock, the clock handed in);
                      the WebSocket is a library, github.com/coder/websocket (a standard protocol is never hand-written
                      where real traffic flows); uplink/edge the reference edge (an http.Handler over the library, the
                      strict subprotocol check and the 4413 past limits.frame its own; its token check, clock and ids
                      handed in; `arbor uplink-edge`); uplink/uplinktest the conformance suite of an edge
                      (Run against the reference in process with its Control, Check/CheckEndpoint against an edge by URL,
                      ManualClock; its nodes dial through the same library; `arbor uplink-edge conformance`). The node's client (uplink/client) is not built yet
script/               the TypeScript host (Sobek) and the build pipeline (script/build); script/build/buildtest: the SDK a
                      test's build imports against, the checkout's sdk/ copied outside the module (SDK, CopySDK for a
                      TestMain, App for an app built in place through its own tsconfig paths); imports nothing of ours
docs/                 the documents, and package docs (embed.go): docs/*.md, docs/scenarios/*.md and docs/console-handoff/*.md embedded, FS() at their
                      repository paths (docs/model.md); imports nothing of ours, and only cmd/arbor imports it, handing it
                      to the CLI (arbor docs) and every node (arbor.WithDocs: the console module's read_guide serves
                      docs/scripting.md from it); a node or a CLI given none answers unavailable.guide / unavailable.docs
catalog/              the definition plane beside the kernel (docs/2026-10-04-design-catalog.md 5b): builds, releases, revisions,
                      labels, ingresses (catalog.Ingress: target, kind (http or a2a; a kind's admission, IngressKindAdmits), outbound target, public; the latest ingress; the log), app settings (the configuration,
                      one document of flat keys), drafts (a whole document; PATCH …/draft merges keys into it, and an
                      experiment's conclusion stages one), prompts (the records: Prompt, PromptTag, PromptSummary), the
                      settings form's schema tree (SettingsSchema, generated from the walk of the arbor tags, domain.SettingsWalk, the modules' sections composed in with its words from settings_schema_text.go, its paths the flat keys), the requirement and revision checks (RequirementsOf,
                      CheckRevision, CheckCrashRisk, DiffDeclarations), and the fleet's configuration (price sheet, tunables); catalog.Store
                      with store/memory|sqlite|postgres (its own catalog_ tables and migration on the node's handle) and
                      catalogtest (the contract suite, Publish for fixtures); CodeOf is the engine's view: code by digest
directory/            who may sign in, the edge's (5c): managed identities and invites, directory.Store with
                      store/memory|sqlite|postgres (directory_ tables) and directorytest; read by auth and the identity routes
secrets/              the secret plane, a third plane beside the catalog and the directory (docs/model.md §5.6,
                      docs/configuration-model.md §7): secrets.Store over secret_record (secrets and wrapped keys by
                      scope: env, app/<app>, app/<app>/partition/<key>, app/<app>/participant/<subject>), with
                      store/memory|sqlite|postgres on the node's handle and the suite storetest; secrets.Plane (every
                      value sealed by the node's domain.Cipher under its scope; put, put at a version (PutIf: 0 if
                      absent, one winner), rotate with a grace, erase); the node's own records (the kind KindNode, at the
                      environment scope: the names domain.NodeSecretNames lists, fleet-key.* and coding-host-key, put and read
                      through Plane.NodePutIf and NodeValue, never a secret a reference reads: a reference naming one is refused at
                      its resolution (secrets.ResolveRef) and by every writer of a configuration value (domain.CheckNoNodeSecretRef), and no secret is written under one at any scope);
                      secrets.Chain, the node's SecretResolver (participant, partition, app, environment by
                      domain.SecretContext, then the node's environment or WithSecretResolver's; a cache by version,
                      Postgres's notify); secrets.EnvelopeCipher (AES-256 keys per scope wrapped by the parent's, the
                      root from --master-key-ref; Rotate, Destroy: erase is key destruction); secrets.ResolveRef,
                      secrets.ResolveTemplate (a header value's references resolved first, its {app} and {partition}
                      placeholders substituted into the literal text after and never scanned again) and
                      secrets.Env, the one environment read. Imports domain only; its stores also secrets
tokens/               the token source, the node's own credential at the outside issuer (docs/2026-11-11-design-identity.md §9):
                      tokens.Source, the domain.TokenSource (a token by audience, app and scope: an ES256 client
                      assertion signed through go-jose with the fleet's active key, read at each assertion; a
                      client_credentials POST to the token endpoint, given or discovered; a cache per request in
                      memory, refreshed on the request path past two thirds of a token's life, single-flight on a
                      context Close cancels, no timer; unavailable.token_issuer with a backoff by the clock,
                      auth.token_refused with the issuer's error; the Date drift warning); tokens.Keys (the fleet's
                      P-256 keys by kid, their RFC 7638 thumbprint; put if absent, the active one set at the version
                      expected; the first key made by the source that needs one, the loser of a race using the
                      winner's) with MemoryKeys and its faults; tokens.Memory, an in-memory TokenSource for other
                      packages' tests; tokens/tokenstest the suites (Run, RunKeys). The root implements Keys over the
                      secret plane at the environment scope (arbor.FleetKeys, token_source.go: fleet-key.<kid>, the
                      PKCS #8 in base64, and fleet-key.active; refused on a node that stores in clear) and builds
                      App.TokenSource from --identity-issuer and Config.IdentityClient, its spans arbor.tokens.fetch
                      on the transport; consumed by the client_credentials credential source. Imports domain and go-jose
credentials/          the credential sources (docs/2026-12-20-design-credential-sources.md): a bearer token a model
                      header names as `${credential:<name>}`, filled per request by model/providers' transport, https
                      only (http for loopback), to a host and port the source lists, for the apps it lists. Sources are
                      not settings keys: they are the operator's node file (--credential-sources, read at boot and on
                      SIGHUP), and an app may only name one it is listed for (SettingsWalk.WithCredentialRules, again
                      at use). The cache core (served to its expiry, never past it; refresh past two thirds of a life
                      clamped to 24h; one fetch at a time, bounded; backoff on every failure; a 401 expires it once),
                      Memory and credentialstest import domain only; kinds: exec (credentials/exec, a program under
                      --credential-exec-dir, the one package under credentials/ that imports os/exec,
                      TestCredentialsSpawnNoProcessOutsideExec), client_credentials (the node's tokens.Source) and
                      aws_web_identity (credentials/awsfed: sts:GetWebIdentityToken on the node's own AWS identity,
                      the only importer of service/sts, TestSTSClientStaysApart). A token is never logged, stored or
                      put in an error; the root wires it (credential_sources.go)
store/memory/         in-memory implementations of every kernel abstraction
store/postgres/       CoordinationStore implementation (stored procs, LISTEN/NOTIFY)
store/postgres/plans/ the Postgres store's plan tests that need none of its test-only exports: tests only (build tag
                      integration), a package apart so the two integration packages run side by side inside the per-package
                      timeout; the young-plan survey and the tests that read the store's statements stay in store/postgres
store/postgres/races/ the Postgres store's tests of concurrent writers (the stress tests, an actor's own close against
                      every other writer, a parent's and a child's commits, a fork against an archive): tests only (build
                      tag integration), a package apart so store/postgres stays inside the per-package timeout; K-88's blob
                      and renewal tests stay in store/postgres beside the kit they share with a test of its test-only exports
store/postgres/plans/ledger/ what reading the ledger costs (a ledger page, an actor's page read first, a session's head,
                      the open-turn table, the head checks) where no test-only export is read: tests only (build tag
                      integration), a package apart for the same reason
store/plantest/       what the Postgres store's test packages share: the seeding, the readings of a plan and its figures,
                      and the kernel's invariants the contract suite and the stress tests check (prev, blobs, session
                      heads, ledger pages)
store/redis/          EphemeralStore implementation (targets MemoryDB in prod: cluster mode, hash-tag keys);
                      a write of several commands is one Lua call, never a MULTI/EXEC transaction
                      (`TestNoTransactionalPipelineInTheStore`: a refused MULTI leaves go-redis's connection with
                      replies unread)
store/localfs/        ArtifactStore on a local directory (S3 stand-in)
archive/              the archive file of a closed session (docs/2026-10-04-design-archive.md §2): gzip JSON Lines with a versioned
                      header, a streaming writer and reader over domain's rows; imports domain only
httpapi/              REST + SSE; exports the edge's envelope and stream (WriteError, StatusOf, WriteJSON, DecodeJSON,
                      NewSSE), the edge's own and nodemod's, and each route's body as a view (StatsView, LedgerView, ...);
                      the consistency checker's two admin reads, GET /v1/admin/check and POST /v1/admin/check/residue (admin:read,
                      a read in both), reached by `arbor admin check run|residue`
nodemod/              arbor:node (docs/2026-10-11-design-node.md): Arbor's own API from actor code, the use cases called in
                      process under the environment's policy (capabilities["arbor:node"]: scopes, apps), each call a
                      recorded host call; the root wires its Node over arbor.App's use cases (node_module.go)
auth/                 the node's authenticators over domain.Authenticator (docs/2026-11-11-design-identity.md §2: a
                      domain.Credential the edge read in, an identity or a refusal out): JWT over the token
                      issuer (*Issuer, HS256), Users (managed identities), Local, None, and the Chain (a
                      presented credential nobody handles is auth.unauthenticated; an identity with a reserved
                      audience from a link the root did not mark Builtin is internal.authenticator); Delegation
                      around the chain (the on-behalf-of subject its own argument); Static, the in-memory one with
                      its faults; auth/authtest the contract suite (Run with a Harness); auth/oidc the generic
                      OIDC implementation (docs/2026-11-11-design-identity.md §4: Provider verifies one outside issuer's
                      JWT access tokens through go-jose/v4, ParseConfig and Config.Check the issuer file and the
                      boot's checks, the key set refreshed on the request path by the clock, single-flight,
                      GuardedClient over the workspace module's egress (the address guard of the node's outbound HTTP, docs/2026-10-10-design-http.md §4), State the key set's last fetch for the reflection; the root
                      wires it from --identity-issuer, identity_issuer.go) and auth/oidc/fakeissuer its
                      issuer in process (discovery, a key set of seeded ES256 and Ed25519 keys, a token
                      endpoint verifying a client assertion and minting access tokens on a clock of its own, and the
                      faults its tests drive; through its Transport, or as a handler on loopback,
                      arbortest.ServeIssuer)
telemetry/            OTEL setup, facet constants, in-memory span/log/metric store + query; the metric samples a node
                      reflects and the views read (MetricSample, EncodeMetricSamples, MetricWindows); the read side
                      (docs/2026-11-10-design-telemetry-read.md): TraceReader/TraceWriter (spans and records by trace, session or
                      agent; a session's records by cursor; *Store is the memory one) and SeriesReader/SeriesWriter (the
                      metrics component: a series of any stored metric by name over a window and a step, filtered by its
                      dimensions; MemorySeries over the MetricStore; ReadSeries the shared reading)
telemetry/telemetrytest/ the read side's contract suites: RunTraces, RunSeries (their faults included)
telemetry/fleet/      the fleet's read side on domain.EphemeralStore (Redis in a fleet): Traces (a session's or an agent's
                      spans and records under {trace:<id>}, the session's index and logs in its slot, --trace-retention)
                      and Series (a node's snapshot a minute, six hours); the root picks it (telemetry_read.go:
                      --trace-store memory|redis, default redis on a Redis ephemeral store; the metrics read follows it)
(root, package arbor) the composition root: Config, Build/BuildWith/New with the With* options (stores, clock, timers, ids, telemetry,
                      providers, pricers, tool sources, auth, app sources); what the binary and the tests (arbortest)
                      call; not an extension point. go:embeds sdk/src, so a binary run outside a checkout still builds apps (sdk.go), and
                      no document (the docs package's, handed in with WithDocs); on a --dev node only, the chaos
                      decorator over its stores (chaos.go: a replay's kernel:<fault> rows, armed per session, domain.KernelFaults);
                      the outside identity issuer (identity_issuer.go: --identity-issuer read and checked at boot,
                      App.OutsideIssuer, the chain's oidc link after users and custom, the recorder of
                      arbor.auth.verify around every link and the arbor.auth.jwks spans on its transport)
ui/                   serves the operator UI at /ui/: go:embed of ui/dist (the built web/ app; only dist/README.md is
                      committed), a "not built" page when dist is empty (ui.Handler; ui.DevProxy for --ui-dev)
web/                  the operator UI sources: React + Vite + TypeScript on its own design kit (src/design, which
                      holds the console: /ui/ the environment's Overview, /ui/kit the kit's story). `make web` builds into ui/dist;
                      `make web-dev` runs Vite on 5173 (at /ui/) proxying /v1 to a node on 8787. Reads only
                      Arbor's API: participant routes through @arbor/client (src/infra/client.ts, the one connect),
                      operator routes (admin, the session listing, the journal) through src/infra/api.ts; call sites
                      write /v1/… as the route table does (the API is at the root; API_BASE is '') (ui_test checks
                      every /v1 literal in web/src against httpapi.Routes(), and that none names a participant route)
                      UI principles and the design kit: web/AGENTS.md (enforced by web/src/design/__tests__)
testdata/views/       the served bodies of the views and reads a real node sends (web_fixtures_test.go writes them with
                      ARBOR_WRITE_FIXTURES=1 and fails on drift); the console's mapper tests may read them
client/               @arbor/client (pnpm workspace, ESM, no runtime deps): a participant's client of a node for the
                      browser and Node (docs/2026-10-10-design-application.md §9): connect, sessions, follow over fetch-read SSE,
                      calls, client tools and events, participants, artifacts, module routes; ArborError. Names only
                      participant routes (client_routes_test.go); client_e2e_test.go runs the tsc-built package in node.
                      client.go (root) go:embeds client/dist (only dist/README.md is committed; `make client` builds it,
                      `make web` and so `make build` chain it), client/package.json and README: the node packs it at boot
                      and its registry serves it at /npm/@arbor/client (unavailable.client_not_built when not built)
behavior/echo/        the echo test double behavior
cli/                  the cobra command tree (thin; call use cases or routes): cli.Main (cmd/arbor's main) and
                      NewRoot (its arbor.Option arguments are the tests' seam, applied to every node a command
                      builds); the project's commands
                      (docs/2026-10-10-design-application.md §3, §6, §7) find arbor.yaml upward and a node by --env (tokens
                      under ~/.arbor/envs/<project>/<env>, never in the project; the local node's data under
                      ~/.arbor/projects/<name>/); --env is a root flag, and the operator's commands resolve it
                      inside a project too (cfg.operatorClient; --server overrides); arbor.yaml's dev: block
                      (port, ui, model; no secrets) feeds dev watch below its flags and ARBOR_* variables;
                      the command tree (docs/2026-11-10-proposal-cli-rename.md): a group is a model noun in the singular, the
                      record verbs are list, get, set, add and rm, `arbor <noun>` is the builder's and participant's and
                      `arbor admin <noun>` the operator's, a catalog noun both read (release, revision, label, ingress)
                      takes --app outside a project, and no alias is kept for a moved name;
                      cli/soak is `arbor soak`'s engine; quality is the quality module's routes, area → entity → verb
                      (eval, benchmark, case, experiment, probe; `benchmark run` exits 1 on a replay that could not
                      run, the CI entry, never on a grade);
                      the coding agent's surface (docs/2026-10-25-design-agent-cli.md): settings set stages, settings
                      override merges keys into the live overrides, settings replace writes a document whole and live, settings schema lists the keys, draft get|review|publish|discard in
                      the project group (a write with a different blast radius is its own command, never a
                      flag); every leaf outside the node's own takes --json (the route's body; the error
                      envelope as JSON on stderr), a list that pages --limit/--after with next
                      (cli/agent_surface_test.go); init writes AGENTS.md, pointing at docs/agent.md (the
                      agent's page, shipped; the permission recipe in both, permissionRecipe)
apps/                 the apps Arbor itself ships, TypeScript bundles embedded in the binary (package apps, go:embed):
                      apps/quality (arbor-quality, the quality module's grader, the judge of an eval, and its simulated
                      user), published at boot by serve, node and dev watch unless --no-quality-app. A release never
                      changes, and an embedded app's build hash covers the SDK it builds against: a change under
                      apps/quality or sdk/src bumps apps/quality/package.json with the test pinning it
                      (quality_judge_test.go), or a node with an existing database refuses to boot (conflict.version_taken)
arbortest/            the test harness: arbortest.New(t) boots a node on the memory stores with the scripted model,
                      an injected clock, deterministic ids and random (Publish, PutSettings, Open, Say, WaitLedger);
                      helpers.go is what the end-to-end tests share across packages (CallAs, Call0, ArchiveAs, ...,
                      a session use case called as the edge would; HTTPGet, HTTPPost, HTTP; the fixture apps)
tooltest/             one decision for every test that needs a tool CI is supposed to have (git, git-http-backend, docker, tsc, node,
                      bash, python3, the SDK's generated declarations; docker names the executable only, and a test that needs
                      the daemon asks the daemon itself and fails where docker is required and it does not answer): run, skip
                      or fail by ARBOR_REQUIRE_TOOLS; names.txt holds the names for a shell step; imports the standard library alone. module/coding/sandboxtest is the same decision for a
                      sandbox strategy (ARBOR_REQUIRE_SANDBOX), kept apart since it falls under module/coding's import rule
tests/                the root package's heaviest end-to-end tests, a package per area so no one -race package
                      runs past about five minutes: chaos (the decorator over every store), scenarios (the stories
                      on every store), faults (the store-call sweeps), floors (the access floors per route); test
                      files only, each package its own embedded Postgres under the integration tag; shipped (what ships
                      beside the Go code, read from disk or the docs package: arbor docs, read_guide, the lint rules in
                      docs/scripting.md, the console's quality types in web/; small, and nothing imports it)
tests/load/           the load test (docs/model.md §2.4, build tag load, `make load`): nodes booted in process on SQLite,
                      on embedded Postgres with a real Valkey (`postgres-valkey`), and two on one Postgres and one Valkey
                      (`two-nodes-valkey`; no configuration measures miniredis, K-68), driven by `arbor soak --load` (cli/soak
                      load.go: sessions opened at once, turns over the roots' SSE tails, followers, the nodes' metrics read
                      before and after) at 10, 50 and 200 sessions, the model at once and at a fixed 200 ms, each twice;
                      the day's report in docs/load/<date>.md and .json. Its plumbing runs in the unit suite on the memory stores
internal/boundaries/  the import rules below and the test inputs rule, as tests (internal/ holds nothing else)
sql/                  symlink to store/postgres/sql/: numbered .sql files, all CREATE OR REPLACE, applied with psql -f
                      or postgres.Migrate (the files are also go:embed-ed there, which is why they live under the package)
```

- **Import rules are enforced by `internal/boundaries`.** Exported packages never import `internal/`. `domain` and `telemetry` import nothing of ours (`telemetry/fleet`, the fleet's read side, imports `domain` and `telemetry`; `telemetry/telemetrytest` imports `telemetry`); the kernel's stores (`store/routed` among them) import only `domain`, and every SQL store (the kernel's, the planes', the modules') may import `storeerr`, the classifier of its driver's errors, which imports nothing of ours, and the Redis store (`store/redis`) imports `storeerr` and `storeerr/rediserr` beside `domain` (`storeerr/sqliteerr`, `storeerr/pgerr` and `storeerr/rediserr` only `storeerr`, each its own driver and never another's, so no SQL classifier links the Redis client and the Redis one links no SQL driver: `TestStoreErrDriversStayApart`); `module` (the interface itself, exactly) imports only `domain` and, like `module/moduletest`, no module; `catalog`, `directory` and `archive` import only `domain` (the catalog also `jsonmerge`, for the settings documents' merge; the planes' stores and suites also their own package); `auth` imports `domain` and `directory` (its contract suite, `auth/authtest`, only `domain`; the generic OIDC implementation, `auth/oidc`, only `domain` and the workspace module's `egress`, the address guard, and its fake issuer, `auth/oidc/fakeissuer`, nothing of ours), and JOSE (`github.com/go-jose/go-jose/v4`) is imported only by those two and the token source (`TestJOSEStaysApart`, its list `joseImporters`; the node's own tokens stay on `golang-jwt`); `tokens` (the token source) imports `domain`, never the secret plane or telemetry (the root implements its `Keys` over the plane and records on its transport), and its suites, `tokens/tokenstest`, `domain` and `tokens`; `usecase` imports `domain`, `catalog`, `directory`, `telemetry` and `jsonmerge` (the step drawer's diff of two state documents); `secrets` imports only `domain` (its stores and suite also `secrets`), and the model packages may import it; header placeholders (`{app}`, `{partition}`) are expanded only where `TestPlaceholdersAreExpandedOnlyWhereListed` lists it (`placeholderExpanders`: the model providers' headers, through `secrets.ResolveTemplate` and `ResolveTemplateParts`); `crypto/rand` only where `TestCryptoRandWhereListed` lists it (domain's seed, the root's codes and TLS keys, the envelope cipher's keys, the fleet's key in `tokens`); a binding with a stream target is built in non-test code only where `TestNothingMakesATypedStreamBindingUnannounced` lists it (`streamTargetMakers`: `domain.StreamBinding`, `PlanFork` and the stores' row scans), since a typed stream binding's read walks the actor's earlier rows (`docs/2026-11-15-report-typed-stream-read.md`), and a new maker first runs its backward search one statement a chunk with its plans checked; `uplink` (the Uplink's contract) imports nothing of ours, `uplink/edge` and `uplink/uplinktest` only `uplink`, and the WebSocket library (`github.com/coder/websocket`) is imported only by those two (and `uplink/client` when built; `TestUplinkStaysApart`, its list `websocketImporters`); `nodemod` (arbor:node) imports `domain`, `script`, `usecase`, `catalog` and `telemetry`; `runtime`, `loop` and `script` never import `catalog` (the engine reads the session's pinned definition, `domain.Definition`, and code by digest through `domain.CodeSource`); `runtime` imports only `domain` and `telemetry`; a resource module (`module/<name>`) imports only `domain` and `module` (the artifacts module also `jsonmerge`, `jsonschema`, `textindex`, which import nothing of ours; the console module also `jsonmerge`; the schedules module nothing more, the quality module its own `module/quality/check` and `module/quality/match`, which import only `domain`, the coding module also its own `module/coding/control`, `module/coding/provision` and `module/coding/remote` and the workspace module's `engine` packages it is listed with), its stores (`module/<name>/store/*`) also their module, and no module imports another. The packages of `github.com/loaapp/workspace` (Loa's workspace project, another Go module: the engine, one workspace's, and its leaves `engine/fault`, `engine/files`, `engine/gitws`, `engine/proxy`, `engine/sandbox`, its state `engine/state` with `engine/state/files`, and the address guard `egress`) are imported only where `workspaceImports` lists them, each package with exactly the packages listed (`TestTheWorkspaceModuleIsImportedWhereListed`; tests not held), and that module imports nothing of Arbor: `module/coding` the engine, `engine/fault`, `engine/files`, `engine/gitws`, `engine/proxy`, `engine/sandbox` and `engine/state/files`; `module/coding/host` (what an embedder keeps around the engine: the held waits, the wire names the engine dropped, the shell's approval, the words of the next call) the engine and `engine/fault` and nothing of Arbor; `module/coding/remote` (the translation to a daemon's tools) only `engine`, for its reply types, and of Arbor `domain` alone; `module/coding/daemontest` (the stand-in daemon, a test helper) `engine`, `engine/enginetest`, `engine/fault`, `engine/gitws`, `engine/sandbox`, `mcp`, `tool` and `toolset`, and of Arbor `module/coding/control/controltest` and `tooltest`; the root `engine/gitws`, `engine/proxy`, `engine/sandbox` and the address guard; `cli` only `engine/sandbox` (the sandbox helper); and the address guard is imported by `auth/oidc`, `module/outbound`, `script/httpmod` and the root. The Docker client (`github.com/moby/moby/` and the packages it is made of) is imported only by `module/coding/provision/docker`, in code and in tests (`TestDockerClientStaysApart`, its list `dockerImporters`): the coding module, the provisioner's interface and its in-memory implementation, and the control client are reached by a node that has no Docker. Of the coding module's packages, `module/coding/provision` and `module/coding/control` import `domain` alone, `module/coding/provision/provisiontest` `domain` and `module/coding/provision`, and `module/coding/provision/docker` `domain` and `module/coding/provision` besides the Docker client; the packages under `module/coding` with no rule of their own fall under the module's (`domain`, `module`, `module/coding/control`, `module/coding/provision`, `module/coding/remote`). The coding module's own store (`coding.Store`: the workspaces with their host placement, the environment's id, the approvals and the held waits, `coding_workspace`, `coding_environment`, `coding_approval`, `coding_wait`), its stores `module/coding/store/*` and its suite `module/coding/storetest`, see `domain`, the module (and so `module/coding/host`) and `storeerr`, nothing of the workspace module. Only the root package, the stores, `domain/coordtest` and `arbortest` hold `domain.CoordinationStore` in a struct field or parameter. `domain` and every package under it import no `os`, `os/…` or `syscall` and declare no exported package variable (`TestDomainHoldsNoMutableStateAndReadsNoEnvironment`; its two lists name the exceptions with their reasons: the stress harness's `ARBOR_STRESS_*` and trace files, and `coordtest.T0` until it becomes a function). Non-test code outside the root package, `cli`, `cmd` and the test helpers (a package with a path segment ending in `test`) never reads the wall clock (`time.Now`, `time.Since`, `time.Until`) or mints a `uuid.New*` (`TestNoWallClockOrRandomIDsOutsideTheRoot`), and imports `math/rand` only where `TestNoMathRandInATool` lists it (the generator behind `domain.Random`, two retry jitters), never in a package that holds a tool. No non-test file logs through slog without its context: a line is `InfoContext(ctx, …)` and its siblings, so the OTEL bridge stamps the turn's and the step's span on it, outside a short list of lines with no context in scope (`TestLogLinesCarryTheirContext`). `TestNothingMakesATypedStreamBindingUnannounced` fails when non-test code outside `domain.StreamBinding`, `PlanFork` and the stores' row scans builds a binding with a stream target (a typed stream binding's read walks the actor's history, 1.4 s at 12,000 delivered rows, `docs/2026-11-15-report-typed-stream-read.md`); a creator first runs the backward search as one statement per chunk with its plans checked, then lists itself in `streamTargetMakers`. Change the test and this list together, never one alone.
- Domain defines abstractions; technology packages implement them; the root package glues. Nothing in `domain` references a technology package. Don't name things "port" or "adapter". No value-object ceremony.
- Every capability is a domain **use case** (command or query): a struct with deps and one method, or a closure over deps. Use cases are protocol-agnostic and reused by REST, CLI, MCP, and agent tools.
- **Every domain abstraction has an in-memory implementation.** In-memory impls must model failure modes, not just the happy path: lease expiry, epoch fence rejection, non-increasing stream ID rejection, a done context refused as `unavailable`, commit failure (`FailNextCommit`/`FailCommitWhen`), a call applied with its reply lost (`FailCommitAfterApply`/`FailNextAfterApply`), lease/claim call failure and an owed lifecycle call's list or acknowledgment failing (`FailNext(op)`), lost work notices (`DropWorkNotices`), the watches' listener lost under a live caller, their channels closed (`DropWatches`; a watch refused: `FailNext("WatchWork")`), a watch that stays open but hears nothing until the store's own ping tick ends it (`SilenceWatches`/`PingWatches`; the Postgres watches' pings, `domain.ListenerPing`), the kernel's store down, every call and both watches refused as unavailable (`Unavailable`), ephemeral store down or one call failing (`Unavailable`, `FailNext`/`FailWhen`), artifact store down or one write failing (`Unavailable`, `FailNext`), the catalog and the directory down or one call failing (`Unavailable`, `FailNext`, the catalog's `FailWhen`); each has a contract scenario (`*test.RunFaults` or a coordtest group) and a runtime test (`runtime/*_fault_test.go`).
- **Contract tests**: one shared test suite per abstraction, run against the in-memory impl and the real one. A behavior difference between them is a bug in the abstraction.
- A store's failure is one of three, decided by `storeerr` for every SQL store and the Redis store: `unavailable` (retryable) means the store could not be reached or the call could not be carried (a closed database or pool, a connection refused or dropped, a done context, I/O underneath; from Redis also the server's own "not now" replies, which `storeerr/rediserr` lists); the driver's own answer (a result code, a SQLSTATE, a Redis error reply) is the store's to map; anything else is `internal`, never retried.
- Three technologies, no more: the coordination store (Postgres; SQLite single-node), `EphemeralStore` (Redis/MemoryDB), `ArtifactStore` (fs/S3). The kernel's store is eight interfaces named for the model's constructs (`domain.Sessions`, `Actors`, `Participants`, `Inbox`, `Bindings`, `Claims`, `Steps`, `Ledger`); the catalog (`catalog.Store`), the directory (`directory.Store`) and the secret plane (`secrets.Store`) are planes beside it with stores of their own in the same database, and no code assumes a catalog or directory write shares a transaction with a kernel write; a resource module brings its own store. `domain.CoordinationStore` is the union of the eight (45 methods: Sessions 16, Actors 6, Participants 3, Inbox 3, Bindings 4, Claims 6, Steps 3, Ledger 4, the last counting `ActorLedgers`, which it embeds; `internal/boundaries`'s `kernelClasses` lists them and fails on one it does not name): only the composition root, the stores, the contract suite's entry point and `arbortest` name it, and a consumer takes the interfaces it uses (`internal/boundaries` fails a struct field or parameter of that type anywhere else outside tests). The contract suite is split the same way: one `coordtest` group per interface. The step, not the turn, is the unit of commit. A session ends closed, then archived (its rows leave the kernel's tables for one archive file in the blob store; the session row stays as the index), then purged, which is always explicit (`docs/2026-10-04-design-archive.md`).
- **Layers** (`docs/core-model.md`): the kernel (forest, actor, inbox, wake policy, claim, step, ledger, outbox, bindings, identity, labels, the meter, telemetry) has to be atomic with a step, knows nothing about models and changes rarely; the standard library (the agent loop, the model gateway, tools, resource modules, the SDK's surface) ships with Arbor but uses only what an outside module could use, is reached from a behavior through recorded calls, and can be swapped; the application is what the implementor writes in TypeScript and publishes (a bundle), with no Go. "Framework" is the kernel and the library together. Not layers: middleware sits at fixed interception points and owns no kernel state; the catalog and the directory sit beside the kernel; an application's own service sits above the node, reaching it through the API. A step commits five things: messages consumed, the result of a recorded call, messages sent, messages withdrawn (`Step.Withdraw`: pending messages the actor sent itself, a timer taken back, by the id it gave them; another actor's refused, one consumed or unknown no error), new state. Do not add a feature-specific field to `domain.Step` or a feature's method to `CoordinationStore`: a feature is derived from an actor's own ledger, or it is a resource module with storage of its own. The model stays pristine in code and the database does not: anything that can be precomputed is, stored on the row for speed and reliability (owner, 2026-11-23 and 2026-11-25). A precomputed fact is a field of the stored row's own struct (`domain.TurnStep`, such as `Pos`; a view's or a table's row), never of `domain.Step`, which is what a behavior returns. What a step did is computed when it is written and read off the row (its notes: `arbor.state` `{sha256, before?}`, `arbor.labels`, `arbor.bound`; a module's facts on the call, `memory.note`), never rebuilt on a read; a step's state document is kept once per distinct hash in the session's home in the blob store (`domain.StateRef`), a put that fails lost and never the step.
- **Configuration policy** (`docs/configuration-model.md` §5, §10): every field of `domain.AppSettings` and the structs under it carries an `arbor:"..."` tag (`scope=env|app|actor|session`, `live`, `secret`, `required`; absent scope is the field above's, `app` at the top; a field with no tag fails `TestTheConfigurationWalks`). One function answers a key, `domain.KeyPolicy`, and one resolves it, `domain.Resolve` (session, then `actor.<name>.<path>`, then the document); every writer asks them (the defaults check, every settings document, the draft, the overlay, the redaction, the review, `arbor pull`, a session's open: `sessions.open`'s `settings`, `arbor session open --set`, for keys tagged `session`, `app.caps` first). A new key gets its tag and its words in `catalog/settings_schema_text.go`, never a hand-kept list.
- **Resource modules** (`module/`, `docs/2026-10-04-design-resource.md`): compiled into the node, declared by a bundle (`uses`), six faces (lifecycle, methods and tools, routes, actions, views, and its section of the configuration: `Settings() *module.Settings`, a tagged struct under a name, nil for none; `docs/configuration-model.md` §6). The registry collects the sections and the root composes them beside the kernel's (`catalog.ComposeSettings` into the `*domain.SettingsWalk` every writer and reader of a configuration takes, `App.Settings`; an untagged field or an undescribed path fails the build); an app's configuration holds a section as JSON (`AppSettings.Sections`), and the module reads its own with `module.SettingsOf` (an actor's `actor.<name>.<section>.*` overrides of its `actor`-tagged keys applied). `coding.*` is the coding module's (`module/coding.Config`); the HTTP endpoints and the schedules stay kernel sections. `capability.arbor:<module>` is the one enablement: `false` refuses, `{hosts}` narrows a component with a `host`-tagged URL. A module's store is its own interface with memory, SQLite and Postgres implementations and a contract suite, reusing the node's database handle; kernel operations may be native to a store (a Postgres procedure), a feature never is.
- Clock and ID generation are injected (`domain.Clock`, `domain.IDGen`). No `time.Now()` or `uuid.New()` outside the root package, `cli` and the test helpers (`internal/boundaries` checks it); a package that needs either takes it from its caller (`tools/mcp` its clock, `store/localfs` its ids). Tests never sleep (`TestTestsNeverSleep`).
- Randomness is injected too (`domain.Random`, `arbor.WithRandom`; `domain.SeededRandom` in tests): Go tools draw from their call's handle (`call.Random()`), the sandbox's `Math.random` from the same source. No `math/rand` in a tool (`TestNoMathRandInATool`).

## No backwards compatibility

Arbor is pre-release and has no stored data worth keeping (owner, 2026-10-04). A schema or a stored shape that changes is
created fresh; an old database is deleted, not migrated.

- Schemas are created if absent, idempotently (`CREATE … IF NOT EXISTS`, `CREATE OR REPLACE`), on every store (kernel,
  catalog, directory, modules). No migrations of old rows, no backfills, no `ALTER TABLE` on a table the same code
  creates (fold the column into the `CREATE`), no renames of old tables or columns, no drops of what only an older
  database had, no columns kept unused for old files.
- Until the first production release, a node checks each store's tables against a fresh bootstrap of the same schema
  when it opens them (`schema_check.go`: every SQL store, both drivers) and refuses a database whose tables or columns
  differ, `conflict.schema_outdated`, naming each difference and the database to delete; it never migrates or repairs
  one. The first production release must ship a migration path (versioned, approved migrations whose entry point is
  this check), and this section's rule ends with it (owner, 2026-11-18).
- On Postgres a node never applies the kernel's schema or procedures when it opens a database (`serve`, `node`,
  `run` and `dev watch` only connect): `arbor admin migrate` is the one command that does, and a test's pool
  (`integtest.NewPool`) migrates for itself. After a change to `002_procs.sql`, an existing database is migrated
  again or deleted before a node of the new binary opens it. Migration stays separate from a node's start, and a
  live fleet's upgrade, when the production path is built, goes version to version (owner, 2026-12-15).
- No legacy aliases: a renamed wire field, error code, flag, route or stored form is renamed everywhere (console, CLI,
  SDK, client, seeds and tests in the same change), never kept beside the new one. No "read the old shape if present"
  branches, and no tests that prove an old database opens or an old shape is read.
- Removed under this rule (2026-10-04, docs/2026-10-04-design-catalog.md §5): the kernel's column adds, renames, drops and the
  actor-ledger, session-subject and park/retry backfills (SQLite and Postgres), the old procedure signatures' drops,
  the catalog's and the directory's adoption of the kernel's old tables, the build-source backfill, the session's
  `bundle_version` (now `release`), the reads' `spent_micros`/`cap_micros` and the agent's `approval` aliases, the
  `member:<pid>` audience (now `participant:<pid>`, `domain.ForParticipant`, the SDK's `principal: 'participant'`),
  `not_found.bundle*` codes, the wiretap's `kinds` spelling, the retired adapter's journal rows, the legacy log cursor,
  `--version` on `admin pointer`, the `/versions/{v}/source` alias, and the RPG app's pre-sheet seats.
- One exception, for security (2026-12-17): a node may detect a retired stored form at boot and warn about it, naming the
  records and the command that removes them, when the retired form may have exposed key material that an operator must
  revoke elsewhere (the fleet's keys once stored as ordinary environment secrets, `warnRetiredFleetKeys`). It never reads
  the old form into use, repairs it or migrates it; its tests prove only the warning.

## Validation & auth

- Protocol layer validates shape only (JSON body, query params, "is this a UUID"). Semantic validation lives in domain so it is written once.
- Authn: self-signed JWT, verified in the protocol layer. Protocol builds `domain.Identity{Subject, Scopes}` by mapping subject → coarse scopes, checks coarse scopes itself, and puts Identity in context.
- Identity uses the null-object pattern: `domain.Anonymous()` when no credentials are present. Audiences are an open set: any id matching `^[a-z][a-z0-9_-]{0,31}$` the deployment's authenticator produces (`customer`, `employee`, `dm`, `player`, …); two are reserved, `anonymous` (no credentials, a minted session token; never an operator) and `service` (the platform's machinery; only a service or an `admin:write` holder hands it out). Core never branches on any other audience string: the authorizer maps audience → scopes from deployment config (`--operator-audiences`, default `employee,service`; `--audience-scopes`), and "operator" is a scope (`sessions:read_all` makes a session caller an operator, `domain.KindOf`; an admin-class scope opens the admin routes, the route table's `Operators` declarations). Settings admit audiences, and roles admit an audience or an attribute (`{attr, value}`). A bad or expired credential → `auth.unauthenticated` (401). An anonymous caller is 401 where the route does not support anonymous callers (the anonymous audience's scopes lack the route's scope, or the session it names was opened, or the app it names runs settings, that do not admit the `anonymous` audience) and 403 where it does and a finer check refuses; any other identity lacking a scope, a grant or an audience → `auth.forbidden` (403). One function decides: `domain.Identity.Refusal` (`docs/model.md` §4.1).
- An identity from an outside issuer (`Identity.Issuer`) names the apps its token is for (`Identity.Apps`): `httpapi`'s `authn` asks `Identity.InApp` once on every route whose pattern names `{app}`, before the caller is resolved (403, detail `app_claim`; never asked by `usecase.Callers`, `module.Serve` or a use case); the scope table caps it to the session scopes, and the admit step refuses it every `operators` route (403, detail `outside_identity`).
- One caller per request (`docs/2026-10-04-design-access.md`): the edge resolves a `domain.Caller` (`usecase.Callers`: identity, kind, member, scope, who acts for whom) against the session or app the route names, and the route table declares who may call each route (`httpapi.Access`: operators, a member with an action, anyone with a scope, a module's action, public; a route without one does not build). Session use cases take the Caller explicitly and ask it the fine questions (`May`, `Reaches`, `ReadsLedger`, `MayAnswer`, `ReadFilter`); app use cases read Identity from context (`domain.IdentityFrom`, never nil). Coarse scope checks never appear in use cases.

## Error model

- One `domain.Error` for every failure: `Code` (hierarchical, dot-separated: `req.invalid.params`, `auth.forbidden`, `not_found.session`, `conflict.stale_epoch`, `limit.budget`, `internal.store`), `Reason` (plain language), `Details` (list; validation details carry `field` so a UI can splat them onto a form), `Retryable`, wrapped `Cause`.
- Transport mapping happens only at the edge: HTTP status from the code's category prefix, CLI exit code likewise. Never return HTTP status codes through non-HTTP channels.
- Wire envelope on every interface: `{code, reason, details, retryable, traceId}`. `traceId` comes from the active span at the edge, never from domain.
- Match errors by code prefix (`domain.HasCode(err, "req.invalid")`), not by string comparison.
- Read an error as a domain error through `domain.As` (and `HasCode`, `CodeOf`, `Category`, `IsRetryable`, which use it), never with `errors.As` on a `*domain.Error` or a type assertion to it. `domain.As` reads the outermost error in a chain that carries the envelope by method (`EnvelopeCode`, `EnvelopeReason`, `EnvelopeRetryable`, `EnvelopeDetails`), so a library the node embeds with an error type of its own (the workspace module's `engine/fault`) crosses into Arbor with its code, reason, retryable hint and details, and `*domain.Error` crosses into it the same way; neither package imports the other. `internal/boundaries` fails a direct read in a non-test file outside `domain` (`TestDomainErrorsAreReadThroughDomainAs`; change the test and this rule together).

## Testing (TDD)

- Write the domain model, then the test asserting behavior against the domain, confirm red, then make it green with no regressions.
- Never skip, weaken, or force-pass a test to get past a failure. If a contract changed, say so and ask before touching the test.
- A check that can pass by not running does not pass. A test that needs a tool or a sandbox strategy asks `tooltest` or `module/coding/sandboxtest` and never calls `t.Skip` on its own probe: where CI names the tool or the strategy (`ARBOR_REQUIRE_TOOLS`, `ARBOR_REQUIRE_SANDBOX`, set once the runner has proved it), a test that would have skipped fails, saying what the probe answered; on a developer's machine, where the variable is unset, it skips as before. A test that needs Docker asks `tooltest` too, which asks the daemon, and fails where `docker` is required and it does not answer; CI names `git-http-backend` among the tools the way it names `git`.
- A test that walks the activity assembler's harness in `usecase` is named `TestWalk…`, and every `TestWalk…` there is a walk: CI's `go (root-2-walks)` job runs them as a step of their own, selected by that name (`USECASE_WALKS` in `.github/workflows/ci.yml`), and `TestTheWalksAreNamedTestWalk` holds the two together.
- CI's runners are loaded machines (shared, and busy with six jobs at once), so a test that waits on the wall clock flakes there: a new flake on CI that passes locally under `-race` is a test that measures time, and the fix is the test (deterministic clocks, CPU time, a dropped notice), never a longer wait.
- Tests never sleep, and `internal/boundaries` enforces it (`TestTestsNeverSleep`): no `time.Sleep` in a test file or a contract suite, and `time.After`/`NewTimer`/`Tick`/`AfterFunc` there only as a hang guard of at least 10s.
- Unit tests run against in-memory impls with no external services. Integration tests use build tag `integration` and self-bootstrap `embedded-postgres` and `miniredis` (no Docker, no brew services required); the Redis store's suites also run on a real Valkey (`store/integtest`, `ARBOR_VALKEY_SERVER`, a server built from pinned source; CI's integration job builds it, a machine without one skips), exercising the same contract suites plus end-to-end scenarios.
- **Test inputs.** Go's test cache keys a package's result on what it compiles (go:embed files among them) and on every file and directory its tests open (a directory by its entries' names, sizes and modification times; only paths inside the module count), so CI re-tests only what a change reaches. The root package and its importers (`cli`, `tests/*`, `usecase` and `nodemod` through `arbortest`) are the slowest, and nothing they compile or open may move with a change to the documents (`docs/`), the console (`web/`) or the repository root's listing: only the `docs` package embeds `docs/` and no package embeds `web/`; only `cmd/arbor` imports `docs` (among tests, only `tests/shipped`); a test that reads a document or the console lives in `tests/shipped` (`loop`'s pipeline table, pinned to docs/2026-10-04-design-agent.md through its unexported stages, and `ui` are the listed exceptions, neither heavy); and a test's build never runs against the checkout's `sdk/` nor in place inside the module, since esbuild lists every ancestor directory of every file it reads, the repository root among them: it takes `buildtest.SDK(t)` (arbortest and the CLI's `TestMain` do so for every node they build) or `buildtest.App(t, dir)`. `internal/boundaries` enforces it (`TestOnlyTheDocsPackageEmbedsTheDocuments`, `TestOnlyTheBinaryImportsTheDocuments`, `TestTestsReadNoDocumentsOrConsole`, `TestNoTestsBuildReadsTheRepositoryRoot`; its `docsReaders` list names the exceptions). Change the test and this list together, never one alone.

## Observability

- OTEL from day one: traces, metrics, and logs (slog via the OTEL bridge so every log line carries trace/span IDs). Accept W3C trace headers inbound; propagate them on every outbound call (LLM, tools, Postgres); the ephemeral store's Redis calls carry no span yet.
- **Facets** are typed constants in `telemetry`, promoted from the domain model, stamped identically on spans, logs, and metrics: `session.id`, `session.kind`, `agent.id`, `agent.parent_id`, `agent.definition_urn`, `agent.phase`, `turn.epoch`, `turn.step`, `message.kind`, `message.seq`, `node.id`, `bundle.app`, `bundle.release`, `bundle.revision`, `identity.subject`, `module.name`, `model.provider`, `session.label.<k>`, `session.partition`. Add a facet when a domain entity gains an ID; never invent ad-hoc attribute names.
- Telemetry is dual-written: in-memory store (queryable by `arbor trace ...` today, admin UI later) and an exporter (OTLP now; Redis/Elastic APM later).
- Span naming: `arbor.<layer>.<operation>` (e.g. `arbor.turn.step`, `arbor.llm.generate`). A turn is a trace (its own root span, linked to the trace context of the messages that woke it); a session is never one trace, since a long conversation would make a trace too large for a backend: the `session.id` facet joins its turns.

## Go conventions

- Idiomatic Go: small interfaces defined by the consumer, errors wrapped with `%w`, typed domain errors (`domain.ErrNotFound`, `domain.ErrStaleEpoch`, ...) mapped to protocol codes at the edge.
- `context.Context` first param everywhere; identity and trace travel in it, nothing else. Capabilities are explicit parameters: a tool gets a `domain.ToolCall` (record an event, report cost, draw randomness, report progress); `internal/boundaries` fails on any other `With…(ctx)`/`…From(ctx)` carrier in `domain`.
- No package-level mutable state; everything constructed in `app`.
- slog only; no `fmt.Println` outside CLI output.
- API is versioned from the first endpoint, and lives at the root (`docs/2026-10-10-design-application.md` §9, built 2026-10-10; `httpapi/paths.go` is the layout): every route is `/v1/…` (`httpapi.APIPrefix`), with no `/arbor` prefix; the console at `/ui/` (`httpapi.ConsolePrefix`), the package registry at `/npm/` (`httpapi.RegistryPrefix`, built 2026-10-10: `httpapi/registry.go`, scope `packages:read`; `docs/2026-10-10-design-application.md` §8), the health probe at `/healthz`; `/` redirects to the console, and any other path is the API's 404 envelope (`mux.go`). Participant and operator routes are one table separated by scope, not by mount. The route table and every client (console, CLI, soak, tests) write the full `/v1/…` path; nothing adds a base.

## CLI conventions

The command tree follows the model (`docs/2026-11-10-proposal-cli-rename.md` is the brief, with every verb the model names in its R3). A new or changed command keeps these rules, and `cli/agent_surface_test.go` checks the mechanical ones.

- **A group is a noun of the model, in the singular**, and groups nest as the nouns nest: `release`, `revision`, `label`, `ingress`, `session` (`session call`, `session workspace`), `draft`, `schedule`, `connection`, `admin identity`, `admin tunable`. Mass nouns stay (`settings`, `docs`, `metrics`, `stats`, `quality`). A plural leaf only where it lists what a model verb makes (`quality benchmark runs` beside `run`, `quality eval grades` beside `grade`). Never a group named for an act (`arbor release` reads releases; `arbor deploy` makes one).
- **Five verbs for records, by what the route does, and no other spelling**: `list` (GET a collection), `get` (GET one), `set` (PUT a record the caller names: creates it, or changes what the flags give), `add` (POST a record the node names, inside its owner), `rm` (DELETE, or the draft's null). Not `show`, `put`, `new`, `create`, `delete` or `remove`.
- **A `set` from flags merges**: it reads the record, changes the fields its flags give and writes it back, so a flag left out never clears a field; each such `set` has a test that proves it. A `set` whose argument is a file or a single value has nothing to merge.
- **A verb the model names stays, and a new verb needs the model to name it first**: `deploy`, `pull`, `publish`, `discard`, `open`, `terminate`, `archive`, `purge`, `answer`, `invite`, `revoke`, `rotate`, `pause`, `resume`, `unset`, `replace`, `run`, `conclude`, … Before adding a verb, check whether one of the five record verbs already says it; use as few verbs as the model needs.
- **Who is calling picks the top of the path, not the noun**: `arbor <noun> …` is the builder's and the participant's; `arbor admin <noun> …` is an act only an operator does on that noun, or a record of the environment no app owns. A noun never has a second group for a second caller. A catalog noun both read (`release`, `revision`, `label`, `ingress`, and `settings get|replace`) has one group at the top: the project's app on `--env` inside a project, `--app` outside one (and `--app` wins inside), else `req.invalid` with field `app` (`catalogClient`, `cli/release.go`).
- **A write with a different blast radius is its own command, never a flag** (`ingress rm`, not `ingress set --remove`; `settings set` stages, `settings override` and `settings replace` write live).
- **No alias for a moved name.** A rename lands in one change everywhere: the command, its tests, the docs and seeds, the permission recipe in both `cli/init.go` (`agentAllow`, `agentAsk`) and `docs/agent.md`, and a note for the console under `docs/console-handoff/<UTC date>-<slug>.md` with a table of old and new names.
- **Every leaf outside the node's own** takes `--json` (the route's body; the error envelope as JSON on stderr) and carries an example line; a list has a `| jq` example and pages with `--limit`/`--after`, printing `next`. A new command of the builder's or the participant's goes into the permission recipe as allow (a read) or ask (a write that lands live); the recipe is what a coding agent in an app's project may run, so an operator's `arbor admin` command stays out of it (`admin session watch` is the one listed) and is asked about by default.
- **A destructive command takes `--yes`** (its effect no other command undoes: `rm`, `purge`, `erase`, `discard`, `terminate`, `revoke`, `kill`, `reset` and their like): it is wrapped in `destructive` (`cli/confirm.go`), which refuses without `--yes` before any request (`req.invalid.params`, field `yes`, exit 2), asks one `[y/N]` only on a terminal without `--json`, and has no short form; `--force` stays a separate meaning. `TestEveryDestructiveCommandTakesYes` (`cli/agent_surface_test.go`) fails a leaf named by one of those verbs without it, and runs each without it to prove the refusal.

## Landing a change

**Two branches (owner, 2026-12-15).** `store-fixes` is the release branch: stability work (a defect of the
kernel, a store, a schema or a procedure, and its tests) lands there first, with the proofs this section asks
for and the coordinator's word, and the nightly stress, the soak and the count of green nights run on it; the
stability milestone is a tag on it. A tag is released by the release workflow as the tagged commit holds it (its
integration, build, signing and publication read the tag's own tree, whichever branch a run was started from).
`main` is where features land. `main` always contains the release branch:
`backend` merges `store-fixes` forward into `main` once a day when it has moved, by a branch cut from
`store-fixes` with `main` merged in (never a pull request whose head is `store-fixes` itself). Nothing merges
from `main` into `store-fixes`: a fix a feature needs is made on the release branch and flows forward, and
what the release branch needs of `main`'s (a workflow file, a document's row) is cherry-picked and said in its
pull request. A row of `docs/bugs.md` whose fix is built on the release branch closes when the fix has
flowed forward to `main`. Each branch has its own nightly, started by its own schedule; what follows in
this section holds for a pull request to either branch.

Nothing is pushed to `main` or to `store-fixes`. A change lands by a pull request whose checks passed (owner, 2026-11-11:
three sessions pushing to `main` cancelled each other's CI runs, and a failure sat there unseen).

- Work on a branch (in a worktree under `.claude/worktrees/`), push the branch, open a pull request
  (`gh pr create`), and set it to merge itself when its checks pass: `gh pr merge --auto --merge`
  (a merge commit, as the waves always were; the branch is deleted on merge). No review is required.
  `main` is protected: the six CI jobs (`go`, `integration`, `sdk`, `client`, `web`, `build`) are
  required, for administrators too.
- Before pushing a branch, run what is cheap and local: `go build ./...`, `go vet` and the tests of
  the packages you changed (with `-race`), the SDK's or the console's own tests if you touched them.
  A fresh worktree has no `tsc`: run `pnpm install --frozen-lockfile` in `sdk/` before the root
  package's tests mean anything there (without it the builder skips the type check, and tests that
  expect a type error fail far from the cause).
  The full gate (`make gate`, `scripts/gate.sh`) is the runners' work now; run it locally only to
  chase a failure CI showed, and still only one at a time on this machine.
- A pull request's checks ran against `main` as it was when they started. When another change has
  landed since and touches what yours touches, merge `main` into your branch and let the checks run
  again before it merges. A pull request runs the Go test packages its change reaches
  (`scripts/affected`: the import graph, test imports included; a change to `go.mod`,
  `ci.yml` or an action it calls, `scripts/` (but `scripts/workspace-image.sh`, which selects
  `module/coding`), a shared test helper's non-test file, `sdk/` or `examples/` runs everything;
  another workflow selects `scripts/workflows`, and a helper's `_test.go` its own package:
  `scripts/affected`'s `wholePrefixes` and `notWhole`).
  Integration (`-tags integration`) and the plan survey never run on a pull request: they run in
  `main`'s full run, by dispatch (`gh workflow run ci.yml --ref <branch> -f only=integration`), and
  as a release's gate (no tag publishes without a green integration run on its commit). A pull
  request that changes a store, a schema or a procedure gets a dispatched integration run on its
  head before the coordinator's merge word. A change to `store/postgres/sql/002_procs.sql` moves
  the plan survey's pins when a statement's text changes, and the package's ordinary run covers only
  the survey's per-push subset: run the whole grid (`scripts/plan-survey.sh 40m grid`) before the
  pull request goes up. The aim is a push-to-last-required-check p95 under 20
  minutes for a kernel-wide change and 15 otherwise (owner, 2026-11-19): a goal with an alert (the
  `ci-latency` issue), never a gate. `main`
  runs no whole suite on a merge: the full `go-suite` and `integration` run on `main`'s head twice
  a day, 06:23 and 18:23 UTC, and by dispatch (owner, 2026-11-17: the whole suite on a schedule,
  not on every change). That scheduled run is the backstop for two changes that were each green
  alone and for what a selection missed; a red one opens or updates the `ci-scheduled` issue
  naming the merges since the last green full run, and whoever's merge among them broke it fixes
  it first, before anything else of theirs.
- A failed check is read before it is rerun: the first attempt's log says which test, on which
  runner, with what result. A rerun that passes proves nothing about the first attempt. A failure
  that is not the change's own goes to `devops` with the run, for `docs/flakes.md` and its owner;
  it is never only rerun.
- A pull request's description says what changed for the other sessions (a contract, a route, a
  command, a served shape), since they read it in place of a handoff note where one is short.
- Never `--force` a push to a branch another session works on, never push to another session's
  branch, never merge another session's pull request.

## Housekeeping

- `depcheck/` is a throwaway used to warm module caches; delete when the real module exists.
- Local services: Postgres 17 (`arbor` db) via brew; Ollama at `localhost:11434/v1` (Responses API) with `qwen3.8:27b` / `gemma4:26b`.
- Documents in docs/ follow loa-docs/Tracking.md (references plain names; records `<date>-<type>-<slug>.md` with a type and status line; docs/README.md is the index).
