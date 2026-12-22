# Connections: acting for a person at a downstream service

**Design · built · written by the owner with Claude sessions.**

Written 2026-11-10 with the owner, as the brief for the connections module: the per-person
authorizations an agent needs to reach a downstream service as that person (a Jira token,
a GitHub token), acquired by OAuth at the edge, kept in the secret plane, injected at the
egress, and never seen by a model, a sandbox or a ledger. It builds on
`docs/configuration-model.md` (the scopes, the secret plane and the cipher of C3, the
principal rule of §7) and on `docs/2026-10-04-design-access.md` §5 4c (the delegation seam). The
owner's decisions (2026-11-10): an actor acts for at most one participant, declared, the
app by default; a missing authorization is a held call, never the app's code; the first
live test is Atlassian's remote MCP server through Arbor's MCP tool source. Where this
document and the code disagree, the code wins.

## 0. The shape in one paragraph

A bundle declares the connections it needs by its own names (`uses.connections.jira:
{provider: 'atlassian', scopes}`); the environment holds the provider **recipes** (how to
authorize at Atlassian) and, once a person has authorized, their **tokens**, at the
participant scope of the secret plane; an actor whose **principal** is that person makes
a call that names the connection (`auth: {connection: 'jira'}` on an `arbor:http`
endpoint, or any tool of an MCP server bound to it), and the host injects the token at
the egress. If the person has not authorized yet, the call **holds** for them with the
authorize URL, the callback on the node stores the tokens and answers the hold, and the
call resumes. Nothing in the kernel, the loop or the sandbox knows a token exists.

## 1. Principals (the kernel-neutral additions this module needs first)

From `docs/configuration-model.md` §7. Every actor has a principal: the app, or exactly
one participant, recorded on the actor's row at creation (`domain.Agent.Principal`:
`{kind: app|participant, subject}`), never changed, never inferred.

- A definition declares it: `.principal('app')` (the default) or `.principal('opener')`,
  the participant whose arrival created the actor: the session's creator for a singleton
  root, the person whose instance it is for a root in `participant` mode. An `opener`
  root created by no participant (a schedule's or a service's open) gets the app.
