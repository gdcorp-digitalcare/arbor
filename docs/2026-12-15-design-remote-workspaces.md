# Remote workspaces: a pod's workspace on another machine

**Design · built through the Docker backend (2026-12-17) · written by the coordinator for the owner's review.**

**Built 2026-12-16 to 2026-12-17** (slices 1 to 9): the place, the translation, the stand-in daemon, the open and the host's life, the processes, the save and the sweeps, and the turn-on by configuration with Docker first. What differs from this design: the host's state is a `HostPlacement` beside the row's lifecycle state, not one state set; the operations that arrive before a host is open are queued in the workspace actor's own state; readiness is polled by the sweep; `coding.env` is carried to each shell command (so a workspace with `coding.env` is not refused); the host's token is an HMAC under a key in the secret plane; a daemon of another Workspace version is refused. The operator's guide is `docs/docker-workspaces.md`, the reference `docs/model.md` ("Workspaces on a host"). Registered hosts, the managed runtime, GitHub App tokens, cost metering and a command to list or remove a kept disk are not built.

**Revised 2026-12-16** to match what the Workspace repository built since (its PRs 183, 184, 186, 187, 188 and 190): the credential rides each call and the daemon never calls the node (§6), setup, status and save are control routes and readiness is polled (§3, §4, §5, §7), the Docker deployment exists, and the managed runtime's reported limits and its open questions are recorded (§4.1, §10). Arbor's side is still unbuilt.

Written 2026-12-15 from the owner's direction of the same day: Arbor as the backbone of a
software factory, where an app is the template of a software team, a session is one pod of
that team with a fixed budget, and the pod writes and runs code in workspaces that are not on
the node. He asked three things of the design: how a workspace is provisioned and whether
that is visible to the workspace actor, whether the workspace's daemon can take the git
token when git asks for it, and that the first backend be Docker on one machine so the daemon
and the provisioner are tested before any cloud. His rulings recorded here: pull requests
carry a bot's identity, not a person's; token minting and Docker provisioning are part of
Arbor, not add-ons; the place this will later run can keep a group of machines alive but may
not let a service start one, so machines register and Arbor assigns.

Nothing of Arbor's side is built; the Workspace daemon's side is (§5). The design rests on two readings of the code made the same day, one of this
repository at `main` and one of `loaapp/workspace` at v0.11.2; where a statement comes from
those readings it says so, and §11 lists what was read and not run.

## 1. What exists and what does not

A workspace in Arbor today is an actor over a git worktree on the node's own disk. The
coding module builds one engine per workspace in the node's process, and a node that shares
a fleet refuses to open one (`conflict.coding_fleet`, checked once, at the open). The HTTP
protocol and the providers Arbor once had for remote workspaces were removed on 2026-11-12,
with the decision that the first remote workspace would be a Workspace daemon reached over
`workspace/1`.

That daemon exists, and since this design was first written it has been extended for it
(§5). `loaapp/workspace` ships `workspace serve`: one daemon serves one
workspace as the `workspace/1` contract, 27 tools over stateless MCP, with a conformance
checker, a bearer token kept only as a hash, a call record, and a confinement it proves at
every start and refuses to run without. It has run in a container on a managed microVM
service, where an agent changed a repository and pushed through it without seeing the token.

What was missing on 2026-12-15, and where it stands:

| Missing | Where it belongs | State |
|---|---|---|
| Anything that creates, stops or finds a workspace host | Arbor, the coding module | not built |
| A workspace actor that talks to a daemon instead of an engine | Arbor, the coding module | not built |
| A way for the daemon to get a git credential from anywhere but its own disk | Workspace | built: the caller supplies it with the call (PR 186) |
| A daemon that places its repository itself at first use | Workspace | built: `PUT /control/setup` (PR 190) |
| Work that survives the loss of its host | Workspace, with Arbor deciding when | built: `POST /control/save` (PRs 187, 188) |
| A listener a container can publish | Workspace | built: `platform: container` (PR 183), a Docker deployment (PR 184) |
| GitHub App installation tokens | Arbor, the connections module | not built |
| A cost for the time a host is up | Arbor, the coding module | not built |

This design does not add a protocol. Arbor becomes a client of `workspace/1` as it stands,
and the contract changed only where §5 and §6 say (two additive edits, §5), by the Workspace repository's own rule
for changing it.

## 2. The shape

