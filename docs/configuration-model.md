# The configuration model: scopes, the tag, components, secrets

Written 2026-11-10 with the owner, in two sittings: first to name a distinction the code
already makes in three places and nowhere says in one (§1 to §4), then as the brief for
the design that makes it one thing an implementer can see (§5 to §8). Configuration in
Arbor lives at scopes nested one inside the other: the **environment** (a fleet of nodes
serving many apps), the **app** (one bundle in that environment, configured and pinned
into a revision), and below the app its **partitions** (tenants), its **participants**
(people, by subject) and its **sessions**. Where this document and the code disagree, the
code wins; the sources are `docs/model.md` §5.3, `docs/2026-10-08-design-providers.md` §1,
`docs/2026-10-23-design-overlay.md` §3.1, `docs/2026-10-10-design-application.md` §5, `docs/2026-11-07-design-placement.md`
and the backlog's rows for content encryption and the connections module.

## 1. The scopes

| scope | what lives there | who writes it | when a change takes effect |
|---|---|---|---|
| **Environment** | The records every app may refer to by name and no app may hold: the **model providers** (name, API, endpoint, credential, curated models), the **price sheet**, and the **tunables** (§7). The node's own policy as flags: audiences and scopes, `--http-allow`, `--coding-roots`, the sandbox strategies allowed, `--public-url`, `--env-name`. And, per app, the **environment document** of the app's configuration (§2). | the admin (`admin:write`), the operator at boot | now, for every app and every session that reads the record live (a provider's endpoint, a tunable); a session keeps the *choice* it pinned (which provider, which model) |
| **App** | The app's **configuration**: one document of flat keys, kept as three documents merged in order, the bundle's **defaults** (from `arbor.yaml`), the **environment** document (the admin's values for this app in this environment) and the operator's **overrides** (the draft's publish, `settings override`). A **publish** pins the effective configuration with a release into a **revision**. | the developer (defaults, with the release), the admin (environment), the operator (overrides, the draft) | at the next publish, through the revision new sessions open on; the **live** keys excepted (§2) |
| **Partition** | A tenant inside an app (`docs/2026-11-07-design-placement.md`): the unit of placement, erase and, from §7, of keys. It holds no configuration document today; a schedule may name one, a session is placed in one, an erase takes one whole. | the app's service identity, the operator | — |
| **Participant** | A person inside an app, by subject: what they authorized (a connection's tokens, §7), their grants, their notes in memory. | the person, through the edge | at once |
| **Session** | What the session resolved at its creation and reads for life: the revision's **pinned definition** (the code by digest, every configuration value, every prompt pointer resolved), its **inputs** and **labels**, its participants and their grants, its partition. Plus the few knobs an operator may turn on a running session: its **caps** (`PUT /v1/apps/{app}/sessions/{id}/caps`), its labels, a held call's answer, unpark, terminate. | the opener (inputs, labels), the operator (caps and the lifecycle verbs) | at once, for this session only; nothing else moves under a running session |

**Precedence** is the owner's rule (2026-11-10): **the most specific scope wins.** A
session's caps beat the revision's, an actor's override beats the app's, an operator's
override beats the admin's environment value beats the developer's default. The one
exception is a key a broader scope reserves (a **home**, §2), which nothing narrower may
say at all. Two rules make that exact.

## 2. The two rules inside the app's configuration

**Merge order, specific over general.** The effective configuration is defaults, then the
environment document, then the overrides, merged RFC 7386 (an object key by key, `null`
removing a key, anything else replacing); then, for an actor, `actor.<name>.*` over the
app-wide value; then the session's own knobs.

**Homes: keys a scope reserves.** The settings schema marks keys whose only home is the
environment document (`SchemaField.Home`, `x-arbor-home: environment`): a model role's
whole configuration (`model.<role>.*`, `app.model`, `actor.<name>.model`), an HTTP
endpoint's `url`, `credential` and `headers`, `app.tools` (the mock policy),
`schedule.*`, `capability.*`, and from the coding program `coding.*`. A defaults document
that sets one is refused (`environment_only`), `arbor pull` never pulls one into
`arbor.yaml`, and the draft's review names it. For these keys the environment wins by
construction: nothing narrower may say them. They are the admin's binding of the app to
the environment's records: *this* app's `fast` role runs on *that* provider, *this* app's
workspaces clone *that* repository alias, *this* app
may or may not use `arbor:http`.

**Pinned or live.** A publish pins the whole effective configuration into the revision,
and a session reads its pinned copy for life; a put of any document after that reaches
new sessions only through the next publish. Three families are read live instead,
because changing them must not need a publish and a running session must follow:
`schedule.<name>.*` (pause, resume, a new spec), `app.retention.*` (archive and purge
after), and the coding module's policy (`coding.*`, read at a workspace's open and kept
on its row for the workspace's life). A key is live only when a session following it is
safe and expected; the default is pinned.

## 3. Where new configuration goes

- **A credential, an endpoint, an account**: an environment record, by name, never an
  app's document (§7). Model providers today; connections' provider client credentials
  later (the workspace provider records were retired with the workspace protocol on
  2026-11-12). An app's documents hold names and `secret:`
  references at most, which is what the redaction rule already assumes.
- **An app's choice among the environment's records, and its app-scoped parameters**:
  an environment-home key (`model.<role>.provider`, `coding.repo.<alias>.*`, `capability.<module>`).
- **A developer's default that an operator may tune**: an ordinary key (a lifetime, a
  cap, a prompt pointer, a guardrail), in `arbor.yaml` and the draft.
- **A knob a running session must follow**: a live key, with the reason written beside
  it in the schema; or, when it is one session's, a session verb (`caps`).
- **Fleet-wide behaviour of the runtime itself**: a node flag, or a tunable when
  operators should turn it without a restart.

What is *not* a scope of its own: an app-level record outside the configuration. The
ingress is the one app-level binding beside the revisions, and it earns that by being
routing. A provider's config is the environment's; an app's use of it is a setting.

## 4. The vocabulary, fixed

- **Environment**: the fleet (one or many nodes, one catalog) an app is deployed to; what
  `--env` names in the CLI and `--env-name` carries on every console view. Its records
  are **environment configuration**; its per-app values are the app's **environment
  document**. The two share the word because the same person owns both.
- **Configuration** (of an app): the one effective document of flat keys; **settings**
  is its older name and the API's path, and means the same thing.
- **Revision**: a release plus the effective configuration at a publish; what a session
  opens on. **Overlay**: a patch of keys over a revision, an experiment's candidate.
- **Scope** (of a key): the levels it may be set at (§5), `domain.Scopes`. **Level**: one
  of `env`, `app`, `actor`, `session` (`domain.Level`). **Home**: the one document a key
  may live in, when it has one; since C1 a view of the scopes (`environment` where they
  leave out `app`). **Live key**: a key a session does not pin.
- **Tag**: the `arbor:"..."` struct tag on a configuration field, the one place its
  scopes, live, secret and required are written. **Policy** (of a key): what the tags
  say of it, `domain.KeyPolicy(key)` → `Policy{Scopes, Live, Secret}`. **Resolve**: the
  precedence as code, `domain.Resolve(cfg, actor, session, key)` → the value and the
  level it came from.
- **Session level**: the values a session is given at its open for keys tagged
  `session` (`sessions.open`'s `settings`, `arbor session open --set`), pinned on it
  (`SessionParams.Settings`, `domain.SessionSettings`); `app.caps` is the first.
- **Pin**: what a session resolved at its creation and reads for life.
- **Component**: a gateway or a resource module an app uses, with configuration at
  several scopes (§6). **Record**: an environment's named configuration object (a
  provider, a secret).

## 5. The tag: one declaration of where a key may be set

Today the knowledge is in one place and the enforcement in several: `catalog.SettingsSchema`
is a hand-written tree of about thirty groups with a `Home` per key, held to
`domain.AppSettings` by a reflection test, and the rules that read it (the defaults check,
the draft's review, `arbor pull`, `settings override`, the live reads) each know their
own slice. Nothing says "live" in the schema, nothing says "actor-overridable"; the
`actor.<name>` section is a hand-picked list. The design (the owner, 2026-11-10): a tag on
the struct, one function that answers it, every writer asking that function.

```go
type CodingSettings struct {
    Repos   map[string]CodingRepo `json:"repo"    arbor:"scope=env,live"`
    Sandbox string                `json:"sandbox" arbor:"scope=env,live"`
    Check   map[string]string     `json:"check"   arbor:"scope=env|actor,live"`
}
type ModelConfig struct {
    Provider string `json:"provider" arbor:"scope=env|actor"`
    Model    string `json:"model"    arbor:"scope=env|actor"`
    APIKey   string `json:"api_key"  arbor:"scope=env,secret"`
}
type LifetimeConfig struct {
    MaxTurns int `json:"max_turns" arbor:"scope=app|actor|session"`
}
```

**The grammar.** One tag, `arbor:"..."`, comma-separated facts: `scope=<levels>` with
levels joined by `|` from `env`, `app`, `actor`, `session` (absent: `app`, an ordinary
key the three documents may set); `live` (a session does not pin it); `secret` (redacted
on read, a reference only in a document); `doc=<text>` is allowed for a one-line
description, the long ones staying in the tree. A level names who may set the key and
where: `env` the environment document only (today's `Home`); `app` the defaults and the
overrides too; `actor` an `actor.<name>.<path>` override; `session` a value given at the
session's open (`arbor session open --set <key>=<value>`, `sessions.open`'s `settings`)
or a session verb, pinned for that session, no revision. A sub-struct's tag holds for
everything under it unless a field says otherwise.

**The function.** `domain.KeyPolicy(key string) (Policy, bool)` walks the tagged structs
once (a `sync.Once` over reflection in `domain`, no package variable) and answers for any
flat key, `actor.<name>.<path>` and `*` segments included. `domain.Scopes.Allows(level)`,
`.Live`, `.Secret`. Every writer asks it: `CheckDefaultsDoc` (a level without `app` in
the defaults is `environment_only`), the draft's review, `arbor pull`, `settings override`,
`PutAppSettings` for the environment document, the session's open for `session` keys,
the overlay's admission, and the redaction. The reflection test that holds the tree to
the struct turns into the tree being *generated* from the walk (the structure, types,
scopes, live and secret from the tags; descriptions, examples and enums from a small
side table keyed by path), so a key cannot exist without its policy.

**Resolution**, the precedence of §1 as code: `domain.Resolve(cfg, actor, session, key)`
reads the session's value if the key allows `session` and one was given, else
`actor.<name>.<path>` if it allows `actor`, else the effective document's value, else the
component's default. The loop, the gateway and the modules read configuration through
it rather than reaching into the struct, so an override at a new level needs no new code
path.

## 6. Components: one shape for the LLM, memory, the sandbox, HTTP and the rest

A component is a gateway (the model gateway) or a resource module (memory, artifacts,
`arbor:http`, outbound, schedules, quality, coding; a tool source) an app uses. The model
gateway has the whole shape already, and it is worth seeing because the owner once feared
the LLM was one per app: an agent declares a **role** (`model: 'fast'`); `model.<role>`
in the environment document maps the role to a fleet **provider** and a model; `actor.<name>.model`
overrides one actor; `app.model` is the fallback; the gateway resolves per agent at each
call. A local model for one actor and a remote one for another is one override. No
composite gateway, and none will be built.

Every component has the same five points, and the tag makes them the same code:

1. **Declared in the bundle**: the developer's intent (`uses.<module>`, `model: '<role>'`,
   an `arbor:http` import). Without the declaration the component does nothing for the
   app, whatever the configuration says.
2. **Environment records by name**: credentials and endpoints, the admin's (model
   providers; HTTP endpoints'
   credentials, which move here from the app's document; connections' provider clients).
3. **App binding keys**, `scope=env`: which record this app uses and its app-scoped
   parameters (`model.<role>`, `coding.repo.<alias>`, `capability.<module>`).
4. **Per-actor overrides**, `actor.<name>.<component>.*`, for the keys the component
   tags `actor`.
5. **Pinned or live**, by the tag; **session** values where the component allows them.

**The face.** A resource module declares its configuration as a typed, tagged struct
through a sixth face, `Settings() module.Settings` (`{Section string; Zero any; Docs
map[string]Doc}`): the section's name (`coding`, `http`, `memory`), the zero value of the
struct the catalog composes into `AppSettings` under that section, and the descriptions.
The catalog composes every registered component's section into the one schema, the
reference and the JSON Schema; the kernel's own sections (`app`, `role`, `actor`,
`prompt`, `tool`, `var`, `capability`) stay typed fields of `AppSettings`. A module's
settings arrive in its `Deps` resolved for the app (and the actor, when a call has one)
through `domain.Resolve`, never read from the document by hand. A tool source that ships
with Arbor or is added by a deployment registers the same way, which is how an extension
gets a configuration surface without touching the catalog.

**Capability and enablement** are the same key family: `capability.<component>` says
whether the environment allows it to this app (`false` refuses, `{hosts}` narrows), the
bundle's declaration says the app wants it, and the requirements check says what is
missing between them. Nothing else gates a component.

## 7. Secrets and credentials, by scope

**Today.** A configuration value that is a credential is written by reference, `secret:<ref>`
or `${NAME}`, and resolved by `domain.SecretResolver` at the moment of use. The plane is
the home of a credential (`arbor admin secret set env/<name>`); the node's own process
environment is the last link, `secrets.Env`, the one read of the process environment, and it
is **deny by default**: an app's reference reads a variable only when the operator lists it
(`--env-refs`, env `ARBOR_ENV_REFS`: exact names and `PREFIX_*` patterns; a `--dev` node
lists every name its `.env` files define, including ones the shell already set), and never one the node keeps for itself
(`domain.NodeEnvNames`: `ARBOR_*`, the variable `--master-key-ref` names, `AWS_*`,
`GOOGLE_*`, `GCP_*`, `AZURE_*`). A list that names or covers one is a boot error. One
decision serves both forms (`domain.EnvRefPolicy`): `${NAME}` anywhere in a value, and a
`secret:NAME` no plane record answers. A `secret:NAME` is not refused at write, because a plane record may answer it: `secret:ARBOR_SECRET` saves and fails at use. A publish also refuses a bundle whose own defaults (a model default's `api_key`, `base_url`, `headers`) or endpoint URLs name an unlisted variable. A writer of a configuration (settings, draft,
overrides, an ingress's outbound target, a connection recipe) refuses a `${NAME}` the node
does not list, at the key it was written (`req.invalid`, detail code `env_ref`, naming the
variable and the flag, never a value), and the use refuses it again before the process is
asked; the capability sheet and the requirements read report such a name as missing, as
they do one the process lacks, so they are no oracle of the process's environment. The
node's own reads (`--master-key-ref`, the identity client, `arbor admin secret set
--from-env`) go by a door no setting reaches (`secrets.ResolveRootRef`). A resolver wired
with `arbor.WithSecretResolver` replaces the environment link and is the embedder's: the
node cannot bound what it reads, but never asks it for a reserved name. No app reference names the root key (`domain.NamesRootKey`): the reference `--master-key-ref` gives, or the convention `secret:env/root` when it gives none, compared by identity in any spelling (with or without `secret:` or `${}`, a scope pin, surrounding white space, repeated, leading or trailing slashes, any case). The chain refuses it before the plane, the environment or an embedder's resolver is asked, and every writer refuses it at its key (detail `root_key`, naming the flag, never the reference). With no flag, an app secret named `root` (any pin, any case) and the variable `ROOT` are therefore the root key's, and an `--env-refs` entry that covers `ROOT` (`R*`, `RO*`) is a boot error. A `secret:` reference whose body holds a control character is refused (detail `format`); any other character is the embedder's. Arbor guarantees that no app reference equal to the root key's reaches a resolver; it does not model how a resolver aliases names. **A resolver that can reach the same secret under another name must not be given the root key**: for example a versioned path (a root at `projects/p/secrets/rk/versions/latest` that the resolver also serves as `projects/p/secrets/rk` or `…/versions/3`), or a parent path (a root at `kv/data/root/key` whose parent `kv/data/root` returns it). The recommended forms are `arbor.WithCipher`, or a root key in the node's own process environment, which no app reference can read. A literal written where a secret belongs is kept
but shown back as `[redacted]` and refused in the bundle's defaults; the schema marks
exactly what is redacted (`x-arbor-secret`). A session token (an anonymous open's) and a
held call's completion token are minted by the node and stored hashed. A workspace's
repository credential reaches git down a pipe for one call, when git asks, and never the
git process's environment, the
clone, the sandbox or a recorded call. Telemetry carries no payloads. The P1 rows that
remain: **content encryption** (a codec over the stores for payload columns: messages,
outbox, events, journal, notes, artifacts, session params; control columns, labels and
telemetry stay clear) and the **connections module** (per-person OAuth authorizations
to a downstream service, tokens encrypted at rest, injected at the egress, a missing one
a held call). This section places both in the scopes.

**The rule by scope.**

| scope | what is secret there | where it lives | how it is used |
|---|---|---|---|
| environment | provider credentials, repository tokens, webhook signing keys, the connections' client secrets: **secret records** by name | the environment's **secret store** (below), or an external manager behind the same resolver | resolved at use on the node's side, injected at the egress (a header, an askpass, a signature); never in a document, a ledger row, a sandbox or a model's context |
| app | an app-specific secret an admin stores for that app (its own key to a third party), and the identities the node mints for it (its service token); the configuration holds **names** only | the secret store, keyed (app, name); the directory | the reference is pinned, the value is resolved live, so a rotation needs no publish |
| partition | a tenant's own credentials: a connection the tenant's admin authorized for the whole tenant, a tenant's webhook key | the secret store, keyed (app, partition, name) | the same injection; erased with the partition |
| participant | what one person authorized: a connection's access and refresh tokens, keyed (app, subject, connection) | the secret store, keyed by subject; the connections module is its acquirer (the OAuth flow at the edge) and its refresher | injected at the egress for a call the person's actor makes (`auth: {connection}`), never visible to the model; `ctx.needConnection` holds the call until the person authorizes; erased with the person's data |
| session | none. A session pins references, never values; its own tokens (session, completion) are hashed | — | a session's secrets are its partition's and its participants' |

**One secret store, not several** (the owner, 2026-11-10: one value comes from outside,
the environment's root key, from the process environment on a dev node or a manager such
as AWS Secrets Manager or KMS in a fleet; everything else is a record in the database
under it). The environment gets a plane beside the catalog and the directory,
`secrets.Store` (`secret_record`: scope kind and key, name, ciphertext, version, created
and rotated at; memory, SQLite, Postgres, the contract suite), and the resolver reads it
before the node's environment.

**The resolution chain.** A reference names a secret; resolution looks it up most
specific first against the call's context: participant (this app, this subject), then
partition (this app, this tenant), then app, then environment. So `http.jira.credential:
secret:jira_token` resolves to the app's or the environment's token for a call the app
makes as itself, and to the person's token for a call made on their behalf through a
connection, with the same reference. A reference may name its scope when the chain would
be ambiguous (`secret:env/jira_token`). The call's context is what the node already knows:
the app and partition from the session's row, the subject from the caller or the actor's
`auth: {connection}`.

**Caching and change.** A node resolves at use and keeps a short in-memory cache keyed by
the record's version; a put or a rotation bumps the version, so every node sees it on its
next use, or at once on Postgres through the catalog's notify channel. A rotation keeps
the previous version readable for a grace window, so a request in flight does not fail. A
session pins the *reference*, never the value: a rotated credential reaches running
sessions at once, while an environment-document key that changes which record an app uses
reaches new sessions through the next publish, as any pinned key does, unless it is live. The connections module is a *client*
of that store at the participant and partition scopes, not a store of its own: it
acquires (the authorization code flow), refreshes and names; the store keeps and
encrypts. That is the synergy the owner asked about: the OAuth component is the
participant-scope acquirer of the same secret plane the environment's records live in,
and the egress injection it needs is the same mechanism the coding module's proxy and
`arbor:http` use.

**Keys per scope, for the encryption program.** Envelope encryption, all symmetric (no
key agreement is involved): each scope key is a random AES-256 key stored wrapped, that
is encrypted, by its parent's; the root is the one value from outside. To read a row the
node unwraps down the chain once, caches the leaf key in memory, and decrypts the row with
it (AES-GCM, the row's id as associated data):

```
environment root key   (a KMS key, or --master-key on a single node)
  └─ app key            per app
       ├─ partition key  per (app, partition); the app's default partition is one of them
       ├─ participant key per (app, subject)
       └─ (a session has no key of its own: its rows are under its partition's key)
```

The payload codec picks the key from facts every row already carries since the
placement design (app, partition; the subject on a participant's rows), so the codec's
seam is `(scope, id)` rather than a session id. What this buys: **erase is key
destruction.** Erasing a partition (`…/partitions/{key}/erase`, built) or a person's data
destroys the key and deletes the rows; what the archive or a backup still holds is
unreadable, which is the only honest answer to "it is gone" when blobs and backups exist.
Rotation rewraps the child keys under a new parent without touching rows. A session key
of its own is left out on purpose: a session is purged by its rows, and a key per
session is a cost paid on every step for a guarantee the partition key already gives;
if a case asks for per-session shredding, the hierarchy admits it.

**Pluggable, at two seams** (the owner, 2026-11-10: a deployment may have to use its own
library). `domain.SecretResolver` is the first and exists: where the root, or any named
secret, comes from (`secrets.Env`, the store, an external manager). The second is the
cipher, `domain.Cipher`:

```go
type Cipher interface {
    Encrypt(ctx context.Context, scope ScopeKey, plaintext []byte) (Envelope, error)
    Decrypt(ctx context.Context, scope ScopeKey, e Envelope) ([]byte, error)
}
// ScopeKey is the scope's path, "app/<app>", "app/<app>/partition/<p>", "app/<app>/participant/<subject>".
// Envelope is opaque to Arbor: the ciphertext and whatever the cipher needs to open it (a key id, a version).
```

Arbor ships two: the identity cipher (an unencrypted node) and the envelope cipher of the
hierarchy above (wrapped keys in the secret store, the root from the resolver). A
deployment with a library of its own, whose signature is `encrypt(partition, data) →
envelope` and the reverse, wires it with `arbor.WithCipher` in its own Go main, as a
custom placer is wired; the scope key is its partition. Key rotation and destruction then
belong to the library: `Cipher` may implement `Destroy(ctx, scope)`, and erase calls it
when it is there. The payload codec, the secret store and the archive writer all encrypt
through the one `Cipher`, so a deployment swaps one thing.

**Acquiring a participant's secret: the held call, not the app's code.** A reference that
resolves to nothing at the participant scope is one of two things. If its name is
declared as a connection (`uses.connections.jira: {provider, scopes}`), it is *not yet
authorized*, and the host turns the call that needed it into a held call addressed to
the participant (reason client), carrying the authorize URL: the console and the client
show "connect Jira", the person completes the flow, the callback on the node's public URL
stores the tokens at (app, subject, jira) and answers the hold, and the call resumes with
the credential injected at the egress. The model sees only that it is waiting for the
person; the app's code detects nothing. An actor may ask ahead of time
(`ctx.needConnection('jira')`, at onboarding), and an A2A edge translates the hold to
`auth-required`. A reference declared as no connection and found nowhere in the chain is
a configuration error (`not_found.secret`), never a user flow. A partition-scope
connection (a tenant's) is the same hold addressed to the tenant's admin role. A token the
downstream refuses (a 401 at the egress) marks the connection expired and the next call
holds again; refresh is the module's, silent.

**Principals: an actor acts for at most one participant, and that is a fact of the actor**
(the owner, 2026-11-10, after the question of two participants with two tokens). Every
actor has a **principal**: the app itself, or exactly one participant. A participant's
credential is injected only into a call made by an actor whose principal is that
participant, checked by the host at the egress against the actor's row; there is no
`as:` argument a model, a tool or an actor's code can set, so a batch with two people's
messages cannot leak a credential by construction, and acting for a person needs no
message from them (a schedule wakes the shared root, which sends the work to the
person's actor). The principal is declared, never inferred, and the default is the app:

- A root declares it: `agent('assistant').principal('opener')`, the participant whose
  arrival created this actor, fixed at creation and recorded on the row (a session's
  creator for a singleton root, the customer who opened the support conversation; the
  person whose instance it is for a root in `participant` mode, a player's seat); or
  `.principal('app')`, the default, no participant credentials at all. A root created by
  no participant (a schedule's, a service's open) with `opener` declared has the app as
  its principal, and a participant connection it reaches for holds for the role the
  connection names, or is refused.
- A child inherits its parent's principal unless the spawn says otherwise:
  `ctx.spawn(def, input, { for: 'app' })` drops it, `{ for: <participant> }` binds it to
  another member of the session (a shared root sending work to one person's worker).
- A principal-bound actor's outbox is addressed to its principal by default; speaking to
  the room is an explicit `for: everyone`. The console shows the principal on the actor
  and marks a step that acted for a participant, so the provenance is visible.

**What this does not do, said to the developer in `docs/scripting.md`.** A bound actor
reports to its parent, and a shared parent may repeat what it heard to the room. The
credential is safe; the disclosure is the model's judgement. A multi-participant agent
relies on the model's judgement for what it repeats, which may disclose one participant's
data to another; the structural protections are the principal, the default-private
outbox of a bound actor and the reply-to-the-asker rules, and a developer who needs a
guarantee keeps per-person data in per-person actors and never routes it through a
shared one.

**What a secret never does**: enter a settings document as a value, a ledger row, an
archive, a recorded call's arguments or result, a sandboxed process's environment, a
model's context, a log line or a span. The tag's `secret` fact is what every surface
checks, so a new secret-bearing key cannot forget.

**The node's own secrets (2026-12-17).** The node keeps some secrets for itself in the plane at
the environment scope: the fleet's private keys (`fleet-key.<kid>`, `fleet-key.active`) and the
coding host's key (`coding-host-key`). They are a record kind of their own (`secrets.KindNode`),
read, written, listed and deleted by the plane's node path alone (`NodeValue`, `NodePutIf`,
`NodeList`, `NodeDelete`; a put-if-absent has one winner, and each change is a Watcher notice),
sealed and re-sealed on a key rotation as a secret is. The names are `domain.NodeSecretNames()`,
a prefix or a name with its dotted children, compared without regard to case. No reference
reads one: `domain.CheckSecretRefBody` refuses it (`req.invalid`, detail code `node_owned`) with
or without a scope pin, before the plane or the node's environment is asked, in the chain and in
`secrets.ResolveRef`; a settings document, a draft, an ingress's outbound target and a connection
recipe naming one are refused at the write (`domain.CheckNoNodeSecretRef`, the one function);
and `Plane.Put`, `PutIf` and `Rotate` refuse a secret under a reserved name at any scope
(`Delete` stays, to clear what an older database holds). A new reserved name is added to
`NodeSecretNames` and nowhere else. A header's `{app}` or `{partition}` placeholder never
makes a reference: if the expanded value would start with `secret:` or carry a `${` the
unexpanded one did not (a partition `secret:HOME`, an app named `secret`), the call is
refused (`req.invalid`, the header's key) before anything resolves; the door's refusal of a
reserved name is a second guard, not the only one. A path an external manager reads is
refused when its last segment is a reserved name (`kv/prod/coding-host-key`), an accepted
over-refusal.

## 8. The build

Three waves, small ones, before the coding toolset's W2 adds a dozen keys of its own.

**C1, the tag and the function.** The `arbor` struct tag on every section of
`domain.AppSettings` and its sub-structs with today's facts (homes become `scope=env`,
the three live families `live`, the redacted fields `secret`, the actor section's
members `actor`); `domain.KeyPolicy` and `domain.Resolve`; the schema tree generated
from the walk with a side table for descriptions, examples and enums (the golden files
`settings.schema.json` and `configuration_reference.json` unchanged by construction, or
changed only where a tag corrects an inconsistency, each named); every writer asking the
function; `session` level as `--set` on `session open` and `settings` on
`sessions.open` for the keys tagged with it (caps first). A reflection test that fails a
field with no tag.

**C2, the component face.** `Settings()` on `module.Module`; the coding, HTTP, memory,
artifacts and schedules sections moved into their modules' packages and composed by the
catalog; `actor.<name>.<component>.*` admitted generically for tagged keys; the modules
reading their configuration through `Resolve`; `capability.<component>` as the one
enablement. HTTP endpoints' credentials become environment secret records (C3) with the
endpoint keeping a name.

**C3, the secret plane.** `secrets.Store` with its three implementations and suite, the
resolver chain (store, then environment), the records' routes and CLI (`arbor admin
secret set|list|rotate|rm`, values never read back), the scope keys and the
envelope on the payload codec's seam (the content encryption row's first slice, with the
identity codec kept for an unencrypted node), erase by partition destroying the key.
The connections module then builds on it as its acquirer.

Builders: one Opus agent per wave, C1 and C2 about the size of a console pass, C3 larger;
reviewed and merged by the main session; nothing in a session's wire shape changes but
the additions named.

## 9. Decisions, taken (the owner, 2026-11-10)

1. **The session level**: `--set key=value` at a session's open for any key tagged
   `session`; `app.caps` is the first such key, and `PUT …/caps` becomes that key's live
   write.
2. **The secret plane**: Arbor's own store for every secret but one, the environment's
   root key, which comes from the process environment or an external manager behind the
   resolver; one operational dependency, one uniform interface.
3. **The key hierarchy**: environment root, app, partition and participant keys, no key
   per session.
4. **Credentials everywhere resolve through the scope chain**, HTTP endpoints included:
   an endpoint's credential is a reference, found at the participant, partition, app or
   environment scope by the call's context.

## 10. Decisions and commits (C1, built 2026-11-10)

C1 landed on branch `c1` in four commits, each with its tests first: the tag, the walk,
`KeyPolicy` and `Resolve` (domain); the schema generated from the walk with its side
table; every writer asking the function; the session level. What the build decided
where the brief was silent, and where the code won:

1. **An empty tag is a field with no facts of its own** (`arbor:""`): it inherits the
   field above's scopes, live and secret. A field with no `arbor` tag at all fails the
   walk's test; the walk panics only in a test (`TestTheConfigurationWalks`), never in a
   node, because `SettingsFields` runs it once behind a `sync.Once` in an unexported
   variable (domain declares no exported one).
2. **`required` is a fact of the tag**: the walk outputs it (name, role, a price's four
   buckets, a cap's counter, scope and thresholds, a threshold's at and action, a rule's
   match and action), so the side table holds only words. `doc=<text>` is accepted and
   takes the rest of the tag (a comma inside it is kept); no field uses it yet.
3. **The actor level is the app-wide key's** (`app.lifetime`, `app.guardrails`,
   `app.caps`, `app.model` carry `actor`) **and the actor section's** (each member of
   `ActorTuning` allows `actor`): `Resolve` maps `app.<path>` to `actor.<name>.<path>`.
   A test holds the two to one shape; `actor.<name>.tools` is the one member with no
   app-wide key (`app.tools` is the environment's mock policy, another thing).
   `actor.*.caps` is `app|actor` (a session cap belongs in `app.caps`). `Resolve` answers
   the most specific value; where the code combines levels (an actor's caps after the
   app's, a model config merged layer over layer) it still reads both, so a resolver that
   merges is C2's to decide per component.
4. **`model.<role>` is `env`, not `env|actor`**: an actor overrides its model with
   `actor.<name>.model`, never with a role's path.
5. **`from` of the effective document is `app`**: `Resolve` reads the merged
   configuration, the environment document's values included, so it cannot say which of
   the three documents gave a value; the configuration tree's `origin` still does.
6. **The overrides carry environment keys** (the code won): `HomeEnvironment` already
   meant "the environment document or the overrides", and the draft's publish writes a
   model's keys into the overrides. So the defaults take a key whose scopes allow `app`,
   the environment document and the overrides one that allows `env` or `app`; a key with
   neither (none today) is refused, code `scope`. `PutAppSettings` (and so `settings
   override`, which PUTs the overrides) and the draft's patch ask
   `catalog.CheckSettingsDocScopes`.
7. **`CheckDefaultsDoc` refuses on the same fields as before**: the shortest prefix of a
   key whose scopes leave out `app`, a top-level map's entry for `model.<role>`,
   `schedule.<name>`, `capability.<module>`. An empty object (`"app": {"model": {}}`) now
   passes, since it sets nothing (the hand walk refused it).
8. **`coding.repo.*.auth` is `secret`**: it is reference-only (a literal is refused), so
   the tag marks it, the JSON Schema says `x-arbor-secret`, the tree's type is
   `secret-ref`, and `domain.RedactSettings` and `catalog.RedactSettingsDoc` show a
   literal there as `[redacted]`. This is the one golden difference beyond the new marks
   and five descriptions the side table's test required
   (`*.strategy.max_backoff`, `*.guardrails.rules[].action`,
   `*.guardrails.rules[].to.role|participant|operators`).
9. **The redaction stays a function of the struct, held to the tags**:
   `domain.RedactSettings` keeps its shape (a literal `api_key` cleared, the rest shown
   `[redacted]`, which callers and tests rely on) and a test fills every string of a
   configuration with a literal and asserts it changes exactly the keys `KeyPolicy` marks
   secret. `catalog.RedactSettingsDoc` reads `SchemaField.Secret` from the walk directly.
10. **The JSON Schema writes `x-arbor-scope` and `x-arbor-live` where they change** from
    the field above (as `x-arbor-home` is written only where declared); `SchemaField`
    carries the effective `Scopes`, `Live` and `Secret` on every field, and `Secret` is a
    field now (the method is gone). The settings-schema route's tree gains them too.
11. **The side table groups by section**: `catalog/settings_schema_text.go` keeps the
    words in the helpers that wrote them (one per shared type, by prefix), flattened by
    path; the nesting is for reading only, the walk's structure is the schema's.
    `GuardrailsConfig.LeakedCalls` moved first and `CallAddressee.Role` before
    `Participant`, so the generated order is the tree's and the reference kept its own.
12. **The session level's store for `app.caps` is the session's row**: the open resolves
    `app.caps` through `Resolve` (the open's settings over the configuration's) onto the
    session's and its roots' caps, and pins the open's settings on the params as the
    record of what was given. `PUT /v1/apps/{app}/sessions/{id}/caps` replaces the row, which the
    meter reads in a step's transaction; the params are not rewritten, since a store
    method to rewrite them would be a feature's method on the kernel. The verb refuses
    (`auth.forbidden`) should `app.caps` lose its session tag. A fork onto a revision
    keeps its origin's session level. A session's value is validated as the
    configuration's caps are (`settings.app.caps[i]`).
13. **`CheckSessionSettings` codes**: `scope` (the key's scopes as the detail's value),
    `unknown_key`, `format.json` (a null or a value that is not JSON), all under
    `req.invalid.params` with the field `settings.<key>`.

What C2 must know: `domain.SettingsFields` is the walk to compose a module's section into
(its `Settings()` face adds a struct under a section name; the walk takes any struct);
`SchemaField.Home`, `HomeOf`, `HomeOfScopes` and the reference's `home` are views to
remove; `Resolve` returns raw JSON and does not merge (decision 3); `actor.<name>.<component>.*`
is admitted today only for `ActorTuning`'s members, so the overlay's admission and the
actor-level test are where a generic admission lands.


### C2, the component face (built 2026-11-10)

C2 landed on branch `c2` in five commits, each with its tests first: the face and the
composed walk; the coding section moved into its module; per-actor overrides generically;
`capability.<component>` as the one enablement; HTTP credentials as references. What the
build decided where the brief was silent, and where the code won:

1. **The walk is a value, not a function.** A module's section cannot reach `domain`'s
   free `KeyPolicy` (domain imports nothing of ours and holds no mutable package state),
   so the walk became `*domain.SettingsWalk`: `KernelSettings()` the kernel's, the
   composed one built once by the root (`catalog.ComposeSettings(registry.Settings()...)`,
   `App.Settings`) and handed to every use case, the edge and the CLI that write or
   describe a configuration (a `Settings` field; nil is the kernel's). `KeyPolicy`,
   `FieldAt`, `Fields`, `Resolve`, `ResolveInto` and `CheckSession` (was
   `CheckSessionSettings`) are its methods; `Overlay.Check`, `CheckDefaultsDoc`,
   `CheckSettingsDocScopes`, `DiffConfiguration`, `SettingsSchema`, `SettingsJSONSchema`,
   `RequirementsOf`, `CheckRevision`, `CheckCapabilities` and `ReadCapabilities` take it.
   `arbor pull`, which has no node, composes the shipped modules' sections
   (`arbor.ShippedSettings`).
2. **The face carries a tag beside the brief's three fields.** `module.Settings` is
   `domain.SettingsSection{Section, Tag, Zero, Docs}`: `Tag` is the section's own facts
   (`coding`: `scope=env,live`), so a section's top reads as the kernel field it replaced
   and the golden files did not move. A section's own check is a method on its struct
   (`domain.SettingsChecker`), not a face field. The docs check (every path described, no
   path described that is not there) is `domain.ComposeSettings`', so `moduletest.Run`
   runs it too, and a node whose module fails it does not build.
3. **A section rides the JSON form as a member.** `AppSettings.Sections` (and
   `ActorTuning.Sections`, an actor's overrides) hold a section's JSON by name, written
   after the kernel's members and read back from every member the kernel does not name.
   So a member no module declares is no longer silently ignored: the walk refuses it
   (`unknown_section`). The decoder's `DisallowUnknownFields` no longer reaches inside the
   kernel's structs (a custom `UnmarshalJSON`), so the draft's patch refuses an unknown key
   through `KeyPolicy` (`unknown`, per key) instead of through the decode.
4. **A component's credential is a reference, so its section needs no redaction.** The
   walk refuses a literal in any `secret`-tagged key of a section where a document is
   written (`format.secret_ref`); `RedactSettings` keeps its struct shape for the kernel's.
5. **The coding section moved; the HTTP endpoints and the schedules did not** (the code
   won). `http.*` is joined to the bundle's declarations by session creation
   (`domain.PinHTTP`, `SessionParams.HTTP`) and read by the requirements and the sheet;
   `schedule.*` by `domain.SchedulesOf`, which the listing, the pause, the firing's source
   and the requirements use; none of `domain`, `catalog` or `usecase` may import a module
   or `script/httpmod` (which is a host module with no `Settings` face). They stay kernel
   sections, typed in `domain`, tagged and described as before. The coding requirement
   reads the section's keys by name (`coding.repo.<alias>.url`, `coding.workspace.local`,
   `coding.sandbox`).
6. **`app.artifacts` stays the app object's key**: a section's name is its existing
   prefix and paths do not change, and the session pins the limits
   (`SessionParams.Artifacts`). The memory module has no configuration: its face is nil.
7. **The actor level of a section** is the section's actor-tagged keys copied under the
   actor section (`actor.*.<section>.<path>`, scopes less `session`); a container of them
   allows `actor` too, so `actor.<name>.coding` may be written as one object. `Resolve`
   maps a key to its actor override by `domain.ActorKey` (`app.<path>` loses its `app.`, a
   component's key keeps it whole). The kernel's actor section (`ActorTuning`) stays the
   typed list of the kernel's members; what C1 left of a hand-kept list was already gone.
8. **`coding.check` resolves for the agent that spawned the workspace** (its parent's
   definition name), not the workspace actor's own (the SDK's `workspace`, the same for
   every one). The model's config was already the tagged example of an actor key
   (`app.model` `env|actor`, `actor.<name>.model`); its layering (base, settings, the
   bundle's defaults, the actor's) stays the gateway's own merge, as C1's decision 3
   allowed, rather than `Resolve`'s most-specific-wins.
9. **`{hosts}` narrows any component with a URL**, named by a new tag fact, `host`
   (`http.*.url`, `coding.repo.*.url`); a reference, or a URL with no host (a path on the
   node, an scp-like git address), is refused under a list. `hosts_http_only` became
   `hosts_unsupported` and moved from the kernel's shape check to the walk's. The
   capability's key keeps its import specifier (`capability.arbor:coding`): the brief's
   `capability.<component>` names the family, and the wire path of `capability.arbor:http`
   does not change. Nothing else gates a component that I found.
10. **The SDK types every shipped module's `uses`**: `memory`, `artifacts`, `coding`
    (`CodingDecl`, `{}`), `console` (`ConsoleDecl`, `{}`); `outbound`, `schedules` and
    `quality` are `never`, since a bundle may not declare them, so the build's type check
    refuses one before the module's `Declare` would.
11. **HTTP credentials and header values are references only** (`format.secret_ref`),
    resolved against the node's environment until C3's records; a header that is not a
    credential (`X-Tenant`) is a reference too, as the brief asked of every header value.
12. **`SchemaField.Home` stays**, a view of the scopes, since the console reads it; the
    console handoff says to read `scopes`.

What C3 must know: the secret rule is a tag (`secret`) the walk enforces at the put for a
component's section and `httpSettingsDetails` for the kernel's endpoints; every credential
in a document is now a reference, so C3's resolver chain is the one place a value appears.
What the coding toolset's W2 must know: add a key to `module/coding.Config` with its tag
and a `Docs` entry (`configDocs`) and nothing else; tag `actor` on a key an agent may
override (it then appears as `actor.*.coding.<key>`), `host` on a URL a capability's
`{hosts}` should narrow, `secret` on a credential (a reference only); read it through
`ConfigOf(cfg, owner)`, which the workspace already does at its open.

### C3, the secret plane, the cipher, the keys (built 2026-11-10)

C3 landed on branch `c3` in five commits, each with its tests first: the cipher
(`domain.Cipher`, the identity cipher, `arbor.WithCipher`); the secret plane (the store,
the plane, the chain, the cache, the routes and the CLI); the envelope cipher and the
keys per scope, with erase by key destruction; the first callers of the chain; these
documents. What the build decided where the brief was silent, and where the code won:

1. **The cipher takes the row's id** (`Encrypt(ctx, scope, id, plaintext)`, `Decrypt(ctx,
   scope, id, envelope)`), beside the brief's two arguments: §7 binds "the row's id as
   associated data" and names the codec's seam `(scope, id)`, which the brief's signature
   cannot carry. A library whose signature is `encrypt(partition, data)` ignores it.
   `domain.Envelope` is `{key_id, version, data}`.
2. **One table holds secrets and keys** (`secret_record`, a `kind` of `secret` or `key`),
   keyed (scope, kind, name), with the scope's kind and key and the app on every row for
   the placement's sake. A write is a compare-and-set on the version (`Write(r, prev)`,
   `conflict.secret_version`), so two nodes making a scope's first key make one.
3. **A put replaces, a rotation keeps the previous value** for `--secret-grace`: the
   record carries the previous envelope and its end; `Plane.Open(scope, name, version)`
   reads either while it lasts. Nothing in C3 reads a previous version yet (the chain
   serves the current); it is there for a verifier that must accept both (a webhook's
   signature) and for N2's refresh.
4. **The chain's order and pins.** A bare `secret:<name>` walks participant, partition,
   app, environment for the scopes the context names, then the fallback (the node's
   environment, or `WithSecretResolver`'s resolver, which is now the chain's last link,
   not a replacement of it). `secret:env|app|partition|participant/<name>` pins one
   scope of the context, never falls back, and is `not_found.secret` when the context
   lacks the scope. A body that is no record name (a slash path such as `kv/data/x`) goes
   to the fallback alone, so an external manager's paths still work. A store that is down
   is an error, never the fallback in its place. A record name is
   `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`, an environment variable's shape, so a record
   shadows the variable a reference named before.
5. **The cache** is per node, keyed by (scope, name) with the record's version, 30 seconds
   (`Config.SecretCacheTTL`; no flag), absent records cached too; this node's writes drop
   their entries, and on Postgres the plane's own notify channel (`arbor_secret`; the
   catalog has none, the code won) drops another node's at once (`Chain.Watch`, a node
   service that starts again after a lost connection, flushing the cache).
6. **The envelope cipher's rotation keeps the earlier versions** (a KMS's rotation): a new
   seal takes the newest key, the children's keys are rewrapped under it and the plane's
   records at the scope are resealed (each record's version moves by one), and every
   earlier version stays to open what it sealed, so a node whose cache still names the
   old key, or a row of the content program's, never loses a value. Retiring a version is
   left to the content encryption program, which will know its rows. Key records are
   named `v<n>`; a key id is `<scope>#v<n>`.
7. **Keys come from `crypto/rand`** (`EnvelopeCipher.Entropy`, a test's seam):
   `domain.Random` is a fast generator, not key material. `internal/boundaries` now lists
   the packages that import `crypto/rand` (`TestCryptoRandWhereListed`: domain, the root,
   secrets).
8. **The root key** is `--master-key-ref` (`ARBOR_MASTER_KEY_REF`), resolved by the
   fallback resolver only, never by the plane (which it encrypts); empty, the convention
   `secret:env/root` is tried through the same resolver (the node's environment cannot
   have a variable of that name, so in practice it is an external manager's). A ref given
   and not resolving, or a value not 32 bytes of base64, refuses the boot without the
   value in the error. With no root the identity cipher runs and the node logs `secrets
   are stored in clear` at boot (`warning=secrets_in_clear`); it is a log line, not a
   node warning on the reflection, since every development node would carry it. The
   envelope cipher refuses a value the identity cipher stored: a node that turns
   encryption on puts its secrets again (no backwards compatibility).
9. **Erase.** `ErasePartition` erases the partition's scope last, after the sessions and
   the modules (`ScopeEraser`, the plane: the cipher's `Destroy` when it has one, then
   every record at the scope), and its answer gains `secrets: {scope, secrets,
   key_destroyed}`. A participant's erase is new: `DELETE
   /v1/admin/apps/{app}/participants/{subject}/data` (`usecase.EraseParticipant`,
   `admin:write`, refused to a token bound to a partition), which erases their scope of
   the plane only: their sessions are purged by their rows and the memory module has no
   erase by person yet. No CLI verb for it.
10. **The routes** take the scope and the name as one tail (`/v1/admin/secrets/{path...}`,
    the name its last segment, so a subject with a slash works); a POST is a rotation only
    when the path ends in `/rotate`. All five are `admin:write`, a listing included, as
    the brief said. `arbor admin secret set|rotate` read the value from stdin (one
    trailing newline dropped), `--from-file` or `--from-env`, never an argument.
11. **The first callers.** The model gateway: `model.Request.Credentials` (the session's
    app and partition, set by the loop on every model call), `gateway.ScopedProviders`,
    and `providers.Registry.ForIn` resolving the candidate's references at every call
    (the chain caches), one client per endpoint as resolved (the cache key the
    endpoint's and a SHA-256 of what it resolved to, so a rotation reaches the next call
    and one app's key never serves another's). `arbor:http`'s `Secrets` and the coding
    module's take the session's app and partition. No participant (`Subject`) is passed
    yet: that is N2's, with the principal. The outbound module's targets, a text call
    (`loop.Engine.Text`) and the provider listing resolve at the environment's scope. The
    sheet's probe (`usecase.EnvProbe`) gained the app, so an app's record is not reported
    missing (a partition's still is).

What N2 must know: a holder's token record is a secret record, written through
`secrets.Plane` (`Put` for the first authorization, `Rotate` for a refresh, so a call in
flight keeps the old token for the grace) at `domain.ParticipantScope(app, subject)`,
`domain.PartitionScope(app, key)` or `domain.AppScope(app)`, its name the connection's
(`jira`), its value the JSON `{access, refresh?, expires_at, scopes, obtained_at}` (64 KiB
at most); read it with `Plane.Value` (the module's own read, never an edge's) or through
the chain with `domain.SecretContext{App, Partition, Subject}` where `Subject` is the
actor's principal's subject; a participant's erase already destroys their scope. The
routes never answer a value, so `GET …/connections` reads `Plane.Get` for `obtained_at`
and keeps `expires_at` and `scopes` where it can list them without the token (a record
of its own beside the token, or the module's store).

## 11. Credential sources (2026-12-20)

A model gateway that wants a bearer token minted dynamically (it expires) is reached through a
**credential source**. Sources are the **node operator's**, in a file the node is started with,
never a setting: an app's configuration (or a draft a coding agent writes) must not choose where
the node's own identity is sent or what the node runs. The design is
`docs/2026-12-20-design-credential-sources.md`.

- **The file**: `--credential-sources <path>` (env `ARBOR_CREDENTIAL_SOURCES`), YAML or JSON,
  `{sources: {<name>: {...}}}`. Each source: `kind` (`exec`, `client_credentials` or `aws_web_identity`), `hosts`
  (required: `host` or `host:port`, default port 443; the only places the token is sent),
  `apps` (required, non-empty: the apps that may name it; `*` is not allowed), `per_app`; for
  `exec`, `command` (an argv: an absolute path, then its arguments), `env` (names of the node's
  variables the command receives, each one `--env-refs` lists), `timeout` (default 10s, at most
  60s) and `max_output` (default 16 KiB, at most 64 KiB); for `client_credentials`, `audience`
  and `scope`; for `aws_web_identity`, `audiences` (1 to 10), `signing_algorithm` (`ES384`, the default, or `RS256`), `duration` (60s to 1h, default 15m) and `region`. The file is configuration, not a secret store: no token or password belongs in
  it, and none is kept anywhere: the token lives in the node's memory only, in no setting, log
  line, span or recorded call. It is read at boot (a bad file refuses the boot) and again on
  SIGHUP; a bad file on a reload keeps the previous sources and logs which keys were wrong.
- **The reference**: an app's model header (`model.<role>.headers.<h>`, `app.model`, an actor's
  model) may hold `${credential:<name>}`, inside any text (`Bearer ${credential:gw}`); it is
  refused at any other key. A header naming a source the file does not define, or whose `apps`
  leave out the app, is refused where the settings are written and again at use. A provider
  record's header and `--model-header` take none. The token is filled in on each request, never
  when the client is built, so a rotating token does not make a new client.
- **Where it goes.** The request must be https (http only to a loopback host), to a host and a
  port the source's `hosts` names; anything else is refused before the token is read
  (`auth.forbidden.credential_host`). A 401 drops the cached token and the request is sent once
  more when it can be replayed.
- **The exec gate.** An `exec` source runs a program, so the file alone does not allow it: the
  node is started with `--credential-exec-dir <dir>` (env `ARBOR_CREDENTIAL_EXEC_DIR`) and the
  command's absolute path, its symlinks resolved, must be inside that directory. Without the
  flag a file naming the kind is refused. The command prints one JSON object,
  `{"token": "...", "expires_at": "RFC 3339"}` (an expiry is required), has no shell, a closed
  stdin and an environment of only the listed names.
- **The AWS kind.** An `aws_web_identity` source asks AWS STS for a JWT for the node's own AWS
  identity (`sts:GetWebIdentityToken`, signed with the node's default AWS credential chain, to a
  Regional endpoint; the global one does not issue them), and the gateway receives it as the
  bearer token. The account needs outbound identity federation enabled
  (`aws iam enable-outbound-web-identity-federation`, which answers the account's issuer URL),
  the node's role needs `sts:GetWebIdentityToken` (conditions `sts:IdentityTokenAudience`,
  `sts:SigningAlgorithm`, `sts:DurationSeconds`), and the gateway must be configured to trust
  that issuer and audience: its validation is the gateway's own configuration. The AWS
  configuration is read when the first token is asked for, so a node without AWS credentials
  boots and the source fails then (`unavailable.credential_source`); a refusal by AWS is
  `auth.credential_refused`.
- **Per node.** Each node mints its own token; none is shared through the secret plane.