- A child inherits its parent's principal; `ctx.spawn(def, input, { for: 'app' |
  <participant id> })` says otherwise, and `for: <participant>` must name a present member
  of the session (`req.invalid.params` otherwise).
- A principal-bound actor's outbox is addressed to its principal unless an emit or a reply
  says `for: everyone` or names another audience; the manifest flags the declaration
  (`principal: "opener"`), the session read and the console carry the principal on the
  actor, and a step whose call acted for a participant carries `acted_for` on its call
  record (the subject, never a token).
- The host's one check: a participant's connection is used only by a call made by an
  actor whose principal is that participant. There is no `as:` argument anywhere.

## 2. The declaration and its typing

```ts
export default bundle({
  uses: {
    connections: {
      jira:   { provider: 'atlassian', scopes: ['read:jira-work', 'write:jira-work'] },
      github: { provider: 'github',    scopes: ['repo'], as: 'app' },
    },
  },
  http: {
    jira: { base_url: 'https://api.atlassian.com', auth: { connection: 'jira' } },
  },
  ...
});
```

`connections` is `Record<string, ConnectionDecl>`; the keys are the app's names, inferred
as a literal union by `bundle()` so `auth: { connection }`, `ctx.needConnection(name)` and
`ctx.connections.status(name)` accept only declared names. `ConnectionDecl`: `provider`,
a recipe's name (`'atlassian' | 'github' | 'google' | 'microsoft' | (string & {})`, the
shipped recipes autocompleting and a deployment's own admitted); `scopes`, what to ask
for; `as`, who holds it: `'participant'` (the default: the actor's principal), `'app'`
(one authorization for the app, by an admin), `'partition'` (one per tenant, by the
tenant's admin role, `role` naming it). The manifest carries the block
(`Manifest.Connections`), and the requirements check names a declared connection whose
provider the environment has no recipe for (`connections.jira.provider absent`,
blocking) and a scope the recipe does not know (warning). The generated client package
exposes the declared connections and their status route, so a front end can render
"connect Jira" before any call holds.

## 3. Recipes: how a provider authorizes

A recipe is an environment record (`catalog_provider`'s sibling, `connection_recipe`;
put by an admin, read by every node; `arbor admin recipe set|get|list|rm`), of one
of two kinds:

| kind | what the admin records | how the client is known |
|---|---|---|
| `oauth2` | authorize URL, token URL, revoke URL (optional), the client id, the client secret by reference, the scopes it offers, `pkce: true` (default), the token endpoint's auth method | pre-registered at the provider by the admin |
| `mcp` | the MCP server's URL | discovered: the server's protected-resource metadata (RFC 9728) names its authorization server, whose metadata (RFC 8414) names the endpoints; the node registers itself dynamically (RFC 7591) once per recipe and keeps the client id in the record; PKCE and the resource indicator (RFC 8707) always |

Atlassian's remote MCP is an `mcp` recipe; Atlassian's REST API through `arbor:http` is
an `oauth2` recipe. A connection names one recipe, so an app that wants both declares two
connections. Shipped recipes
(`module/connections/recipes`): `github`, `google`, `microsoft`, `atlassian` (oauth2),
each a few constants an admin completes with a client id and secret; an `mcp` recipe
needs only the URL.

## 4. The flow

1. **Start.** `POST /v1/apps/{app}/connections/{name}/authorize` (the participant's own
   route, scope `sessions:write` on the session it names, or an admin's for `as: app`;
   body `{session?, return_to?}`) answers `{url, state}`: the authorize URL with the
   recipe's client id, the scopes, a PKCE challenge, a `state` the module minted and
   stored (app, subject, name, session, expires in ten minutes) and the callback's URL
   (`--public-url` + `/v1/connections/callback`).
2. **Callback.** `GET /v1/connections/callback?code&state` on the node's public URL:
   the module finds the state, exchanges the code (with the verifier) at the token URL,
   stores the tokens in the secret plane at (app, `participant`, subject, name) — or at
   (app, `app`, name) / (app, `partition`, key, name) for the other holders — as one
   record `{access, refresh?, expires_at, scopes, obtained_at}`, deletes the state, and
   answers the held calls waiting on that connection for that subject (§6), then
   redirects to `return_to` or a plain "connected" page.
3. **Refresh.** The module refreshes a token the egress is about to use when it expires
   within a minute, under a lease per record so two nodes do not race; a refresh that
   fails marks the record `expired` and the next use holds again.
4. **Revoke and forget.** `DELETE …/connections/{name}` (the holder's own) revokes at the
   provider when the recipe has a revoke URL and destroys the record; a participant's
   erase destroys all of theirs (the secret plane's key destruction).
5. **Status.** `GET …/connections` (the holder's) lists the declared connections with
   `connected`, `scopes`, `obtained_at`, `expires_at`, `expired`; never a token.

The module's own store (`connections_state` for the ten-minute states, `connections_client`
for an `mcp` recipe's registered client; memory, SQLite, Postgres, the suite) holds no
token: tokens are the secret plane's.

## 5. Using a connection at the egress

Three egress points, one rule: the host adds the credential outside the sandbox and the
ledger, on a call made by an actor whose principal matches the holder, and redacts it
from everything recorded.

- **`arbor:http`**: an endpoint with `auth: {connection: 'jira'}` gets `Authorization:
  Bearer <token>` added by the http module at send time; the recorded exchange carries
  `acted_for` and the connection's name, never the header.
- **The MCP tool source**: a server bound to a connection (`tools` file: `connection:
  jira` on the server entry, or the recipe being `mcp`) gets one MCP session per
  (server, holder) instead of one per server, the bearer on its transport, created on
  first use by an actor of that principal, closed when the session ends or the token is
  revoked; a tool listing is per holder too (servers may differ by user).

A call that names a connection from an actor whose principal is not its holder (a shared
root naming a `participant` connection) is refused before anything leaves,
`auth.forbidden` with the reason "this actor acts for the app, not a participant; send the
work to the participant's actor", and the refusal is the recorded result, so the model
learns it at once.

## 6. The hold: acquiring an authorization

A call that names a connection whose holder has no live token does not fail: the host
holds it (`domain.ToolCall.NeedsClient`-shaped: reason `client`, addressed to the holder,
the participant or the admin role) with `{connection, url}` as the call's message, the
authorize URL already minted (§4 step 1, no extra round trip). The console and the
client show "connect Jira" with the link; the callback answers the hold (§4 step 2) and
the call resumes with the token injected. `ctx.needConnection('jira')` asks ahead of any
call (onboarding), the same hold. For an A2A task the edge translates the hold to the
protocol's `auth-required` with the URL. The hold times out as a client hold does, and a
timed-out call reads "the person did not connect Jira in time".

The model composes none of this: it sees a tool whose result is pending, then a result.

## 7. The app's and the partition's connections

`as: 'app'`: one authorization for the whole app, done by an admin from the console or
`arbor connection authorize <app> <name>` (the same flow, the holder the app), usable by
any actor whatever its principal (it is the app's credential). `as: 'partition'`: one
per tenant, authorized by a member of the role the declaration names, usable by actors of
sessions placed in that partition. Both are what a schedule-woken shared root uses when
no person is involved; a declaration may list several holders in order
(`as: ['participant', 'app']`): the first with a live token is used, so a person's own
token wins when they have one and the app's stands in otherwise, visibly (`acted_for`).

## 8. Left out, by choice

- Opening a pull request or any provider-specific API: the connection gives a credential,
  the app makes the calls.
- Token exchange (RFC 8693) for a federated deployment that already holds a person's
  token at its gateway: the seam is `Identity.Ext` (`docs/2026-10-04-design-access.md` §5 4c), and
  the module admits an exchange recipe later without changing the holder model.
- Anonymous participants: a minted subject can hold a connection for the session's
  life; the record dies with the session (the subject never returns). Allowed, said in
  the docs.
- Shared `connection` across sessions of one person: it is the point (the record is by
  subject, not by session); a developer who wants per-session authorization uses a
  per-session subject, which Arbor does not mint.

## 9. The build

After C3 (the secret plane), four waves, one Opus builder each, reviewed and merged by
the main session.

**N1, principals.** `domain.Agent.Principal`, the definition's `.principal()`, the spawn's
`for`, the manifest flag, the default audience of a bound actor's outbox, `acted_for` on
the call record, the session read and the console handoff; seeds 11 (participants) and
the RPG seats as the tests; nothing else of the kernel.

**N2, recipes, the flow and the store.** The recipe record and its routes and CLI, the
shipped recipes, the module's store and suite, authorize, callback, refresh under a
lease, revoke, status; the declaration in the SDK with its typing, the manifest, the
requirements check; a fake provider in the tests (an OAuth server in-process, PKCE
checked) on both stores.

**N3, the egress and the hold.** The http module's injection and redaction, the MCP
source's per-holder sessions and transports, the `mcp` recipe's discovery and dynamic
registration against a fake MCP authorization server, the hold on first use and
`ctx.needConnection`, the refusal for a wrong principal, the A2A translation, the
`as` holders in order.

**N4, the proof.** The Atlassian live test: an `mcp` recipe for Atlassian's remote MCP
server on a node booted for it, a seed app whose agent lists a person's Jira issues
through the MCP tools after the person connects from the console, two participants in
one session each connecting their own account and each seeing only their own issues, a
schedule-woken turn acting for a person through her worker; recorded in §10 with what
the provider did that the design did not expect. `docs/scripting.md` ("Connections",
"Principals", the disclosure warning in the owner's words), `docs/model.md`, the console
handoff.

## 10. Decisions and commits

### N1, principals (built 2026-11-09, branch `n1`)

What landed, in five commits: the principal on the row (`domain.Agent.Principal`, the
three stores and `coordtest`'s `Principal*` scenarios, archive format 14); the SDK
(`.principal()` on `agent()` and `actor()`, `agents[name].principal`, `ctx.principal`,
`ctx.spawn`'s `for`, the lint's `principal/not-a-root` and `principal/shared-instance`;
quality app 0.3.7); the default audience; `acted_for` on the call record and the reads;
seeds 11, 12 and 13 and these documents. The decisions, where §1 was silent or the code
disagreed:

1. **The type is `domain.ActorPrincipal`, not `domain.Principal`**: `Principal` is a
   grant's already (who a grant applies to, `{kind: subject|audience|role, value}`).
2. **The row keeps the participant's id, not the subject** (§1 wrote `{kind,
   subject}`; the code wins): `ActorPrincipal{Kind: app|participant, Participant: "p2"}`.
   A participant's id is control data, as a speaker's is; its subject is payload
   (`domain.Participant`'s rule: never a label, never a facet), already on the session's
   participant row, and a participant id is never reused, so the subject is read from
   there (`Session.PrincipalSubject`) when a record needs it. `ctx.principal` gives code
   the id (`{kind: 'participant', participant: 'p2'}`), never the subject, as
   `ctx.participants` does. N3's host check reads the subject the same way.
3. **`acted_for` is the subject**, as §1 says: a call record is payload. It rides on a
   tool result's item (`ItemMeta.ActedFor`, every result that ran: journaled, answered
   after a hold, a run program's inner call), on a `ctx.call` record, on an `arbor:http`
   entry or exchange event (`HostCalls.Record` stamps it, so every host module's record
   carries it) and on the `HTTPExchange` artifact. A refused or blocked call acted for no
   one and carries none. The ledger view reads a step's back (`stepJSON.acted_for`,
   `domain.ActedForOf`); nothing was added to `domain.Step`.
4. **`opener` is a singleton's or a `participant`-mode root's only.** A root instanced by
   role, label or key is a row everyone it admits shares; binding it to whoever happened
   to arrive first would make its outbox private to one of many. Publish refuses it
   (`shared_instance`), the lint says so first. On a non-root it is `not_root`: a child's
   principal is its spawn's. Both are build errors, not SDK throws, because the SDK does
   not know the bundle's roots when `.principal()` is called (as `.instance()`).
5. **Who is no opener**: a session a schedule opens (`cmd.scheduled`) or a service opens
   (audience `service`) gives an opener singleton the app; any other creator, the
   anonymous one included, is `p1`. A `participant`-mode instance acts for the
   participant its key names, whoever opened it (an operator opening a player's seat does
   not become its principal).
6. **The default audience is applied by the runtime**, where it stamps a step's sends
   (`stampSends`, beside the speaker), so every entry of a bound actor's own outbox is
   covered whoever staged it (a hook's emit, the loop's reply and interim reply, the
   loop's error and retract notes, the runtime's error). Exempt: `call_waiting` and
   `call_settled` (a hold is addressed by its own `to`; an approval routed to a role must
   reach it) and `outcome` (the session's record). `for: 'everyone'` is a transient
   audience (`domain.ForEveryone`, `@everyone`) a behavior stages and the runtime commits
   as `ForAll`, so no store keeps a new form; a reader that met it would admit it as
   everyone.
7. **Live text follows the replies**: a bound actor's streamed tokens and tool progress
   reach its principal and the privileged alone (`Caller.HearsLive`: the tail's live
   frames, the outbox follow's watched actors). Without it a whispered reply would stream
   to the room token by token.
8. **The model's spawn tool takes no `for`**: a child the model spawns inherits; only
   code chooses another principal.
9. **Copies keep it**: a fork's and an import's rows keep each actor's principal. An
   import has no participants, so a bound actor there speaks to a participant nobody
   is; an operator (a replay's reader) reads everything anyway.
10. **The client (`@arbor/client`) does not read `principal` yet**: its `Actor` keeps its
    fields; adding it is a small follow-up when an app above Arbor needs it.
11. **A relay's audiences are declared, so the principal's default never narrows them**
   (the coordinator's review, 2026-11-09). The default applies to an implicit audience,
   a reply or an emit that names none; a relay's re-emits are never implicit: each kind
   declares its audience (`text: {}` is everyone by declaration, `note: { for: { role }
   }`, `whisper: { for: { participant } }`) and its `audience` hook answers explicitly. A
   relay a bound actor spawns inherits the principal (the row's fact, for any
   credentialed call it makes), and its re-emits keep their declared audience: the host
   stages a relay's emit that names no audience as `for: everyone` (`script/effects.go`
   "emit", the manifest's `Relay`), so the SDK's wire and the relay's tests are
   unchanged. The test: `TestARelayABoundActorSpawnsReEmitsToEveryone`.

What N2 and N3 build on: `domain.Agent.Principal` on every row a turn sees
(`Activation.Agent`), `Session.PrincipalSubject` for the subject the participant scope of
the secret plane is keyed by, `HostCalls.ActedFor()` in a host module, and the rule that
the principal never changes after creation.

### N2, recipes, the flow and the store (built 2026-11-10, branch `n2`)

What landed, in six commits with their tests (and a seventh, the floors' list of what a participant reads gaining `connections.list`): the recipe record (`domain.ConnectionRecipe`,
the catalog's `catalog_connection_recipe` on the three stores with the contract suite and
its faults, `GET|PUT|DELETE /v1/admin/recipes/{name}`, `GET /v1/admin/recipes`, `arbor
admin recipe set|get|list|rm`, the shipped recipes); the declaration (`uses.connections`
in the SDK with its names a literal union, `Manifest.Connections()`, the requirements check,
the capabilities view and `arbor release capabilities`; the quality app 0.3.9); the module
and its store (`connections_state`, `connections_status`, the suite, the root's wiring); the
flow (authorize, the public callback, refresh under a lease, revoke, status; their routes and
`arbor connection list|authorize|revoke`; the in-process fake provider); the proof end to end
on the in-memory stores and on SQLite; these documents. The decisions, where §3 and §4 were
silent or the code disagreed:

1. **The recipe is domain's type** (`domain.ConnectionRecipe`; `catalog.ConnectionRecipe` is
   an alias): the connections module reads it and a module imports `domain` only. Its table is
   `catalog_connection_recipe`, the catalog's prefix on the brief's `connection_recipe`. It has
   a `kind` (`oauth2`, `mcp`), the three URLs, `client_id`, `client_secret`, `scopes`, `pkce`
   (absent is true; an `mcp` recipe always), `token_auth` (`basic`, the default, or `post`),
   `authorize_params` (new: Atlassian's `audience` and `prompt`, Google's `access_type`), `url`
   and `client` (an `mcp` recipe's server and the registration N3 writes), `shipped`, `note`,
   the stamps.
2. **A recipe holds no secret.** `client_secret` is a reference (`secret:<name>`, `${NAME}`)
   or the put is refused (`client_secret` `reference`, the literal never repeated), so the
   routes answer a recipe as stored, the reference included; there is nothing to redact. The
   CLI refuses a literal before sending it. `admin:read` reads, `admin:write` writes.
3. **The shipped recipes are templates loaded at boot** (`module/connections/recipes`:
   `atlassian`, `github`, `google`, `microsoft` as `oauth2`, `atlassian-mcp` as `mcp`), each
   added only where the name has no recipe (`AddConnectionRecipe`, an insert that never
   replaces), marked `shipped`. An `oauth2` template has no client, so its read says
   `complete: false` until an admin completes it (`arbor admin recipe set github --client-id …
   --client-secret secret:…`), which clears `shipped`; a shipped recipe deleted comes back as
   its template at the next boot. GitHub, Microsoft and Atlassian have no RFC 7009 endpoint, so
   their revoke removes the record only; `atlassian-mcp`'s URL
   (`https://mcp.atlassian.com/v1/mcp`) is N4's to confirm.
