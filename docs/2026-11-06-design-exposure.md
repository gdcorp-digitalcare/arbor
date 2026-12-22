# Exposure, the session declaration and the ingress's protocol (2026-11-06)

**Design · built 2026-11-07 · written by the owner with Claude sessions.**

The gateway goes away. Its jobs move to the components that already own the
neighbouring job: the gate on who may post to an actor becomes the actor's own inbox
declaration, the rule for opening a session becomes one declaration per app, which
roots the outside may reach becomes an exposure list, and the protocol a session is
reached through becomes the ingress's. The owner settled this with the main session on
2026-11-06, after the inbox control and the relay showed where the seams are; this file
is the design, read against the code as it stands at `3f934b2a`. It is built (§4
"Built", 2026-11-07).

## 1. Why

`docs/2026-10-23-design-ingress.md` §3.1 gave the bundle its gateways: a name, the root it
reaches, the roles it serves, a kind and a path, the events it passes on, where a
session's partition comes from, an outbound target. That is five jobs on one
declaration, and the word suggests a sixth, transit, that nothing does: inside a
session a post names an actor and is judged by the session's grants, which the
gateways were resolved into at the open. The glossary needs two rows for the word (the
declaration, and the per-session stream it feeds), the code reaches for a third word
("surface") in comments, and "ingress" beside "gateway" is two words for a door. The
owner's reading: a gateway is a gatekeeper, a way to open a session, and a place to
collect output, and that is not one thing.

Two features built this week made the seams visible. The inbox control gave the actor a
dynamic gate (`ctx.refuse`, `ctx.accept`) while the static one sat on the gateway. The
relay showed that exposure is already dynamic (a spawned relay is exposed by its parent)
and that a root without a gateway is still reachable, which made "who can reach what"
hard to answer in one sentence.

## 2. The decisions

**D1. The gate is the actor's.** An actor declares the roles whose posts it takes
(`.participants(roles)`, which already exists as "the roles a root admits"). That is the
static gate; `refuse` and `accept` are the dynamic one, on the same box. A grant on the
root for those roles is made at the open from this declaration alone. The role map in
the settings is unchanged: it maps identities (audiences, attributes) to roles, and
says nothing about roots.

**D2. One session declaration per app.** The bundle says, once, how its sessions are
made: the roles and their seats (the `participants` block as it stands: max, principal),
the partition and its mode and where its key comes from (today's `partition: { by, mode }`,
taking `from` from the gateway), and which roots are exposed (D3), each with the platform
signals its clients see. No per-entrance variation: an app
that needs two opening rules is two apps, or one rule with roles. The word is "session"
in the bundle, `bundle({ session: { roles, partition, exposed } })`; "activator"
was considered and set aside because an activation is already a turn's activation of an
actor in the runtime.