```
agent ── ws_ tools (held calls) ──▶ workspace actor ──▶ coding module ──▶ provisioner ──▶ host
                                         │                    │                            │
                                         │ its state: the     │ MCP client, workspace/1    │ workspace serve
                                         │ placement          └────────────────────────────▶ (one workspace)
```

Three parts, each with one job.

**The workspace actor is the record of where its workspace is.** Its durable state and the
coding module's row hold the placement: which backend, the host's handle, the daemon's
endpoint, the state (provisioning, open, stopped, lost, closed). Any node that claims the
actor reads the placement and calls the daemon. Nothing else has to remember which machine
holds which workspace, so there is no proxy in the request path and no table to keep
consistent with the actors. Because `workspace/1` is stateless, any node of a fleet can serve
any call, and the fleet refusal is lifted for a workspace that is remote.

**The provisioner makes hosts and does not route.** It is an interface in the coding module
with a small set of calls: provision a host for a spec and return its handle, stop it keeping
its disk, start it again, destroy it, say its status. It is consulted when a workspace opens,
stops, restarts or ends, never on a tool call.

**The daemon is the Workspace repository's, unchanged in what it serves.** Arbor's operations
map onto the contract's tools. What Arbor's own engine callbacks did in process (the wake for
process events, the output stream, the secret resolver) is replaced as §5, §6 and §8 say.

## 3. Opening a workspace: provisioning without blocking

The owner's question was whether a workspace actor asks for a workspace and blocks until it
exists. It asks and does not block, because nothing in Arbor runs between steps.

Today the open is the actor's first message: its `boot` makes one recorded call to the
module, which places the tree and returns. There is no `ws_open` tool; an agent gets a
workspace by spawning the `workspace` definition, and its `ws_` tools are held calls whose
sends go to that actor (read: `sdk/src/workspace.ts`, `module/coding/open.go`).

For a remote workspace the open becomes two steps of the actor:

1. **Boot.** The module records the row in state `provisioning`, asks the provisioner for a
   host, and returns "provisioning" to the actor, which saves that in its state. The actor's
   turn ends. No node waits. The provisioner then sends the host its setup spec (§5) and
   long-polls its status.
2. **Ready.** The daemon never calls the node, so readiness is polled: when the status the
   provisioner is long-polling says `ready` (the repository placed and the confinement
   proved, §5), the module posts the actor a notice as the coding service, the way it
   already posts process notices. The actor asks the module for the standing, records the
   placement and state `open`. A status of `failed` carries the daemon's refusal and moves
   the row to `lost` the same way a missed deadline does.

An agent may call a `ws_` tool before step 2. The call is already a held call with a durable
timeout (a wake message written in the same step, ten minutes by default), so it needs no
new mechanism: the workspace actor answers operations it receives while provisioning only
after it is open, and the module keeps a wait for each, as it does for a process wait,
answered at the ready notice or refused at the deadline. To the agent a workspace is
sometimes slow to answer its first call.

Failure is an answer, never a hang. A host that does not become ready by the provision
deadline moves the row to `lost` and the actor's waits are answered with a refusal the agent
can read (`unavailable.workspace_host`, retryable). The module's existing service loop
sweeps the deadlines; a provisioner whose backend reports a host gone does the same at once.

The same two steps serve a restart: a workspace stopped for idleness (§7) is `stopped`; the
next operation starts the host and is held until the ready notice.

## 4. The provisioner and its backends

```go
type Provisioner interface {
    Provision(ctx, Spec) (Host, error)   // returns at once; readiness is polled from the daemon's status
    Stop(ctx, HostRef) error             // keep the disk
    Start(ctx, HostRef) error
    Destroy(ctx, HostRef) error          // the disk too
    Status(ctx, HostRef) (HostStatus, error)
}
```

`Spec` carries the size asked for (cores, memory, disk), the image or daemon version, the
workspace's id and the hash of a bearer token Arbor made for this host (the daemon keeps only
the hash; a new hash sent with the setup spec rotates it). Readiness is not `Provision`'s
return and is not a call to the node: the daemon holds no URL or secret for calling the node.
Arbor sends the setup spec to the daemon's control route (`PUT /control/setup`: remote, ref,
branch, author, `allow`, limits, `push`, `existing_branch`, the optional `token_sha256` and a
credential, §5), then long-polls `GET /control/status?wait=25s` through `unplaced`,
`placing` and `proving` to `ready` or `failed`, and that poll is what posts the ready
notice. Before `ready` the daemon's `/mcp` answers 503 and lists no tools. One path serves
every backend.