4. **`Manifest.Connections` is a method**: `uses.connections` is a module's declaration, so
   the wire is `Manifest.Uses["connections"]` and the method decodes it
   (`domain.ParseConnections`); a field beside it would carry the block twice. `ParseManifest`
   checks it (a name `^[a-z][a-z0-9_-]{0,31}$`, a provider of a recipe's shape, scopes,
   holders listed once, `as: partition` with its `role`, that role one of the bundle's, the
   app partitioned) and so does the module's `Declare`, which pins the holders as a list. The
   SDK writes `as` as a list, checks the same and throws first.
5. **The requirements check**: `connections.<name>.provider` `absent` (no recipe) or
   `incomplete` (a template with no client) blocks; `connections.<name>.scopes` `not_offered`
   (a scope the recipe does not list; a recipe listing none offers any) warns. As every
   blocking requirement, it refuses the operator's publish (a revision published strict, a
   draft's publish) and is recorded on a one-shot publish (boot, `arbor run`, a build that
   publishes), which never blocks on a requirement: "refused at publish" is the strict
   publish (the code wins). The module is a capability as any (`arbor:connections`), so
   `capability.arbor:connections: false` refuses it with no line of the module's.
   `AppRequirements.Connections` lists the declarations; the capabilities view and `arbor
   release capabilities` show each with how its recipe stands (`present`, `incomplete`,
   `absent`) and the scopes not offered.