**D3. Exposure is the only surface.** The session declaration lists the roots the
outside may reach; a root not listed is internal: nothing that comes through an ingress
posts to it or reads its outbox, whatever role or identity it holds, and the app's own
backend is outside too (a service above the node, reaching it through the API).
"Internal" means internal to Arbor, and Arbor's own machinery is inside: the evals
module opening a trial or feeding a simulated user, and a schedule firing, may address
an internal root (the owner, 2026-11-06: the evals and experiment system is part of
Arbor, so the publishing rules inside may be looser than the ingress's). The other
exception is an operator on a development node testing something. A
spawned child is exposed by its parent's say (`expose` on the spawn, a relay's default),
which is the dynamic half and already exists. The rule for an API caller is then one
sentence: a participant reaches exposed actors whose gate admits their role (to
post to them, to tail them and to read their rows and outbox: one rule, `Caller.ReadFilter` for the
reads), an operator reads everything and may post anywhere on a development node, and nothing
else reaches an internal actor. The session's stream is the outboxes of its exposed
actors, each entry under its audience (everyone, a role, a participant), as the outbox
read already filters. Each exposed entry says which of the model gateway's platform
signals its clients are shown (`events`: fallback notices, retractions, tool progress;
today the gateway's `Events`): they come out of one actor's outbox, so the setting is
per exposed root, not per session. The owner's reading: this is the outbox's settings,
the counterpart of the gate on the inbox, and the place any later setting of what an
exposed actor shows of itself belongs.

**D4. Roots are addressed by name, or by id when instanced.** A post inside a session
names the actor (`/v1/apps/{app}/sessions/{id}/agents/{agent}/messages`, or
`/roots/{name}/messages` for a root by its definition name); a post from outside names
the app, the ingress, the partition key and the root's name. No alias for a root and no
default root: the owner's call, against a proposal to keep a stable name per exposed
root ("we were being too clever"). A client holds a session id and root names, and a
renamed root is a contract change, as it is today for a client tool.

**D5. The ingress carries the protocol.** The ingress is the deployment's edge and
stays what it is (a name, a target revision or label or split, public or private) and
gains a kind: `http` (the default, the API as it stands), later `sms`, `email`, `a2a`.
The kind says how an outside identity and transport become a participant and a post
(and how that protocol addresses roots), and where the outbound push goes: the outbound
module's target moves from the gateway to the ingress, its cursor keyed by session and
ingress. An ingress has one kind, and an app has as many ingresses as it has protocols:
a webhook target and an Agent2Agent entrance are two ingresses, which may point at the
same revision. (The catalog already keeps many ingresses per app, `latest` among them;
the kind is what is new.) The behavior of the session is the same whatever the protocol. Agent2Agent is
then an ingress kind plus a tool source, which settles the question the backlog's A2A
row asked (what a task maps to: a session, opened through an `a2a` ingress).

**D6. What goes away.** `bundle({ gateways })` and `GatewayDecl`; the settings'
`gateway.{name}` entries and `domain.Gateway`; the label `arbor.gateway` on a session
(replaced by `arbor.ingress`, which says what the deployment needs to know); the
`gateways/{gateway}` segment of the open and partition-post routes; `--gateway` on every
CLI leaf; `Ingress.Gateways` (an ingress exposes the app, and the session declaration
says which roots); a schedule's, an eval trial's and the evals host's gateway; the
console's gateway forms and the gateway preselection. The glossary keeps "ingress",
"exposure" and "the session's stream", and loses both rows for "gateway".

## 3. The shapes

The bundle:

```ts
export default bundle({
  app: 'support',
  roots: [desk, lobby, coach],
  session: {
    roles: { customer: { max: 2, principal: true }, employee: { max: 3 } },
    partition: { by: 'account', mode: 'one', from: 'subject' },   // today's { by, mode }, plus from
    exposed: [{ root: desk, events: { retract: true } }, lobby],   // coach is internal
  },
});
const desk = agent('desk', {...}).participants(['customer', 'employee']);   // its gate
```

The settings keep the role map (`role.{name}: [audiences, attributes]`) and lose
`gateway.*`; the ingress gains `kind` and `outbound`:

```yaml
ingress:
  web:   { target: { label: stable }, public: true, kind: http }
  phone: { target: { label: stable }, public: true, kind: sms, outbound: { url: ... } }
```

The routes: `POST /v1/apps/{app}/ingress/{ingress}/sessions` opens a session;
`POST /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages` posts to
a partition's running session or opens one; everything inside a session is as it is.
The CLI follows: `session open --app --ingress`, `session send --partition --root`.

Where each field of today's gateway goes:

| Field of `domain.Gateway` | Goes to |
|---|---|
| `Name` | nowhere; the ingress is named, the root is named |
| `Kind`, `Path` | the ingress |
| `Agent` | the session's `exposed` list |
| `Roles` | the actor's `participants` (its gate) |
| `Grants` | derived from the gate at the open, as today |
| `Events` | each entry of the session's `exposed` list |
| `Partition` (its source) | the session's `partition.from` |
| `Outbound` | the ingress |

## 4. The build, in order

Each step leaves the tree green; the whole is two to three days of agent work under the
no-compatibility rule (`CLAUDE.md`: a stored shape that changes is created fresh).

- **X1 The session declaration and exposure.** `domain.Manifest` gains `Session`
  (roles, partition with `from`, exposed, events) and loses `Gateways`; the SDK's
  `bundle()` takes `session` and refuses `gateways`; the build lints an exposed name
  against the roots and an actor's `participants` against the declared roles; the open
  makes grants from each exposed root's gate; the outside read and the stream cover
  exposed actors only; `IsExposed` covers roots. Every seed, both shipped apps, every
  fixture.
- **X2 The routes and the CLI.** The open and the partition post without the gateway
  segment, the root named; `--gateway` removed; `arbor.ingress` stamped; the console's
  call sites to match (the route table test pins them).
- **X3 The ingress's kind and the outbound target.** `catalog.Ingress` gains `Kind`
  and `Outbound` and loses `Gateways`; the outbound module keys its cursor by ingress;
  `http` is the one kind built; the ingress design's §3.1 amended.
- **X4 Schedules and evals.** A schedule fires at a root (exposed or not: it is
  Arbor's); the evals host opens trials at a root likewise; `docs/2026-10-04-design-resource.md` §6 and §7
  and `docs/2026-10-21-design-eval.md` amended.
- **X5 The documents and the glossary.** `docs/model.md` §2.1, §4 and §5.1,
  `docs/core-model.md`, `docs/scripting.md`, `docs/agent.md`, `docs/2026-10-10-design-application.md`
  §9, the explainer page's client section; the glossary rows.

The private breakout fix (the relay's audience as a list, `docs/tasks.md`) is
independent and may land on either side. Agent2Agent waits for X3.

**Built (2026-11-07).** X1 to X4 landed as four commits: "kernel: a root's Gateway
binding is its stream (BindingTarget.Stream, StreamBacklog), archive format 11", "exposure:
the gateway is gone; sessions open at an exposed root through an ingress", "web: the call
sites the gate forces after the gateway's removal" and "docs: the outbound target on the
ingress, schedules and trials at a root, §3.1 superseded"; X5 is the documents' commits
ending `(exposure docs)`. The route table lost two routes and gained two:
`POST /v1/apps/{app}/ingress/{ingress}/sessions` (the root in the body, default the first
exposed) replaced the open with a `gateways/{gateway}` segment, and `POST
/v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages` replaced the
partition post with one. The node tells its own machinery from an outside service by
`domain.Identity.Internal`, set only by `ServiceIdentity` (the evals host, the node's
in-process publishing) and `ScheduleIdentity`, never from a token; `NodeIdentity`
(`arbor:node`) leaves it unset, so an app's backend and its own code are outside;
`Caller.ReachesInternal(dev)` holds for an Internal service and for an operator on a
`--dev` node, and an operator's answer to a held call is exempt (`MayAnswer`). The
decisions the build took:

- An operator and a service hold `session.grant`; the configuration's grants are gone,
  so a participant holds it, or `session.terminate`, only through its role's `may`.
- An operator answers a held call without a post grant, as `MayAnswer` says.
- Post and tail grants come from the gates; in an app that declares no roles the
  implicit role gets post and tail on every exposed root.
- The partition's source is app-wide, one declaration per app.
- A partition post reaches the running session first: when no revision the ingress
  yields would open at the named root, a running session of the partition still takes
  the post, and its revision answers with `conflict.partition_root` or `auth.forbidden`.
- The converted bundles expose the roots their participants posted to, through their
  gates; a root only a wiretap or a ranger reads is internal.
- Stats no longer group by gateway (`by=gateway` is `req.invalid`, in the console's tool
  and `arbor stats` too); they group by ingress, on the `session.ingress` facet.
- An open naming no root lands on the first exposed root, which is a default root for
  the open (D4 kept none); a partition post always names its root.

Left out: the console's gateway views (`adminTypes.ts`, the topology, the ingress tab, the
picker's sources) still read wire fields that no longer exist, for the console rewrite;
the explainer page's client section (`docs/site`); the `sms`, `email` and `a2a` kinds; an
outbound target for a session opened at an instanced root.

## 5. Left open

- Settled with the owner (2026-11-06): an internal root is unreachable from outside,
  the app's own backend included, Arbor's own machinery (evals, schedules) and an
  operator on a development node excepted; the platform signals setting sits on each
  exposed root (the outbox's settings); an app has one ingress per protocol.
- The `sms` and `email` ingress kinds are named, not designed; `a2a` is designed with
  Agent2Agent.