**Docker**, the first backend. The provisioner runs a container from an image that holds the
`workspace` binary, with a named volume as the pod's disk and CPU and memory limits from the
spec. Stopping the container keeps the volume, so a restarted pod has its build cache. It
uses Docker's own Go client, not a hand-written one. The Workspace repository's deployment
(`deploy/docker`, PR 184) is what the provisioner starts: the daemon under `platform:
container` as an unprivileged user with no added capability, a custom seccomp profile
(Docker's default plus five system calls) and `systempaths=unconfined`, the port published to
the host's loopback only, CPU, memory and process limits. Verified on OrbStack on an Apple
silicon Mac only: the start-up proof, the conformance checker (18 passed, 3 skipped), the
limits and stop, start and recreate on named volumes. Not tested: Docker on a Linux host,
Docker Desktop, rootless Docker, Podman, Kubernetes.

**Registered hosts**, the second. It creates nothing. Hosts that some other system keeps
alive (a group of machines scaled by whoever is allowed to scale it) start the daemon, which
registers its capacity. `Provision` assigns the workspace to a host with room or leaves it
waiting, and the module exposes how many are waiting and for what size, so the group's owner
can scale on it. Arbor needs no permission to create a machine. This is the backend the
owner's environment needs, and the Docker backend exercises the same setup and status path
first. It is unchanged by the revision.

The setting that picks a backend is the environment's (`coding.workspace.provisioner`, env
scope): an app cannot choose where its code runs.