6. **No settings section** (`Settings()` is nil): what a connection needs of the environment
   is its recipe, a record of its own, so the configuration reference has nothing new to show;
   the declared connections are shown by the requirements and the capabilities view.
7. **The names are a literal union** through `bundle()`'s type parameter: `Bundle<C>` carries
   `connections` (the names, sorted) and `ConnectionName<typeof b>` is their union. `auth:
   {connection}`, `ctx.needConnection` and `ctx.connections.status` are N3's, typed against it.
8. **The flow's routes are the edge's**, in the route table, not under the module's mount
   (`/v1/apps/{app}/m/connections/…`): the brief's paths, and a public callback no mount
   carries. `Routes()` is empty. The actions `connections.read` and `connections.write` let a
   role read and change the session's partition's connection beside the declared role.
9. **The holder on the wire is `holder`** (the authorize body's, the listing's and the
   revoke's query parameter), `--as` on the CLI: the edge refuses an `as` query parameter on
   every route (the removed delegation parameter). Absent, it is the declaration's first holder
   (`participant` for the listing).
10. **Who holds it** (`usecase.connectionReads.holder`): a participant's connection is the
    caller's own subject, in a session their participant's (an anonymous caller names its
    session; a caller who is no participant of the named session is refused); the app's needs
    `admin:write` (`admin:read` to read); a partition's is the named session's partition, for a
    member of the declared role, a role granted `connections.write` (`connections.read` to
    read), or an admin. The declaration is the app's latest release's: a connection is the
    app's, not a session's.
11. **The state is kept by its SHA-256** (`connections.StateID`), never itself, and taken
    once: a second callback, an unknown state and one past its ten minutes are
    `not_found.connection_state` (404). Beside the brief's columns it keeps the recipe it
    started through (`provider`), the scopes and the redirect URI. The PKCE verifier (S256) is
    sealed by the node's cipher under the app's scope, the state's id bound in; on a node with
    the identity cipher it is in clear, as every secret there is.
12. **States and verifiers come from `crypto/rand`**, handed in by the root (`Deps.Entropy`),
    never `domain.Random`: they are bearer values.
13. **The token record** is exactly `{access, refresh?, expires_at, scopes, obtained_at}`
    (`connections.Token`, which prints as a placeholder): `expires_at` from `expires_in` on
    the node's clock (absent: none), `scopes` the granted ones (space or comma separated, as
    GitHub writes them) or the asked ones. A callback rotates the holder's record and puts it
    when there is none.
14. **The status keeps the recipe and whether a refresh token is held**, and no `revoked_at`:
    a revoke removes the status (§4 step 4), so the column would only be read on a row the
    revoke deletes.
15. **Refresh** (`Module.Refresh`, what N3 calls before a use) answers the token as it is
    unless it expires within a minute; then one node refreshes under the status row's lease
    (`ClaimRefresh`, released by `FinishRefresh`), and the record is rotated. A node serializes
    its own callers per (holder, connection), since the lease's owner is the node: the two-node
    test found two goroutines of one node both holding it, the second refreshing with a refresh
    token the provider had rotated away and expiring the connection. The winner reads the token
    again before refreshing; the loser answers the current token while it lives, else
    `unavailable.connection_refreshing` (retryable). A provider's refusal (a 4xx) marks the
    connection expired (`not_found.connection`, "authorize it again"); a provider that does not
    answer, or a 5xx, leaves it as it was (`unavailable.connection_provider`, retryable). A
    token with no refresh token is answered while it lives and expires the connection after.
    `Module.Expire` is N3's for a token the downstream refuses.
16. **Revoke** tells the provider when the recipe (or an `mcp` recipe's client) has a revocation
    endpoint (RFC 7009, the refresh token preferred), then removes the record and the status
    whatever it answered; the answer's `at_provider` says whether it was told.
17. **The codes**: `unavailable.connection_provider` (a code of its own the edge maps to 502,
    its category still `unavailable`) carries the provider's words with the code, the verifier,
    the client secret and a refresh token struck from them; `not_found.connection` (not
    authorized, or expired); `not_found.connection_state`; `unavailable.public_url` (a node
    with no `--public-url`, refusing every authorize with the reason);
    `unavailable.connection_recipe` (a template, an unregistered `mcp` recipe, a client secret
    that does not resolve).
18. **The callback answers** `302` to `return_to` (validated at the authorize: an absolute
    http or https URL) or `200` `text/plain` "connected <name>", with `Cache-Control: no-store`
    and `Referrer-Policy: no-referrer`.
19. **The token and revocation calls** go through the node's default transport
    (`arbor.WithConnectionsTransport` in a test), not the egress guard: a recipe's endpoints
    are an admin's record, not an app's code.
20. **A participant's erase** asks the modules after the plane (the new optional
    `module.ParticipantDeleter`, which the connections module implements, removing the
    person's statuses); a partition's erase removes the partition's (`PartitionDeleter`).
21. **The fake provider** (`module/connections/fakeprovider`) landed with the flow, whose
    module tests run against it; it is reached through a `RoundTripper` in process, never a
    socket.
22. **An `mcp` recipe authorizes once its client is registered**: the registered client, PKCE
    and the resource indicator (RFC 8707); until N3 registers it, `unavailable.connection_recipe`.
    An admin's put never writes `client` (kept while the URL is the same, dropped when it moves).
23. **The quality app is 0.3.9** (`sdk/src` changed); the coding toolset's W2 bumps it to 0.3.9
    too, so the merge bumps once more.

What N3 builds on: `App.Connections` (`*connections.Module`); a holder is
`connections.ParticipantHolder(app, subject)` (the subject from `Session.PrincipalSubject`),
`AppHolder(app)` or `PartitionHolder(app, partition)`; `Refresh(ctx, holder, name)` is the live
token or `not_found.connection` (the hold), `Authorize(ctx, AuthorizeCmd{Holder, Name, Decl,
Session})` the URL a hold carries, `Callback`'s `Connected{Holder, Name, Session}` the seam
that answers the hold, `Expire` a refused token, `Status(holder)` the listing; an `mcp`
recipe's registration is written with the catalog's `PutConnectionRecipe` (`client`), which the
admin's put never touches. `For` gives an actor nothing yet.

### N3, the egress and the hold (built 2026-11-10, branch `n3`)

What landed, in six commits with their tests and a seventh, these documents: the credential
seam and the holders in order; `arbor:http`'s injection and redaction; the hold,
`ctx.needConnection`, `ctx.connections.status`, the callback answering the waiting calls and
the A2A translation; the MCP source per holder with the `mcp` recipe's discovery and
registration against an in-process fake (`module/connections/fakemcp`); the coding proxy's
seam (removed 2026-11-14, decision 14); the proof end to end on the in-memory stores and SQLite. The decisions, where §5 and §6
were silent or the code disagreed:

1. **The seam is `domain.Credentials`** (`For`, `Live`, `Expire`, `Status`), the connections
   module's (`Module.Credentials()`, the root's `App.Credentials`). `For` takes the
   declaration beside the name (the egress has the session's bundle; the module would
   otherwise read the latest release's). The caller of record (`domain.CallerOfRecord`) is
   the acting actor's app, session, partition, principal (the row's), subject
   (`Session.PrincipalSubject`) and the tool call; `Holders(decl)` is the order filtered:
   a participant's only for an actor acting for one, a partition's only in a placed
   session, the app's always. `Live` is the walk without minting a hold (a listing, which
   holds nothing).