**A managed runtime**, added the same day on the owner's direction: where the daemon is to
run in his working environment, a managed agent runtime that starts an isolated microVM per
session already is the control plane this section would otherwise build, so it is a backend
of its own and comes before registered hosts. The daemon has run there (the Workspace
repository's report of 2026-11-20): its confinement passed, a repository was cloned and
pushed without the agent seeing the token, and the daemon gained a platform mode, a token
header and a health route for it. `Provision` there is the start of a runtime session and
the host's handle is that session; the service's own request signing stands in front of the
daemon's token. Setup at a session's first call, which that report left open because such a
service keeps a warm pool, is built (§5); whether the service carries it is open (§10).

### 4.1 The managed runtime as research reported it

**Reported by research and not yet verified by us; none of it was read from the service's
documents for this design.** Two compute types:

- The standard AgentCore runtime: a microVM session of at most 8 hours, ended by default
  after 15 minutes idle, 2 vCPU and 8 GB by default and up to 8 vCPU and 32 GB, with an
  ephemeral disk.
- A newer "Instances" compute type: sessions run on EC2 in the customer's own account
  through a capacity provider, for up to 14 days, with a persistent EBS volume, instance
  types the customer chooses, VPC only, billed as the EC2 cost plus a platform fee of about
  12%.

The design's direction, if those reports hold: target the Instances type for long-lived,
large-build workspaces (the owner's stated pain is a large compile) and the standard
runtime for short ones. With the standard runtime's ephemeral disk, save and a shared build
cache carry all the state (§7). Two things about it are open, not facts, and are listed in
§10: whether the service forwards `/control/*` to the container, and whether a capacity
provider can be created in the target account.

## 5. What the Workspace daemon needed, and what was built

Five changes in `loaapp/workspace`, each small against what was there. The Workspace task line
was paused on 2026-11-15; the owner restarted it for this on 2026-12-15, and all five are
built as of 2026-12-16, with the PR numbers below. The daemon's own page is its `docs/serve.md`.

1. **A listener a container can publish** (PR 183). `platform: container` lets the daemon
   listen on a non-loopback address (default `0.0.0.0:8000`) with the bearer token required
   first (401) and then a Host check against `allowed_hosts` (default `localhost`,
   `127.0.0.1`, `::1`; 403). There is no TLS: only a port published to the host's loopback
   is supported, and the daemon cannot check how Docker published it (it logs a warning). A
   host on a network, reached across machines, still needs an encrypted transport (§10).
2. **Setup at first use** (PR 190). With `setup: first_call` the daemon starts with an empty
   root and no engine, and Arbor places the workspace with `PUT /control/setup`. The
   placement is a plain clone (not the mirror and worktree code): the remote's branch of
   the workspace's name if it has one, else the ref. A branch equal to the remote's default
   branch is refused. Status is `GET /control/status`, long-polled with `?wait=` up to 25
   seconds. There is no registration and no spec "given at registration". The spec cannot
   set the confinement (the image owner's), and the same spec sent twice is idempotent.
   Contract (`workspace/1`) edits, both additive: a server not yet placed lists no tools and
   answers 503 (§3.1), and `workspace` may report `restored` (§6.1).
3. **A credential from its embedder** (PR 186, §6). The caller supplies it with each
   `git_fetch` and `git_push` call, and in the body of setup and save.
*Note, 2026-12-19: on a backend that keeps no disk a save no longer pushes the workspace's branch; it pushes a ref of its own, `arbor/save/<session>/<name>`, and only an approved push writes the branch (Workspace v0.13.4, its decision 2026-12-19-decision-save-branch; docs/agentcore-workspaces.md, "Where saves go"). The text below is the design as first built.*

4. **Work that outlives the host** (PRs 187, 188). `POST /control/save` commits and pushes
   the workspace's own branch (`arbor/<session>/<name>`, the name Arbor already uses) and
   answers `branch_saved` (the remote's branch is at the head), `saved` (that, with nothing
   left out and nothing changed during the save) and `not_saved`. It is a control route, not
   a tool, so no model can call it. Snapshot refs are never pushed. What is still lost with
   a host: the paths a save left out, ignored files, the snapshots, running processes and
   their output, and the record of answered call ids (§7). A path the owner hides from
   reading (`deny_read`) is never committed or pushed by a save, and the save's result names
   it. Arbor calls save before it stops a host and on a cadence while one is busy.
5. **Confinement inside a container** (PR 184, on the spike of 2026-12-15, the Workspace
   repository's `docs/notes/2026-12-15-report-docker-spike.md`). The daemon's sandbox needs
   user namespaces, which a stock container denies, and it refuses to run a command without
   a confinement it has proved; with `sandbox: none` it refuses a credential the caller
   brings, so "no inner sandbox" is not a way round. The proof passes as an unprivileged
   user with no added capability, under a seccomp profile that adds five system calls to
   Docker's default and with Docker's masked `/proc` paths unmasked
   (`--security-opt systempaths=unconfined`); what passes on the managed microVM does not
   pass in Docker, and the reverse. Verified on OrbStack on an Apple silicon Mac only. One
   finding was left unchanged: a command that reaches the pids limit makes the sandbox
   helper die and its output is a Go stack trace.

Not needed for the first version: events over the wire (Arbor polls `process_wait` for the
waits it holds, as a remote caller must today), `upload` and `download`, more than one
workspace per daemon.

## 6. The git token

The owner asked whether the daemon can take the token when git asks. It can, and the design
that was built (Workspace PR 186) is that the caller brings it: Arbor mints a short-lived,
repository-scoped GitHub App installation token and the key that makes tokens never leaves
the node. The first version of this section had the daemon call the node for a credential,
authenticated as the host. That is gone: the daemon never calls out, holds no URL or secret
for doing so, and never stores a token.

Arbor puts the credential in the call's `_meta`, under `run.loa.workspace/credential`, as
`{remote, token, operations, expires_at}`, when it relays a `git_fetch` or a `git_push`, and
in the body of the setup and save control routes (setup's must include `git_fetch`, save's
`git_push`). It is in no tool's arguments. The remote must be the workspace's own, the token
is bare, `operations` names the operations it may be used for, and `expires_at` may be at
most two hours away (the daemon's `git.caller_credential_max_life`, default two hours); the
token Arbor mints lives about an hour. The engine asks for it only at the moment git asks and hands it to git down a pipe,
never in the environment, the arguments, a file, a log line, a result or a refusal; it is
dropped when the call ends. Arbor makes its own checks when it relays the call, before it
mints: that the workspace is open, that the remote is the one it opened, and that the
operation is one the session allowed (a push is approved once a session, as now).

A workspace host is where code written by an agent runs, so what can reach it is bounded:
the token is for one installation, narrowed to the workspace's repositories and to the
permissions a push needs, and lives about an hour. A host that is taken over can push to its
own pod's repository until the token ends, and nothing else.

**This changed a rule, and the owner ruled for it on 2026-12-15** ("How else would this work?"). The Workspace design said a node's
secrets are never sent to a workspace host, and the design for sending one sealed was
withdrawn for want of a remote source (it is not needed here: nothing is sealed, because
nothing is stored). The rule as built, and stated in the Workspace design (§6): a node's
stored secrets are still never sent; a token minted for one workspace's repositories, of
about an hour's life, is released to that workspace's host for the operation that needs it.
A `coding.env` secret reference (a value a command reads) stays node-only and is refused for
a remote workspace until that case has its own design.

**Minting.** A GitHub App installation token is a request signed with the app's private key
(RS256) and exchanged for a token narrowed to repositories and permissions. Arbor has none of
this: the connections module does the authorization-code and refresh flows only, and the
`tokens` package signs ES256 with the fleet's key for one grant. It is added to the
connections module as a recipe kind (`github_app`: app id, installation, the key as a secret
reference at the app's or the environment's scope), behind the same `domain.TokenSource`
shape the token source has (a cache per request, refreshed early, single flight, the
issuer's refusal carried), signed through the JOSE library already in the tree. The coding
module's `repo.auth` gains a form that names a connection in place of a secret reference; the
holder is the app or the partition, never a participant, since the bot is the team's.

**The bot's identity and the person behind it.** Commits are authored by the bot. The
intent is that each commit carries a trailer naming the participant on whose behalf the
session's pod is working, taken from the caller of record, so the pull request says who
asked. That is not built: the engine's commit message is fixed, and the sources give no
other carrier, so how the pull request names the human is open until the engine or Arbor
grows one. Opening the pull request is an API call, not a git operation: the first version does
it from the app through `arbor:http` with the same connection, and a `ws_` tool for it is
left for later.

## 7. A host's life, and what it costs

- **Idle stop.** A workspace with no operation and no running process for a set time is
  saved (`POST /control/save`, §5.4) and its host stopped. The disk stays. Arbor also saves
  on a cadence while a host is busy. A save says `saved` only when nothing was left out
  (protected and `deny_read` paths are never pushed and are named in the result).
- **Restart.** The next operation starts it; the call is held until the ready notice.
- **Loss.** A host that stops answering is `lost`. The next operation provisions a new one
  and rebuilds it by sending the same spec with `existing_branch: "open"` (under the default
  `refuse`, a branch the remote already has fails the placement). The tree opens at the head
  of the workspace's branch on the remote, and `workspace` reports `restored` with
  `not_restored`: the paths a save left out, ignored files, snapshots, running processes
  and their output, and the answered call ids (a call repeated to the new host is done
  again). The agent is told that list. Arbor may send `open` from the first call, since
  with no such branch yet the tree begins at the ref.
- **Token rotation.** The same spec with a new `token_sha256` replaces the daemon's token.
- **End.** The session's close, archive and purge already call the module; a remote
  workspace is saved at close and its host destroyed, and a sweep destroys hosts whose
  workspace no longer exists.

A session's meter is added only by a committed step, so time has to enter through one. The
module's service loop posts the workspace actor a notice each interval a host is up; the
actor makes a recorded call, and the module reports the interval's cost on it through the
cost reporter the module interface already has. The session's cap then applies to
machine time as it does to model spend, and a pod that reaches its budget has its hosts
stopped. That reporter has no caller among Arbor's modules today, so this path is new in
practice. A budget across a partition's sessions does not exist and is not in this design.

## 8. What stays on the node

- **Approvals.** The engine never holds a call and never reads an approval from the wire.
  Arbor keeps judging a command on the node with the engine's own judge, holds it for a
  person as now, and sends it to a daemon configured to run what it is sent. The node and
  the daemon must run the same engine version for the judgement to mean the same thing; how
  the node learns a host's version, now that there is no registration, is not settled by the
  sources and stays open (§10).
- **The rows.** Workspaces, approvals and waits stay in the node's database, so any node of a
  fleet can answer.
- **Egress.** The daemon runs its own proxy and address guard on its host. The app's
  `coding.network.allow` travels in the spec. The guard refuses private ranges with no
  exemption, so a workspace host cannot reach an internal registry or git server through it;
  where that is wanted it is a setting to add in the Workspace repository, with the owner's
  yes.

## 9. Building on Arbor from outside

The owner also asked how a service is built on Arbor's libraries. The reading found the
seams uneven.

Open today, from another Go module with its own `main` calling `cli.Main` with options: a
resource module added or a standard one replaced (`arbor.WithModule`), an authenticator, a
model provider, a tool source, a pricer, the stores, the placer.

Closed today: an ingress kind (the list is `http` and `a2a`, fixed in the catalog); a script
host module; and, for a module added from outside, any way to act. An outside module gets no
handle to post a message or answer a held call as its own service identity, and no
background service, because the built-in modules receive both from the root after
construction and nothing exported does the same.

So a provisioner or a token source could not be built outside Arbor today even if that were
wanted, which is one reason they are built inside. The seam worth adding, as its own small
design after this one: a module may declare a service the node runs and is handed a host
(post and answer under its service identity) when it is registered; and an ingress kind may
be registered by name with its admission. With those, a protocol at the edge and a module
behind it can live in another repository without a fork.

## 10. Open questions

1. **How a node reaches a daemon that is not on its machine.** The daemon has no TLS.
   Options: TLS on the daemon's listener with the token, or the daemon dialling out through
   the Uplink. Docker on one machine needs neither (the port is published to the host's
   loopback, PR 183). Recommendation: TLS and token for hosts on a private network, since it
   adds no moving part; the Uplink only where a host cannot be reached at all.
2. **One host per workspace or per pod.** A pod with several workspaces could share one host
   and one disk. The daemon serves one workspace today, so the first version is a host per
   workspace; a pod-sized host needs a daemon that serves several.
3. **Who waits when there is no room.** With registered hosts, more pods can be wanted than
   hosts exist. The first version assigns in order of asking; fairness between teams is a
   scheduler and belongs with partition budgets.
4. **Whether AgentCore forwards `/control/*` to the container.** Only `/ping` and the MCP
   POST were observed. If it does not, setup and save (and the status poll) need another
   carrier on the managed runtime. Unmeasured; the Workspace repository's setup decision
   leaves the measurement to someone else.
5. **Whether a capacity provider can be created in the target account.** Listing them is
   permitted; creating one is untested. It decides whether the Instances compute type
   (§4.1) is available to us.
6. **How the node learns a host's engine version** (§8), and so refuses a mismatch.
7. **How a pull request names the human who asked** (§6): the trailer is not built.

**Settled since the first draft**

- *How the daemon gets the token (the secrets rule).* Settled by the owner on 2026-12-15 and
  built: the caller supplies a short-lived, repository-scoped token with each call, the
  daemon never calls out (§6; Workspace PR 186).
- *Confinement in a container.* Settled by the spike and built as a deployment: unprivileged,
  custom seccomp profile, `systempaths=unconfined`, verified on OrbStack only (§5.5;
  Workspace PR 184). The fallback of a daemon per small VM is not needed for Docker.
- *Readiness.* Polled by Arbor from `GET /control/status`, not a call from the daemon
  (§3, §4; Workspace PR 190).

## 11. Order of work and what was not verified

| Step | Repository | Size | State |
|---|---|---|---|
| 0. Spike: the daemon in Docker, confinement proved | Workspace | S | built, OrbStack only (PR 184) |
| 1. Container listener; setup at first use; save (commit and push) | Workspace | M | built (PRs 183, 187, 188, 190) |
| 2. Credential from the caller | Workspace | S | built (PR 186) |
| 3. Remote workspace in the coding module: states, the client, the open in two steps, the fleet refusal lifted | Arbor | L | not built |
| 4. Provisioner interface and the Docker backend; the setup and status calls | Arbor | M | not built |
| 5. GitHub App tokens in the connections module; `repo.auth` by connection; the credential on each relayed call | Arbor | M | not built |
| 6. Idle stop, save cadence, loss and rebuild, host time on the meter | Arbor | M | not built |
| 7. Registered-hosts backend | Arbor | M | not built |
| 8. A managed-runtime backend (§4.1), after its open questions are answered | Arbor | M | not built |

Steps 0 to 2 touched nothing of Arbor's kernel. Steps 3 to 8 are features, built on `main` under the branching the owner set the same
day (fixes land on the release branch and flow forward; features never flow back).

Read, not run: every statement about the two repositories above, and the Workspace PR
descriptions and documents of 2026-12-16 cited in the revision. Reported, not verified by us:
everything in §4.1. Verified by the Workspace repository, on OrbStack only: the Docker
deployment. Not checked: whether Docker's limits are enough for a Rust build's memory on the owner's
machine, and what a GitHub App's rate limits allow for a team's pushes.