2. **The refusal is `auth.forbidden.connection_principal`**, under `auth.forbidden`, with
   the brief's words; a partition's connection outside a partition says so.
3. **A connection's hold is a client hold** (the code's three reasons kept), with
   `HeldCall.Connection` and `URL`, `prompt: "connect <name>"`, addressed to the
   participant, the partition's role or the operators. Its answer (a result) runs the tool
   again, with no approval on its handle; a failure fails it with the note; the timeout
   (an hour, a client hold's) reads "timed out: the person did not connect <name> in
   time". `call_waiting` carries `connection` and `url`; the URL is withheld from a reader
   who may not answer (`Caller.OutboxPayload`) and never in the ledger's
   `call_requested` (its state is a bearer for ten minutes).
4. **The hold wins over the handler.** A host call that holds (`HostCalls.Hold`) marks the
   tool call's scope: whatever the handler makes of the rejection (catches it, throws it),
   the call is held.
5. **A receive or a hook has no call to hold**: `ctx.needConnection` and an `arbor:http`
   call there throw `unavailable.connection_needed` with `connection` and `url` beside the
   code (a `ConnectionNeeded`, `isConnectionNeeded`); no wait is kept, and the next message
   after the person connects finds the token. The brief's "the same hold" in a receive is
   not built: a hold is the loop's, on a tool call.
6. **`acted_for` on a credentialed record is whom the token acted for**: the participant's
   subject for theirs, absent for the app's or a partition's, with `connection` and
   `holder` beside it (the http entry and exchange, the `mcp.call` event). A tool
   result's item keeps N1's `acted_for`, the principal's. So `as: ['participant', 'app']`
   picking the app's token shows as `holder: app` with no `acted_for`.
7. **The waits are the module's** (`connections_wait`, memory/SQLite/Postgres with the
   suite): one per tool call that held (session, agent, call), by the hold's holder and
   connection, kept until the hold's timeout and swept. The callback takes every wait on
   the holder's connection, whatever session or state started the flow (a fresh authorize
   from the route answers them too), and answers each with a `call_answer` posted as
   `service:connections` (`connectionsHost`, over the post use case); a call answered or
   timed out meanwhile is dropped. A wait names the hold's first holder only: the app
   authorizing does not answer a person's hold.
8. **The authorize URL a hold carries is the flow's start, ten minutes**; the hold waits an
   hour. A console opening it late calls the authorize route for a fresh one.
9. **The A2A translation is the SDK's task behavior's**, as `input-required` is: a held call
   with a connection aimed at the caller moves the task to `auth-required` (parts: the
   text and the URL; the call's metadata with `connection` and `url`), the answer back to
   `working`; the edge maps the state. A task's actor acts for the app (a keyed instance),
   so its caller-addressed connection is a partition's with the caller's role; the proof
   does that. A call held for the operators keeps the task working (before, a waiting turn
   under `onReply: 'complete'` could complete it).
10. **An `mcp` recipe registers on its first authorize** or by `arbor admin recipe register
    <name> [--client-id]` (`POST /v1/admin/recipes/{name}/register`, `admin:write`): the
    protected-resource metadata at the path-inserted well-known URL, then the root's; the
    authorization server's at RFC 8414's, then OpenID's; the resource and the issuer
    checked; S256 required; a public client (`token_endpoint_auth_method: none`) with the
    node's callback; the result in `recipe.client`. A refusal or no registration endpoint
    answers `unavailable.connection_recipe` with what to do (register by hand, put the id).
    The N2 test that an unregistered recipe's authorize is refused now reads the discovery's
    failure (`unavailable.connection_provider` for a server that does not answer): the
    brief's contract change.
11. **The MCP binding is the root's** (`mcpBinder`, `tools/mcp` `Options.Bind`): the entry's
    `connection`, else the app's declared connection whose recipe is an `mcp` recipe of the
    server's URL; a server naming a connection the app does not declare is not offered. A
    bound server's session is per (server, holder), its bearer read from the seam at each
    use (a refreshed token rides on); it closes when the server refuses the bearer (the
    token expired at the seam and the call held again), when the seam has no token for its
    holder, or after ten minutes unused. It is not tied to an Arbor session: a holder's
    session serves their actors across sessions.
12. **Before anyone listed a bound server**, an actor with no token is offered one tool,
    `<server>.connect`, whose call holds and, answered, lists the holder's tools; after,
    the server's last listing is offered to everyone and a call holds.
13. **An endpoint naming a connection needs no settings credential** (`HTTPRequirement`
    gains `connection`; found by the proof: the session's crash-risk check asked for one).
14. **The coding proxy's seam was removed (2026-11-14).** It was
    `coding.network.connections.<host>: {connection, scheme: http}`: the workspace's proxy
    added the workspace actor's holder's bearer to a plain-HTTP request to the host. The
    owner ruled that a secret is attached to a destination over HTTPS only. The proxy never
    sees inside an HTTPS tunnel, so it could attach only to plain HTTP, and the engine was to
    refuse plain HTTP except to the machine's own loopback; in the proxy, loopback reaches
    only the ports the workspace's own processes bound, so the one use left would have handed
    a holder's bearer to code running inside the sandbox. Nothing shipped set the key; it went
    in one change, with no alias (decided by the coordinator on 2026-11-14, following the
    owner's rule). The coding module no longer takes the seam (`coding.Deps.Credentials` and
    `CallerOf` are gone), and the engine is handed no credential hook: a workspace's requests
    carry no connection's credential. A settings document that still carries the key is
    refused at every write as any unknown member is (`coding`, `format`; a draft's flat key
    `unknown`), with no special handling. The seam's users
    are `arbor:http` (`auth: {connection}`) and the MCP source. The rules for attaching a
    secret over HTTPS are being written as the workspace contract's; a credentialed request
    from a workspace may return over HTTPS, with no date.
15. **Typing**: `ctx.needConnection` and `ctx.connections.status` take `DeclaredConnection`,
    the names an app registers (`interface Register { connections: typeof connections }`),
    any string unregistered; an endpoint's `auth.connection` is typed against the bundle's
    declared names. Quality app 0.3.11.
16. **The connections module is built before the coding module**, so both took the seam
    (the coding module's use removed 2026-11-14, decision 14).

What N4 must know: `docs/2026-11-10-design-connections.md` §9 "N4" and the report
(`n3-report.md`): an `mcp` recipe with Atlassian's URL, the tools file's server by URL,
a seed app of a participant-mode worker selecting the server's tools, the two people's
flow from the hold's link, and what to watch (registration, the resource indicator, the
refresh, the 401).

### N4, the Atlassian live test, prepared (2026-11-10, branch `n4`)

What landed, in five commits, for the main session to run with the owner (the live result
is written here after the run, from the runbook's §8): Atlassian's facts confirmed from its
public documentation and its MCP server's issue tracker, with no request to the server
(`docs/live/connections-atlassian-2026-11-10.md` §1, every fact with its source); seed 23,
`examples/seed/23-connections`, with its e2e; the runbook; `scripts/live/connections-check.sh`;
these documents. The decisions:

1. **The shipped `atlassian-mcp` recipe is `https://mcp.atlassian.com/v2/mcp`**, the endpoint
   Atlassian documents for every client (streamable HTTP); N2's `…/v1/mcp` is reported to
   answer its 401 with no protected-resource metadata, which discovery needs. The fallback
   the runbook names is `https://mcp.atlassian.com/v1/mcp/authv2`, whose metadata Atlassian
   documents at the path-inserted RFC 9728 URL.
2. **Discovery fits Atlassian's documented shape unchanged**: an authorization server with a
   path (`https://auth.atlassian.com/<tenant id>`), its RFC 8414 metadata at the path-inserted
   URL, its registration under the path. `TestRegisterAgainstAnIssuerWithAPath` models it; the
   bare-origin issuer Atlassian shipped until 2026-10 (atlassian-mcp-server#205) is refused
   with both named, and the run stops there if it is back (relaxing RFC 8414 §3.3 is the
   owner's call). Arbor reads no ID token, so #205's remaining ID-token `iss` mismatch does
   not touch it.
3. **Dynamic registration is the only way in**: Atlassian accepts no developer-console client
   for this server (ROVO-870), so `--client-id` is no fallback here; the redirect URI's origin
   is the organization's Rovo MCP domain rules', which allow `http://127.0.0.1` and
   `http://localhost` on any port by default. The run's node is `--public-url
   http://127.0.0.1:8791`; a tunnel (HTTPS, an admin adding its domain, `--auth jwt`) is the
   runbook's answer to a refusal.
4. **The seed declares no scopes.** The MCP server's scopes are per permission group
   (`read:jira:agent-interface`, `search:jira:agent-interface`, …), not the REST API's
   `read:jira-work`; Arbor sends the declaration's scopes on authorize and reads neither the
   metadata's `scopes_supported` nor a 401's `scope`, so the registered client's defaults and
   the consent screen decide. The run records what the consent offered; a declaration of the
   two read scopes is the fix if Jira is missing.
5. **The seed**: a `worker` instanced per participant acting for its opener with
   `.tools('jira.*')`, a `desk` acting for the app that routes a person's message to their
   worker (a send reaches an open instance only, so before that it says to post to `worker`)
   and, on the `checkin` schedule's post (no participant behind it), asks each present
   person's worker over the peer edge; the session partitioned `one` by the token's
   partition claim (an input partition is an operator's to choose), so the schedule reaches
   the running session; the schedule shipped `paused` so seeding calls nothing.
6. **The fake MCP server gains `searchJiraIssuesUsingJql`** (Atlassian's name), answering the
   issues a test gives each person (`SetIssues`), so the seed's e2e runs the seed's own
   sources and settings: two people connecting from their own held links, each search acting
   for its person (the routed and the scheduled turns too), a revoke holding again, no token
   anywhere, on memory and SQLite.
7. **The runbook runs every command from a directory outside any project with
   `ARBOR_DATA_DIR` set**, passing `--server` and `--token` as flags: outside a project the
   session, connections and schedules commands read only the flags, and their default is the
   local port the owner's play node holds.

### N4 (run 2026-11-10, `docs/live/connections-atlassian-2026-11-10.md` §8)

The live test against Atlassian's remote MCP server passed: discovery, dynamic registration
and revocation on the v2 endpoint first time; two people each connecting, each worker acting
for its own person (`acted_for` on every `mcp.call`), a schedule-woken turn acting for both
with no message from them, the hold again after a revoke, and no token anywhere a check
could find. Findings for the backlog: a connection with no declared scopes gets the provider's
whole default set (twenty scopes, write among them): warn at publish and declare the read
scopes in seed 23; the verification script's `Bearer ` marker must exempt `${…}` references;
whether a refresh token was issued is read from the record, not the status, and the refresh
path is unexercised; an operator cannot terminate a session through the API; the old console
read `gateways` on the outbound route (fixed). What was not proven: two Atlassian accounts
seeing only their own issues (one account was used).

### N5, the live test's loose ends (built 2026-11-10, branch `n5`)

What landed, in five commits with their tests and a sixth, these documents: the scopes warning
and seed 23's scopes; the refresh path exercised at the egress, with `refresh` on the status;
the operator's terminate; the verification script's exemption; the client's connections. The
decisions, where the brief was silent or the code disagreed:

1. **A connection with no `scopes` warns, never blocks** (`connections.<name>.scopes` `none`,
   `catalog.ScopesNone`), whatever its recipe: the provider's defaults apply, and at Atlassian
   they were twenty scopes, write among them. `arbor release capabilities` prints "no scopes
   declared (the provider's defaults apply; declare what the app needs)"; the view's JSON
   needed nothing new (`scopes: []`). Seed 23 declares `read:jira:agent-interface` and
   `search:jira:agent-interface`, the MCP server's permission groups for its two tools.
2. **The refresh path, exercised** against the fake provider at the egress (an `arbor:http`
   endpoint through a connection, on memory and SQLite): a two-minute token, a use at thirty
   seconds answered as it is, a use within the minute refreshed (one refresh, `obtained_at`
   moved, the plane's record at version 2, the downstream seeing the new bearer), a refused
   refresh expiring it and the next use holding. The two-node test runs on a two-minute token
   too. **A defect it found**: a node whose lease claim came after another node's finished
   refresh released the lease with the status it had read before claiming, writing the old
   token's `obtained_at` and `expires_at` back over the new ones (the record itself was right).
   The winner of a claim now reads the status again and releases with that one, and a status
   read that fails leaves the lease to run out rather than write a stale status;
   `TestALateClaimKeepsTheOtherNodesStatus` interleaves the two nodes deterministically.
3. **`refresh` on the status** is `ConnectionView.Refresh` (the module's `Refreshable`, kept
   since N2 but never on the wire: the live test read `null`), false when not connected;
   `arbor connection list` prints "refresh token held" or "no refresh token (authorize again
   after it expires)" on a connected line.
4. **The operator's terminate is an admin route**, `POST /v1/admin/sessions/{id}/terminate`
   (`sessions.operator_terminate`, operators, `admin:write`), not the participant's route
   admitting an operator: an operator acts as itself, and as a party it ends a session only
   where the session grants it (`domain.Caller.Reaches`, `docs/2026-10-04-design-access.md` §4 "Deviations
   from §2"), so the participant's `DELETE /v1/apps/{app}/sessions/{id}` keeps refusing it. `POST`, not the
   brief's `DELETE …/terminate`: it is a verb on the session beside `POST …/archive`, and
   `DELETE /v1/admin/sessions/{id}` is already the purge. The use case is
   `TerminateSession.ByOperator` (no grant asked; the edge admitted the operator, as it does an
   archive). CLI: `arbor admin session terminate --session`. `arbor session terminate` stays the
   party's route (the creator's token, as the README uses it): moving it under `arbor session`
   would put ending a session under the agent's allowed `arbor session:*` prefix. The floors
   matrix runs the new route after the participant's terminate and before the archive.
5. **The verification script's exemption**: `Bearer ` counts only with a value after it;
   `Bearer ${NAME}`, `Bearer secret:<name>` and a bare `Bearer ` (an endpoint's auth prefix,
   nothing after it) are exempt. `make gate` has no shell step, so the sample-data test is a Go
   test beside the script (`scripts/live/connections_check_test.go`, package `live_test`) running
   its new `--scan <file>...` mode (each file's markers, nothing else read); `--explain` names
   the exemption.
6. **What an app declares is a participant route of its own**, `GET
   /v1/apps/{app}/connections/declared` (`connections.declared`, anyone with `sessions:read`),
   answering `{app, connections: [{name, provider, as, scopes, role?}]}` from the latest
   release with no holder resolved (`usecase.ReadDeclaredConnections`): the listing's holder
   filter and its granted `scopes` are a different question, and the capabilities view is an
   operator's. The names and providers were already readable through the listing; the scopes
   asked for are in every authorize URL. The floors' list of what a participant reads gains it.
7. **The client** (`@arbor/client`): `arbor.declaredConnections(app)` (the declared route),
   `session.connections()` (the listing with `?session=`, mapped to camelCase:
   `obtainedAt`, `expiresAt`, `refresh`) and `session.connect(name, {returnTo})` → `{url,
   expiresAt}` (the authorize route with the session); a handle from `sessions.get` reads its
   app with `describe` first. The client end to end (`client_connections_e2e_test.go`) lists,
   reads, connects, consents at the fake provider and reads the status connected with
   `refresh: true`. `client/src` changed and `sdk/src` did not, so the quality app stays at
   0.3.11 (its build hash covers the SDK, not the client).
