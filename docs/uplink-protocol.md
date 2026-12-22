# The Uplink protocol, `uplink/1`

Written 2026-11-11 from the owner's decisions of that day (`docs/tasks.md` "Loa Edge
Services (2026-11-11)"). This is the contract between an Arbor node and an **edge**: a
service on the public internet that gives a node with no inbound port a public origin.
The node dials the edge over a WebSocket and keeps that connection open; the edge
accepts HTTP requests from callers at the app's public host and sends each one down a
socket to the node, which answers it through its own route table and sends the response
back up. Arbor owns the contract. The edge Arbor names is Loa Edge Services on
Cloudflare (a Worker and a Durable Object holding hibernating WebSockets), which
implements it; Arbor ships a reference edge in Go and a conformance suite that both must
pass (§12). An edge that fails the suite is not this protocol. Where this document and
the code disagree, the code wins.

The second half of the document (§13) is the brief for Arbor's side: the client, the
settings, what changes where. Nothing in it is built yet. The owner decided this
draft's open questions on 2026-11-11, later the same day; each decision is folded in
where it belongs.

**Nothing in Arbor requires Loa Edge Services.** Each of its products is one
implementation of something Arbor abstracts, switched on by configuration, and a node
without it works:

| Edge product | What Arbor abstracts | Switched on by | Without it |
|---|---|---|---|
| Identity | an authenticator (`docs/2026-11-11-design-identity.md` §2): the generic OIDC implementation configured for the tenant's issuer | `--identity-issuer <file>` | the local provider (managed identities, the node's tokens, the local profile) or another issuer in the same file |
| Inference | a model provider (`domain.ModelConfig`; its `api_key` a secret reference) | the provider's base URL and an edge service key (`identity-protocol.md` §3a) as its key | any other provider |
| Sandboxes | a remote workspace: none today (the HTTP workspace protocol and its providers were retired 2026-11-12; the first remote workspace will be a Workspace daemon of `loaapp/workspace` over `workspace/1`) | not yet | the node's own workspaces |
| The blob store (`blobs/1`) | a landing place for uploads (the backlog's "Large content by reference"; §9) | the node behind an Uplink | the node's own address, or its object store by a signed URL |
| The Uplink | a reach on an ingress (§6): an ingress may be reached through a tunnel as well as directly | an ingress marked for it, and `--uplink-domain` | direct reach: the node's own address, `--public-url` |

A feature that works only with the edge means the abstraction is wrong, and is fixed
there, not special-cased. The edge's Email product has no row: inbound mail would be a
request to a route of the node's, which is not designed yet (§14).

**This document depends on a session's routes moving under its app**
(`/v1/apps/{app}/sessions/{id}/…`, a backlog row in `docs/tasks.md`, to be built before
the Uplink client; the operator's listing across apps, `GET /v1/sessions`, stays where
it is). Every path below is written in that form. With it, every route a tunnel exposes
names the tunnel's app in its path, but for `GET /v1/me` and `GET /v1/capabilities`.

The edge's facts live in Loa Edge Services' own documents, which this one depends on by
name and does not restate: `uplink-edge.md` (the address form, the dial's
authentication, the headers the edge adds, the numbers in `welcome`, what Cloudflare
imposes), `identity-protocol.md` (`identity/1`: the dial token's claims and audiences),
`oauth-callback.md` (`callback/1`: the tenant's callback URL and the `state`
convention) and `blobs-protocol.md` (`blobs/1`: the claim check). Its review of this
protocol is `uplink-review.md` (2026-11-11), whose requested changes are taken as facts of the platform (§1.1, §2.5, §3.1, §6.2).

## 1. What it carries, and how it grows

The Uplink is a reverse HTTP tunnel. It carries HTTP requests and their responses,
streamed both ways, and understands no protocol above HTTP. Agent2Agent, MCP (when the
node serves it), an OAuth provider's redirect, inbound mail delivered by the edge as a
request, and later an operator's command are all requests that ride it, each served by
a route the node already has. The edge never parses a body, never knows what a route
means, and keeps nothing between frames beyond a small attachment per socket (§2.6).

The protocol is a closed set of ten frames: `hello`, `welcome`, `open`, `head`, `data`,
`end`, `reset`, `ping`, `pong`, `goaway`. A frame is added only where HTTP itself cannot
express the need, and then as a new protocol version (`uplink/2`), never as an optional
frame of this one. A side that receives a frame outside the ten, or a `reset` code
outside the list of §5, has met a violation (§5.2). Everything else an application
needs is said in HTTP: a status, a header, a body, a route of the node's.

There is no flow control in version 1. In its place: `welcome` declares the bounds
(§2.3), a body is chunked into `data` frames no larger than the declared frame, a side
that would have to buffer past a declared bound for a slow reader resets that one
stream with a retryable code (§8), and large content never rides the tunnel (§9).

### 1.1 What the edge never changes

Three rules of `uplink/1` bind every edge and every node, and keep doors open that
nothing in version 1 uses yet:

- **The edge does not rewrite the path** beyond the platform's resolution of `.` and
  `..` segments (§3.1): it adds no prefix, strips none, and changes no
  percent-encoding; the query passes as received.
- **The edge does not transform a request or response body.** A body's bytes reach the
  other side as they were sent, in the frames' order; the edge chunks and buffers but
  never decodes, re-encodes, compresses, rewrites or truncates one (a stream it cannot
  carry whole is reset, §3.3, §8). A content coding the edge's platform applies on its
  own connection to the caller is not a change to the representation the node sent.
- **The node takes its authority from configuration, never from the `Host` header.**
  Its public origin for an app is `origin(app)` (§13.4), built from the node's flags
  and the app's ingresses; `host`, `x-forwarded-host` and `x-forwarded-proto` through a
  tunnel are what the edge says the caller used, for logs, never the base of a URL the
  node mints or a check it makes.

So a request-signing scheme that signs the method, the path and the body (a proof of
possession bound to a token, such as RFC 9449's DPoP or an HTTP message signature)
verifies through a tunnel as it does directly, against the node's configured origin.

## 2. The connection

### 2.1 The dial

The node opens a WebSocket to `wss://<app's public host>/.well-known/loa-uplink`, the
address form of `uplink-edge.md` §1 (the public host is one label,
`<app>--<tenant>.<tunnel domain>`, on a domain kept apart from the issuer's). The
`<tenant>` part is the tenant's slug, not its id (the owner's decision; `uplink-edge.md`
§1): the id names the issuer and is the `tid` claim, and a UUID would leave too little
of a label's 63 bytes for the app. The node takes the slug as configuration
(`--uplink-tenant`, §13.2). That one path is the edge's: it is never forwarded to a
node. The request carries:

- `Authorization: Bearer <token>`, the dial's only credential: an access token from
  the tenant's issuer (`identity-protocol.md` §3, §5): audience `edge:uplink`, the
  claim `app` naming the app, the scope `edge.uplink:connect`. The edge checks the
  token (signature, `iss`, `tid`, `aud`, `exp`) and that the host names the token's
  tenant and its `app` (by the token's `tenant_slug` and `app` claims, `uplink-edge.md`
  §2; the node never reads `tenant_slug`), before it upgrades. A missing or invalid
  token is `401`, a token for another tenant or app `403`, both as plain HTTP answers
  to the upgrade request, so a bad dial is refused before a socket exists.
- `Sec-WebSocket-Protocol: uplink.1`. The edge answers with the same value or refuses
  the upgrade with `426`. This is the version check before any frame; `hello` repeats
  it.

The protocol has two names for one version, and they differ on purpose. **`uplink.1`
is the WebSocket subprotocol**: a subprotocol must be an HTTP token (RFC 6455 §4.1,
RFC 9110 §5.6.2), and `/` is not a token character, so strict clients refuse to send
`uplink/1` at all (the edge's probe's WebSocket library threw before dialling, and a
browser would too; Go's libraries are lenient, which is why Arbor's own tests would not
have shown it, `uplink-review.md`, "Results"). **`uplink/1` is the protocol's version
string**, carried in `hello` and `welcome` as `v` and used in this document's prose,
where no token rule applies. The reference edge accepts only `uplink.1` at the upgrade;
Loa's edge accepts both spellings for now and echoes whichever was offered, and Arbor's
client sends only `uplink.1`.

The token is checked at the dial only (§2.5 for how long a socket may then live). The
edge never holds, mints or forwards the node's tokens, and the node never sends its
token on any other frame: `hello` carries no credential.

A node dials one socket per app it serves through the edge (a tunnel is for one tenant
and one app), and only for an app with at least one ingress marked for the Uplink
(§6.1). Several node processes of one fleet may each dial for the same app; the
edge picks one socket per request (§2.7).

### 2.2 `hello`

The node's first frame, a text frame:

```json
{"t": "hello", "v": "uplink/1", "node": "arbor-7f3a-41822", "app": "support",
 "fleet": "0b9d6c1e-3f2a-4c55-9a77-2f1e5b8d4c10",
 "routes": ["* /v1/apps/support/sessions/", "POST /v1/apps/support/ingress/latest/",
            "GET,POST /v1/apps/support/ingress/agents/roots/",
            "GET,POST,DELETE /v1/apps/support/connections/", "* /v1/apps/support/m/",
            "GET /v1/apps/support/partitions/", "GET /v1/me", "GET /v1/capabilities"]}
```

The frame carries no credential (§2.1).

- `v` must be `uplink/1`. Any other value: the edge closes the socket with `4426`
  (§5.1). There is no negotiation: a node that speaks two versions dials once per
  version it tries.
- `node` is the node's id (`--node-id`, by default `<hostname>-<pid>`, `app.go`
  `BuildWith`), at most 64 bytes of `[A-Za-z0-9._-]`. It names the socket in presence
  (§10.2) and in logs; the edge routes on nothing in it.
- `app` must equal the token's `app` and the host's app, or `4403`.
- `fleet` is the fleet id (§2.8), 1 to 64 bytes of `[A-Za-z0-9._-]`. While any socket of
  the app is connected with one fleet id, a `hello` with another is refused with
  `4409`.
- `routes` is the exposure declaration (§6): at most 32 rules, at most 1,024 bytes as
  compact JSON (the array as `JSON.stringify` writes it, which for the characters a rule
  may hold, §6.2, is Go's encoding without HTML escaping: `uplink.RoutesSize`). A
  declaration past either bound is `4400`.

A hello is checked whole, its version first: a `v` other than `uplink/1` is `4426`
whatever else the frame holds (a hello of another version is that version's to define).
Every other fault of a hello (a field it does not define, a required field absent, a
value of the wrong type, a bound of this section, a rule that does not parse) is `4400`,
not the `4002` of other frames' faults.

A node may send `hello` again on a live socket when what it exposes changes (an ingress
marked for the Uplink or unmarked, or made public or private, §6.3). A repeated `hello` must carry the same `v`, `node`, `app`
and `fleet` (else `4400`); its `routes` replace the socket's from the edge's next `open`
on, and streams already open are not touched. The edge answers every `hello` with a
`welcome`.

Until the node has received the first `welcome`, the edge sends it nothing but
`welcome` or a close, and the node sends nothing but `hello` and `ping`.

### 2.3 `welcome`

The edge's answer to `hello`, a text frame:

```json
{"t": "welcome", "v": "uplink/1", "socket": "ws_3kq9…", "origin": "https://support--acme.example-tunnel.net",
 "limits": {"frame": 1048576, "request_body": 4194304, "response_body": 4194304,
            "streams": 100, "ping_ms": 30000, "idle_ms": 120000, "max_age_ms": 3600000}}
```

- `socket` is the edge's id for this socket (opaque, at most 64 bytes), for logs on both
  sides.
- `origin` is the app's public origin as the edge serves it. The node checks it against
  the origin it derived (§13.4) and logs a mismatch; it does not dial again for one.
- `limits` are the edge's bounds, every one required; the numbers above are the ones
  `uplink-edge.md` §4 proposes from Cloudflare's documentation:

| limit | meaning |
|---|---|
| `frame` | the largest WebSocket message either side may send, in bytes (a `data` frame with its header included). A larger message is a violation, `4413`. Loa's edge declares 1 MiB, well under the 32 MiB a Durable Object can receive in one message (`uplink-review.md` §4): the bound is the edge's choice, not the platform's limit |
| `request_body` | the largest request body the edge sends down one stream. A body past it is refused, the caller answered `413` `req.invalid.too_large`, in one of two ways. An edge that knows the body's length before it opens a stream (a declared `Content-Length`, or an edge that has the whole body first, §3.2) refuses without opening one: the node sees nothing. An edge that learns the length only while it streams sends `open`, at most `request_body` of `data`, then `reset` with `too_large`. Either is conformant; an edge SHOULD refuse without opening when it can, since that costs the node nothing |
| `response_body` | the most response bytes the edge holds for one stream that it has received from the node and not yet written to a slow caller. A response streamed to a caller who keeps up has no total bound; one that would make the edge hold more is reset with `overflow` (§8) |
| `streams` | the most streams open at once on one socket. The edge opens no more: a request it would have to open past it on the app's last free socket is answered `503` `unavailable.uplink` with `retry-after`, as when the app has no socket (§6.4). A node that receives an `open` past it resets that stream with `refused` |
| `ping_ms` | how often the node sends `ping` (§2.4) |
| `idle_ms` | the longest a stream may go with no frame in either direction before the edge resets it with `idle` |
| `max_age_ms` | the age at which the edge sends `goaway` (§2.5) |

A repeated `welcome` (the answer to a repeated `hello`) may carry other limits; they
apply to streams opened after it.

### 2.4 Keepalive: `ping` and `pong`

`ping` and `pong` are fixed text frames, byte for byte:

```
{"t":"ping"}
{"t":"pong"}
```

No stream id, counter or time: a hibernating Durable Object answers a fixed message with
a fixed reply without waking (Cloudflare's WebSocket auto-response). The edge has
measured what the platform allows (`uplink-edge.md` §5): exactly one registered pair of
text messages, each at most 2,048 characters, which these two are. So this is the one
pair, and nothing else the protocol sends can be answered without waking. Only the node
sends `ping`, every `ping_ms`
from the first `welcome`; the edge (or the platform for it) answers `pong`. A node that
has had no `pong` and no other frame for two intervals treats the socket as dropped
(§2.7). The edge never pings: sending would mean waking the object on a timer. A `ping`
from the edge is not a violation; the node answers it with `pong`.

Any other spelling (whitespace, a field added) is not `ping` but an unknown frame.

### 2.5 `goaway`

```json
{"t": "goaway", "reason": "max_age", "grace_ms": 30000}
```

Either side may send it. The sender opens no new stream on this socket (only the edge
opens streams in version 1, §3), and after `grace_ms` resets every stream still open on
it with `going_away` and closes the socket with `1000`. `reason` is one of `max_age`
(the socket reached `max_age_ms`; the bound on how long a token checked at the dial
keeps a socket alive, `uplink-edge.md` §2), `deploy` (the edge is being replaced;
an edge MAY send it, and a node MUST handle it like any other reason),
`draining` (a node shutting down, or an app no longer served through the edge), or
`version` (the edge is moving its sockets to another version). `grace_ms` is 0 to
60,000.

A node that receives `goaway` dials a fresh socket at once, with a fresh token, before
the old one closes: the edge picks the newer socket for new requests (§2.7), the old one
finishes what it has. A node that sends `goaway` (`draining`) finishes its open streams
within the grace it named, and the edge sends that socket no new `open`.

Loa's edge never sends `goaway` with `deploy`, nor the close code `1001`
(`uplink-review.md` §3): a Worker deploy, and the platform's own runtime updates, end
every socket without running the edge's code first. A deploy there is an abrupt close,
which the reconnect rule of §2.7 already covers: the streams on the socket are lost as
by any drop (§3.3) and the node dials again with backoff. Both stay in the contract as
things an edge MAY send and a node MUST handle; the reference edge sends both, and the
conformance suite exercises them (§12).

### 2.6 What the edge keeps

The edge keeps no state between messages beyond an attachment per socket: the `node`,
`app`, `fleet` and `routes` of its last `hello`, and the time it was accepted. The
bounds of §2.2 keep that under 1,400 bytes as JSON, well inside the 16,384 bytes the
edge measured for a hibernating socket's serialized attachment (`uplink-edge.md` §5,
`uplink-review.md` §4), so the declared routes never need the object's storage. The
bounds stay: the attachment is the edge's only memory, and a declaration bounded at
1,024 bytes of coarse rules keeps it there whatever else the edge attaches. One object
holds up to 32,768 sockets, far above one app's fleet. Every frame is self-describing: it says what
it is and, for a stream's frames, which stream (§4). A request for the app is routed by
reading the attachments of the app's sockets; a frame from the node is handled by
reading its own header and the attachment of the socket it arrived on. While a stream is
open the object holding it is awake (an open stream keeps it so, `uplink-edge.md` §5)
and keeps the stream's in-memory state, which ends with the stream.

### 2.7 Choosing a socket, drops and reconnect

For each request the edge picks one live socket of the app whose routes admit it (§6),
preferring a socket that has not been sent `goaway` and, among those, the most recently
accepted; how it spreads load past that is the edge's. No request needs a particular
node (§7 says where this holds and where it does not).

On Loa's edge one object serves one app: every socket and every request in flight of
an app passes through a single Durable Object, which runs one thing at a time
(`uplink-review.md` §3). That is what makes "pick any socket" and the one-fleet rule
(§2.8) simple, and it is a ceiling on an app's request rate through a tunnel, ample for
the traffic this protocol describes. Nothing in `uplink/1` changes for it; an app that
outgrows it is a later design, the edge's.

A socket ends by a close frame, by a `goaway` whose grace ran out, or by dropping: an
edge deploy drops every socket, Cloudflare's runtime updates do too, a network path
fails. All are normal operation. When a socket ends without `goaway`, every stream on it
is lost (§3.3 for what happens to each). The node reconnects with exponential backoff
and full jitter: a first attempt within one second, then a delay drawn uniformly from
zero to `min(60 s, 1 s × 2^attempt)`, reset after a socket has stayed up for a minute.
A refusal that will not change by trying again (`401`, `403`, `426`, `4403`, `4426`)
stops the dial for that app until its ingresses, the node's configuration or its token
change, and the node
reports it (`domain.NodeWarning`); `4409` (another fleet holds the app) is retried at the
slowest backoff, since the other fleet may leave.

### 2.8 The fleet id

A fleet is the set of nodes sharing one coordination store (`docs/model.md` §17). Today
nothing names it: a node's id is `<hostname>-<pid>` unless `--node-id` is given
(`app.go` `BuildWith`), so it changes at every restart, and no store records an identity
of its own database. The fleet id is therefore new: a UUID minted by the first node that
boots against an empty catalog and kept there, read by every other node of the fleet at
boot (a catalog `Config` method that inserts its candidate if absent and returns what is
stored, §13.6). It is the database's identity, so two nodes on one Postgres present the
same id and two databases never do. The edge's rule that one app has one fleet while any
socket is connected keeps two databases from serving one app at once; with no state
beyond the sockets, the edge cannot remember a fleet once every socket of it has
closed, and does not try. The fleet id is the database's, not the fleet's identity at
the issuer: that is one `service:` principal and one key for the fleet
(`docs/2026-11-11-design-identity.md` §9.2), the same for every node and every app's tunnel.

## 3. Streams

A stream is one HTTP exchange: a request from a caller and its response. In version 1
only the edge opens streams (a node that needs to call out does so directly; it is not
the tunnel's business). Several streams share a socket; every stream frame names its
stream; the frames of different streams interleave freely, so one slow stream never
blocks another (§8).

### 3.1 The frames

Control frames are WebSocket text frames, one JSON object each, with `t` the frame's
name. `data` is a WebSocket binary frame. The reasons: a hibernating object parses a
small JSON object with the runtime's own `JSON.parse` at no cost worth counting, and a
fixed-text `ping` is what auto-response needs; body bytes, by contrast, would cost a
base64 pass and a third more bytes in JSON, and a binary frame with a fixed header lets
the edge route a chunk by reading nine bytes and slicing, never touching the payload.

**`open`** (edge → node): a request begins.

```json
{"t": "open", "s": 4213, "method": "POST", "path": "/v1/apps/support/ingress/agents/roots/helpdesk/a2a",
 "query": "", "headers": [["accept-encoding", "identity"], ["authorization", "Bearer …"],
 ["content-type", "application/json"], ["host", "support--acme.example-tunnel.net"], ["traceparent", "00-…"],
 ["x-forwarded-for", "203.0.113.7"], ["x-forwarded-proto", "https"], ["x-request-id", "…"]], "end": false}
```

- `s` is the stream id: a positive integer below 2^53, never used twice on one socket
  (§4.2).
- `method` is the request's method, `path` its path as the edge received it, and
  `query` the raw query string without `?`. "As received" is a fact of the platform,
  not a choice (`uplink-review.md` §1.1): a Worker sees a request's URL after URL
  parsing (the WHATWG URL standard) has resolved `.` and `..` segments, their `%2e`
  spellings included, so `/v1/apps/a/../b` reaches the edge, and the node, as
  `/v1/apps/b`. Beyond that resolution the path is the caller's: percent-encoding kept,
  nothing stripped, nothing added. An edge that sees the path as sent (the reference
  edge does) may refuse a dot segment outright instead (§6.2).
- `headers` are the request's headers as name and value pairs, names in lower case,
  **sorted by name, a repeated header once with its values joined by `", "`**. This too
  is the platform's: the Fetch standard's `Headers` iterates sorted and joined, and the
  caller's order and separate values are not available to a Worker
  (`uplink-review.md` §1.2). HTTP makes the joined form equivalent for every header
  whose value is a comma-separated list (RFC 9110 §5.3), which is every header a caller
  may repeat but three: `cookie` (whose values HTTP joins with `"; "`, not `", "`), `set-cookie` (a
  response header, below) and a header whose values carry commas of their own. Joining
  can matter for those, and for a caller that sent two `authorization` headers, which
  arrive as one value no authenticator accepts (a 401, where a direct request would be
  ambiguous). None of Arbor's routes depends on header order or on a repeated header:
  `httpapi` and `auth` read every request header they read with `Header.Get`, and none
  reads a cookie. Hop-by-hop headers (`connection`, `keep-alive`, `proxy-*`, `te`,
  `trailer`, `transfer-encoding`, `upgrade`) are dropped. `authorization` passes
  untouched. The edge drops its platform's own headers (every `cf-*` header and
  `cdn-loop`), adds `x-forwarded-for` (derived from the caller's address, never
  passed on from the caller), `x-forwarded-proto: https` (the scheme of the public origin,
which is `https` at every edge on the internet; the reference edge served on plain HTTP
in a test says `http`) and `x-request-id` (the edge's own, never the caller's), and sends
  `accept-encoding: identity` in place of the caller's, so that a node never compresses
  a body: the platform applies a content coding for the caller itself, which carries
  the same representation and is not a change to it (§1.1), and the edge passes the
  node's body through untouched. `host` is the public host (`uplink-edge.md` §3).
- `end: true` says the request has no body: no `data` or `end` follows from the edge.

**`head`** (node → edge): the response's status and headers.

```json
{"t": "head", "s": 4213, "status": 200, "headers": [["content-type", "text/event-stream"]], "end": false}
```

Hop-by-hop headers are dropped; `end: true` says the response has no body. The node
may repeat `set-cookie`, and the edge sends each to the caller as its own header; other
repeated response headers may be joined as request headers are. Exactly one
`head` per stream, before any response `data`. An informational status (1xx) is never
sent: the node's client answers `Expect: 100-continue` itself.

**`data`** (either way): a piece of a body. A binary frame:

| bytes | field |
|---|---|
| 0 | `0x01`: the frame kind, `data` of `uplink/1` |
| 1 to 8 | the stream id, unsigned, big-endian |
| 9 to the end | the body's bytes, at least one |

A binary frame whose first byte is not `0x01`, or which is shorter than ten bytes, is an
unknown frame. The edge sends request body bytes after `open`, the node response body
bytes after `head`; the total of a request's `data` is at most `request_body`.

**`end`** (either way): this side's body is complete.

```json
{"t": "end", "s": 4213}
```

The edge sends `end` after the last request `data` (or not at all, when `open` said
`end: true`); the node sends `end` after the last response `data` (or not at all, when
`head` said `end: true`). There are no trailers in version 1.

**`reset`** (either way): the stream ends now, abnormally.

```json
{"t": "reset", "s": 4213, "code": "overflow", "reason": "the caller read 4 MiB behind"}
```

`code` is one of §5's list; `reason` is plain text for a log, at most 256 bytes, never
shown to a caller as is. After a `reset` sent or received, the stream is closed: neither
side sends another frame for it, and a frame that arrives for it anyway is discarded
(§4.2).

`hello`, `welcome`, `ping`, `pong` and `goaway` (§2) are the socket's, not a stream's.

### 3.2 A stream's states

The edge's view and the node's are the same table; "request" is the edge's half,
"response" the node's.

| state | frame | from | next state |
|---|---|---|---|
| (none) | `open` with `end: false` | edge | receiving: request open, response not begun |
| (none) | `open` with `end: true` | edge | request complete, response not begun |
| request open | `data` | edge | request open |
| request open | `end` | edge | request complete |
| request open or complete, response not begun | `head` with `end: false` | node | response open (the request may still be open: a node may answer before reading the whole body; the edge may hold the answer from the caller until the request is complete, below) |
| request open or complete, response not begun | `head` with `end: true` | node | closed once the request is complete; a request still open is then reset by the node with `cancel` |
| response open | `data` | node | response open |
| response open | `end` | node | closed when the request is complete; while the request is still open, the node resets with `cancel` |
| any open state | `reset` | either | closed |
| any open state | no frame for `idle_ms` | (edge) | the edge resets with `idle`: closed |
| any open state | the socket ends | (both) | lost (§3.3) |
| closed | any frame for the stream | either | discarded, not a violation |

Any other frame in a state is a violation (§5.2): a second `head`, response `data`
before `head`, request `data` after the edge's `end`, an `open` for an id the node has
already seen.

**An early answer may reach the caller late.** A node may send `head`, and response
`data`, while the request is still open, and the table admits it. An edge MAY hold that
`head` and response `data` (up to `response_body`) from the caller until the request's
`end` has gone to the node, and then release them; it releases at once when the node
resets the request half with `cancel`, since nothing more of the request is wanted
(a `head` with `end: true` followed by `cancel` is answered at once). Loa's edge holds:
its platform cannot send a response while it is still reading the request's body
("Can't read from request stream after response has been sent"; a caller whose upload
took 3 seconds got the node's immediate answer at 3.15 seconds, `uplink-review.md`,
"Results"). The node sees nothing different on the socket; the caller sees an early
answer late, by the length of its own upload, which is at most `request_body`.

**A request may reach the node only once its body is complete.** An edge MAY deliver a
request to the node only after it has the whole body: Loa's edge does, because its
platform's front door hands it a request only once the whole body has arrived (a caller
that sent 1 KB of a chunked body and paused was answered only when it finished, six
seconds later, over HTTP/1.1 and HTTP/2; `uplink-review.md`, "The conformance run
(2026-11-11)"). The node still receives the body as `data` frames and an `end`, in
order; it never waits on the caller between them. Such an edge knows a body's length
before it opens a stream, so it refuses one past `request_body` without opening it, as
it does a declared `Content-Length` (§2.3). So a node never relies on seeing a
request before its body ends, and a caller's early answer is not observable through such
an edge: a `head` while the request is open can still happen, in the moment the edge
passes frames it already holds, but no caller can produce it or see it.

### 3.3 Cancellation, and streams a drop loses

**Cancellation goes both ways.** A caller that goes away (closes its connection, aborts
its fetch) makes the edge send `reset` with `cancel`; the node cancels the request's
context, so the handler stops as it would for a caller who hung up on the node directly
(an SSE follow ends, a held A2A wait ends). A node whose handler fails after `head`, or
which is shutting down past its grace, sends `reset` (`internal` or `going_away`); the
edge aborts the response to the caller. Whether the caller can see the abort depends on
whether the response's length was promised (§3.4).

**A stream lost to a dropped socket, or reset with `going_away`, `refused`, `idle` or
`overflow`,** ends for the caller as follows:

| when it ended | the edge does |
|---|---|
| before `head`, the code `refused` (the node guarantees no handler saw the request) | retries once on another live socket of the app if it still holds the whole request body (or there was none), for any method; else answers `503` with `retry-after` |
| before `head`, any other cause, method `GET`, `HEAD` or `OPTIONS`, no body | retries once on another live socket, or answers `503` with `retry-after` when there is none |
| before `head`, any other method | answers `502` with the node's envelope shape, code `unavailable.uplink`, `retryable: true`: the node may have acted, and only the caller knows whether repeating is safe |
| after `head` | aborts the response; never retries |

**Only the edge retries, only once, and only what is safe to repeat.** The node never
retries a stream (it cannot open one). A caller whose response was aborted after `head`
is the one that recovers (and through Loa's edge may see the abort only as an end,
§3.4): an SSE follower reconnects with its cursor, an Agent2Agent
client resubscribes to its task or resends with the same `messageId`; §7 says which
routes make that work.

### 3.4 A cut the caller can see

The edge measured what a caller sees when a response is cut after `head`
(`uplink-review.md`, "Results", finding (a)). On its platform, when a response's body
fails, the front door ends the response cleanly: over HTTP/1.1 the chunked body
terminates normally, over HTTP/2 the stream ends without a reset, and the caller cannot
tell a cut from a finish. The one exception is a response whose length was promised:
when `head` carries `content-length` and the edge promises that length to the caller, a
body cut short reaches the caller as a connection reset (HTTP/1.1) or a stream reset
(HTTP/2). Two rules follow.

**The node sends `content-length` in `head` whenever it knows the length**, which is
every response that is not a stream. Arbor's own handlers set it (built 2026-11-11), and
the client (`uplink/client`, not yet built) is to guarantee it for any handler that does
not:

- `httpapi`'s JSON answers, every route's ordinary response and every error envelope,
  go through `writeJSON` (`httpapi/errors.go`), which marshals the value first (the
  bytes `json.Encoder` writes: HTML escaped, one trailing newline), sets `Content-Type`
  and `Content-Length`, then writes the status and the body. A value that cannot be
  marshalled answers the internal envelope (`500`) instead of a `200` with a truncated
  body, logged by the route middleware with the request's context. Before, it encoded
  straight into the writer with no length: served directly, `net/http` adds one only
  when the handler returns having written less than its first buffer
  (`bufferBeforeChunkingSize`, 2,048 bytes, in `net/http/server.go`) and chunks
  anything larger, and through a tunnel the handler writes into the client's
  `http.ResponseWriter`, not `net/http`'s, so nothing would add one.
- The resource modules' route writers (artifacts, memory, quality, coding), the settings'
  JSON Schema, the price sheet, the sheet's Markdown and the workspace reference server's
  answers set it the same way; the archive download, an artifact's content, a
  quality case's prefix and a package tarball always did.

So the guarantee is to be the client's: its `ResponseWriter` holds a response's head and
body until the handler returns, calls `Flush`, or has written `response_body` bytes.
A handler that returns first is answered with `content-length` set to what it wrote
(its own value kept when it set one, and checked against what it wrote); a handler
that flushes or writes more is a stream, sent without one. Every SSE route flushes
before its first event (`NewSSE` and `Flush` in `httpapi/sse.go`), so a stream is
never held. Because `writeJSON` sets the length itself, the same holds for a node
reached directly behind any proxy that behaves as this edge does.

**A streamed response may be cut with no sign at the HTTP level**, so a stream that
needs to say "this is the real end" says it in its own last event, and a client that
sees a stream end without that event treats it as a drop and reconnects by cursor.
The streams a tunnel carries (§6.1), from `httpapi`'s every use of `NewSSE`:

| stream | route, file | a terminal event | it ends on its own when | a client that sees it end without one |
|---|---|---|---|---|
| a root's or an agent's tail | `roots.tail`, `events.tail`; `httpapi/sse.go` `streamAgent` | none: a tail follows until the caller leaves | only a failed store read (logged, then a clean end) | reconnects with `?cursor=` its last id. `@arbor/client` does (2026-11-11): `client/src/follow.ts` `pump` takes any end of a tail or outbox follow, clean or dropped, for a cut and reconnects from the last delivered id with its backoff, which starts over only once a stream delivered an event or the keep-alive; the follow ends on the caller's abort, a refusal, or its attempts in a row with nothing delivered |
| the outbox follow | `outbox.read` with `?follow=true`; `httpapi/outbox.go` `followOutbox` | none | only a failed read (logged, then a clean end) | as above, with `?after=` its last position; the same `pump` |
| the ledger's follow | `ledger.read` with `?follow=true`; `httpapi/ledger.go` `followLedger` | none: its `session` frame carries the status, closed included, but the stream stays open | only a failed read | reconnect with its cursor (`after`, a position, its one cursor); its readers are the console and `arbor` tools. The console's ledger, logs and node-events follows reconnect on any end already, and its conversation reads `@arbor/client`; what is left of the console's is in `docs/console-handoff.md` (2026-11-11). The CLI's reader (`cli/http.go` `streamOpened`) takes a clean end as the end and does not reconnect (`docs/tasks.md`) |
| the logs' follow | `logs.read` with `?follow=true`; `httpapi/logs.go` `followLogs` | none | only a failed read | reconnect with `?after=` its last id |
| an Agent2Agent stream | `SendStreamingMessage`, `SubscribeToTask` through `a2a.rpc`; `httpapi/a2a_stream.go` `stream` | yes: the event whose task state is terminal, after which the stream closes (A2A 1.0 §3.1.2); a task the kernel ended without one closes with the state its read shows | at the terminal event | `SubscribeToTask` again, on any node (§7.2): it answers the task as it stands first. The events carry no id, so the gap is seen as the task's state, not event by event |

The node events stream (`httpapi/nodeevents.go`) is an operator route and never
crosses a tunnel. Recovery is the same as before for every stream: a follower resumes
by cursor (§7.1). What is lost, on this edge, is telling a failure from a finish at the
HTTP level; the A2A stream says it in its last event, and Arbor's own follows have no
real end, so every end of one is a drop.

## 4. Encoding details

### 4.1 Text frames

UTF-8 JSON objects, no BOM. `t` is required and is one of the nine text frames' names.
A field a frame does not define is a violation, so that the frame set stays closed in
practice and not only on paper; a field's absence where this document requires it is a
violation too. **Every field a frame's example shows is required**, an empty value
where one is allowed: `open`'s `query` is `""` for no query, `headers` is `[]` for none,
`reset`'s `reason` is `""` for none, and `end` is always present on `open` and `head`. A
field named twice in one object is a violation. Numbers are integers (no fraction, no
exponent); a stream id is 1 to 2^53−1. A `head`'s `status` is 200 to 599. A header name
is a lower-case HTTP token. Header names and values are strings; a value that
is not valid UTF-8 cannot be carried, and the edge answers such a request `400` itself.

### 4.2 Stream ids

Only the edge mints them. An id is never used twice on one socket, though the edge keeps
no counter across hibernation: an object evicted while a socket is idle has no open
stream, but a late frame of an old stream may still arrive for it, so an id restarting
at 1 could hand that frame to a new stream. The edge's construction is its own; one
that needs no stored state is the wake time in milliseconds shifted left by 11 bits plus
a counter since the wake (unique while a wake opens fewer streams than 2,048 for each
millisecond until the next wake, and below 2^53 until the year 2109). The node keeps
the ids it has seen on a socket for the socket's life and treats an `open` with one of them as a violation. A
`data`, `end` or `reset` for an id with no open stream is discarded by either side: it
is a stream the receiver already closed (the reset race, §12).

## 5. Errors

### 5.1 The socket's

A refusal of the dial is the upgrade's HTTP answer (§2.1). After the upgrade, the edge
or the node closes the socket with one of these WebSocket close codes and a short
reason:

| code | sent by | when | the node then |
|---|---|---|---|
| `1000` | either | a `goaway`'s grace ended, or a node stopping | dials again unless stopping |
| `1001` | edge | the edge is going away without a `goaway`. An edge MAY send it; Loa's never does (§2.5) | dials again with backoff |
| `4400` | edge | a malformed or out-of-bounds `hello`, or a repeated `hello` that changed `node`, `app` or `fleet` | stops for the app and reports it |
| `4403` | edge | `hello`'s `app` is not the token's or the host's | stops and reports |
| `4409` | edge | another fleet holds the app (§2.8) | retries at the slowest backoff and reports |
| `4413` | either | a message larger than `limits.frame` | dials again; a node that sent one has a bug and reports it |
| `4426` | edge | `hello`'s `v` is not a version the edge speaks | stops and reports |
| `4002` | either | a violation (§5.2) | dials again with backoff and reports |

### 5.2 Violations

A frame outside the ten, a text frame that is not one JSON object with a known `t`, a
field a frame does not define, a `reset` code outside §5.3, a frame a stream's state does
not admit (§3.2), an `open` past `streams` that the edge itself sent, a `data` frame that
carries more than `request_body` in total, a frame sent the wrong way (an `open` or a
`welcome` from the node, a `hello` from the edge, a `pong` from the node, which the edge
never pings): each is a violation. The receiver closes the
socket with `4002`; every stream on it is lost as by a drop (§3.3). There is no lenient
mode: a side that tolerates an unknown frame has made it an optional frame of version 1.

### 5.3 The `reset` codes

A closed list. Whether a code is retryable is fixed here, not chosen per reset.

| code | sent by | meaning | retryable |
|---|---|---|---|
| `cancel` | either | the caller went away, or the node finished its response before the request ended and wants no more of it | no |
| `refused` | node | the node did not hand the request to a handler: over `streams`, the node is draining, the app is not served on this node any more | yes, by the edge for any method (§3.3) |
| `not_exposed` | node | the request is outside what the node exposes for this app (§6.2): the edge's rules admitted a path the node's own check does not | no |
| `too_large` | either | a body past `request_body` (edge), or a request the node bounds lower than the edge does | no |
| `overflow` | either | the sender would have to buffer past its bound for a slow reader (§8) | yes, by the caller: reconnect by cursor |
| `idle` | edge | no frame for `idle_ms` | yes, by the caller |
| `going_away` | either | the socket is closing (`goaway`'s grace ended, a node stopping) | yes, by the edge before `head` for a safe method; by the caller after |
| `over_budget` | edge | the tenant's or the app's budget at the edge is spent; the caller is answered `402` `limit.budget` in the node's envelope shape (§6.4) | no |
| `internal` | either | the sender failed (a handler panicked after `head`, the edge lost the caller's connection state) | no |

A `refused` or `not_exposed` stream before `head` never reaches a caller as the code:
the edge answers `503` `unavailable.uplink` for the first when it cannot retry, `404`
`not_found.route` for the second, both in the node's envelope shape (§6.4). The node's
other resets before `head` are answered as their meaning says: `too_large` is `413`
`req.invalid.too_large`; `cancel` and `internal` are `502` `unavailable.uplink` with
`retryable: false`. A stream lost after `head` whose head the edge still held from the
caller (§3.2) has sent the caller nothing yet: the edge answers it `502`
`unavailable.uplink`, `retryable: false`, in place of an abort. An `over_budget` stream is answered `402`
`limit.budget` the same way (§6.4); `welcome` carries nothing of a plan or a budget.

## 6. What a tunnel exposes

### 6.1 A reach on an ingress

What a tunnel exposes is derived, never a hand-kept list. An app's ingresses are
`catalog.Ingress` records (`catalog/ingress.go`): a name, a kind (`http` or `a2a`,
`catalog.IngressKinds`), a target, an outbound push, and `Public` ("any caller the role
map admits may open through it; else only an operator or a service"). Every app has the
system's ingress `latest`, of kind `http`, public unless an operator made it private
(`catalog.LatestIngress`).

The Uplink is a **reach** on an ingress (the owner's decision): not a setting of the
app, and not an ingress kind. A kind is a protocol (`http`, `a2a`, later `mcp`), and a
protocol is the same whichever way a caller arrives; the reach is by which way. So
beside `Public`, an ingress says whether it is reachable through the Uplink:

```go
// Uplink: the ingress is also reachable through the app's Uplink tunnel
// (docs/uplink-protocol.md §6), at the app's public host on the edge; it is
// always reachable directly. Who may open through it is Public's either way.
Uplink bool `json:"uplink,omitempty"`
```

It is written through the draft as `Public` and the outbound target are: the draft
holds each ingress it writes whole (`catalog.Draft.Ingresses`, staged as
`@ingress.<name>`), the publish writes it after the label moves with one log row per
change (`catalog.IngressLog`), and `catalog.Ingress.Details` checks its shape. The
store writes `latest` unmarked; an operator may mark it as it may make it private. A
reach is not a protocol's admission: `catalog.IngressKindAdmits` does not read it.

A tunnel exposes exactly the ingresses marked for it, and what they imply, and nothing
else. An app with no ingress marked has no tunnel: the node dials nothing for it, the
edge has no socket for its host, and the Uplink carries nothing for it (its OAuth
callback stays the node's own, §10.1). `Public` keeps its meaning through the tunnel: a
private ingress marked for the Uplink is reached there only by the callers its privacy
admits, an operator or a service holding the node's own tokens, since an outside
identity is neither in the first phase (`docs/2026-11-11-design-identity.md` §6).

**Enablement above that.** Two things stop a marked ingress from being reached through
the edge, and neither is a new switch:

- **The environment may refuse the capability**, with the one enablement Arbor has,
  `capability.arbor:<name>` (`domain/capabilities.go`): `capability.arbor:uplink:
  false` in the environment document (`AppSettings.Capabilities`, tagged `scope=env`,
  `domain/settings.go`; the key is already valid, `validHostModuleName`). A module's
  refusal is read from the same field (`policy.Refused()` in
  `catalog/requirements_capabilities.go`) and blocks a publish with a detail under
  `capability.<name>`, status `refused`. The Uplink's is read the same way, at the
  draft's publish, beside the kind's admission (`kindBlocks` in
  `usecase/draft_checks.go`): an ingress the draft writes with `uplink: true` where the
  environment refuses it blocks the publish, `req.invalid.draft`, the detail
  `{field: "ingresses.<name>.uplink", code: "refused", reason: "the environment refuses
  arbor:uplink (capability.arbor:uplink is false)"}`. An environment write that refuses
  it while an ingress is marked is warned of, as a module's is (`RequirementWarnings`,
  `usecase/app_settings.go`), and the node then dials nothing for the app (it sends
  `goaway` `draining` on a live socket and closes it).
- **A node with no edge configured never dials.** Without `--uplink-domain` (§13.2) the
  node has no host to dial; a marked ingress is reached directly only, and the publish
  records a warning beside the outbound target's (`catalog.IngressWarnings`: "this node
  has no edge configured; ingress <name> is reached directly only"), not a block, so one
  draft publishes the same on a laptop and on the fleet.

The node's routes (`httpapi/server.go`, `routeTable`) fall into three groups for this
purpose:

- **Routes under an ingress**, `/v1/apps/{app}/ingress/{ingress}/…`. A marked ingress of
  kind `http` implies its `sessions.open` (`POST …/sessions`), `roots.instances.open`
  (`POST …/roots/{root}/instances`) and `partitions.post`
  (`POST …/partitions/{key}/roots/{root}/messages`). A marked ingress of kind `a2a`
  implies its `a2a.card` (`GET …/roots/{root}/agent-card.json`) and `a2a.rpc`
  (`POST …/roots/{root}/a2a`). A route of one kind through an ingress of the other is
  refused by the node (`conflict.ingress_kind`, `catalog.IngressKindRefusal`), so the
  declaration names each ingress by its kind's methods only.
- **A participant's routes beyond the open**, which a session opened through a marked
  `http` ingress goes on to use (they are what `@arbor/client` calls,
  `client/src`): every route under `/v1/apps/{app}/sessions/{id}/` whose access class
  is not `operators` (`sessions.get`, `sessions.terminate`, the outbox and its follow,
  the roots' and agents' posts and tails, the calls and their answers, participants,
  artifacts, the session views and the journal's reads, which the node refuses to a
  caller without `ledger.read`); `GET /v1/apps/{app}/partitions/{key}`
  (`partitions.get`); the connections routes under `/v1/apps/{app}/connections`; the
  module routes under `/v1/apps/{app}/m/`; and two that name no app, `GET /v1/me` and
  `GET /v1/capabilities`. An `a2a` ingress implies none of these: an Agent2Agent caller
  reaches everything through its RPC endpoint.
- **Never exposed** in version 1: every `operators` route (the admin routes, and under
  `/v1/apps/{app}/sessions/{id}/` the fork, the replay, unpark, the inbox and the caps),
  the session listing `GET /v1/sessions` (an operator's route across apps whose
  `?mine=true` variant lists a caller's sessions across every app, which a tunnel for
  one app must not), `/v1/auth/redeem` and the directory's other routes (the owner's
  decision: sign-in under the edge is the tenant's issuer's, `identity-protocol.md`
  §9), the package registry under `/npm/`, the console under `/ui/`, and `/healthz`
  (presence is the socket, §10.2). An operator's command over the tunnel is a later
  declaration, not a new frame. The connections callback is not declared either: the
  edge forwards it itself (§10.1).

### 6.2 The declaration

`hello`'s `routes` is a list of rules, each a string `<methods> <path>`:

- `<methods>` is `*` or a comma-separated list of upper-case methods (`A` to `Z`), and
  one space separates it from the path.
- `<path>` starts with `/` and holds only what a URI path may (RFC 3986 `pchar` and `/`,
  a `%` followed by two hex digits): no space, no `?`, no `"` or `\`. Ending in `/`, it is a prefix: it admits every path that
  starts with it, and the path without its last `/` (`/v1/apps/a/connections/` admits
  `/v1/apps/a/connections` and `/v1/apps/a/connections/x/authorize`). Not ending in `/`,
  it admits that path exactly.
- A request is admitted when one rule admits its method and its path. Paths are compared
  as the edge received them (§3.1), byte for byte, case-sensitive, before any decoding,
  and **the edge matches the same string it forwards**: a rule can never be stepped
  around, because the path that is checked is the path the node is sent. The edge
  refuses outright (`400`) an encoded `/` (`%2F`, `%2f`) in a segment, which it can
  see. It cannot refuse a `.` or `..` segment (or its `%2E` spelling) that its platform
  resolved before it ran, and need not: it matches and forwards the resolved path. An
  edge that does see dot segments (the reference edge) refuses them with `400`. An
  empty segment (`//`) reaches the edge as sent, Loa's included (measured,
  `uplink-review.md`, "Results"), and every edge refuses it with `400`.
- **The node's exact route check is what stands.** Whatever the edge saw or resolved,
  the node matches every `open`'s path against its exact routes (below), so a path the
  edge's coarse rules admitted and the node does not expose is reset `not_exposed`.

The rules a node declares for app `A` (the coarse form the attachment can hold):

| when | rules |
|---|---|
| an `http` ingress `i` marked for the Uplink | `POST /v1/apps/A/ingress/i/` |
| an `a2a` ingress `i` marked for the Uplink | `GET,POST /v1/apps/A/ingress/i/roots/` |
| any marked `http` ingress | `* /v1/apps/A/sessions/`, `GET,POST,DELETE /v1/apps/A/connections/`, `* /v1/apps/A/m/`, `GET /v1/apps/A/partitions/`, `GET /v1/me`, `GET /v1/capabilities` |

With the session routes under the app, every rule but the last two names the app, so
the edge refuses a request for another app's session by its path alone
(`uplink-edge.md` §3). The prefixes admit more than the exact routes do
(`* /v1/apps/A/sessions/` admits the operator routes under it), so the node checks
every `open` again against the exact list of §6.1, derived from `httpapi.Routes()`
(each route's method, pattern and access class) and the app's marked ingresses, plus
`GET /v1/connections/callback`, which the edge forwards on its own (§10.1) and so is in
the exact list without being declared; it resets a request outside it with
`not_exposed`. The edge's rules keep everything else from reaching the node at all; the
node's check is the authority. Both then leave authorization where it is today: the
node's authenticator and the route's access declaration decide who may call
(`httpapi.Access`, `docs/2026-10-04-design-access.md`).

### 6.3 Re-declared when it changes

An ingress is moved through the draft and every move is logged (`catalog.IngressLog`).
The node re-derives the declaration when the app's ingresses change (it reads them on
the interval it reads the catalog, and at every publish this node makes) and, when the
rules differ, sends `hello` again on each of the app's sockets. The first ingress
marked makes the node dial for the app; the last one unmarked makes it send `goaway`
(`draining`) and close. A request admitted by
the old rules and refused by the node's new exact list in between is reset
`not_exposed`; the window is the node's read interval.

### 6.4 The edge's own answers

The edge answers some requests itself: a path outside the rules (`404`), no socket for
the app (`503` with `retry-after`), a body past `request_body` (`413`), a request that
could not be retried (§3.3). It answers them in the node's error envelope,
`{code, reason, details, retryable, traceId}` (`httpapi/errors.go` `WriteError`), with
the codes `not_found.route` (as the node's own unmatched path, `httpapi/server.go`
`ServeHTTP`), `unavailable.uplink`, `req.invalid.too_large`, `limit.budget` and
`limit.rate` (below), and, for the `400`s it
answers before matching the rules (§6.2) and for a header it cannot carry (§4.1), a code
under `req.invalid` (the reference edge's are `req.invalid.path` and
`req.invalid.header`; the conformance suite checks the status of those, not the code),
and `traceId` from the request's `traceparent` when it has one (its trace id, the 32
hex digits; `""` without one), so that a client of the app meets one error
shape whether the node or the edge answered (the edge's own envelope,
`blobs-protocol.md` §4, is for the edge's own services).

**Budgets and the rate ceiling.** A request refused because a budget at the edge is spent
(the app's budget, the tenant's, or the tenant's balance) is answered `402`
`limit.budget`, `retryable: false`, in the same envelope; a stream already open when the
budget runs out is reset with `over_budget` (§5.3), its caller answered `402`
`limit.budget` when nothing was sent to it yet. The refusal's facts are entries of the
envelope's `details`, which is a list (empty when there is none), never an object: one
detail `{"field": "limit", "value": "app_budget" | "tenant_budget" | "balance", "message":
"…"}`, and, for a budget, one `{"field": "resets_at", "value": "<RFC 3339 time the month
turns>", "message": "…"}`. A request past an app's rate ceiling through the tunnel (a
protection set well above ordinary use, the same for every app) is answered `429`
`limit.rate`, retryable. `welcome` carries nothing of either: a budget is the tenant's
business with the edge (Loa's `metering.md` §5, §7). The conformance suite knows
`over_budget` as a code of the list (a `reset` carrying it is no violation) and has no
check of a budget or the ceiling against an edge by URL: neither can be driven from
outside.

## 7. No request needs a particular node

Several node processes may connect for one app, and the edge picks one per request. The
claim that any of them serves any request rests on a fleet sharing its stores and on a
dropped stream resuming by cursor. Checked route kind by route kind:

### 7.1 The SSE follows

- **The root's and an agent's tail** (`roots.tail`, `events.tail`, `httpapi/sse.go`
  `streamAgent`) read `usecase.Tail` over the ephemeral store's streams, resuming from
  `?cursor=`; every frame carries its id, and a cursor that fell off the stream is told
  as a `gap` frame. On a fleet whose ephemeral store is Redis any node serves it from
  any cursor. **It does not hold** on a fleet whose nodes run `--ephemeral memory`
  beside a shared Postgres (allowed by `Config.Ephemeral`): the stream is the node's
  own. **And the header a browser's `EventSource` sends on reconnect, `Last-Event-ID`,
  is read nowhere** (the CORS policy admits it, `httpapi/cors.go`, but no handler reads
  it): a follower resumes only by passing `?cursor=` itself.
- **The outbox follow** (`outbox.read` with `?follow=true`, `httpapi/outbox.go`) resumes
  from `?after=`: any node.
- **The ledger's and the logs' follows** (`ledger.read`, `logs.read`) resume from their
  cursors. The ledger is the coordination store's: any node. The logs are the trace
  store's (`--trace-store`): any node with `redis`, **only the node that ran the turn
  with `memory`**, the default beside a memory ephemeral store. The session's
  diagnostics views (`view.session.diagnostics`, `view.session.trace`) read spans from
  the same store, with the same exception.
- Every SSE route writes a `ping` comment every 15 seconds (`DefaultPingInterval`,
  `httpapi/server.go`; `sse.go`, `outbox.go`, `ledger.go`, `logs.go`, `a2a_stream.go`),
  well inside the edge's 2-minute `idle_ms`. Events reach the caller as they are
  written, unbuffered and uncompressed, over HTTP/1.1 and HTTP/2 (measured,
  `uplink-review.md`, "Results").
- **What a long stream costs at the edge.** An idle tunnel is free: a node sending only
  `ping` wakes nothing and bills nothing. An open stream bills for wall-clock time,
  since it keeps the app's object awake for as long as it lasts; the edge estimates one
  always-open follow per app at a few dollars a month from Cloudflare's published rates
  (`uplink-review.md` §5, estimated, not measured).

**A fleet without a shared stream store.** The client does not refuse to dial a second
socket for an app on a fleet whose nodes keep their ephemeral or trace store in memory
beside a shared coordination store (the owner's decision). That fleet is a
misconfiguration whether or not it sits behind an Uplink: a load balancer in front of
it fails the same way. The Uplink does not police it; the general answer is the fleet's
configuration drift view (the backlog's "A fleet's configuration drift" row in
`docs/tasks.md`), which compares what each node reports and flags what must match. What
breaks if it is ignored: every write is still right, since it lands in the shared
coordination store, and so are the outbox, the ledger and their follows. A root's or an
agent's tail that lands on another node than the one that ran the turn reads that
node's own stream, which never held the turn's frames: it waits for frames that never
come, or reads a cursor past that stream's end as a `gap`. The logs and the
diagnostics views (`--trace-store memory`) show nothing of turns another node ran.
Which node a request lands on is the edge's choice (§2.7), so these failures come and
go with no change on the node.

### 7.2 Agent2Agent

- **`SendMessage`** is a POST that may wait up to 10 seconds for the task
  (`DefaultA2AWait`, `httpapi/a2a_rpc.go`), reading the store: any node. It is idempotent
  on the caller's `messageId` (the task instance is keyed by the caller's subject and
  the `messageId`), so a caller that lost the answer resends it safely.
- **`SendStreamingMessage` and `SubscribeToTask`** (`httpapi/a2a_stream.go`) answer
  over SSE, but **their events carry no id** (`out.JSON("message", "", …)`): there is
  no cursor to resume from. A dropped stream is recovered by `SubscribeToTask`, which
  answers the task as it stands first and follows from the stream's current end, on any
  node; events between the drop and the resubscription are seen only as the task's
  state, not one by one.
- Push notifications leave the node through the outbound module, not through the
  tunnel.

### 7.3 Posts and opens

`sessions.open`, `roots.post`, `messages.post`, `partitions.post` and `call.answer`
write to the coordination store: any node serves them. **None is safe to repeat**: the
HTTP post passes no caller's id for the message (`httpapi/handlers.go` `post`; the
use case takes `PostMessageCmd.MessageID` only from Arbor's own machinery,
`usecase/post_partition.go`), so a POST lost after the node took it may be posted twice
by a caller who retries. That is why the edge never retries one (§3.3).

### 7.4 The OAuth callback

`GET /v1/connections/callback` takes the state by its digest from the connections
module's store (`module/connections/flow.go` `Callback`, `TakeState`; the
`connections_state` table on the fleet's database) and opens the PKCE verifier sealed
under the app's scope by the node's cipher, which every node of a fleet shares: any node
serves it. §10.1 is how it reaches a node at all.

## 8. Limits and overflow

No flow control: no window, no credit frame. What stands in for it:

- **The edge's per-stream bound.** The edge holds at most `response_body` bytes of one
  stream that it has received from the node and not yet written to the caller. A caller
  reading slower than the node writes (a follower on a poor connection) fills it; the
  edge then resets that stream with `overflow` and aborts the caller's response, and the
  caller reconnects by cursor (§7.1). Other streams on the socket are untouched.
- **The node's per-stream queue.** The node's client gives each stream its own queue of
  frames to send, at most `response_body` bytes, and its one socket writer takes a frame
  at a time from each queue in turn, so a stream that writes fast cannot hold the socket
  for another. A handler whose queue is full blocks (its write waits, as on a slow
  direct connection) up to `idle_ms`, then the stream is reset with `overflow`. A socket
  too slow for everything shows as every stream overflowing, which the node logs and
  answers by dialing again.
- **The request body.** The node reads a request body as the edge sends it; at most
  `request_body` bytes ever exist for a stream, so it never needs more. An edge MAY
  deliver a request only after it has the whole body (§3.2): a node never relies on
  seeing a request, or answering its caller, before the body ends, and an edge like
  that refuses a chunked body past `request_body` once the caller has finished sending,
  not while it sends, and without a stream (§2.3). The node's own
  bounds still apply on top (a JSON body at most 1 MiB, `maxJSONBody`; an artifact at
  most 15 MiB, `DefaultMaxArtifactBytes`; `httpapi/errors.go`, `server.go`). An artifact
  between the edge's 4 MiB and the node's 15 MiB is refused at the edge with `413`
  through the tunnel and admitted by a node reached directly: through the tunnel it goes
  by reference (§9).
- **A frame** is at most `frame` bytes; a body is split into as many `data` frames as it
  needs. A sender chooses chunk sizes; a receiver never assumes a chunk boundary means
  anything (an SSE event may span two frames, two events may share one).

## 9. Large content by reference (not normative)

Large content never rides the tunnel. A caller that has more to send than `request_body`
asks the node for an upload target (a request through the tunnel), puts the bytes where
the target says, and sends its real request with a reference in place of the bytes; the
node fetches the bytes, checks them against the reference and what the root accepts,
keeps them as an artifact owned by the sender, and deletes the landed copy, before the
message is committed. A node that answers with more than a caller should stream through
the edge hands it a short-lived link instead. Behind an Uplink the landing place is the
edge's blob store, `blobs/1` (`blobs-protocol.md`); the design of the node's side is the
backlog's "Large content by reference" row (`docs/tasks.md`) and is not this document's.
Nothing in `uplink/1` changes for it: the upload target, the reference and the link are
ordinary requests and bodies.

## 10. The callback, and presence

### 10.1 The callback follows each app's public address

An app's OAuth callback is at the app's own public address (the owner's decision). An
app reached through the Uplink (one with an ingress marked for it, §6.1) uses the
tenant's callback at the edge, `callback/1` (`oauth-callback.md` §1:
`https://id.loa.run/t/<tenant id>/callback`, one URL a tenant registers once with each
provider). An app that is not uses the node's own address as today,
`--public-url` + `/v1/connections/callback`. The Uplink carries nothing for an app that
does not use it.

So a node serving both kinds of app has two redirect addresses, and a recipe registers
both: providers allow several redirect URIs per client, and the redirect URI a flow
used is already recorded with its state and sent again in the code exchange
(`module/connections/store.go` `RedirectURI`, `flow.go` `Callback`), so each flow
keeps its own. A recipe that registers itself (`module/connections/discover.go`
`Register`, RFC 7591) lists both in `redirect_uris`, which is a list there already; a
recipe whose client an operator registered by hand needs both registered at the
provider, and the recipes listing (`httpapi/recipes.go`, `callback_url`) shows every
address the node uses, not one.

**At the edge, the callback is forwarded down the tunnel, and only a redirect comes
back.** The node mints `state` as `<app>.<opaque>` (§13.5); the edge reads up to the
first `.` and forwards the request down that app's tunnel to
`GET /v1/connections/callback` with the query unchanged, as a stream like any other,
keeping no state. Because the node's answer would be shown on the issuer's origin, the
edge relays only a redirect (`oauth-callback.md` §3, revised): a `3xx` with a
`Location` is passed to the browser; every `Set-Cookie` and any body from the node are
dropped; any other answer is replaced by the edge's own fixed page saying, by the
node's status, whether the connection succeeded (the reference edge answers a `2xx` with
its page and `200`, anything else with its page and the node's status). So the node's callback ends in a
redirect on failure too, carrying the error to `return_to` (§13.5); a node that knows
no `return_to` (the state unknown or expired, or a flow begun without one) answers as
today and the browser sees the edge's page. The callback route is not in a tunnel's
declared routes (§6.2): this is the one request the edge originates itself. The node
takes the state whole by its digest, so the prefix is part of what it verifies.

### 10.2 Presence

Presence is the open connection, nothing more. The edge may report, per app: whether a
socket is connected; for each, the `node` and `fleet` of its `hello`, when it was
accepted, whether it has been sent `goaway`, and when its last `ping` arrived (which a
hibernated object reads without having woken for it). It may not report anything it
would learn from the streams (callers, paths, statuses, sizes) as the node's presence;
what it meters for its own billing and abuse handling is the edge's business and outside
this contract. A node's health is the node's (`/healthz`, `/v1/admin/nodes`), never read
through the tunnel.

## 11. Security

- **TLS ends at the edge.** The edge, and Cloudflare under it, sees every request and
  response in the clear as it passes: bodies, the caller's `Authorization`, an OAuth
  code on its way to the callback. An app that may not show its payloads to the edge
  does not use the Uplink. The tunnel's own WebSocket is TLS from the node to the edge.
- **The edge authenticates the node, not the callers.** The dial's token is the tenant
  issuer's, for `edge:uplink` and the app (§2.1); a node without one cannot serve the
  app. The edge never authenticates a caller, never mints a token for the node, and
  passes `Authorization` through untouched; the node authorizes every request as it does
  today.
- **The node trusts the edge for nothing it can check itself.** It checks every `open`
  against its exact exposure (§6.2), which admits only paths naming the tunnel's app
  (but `GET /v1/me` and `GET /v1/capabilities`). Whether the session a path names is
  that app's is the ordinary check every nested session route makes, through a tunnel or
  not (§13.3). `x-forwarded-for` is informational (logs, rate decisions); `x-forwarded-proto` and
  `host` are what the edge says the caller used, never the node's authority (§1.1).
- **Tunnels are kept apart by host.** One host per app, on a domain kept apart from the
  issuer's; the edge strips `Domain` from a node's `Set-Cookie` (`uplink-edge.md` §3).
  Arbor sets no cookie on any route today (`httpapi` writes no `Set-Cookie`).
- **The attachment holds no secret**: node, app, fleet, rules.
- **What the node logs about the tunnel** carries no header value and no body: the
  stream id, the route's name, the status, the sizes, and the trace context the request
  brought (`traceparent` passes through and the node continues the caller's trace, as
  it does today).

## 12. Conformance

The suite is `uplink/uplinktest` (§13.1). It runs every check against Arbor's
reference edge in process, and against any edge by URL (an outside implementation such
as Loa Edge Services' Worker) through a scripted node the suite drives and a scripted
caller it sends requests with. Its node half runs against Arbor's client in process,
with the reference edge. An edge passes all of the edge's checks, or it is not this
protocol.

Built so far (U1): the edge's checks, each a scenario over a small `T`, run by
`uplinktest.Run` against the reference edge in process (its clock driven, never
waited on) and by `uplinktest.Check`/`CheckEndpoint` against an edge by its addresses.
The checks marked *client half* below, and the client halves of the faults (the node's
client cancelling its handlers' contexts, redialing within its backoff), come with
`uplink/client` (U3). Against an edge by URL four checks are skipped, each with its
reason, because only the reference can be driven to do what they need:
`GoawayDeployHandled` and `Close1001Handled` (Loa's edge never sends either; they
exercise a client), `StaleStreamIdAfterHibernation` and `RedeployDropsEverySocket` (an
edge's hibernation and redeploy cannot be driven from outside). Halves that need the
same are the reference's alone too: the edge's own `goaway` in `GoawayDrainsThenCloses`
and `NewSocketPreferredAfterGoaway` (a remote edge sends one only at `max_age_ms`; the
node's `goaway`, `draining`, is checked everywhere), `uplink/1` refused at the upgrade
in `DialRefusedForUnknownVersion` (Loa's edge accepts both spellings), the object
not entered in `PingAnsweredWithoutWaking`, and the request still open when `head`
arrives in `ResponseBeforeRequestEnds` (an edge MAY deliver a request only once it has
the whole body, §3.2, so no caller can hold one open at the node from outside; against an
edge by URL the caller sends its whole body first, the node's `head` before it reads the
body is checked, and the check ends skipped with that reason). `CallbackForwardedUndeclared`'s forward half
needs the tenant's callback URL; `DialRefusedForAnotherApp`'s `403` half needs another
app's host on the same tunnel domain to resolve. `IdleStreamReset` waits out `idle_ms`
against an edge by URL. A node's frames the suite waits on are read as they come; where
a check needs the edge to have handled what the node sent before it acts (a `goaway`, a
repeated `hello`), it sends `hello` again and waits for its `welcome`, since an object
handles a socket's messages in order.

**The connection.** `DialRefusedWithoutToken` (401), `DialRefusedForAnotherApp` (403),
`DialRefusedForUnknownVersion` (426 at the upgrade for a subprotocol other than
`uplink.1`, `uplink/1` included against the reference edge; 4426 for a `hello` with a
`v` other than `uplink/1`), `SubprotocolIsAToken` (client half: the client offers
exactly `uplink.1`, which a strict WebSocket client accepts), `HelloAnsweredWithWelcome` (every limit present), `HelloBoundsEnforced` (32 rules,
1,024 bytes and a 64-byte node welcomed; 33 rules, 1,025 bytes, a 65-byte node: 4400;
each case built from its bound, not from the app's name, so it is exactly at or one past
its bound alone for any legal app name, up to 30 characters), `RepeatedHelloReplacesRoutes`,
`RepeatedHelloCannotChangeIdentity` (4400, for a changed `node` or `fleet`), `PingAnsweredWithoutWaking` (a fixed `pong`;
against the reference edge, the object's handler is not entered), `PingSpellingIsExact`
(a `ping` with a space is an unknown frame), `GoawayDrainsThenCloses` (no new `open`
after it, streams finish within the grace, then `going_away` and 1000),
`NewSocketPreferredAfterGoaway`, `GoawayDeployHandled` and `Close1001Handled` (client
half, against the reference edge, which sends both: the node dials again as for any
`goaway` or drop; an edge need not send either).

**Streams.** `RequestRoundTrip` (method, path with percent-encoding kept, query, and
headers compared as a set of lower-case names with joined values, not as a sequence;
hop-by-hop and the platform's own `cf-*` and `cdn-loop` dropped; the three added
headers; `accept-encoding: identity`), `PathNotRewritten` (no prefix added or
stripped, percent-encoding unchanged), `BodyUntransformed` (a request and a response
body of every byte value, compressible and not, arrive byte for byte),
`SetCookieKeptApart` (two `set-cookie` in `head` reach the caller as two headers), `AuthorizationUntouched`,
`BodyChunkedWithinFrame`, `StreamsInterleave` (two streams, one stalled, the other
completes), `ResponseBeforeRequestEnds` (asserts the frames on the socket: a `head`
the node sends while the request is open is accepted, not a violation, and a `cancel`
of the request half releases a held answer at once; never when the caller's response
arrives, which an edge may hold, §3.2; against an edge by URL, a `head` the node sends
before it has read a body the caller already finished, the body carried after it and the
answer reaching the caller, the request-still-open half the reference's alone, above), `CancelFromCaller` (the node sees `reset`
`cancel`), `CancelFromNode` (when `head` carried `content-length`, the caller's
connection or stream is reset, never ended cleanly; without one, nothing is asserted
of what the caller sees, §3.4), `LengthPromised` (client half: a handler that returns
without flushing is answered with `content-length` in `head`; one that flushes is
not),
`IdleStreamReset`, `StreamsBoundEnforced` (no `open` past `streams` on the app's one
socket, and the request past it answered `503`, §2.3).

**Exposure.** `PathOutsideRulesIs404` (in the node's envelope, `not_found.route`),
`PrefixRuleAdmitsBarePath`, `MethodListEnforced`, `TrickPathsRefused` (`%2F` and
`%2f` refused with `400`; `//` refused with `400`, exactly; for `..` and `%2E`,
either a `400` or the resolved path judged by the rules, so a `404` when it falls
outside them; the reference edge refuses all with `400`), `NodeRefusesWhatItDoesNotExpose` (the client resets `not_exposed`; the
edge answers 404), `AnotherAppsPathIs404` (a session path naming another app is
outside the rules), `UnmarkedIngressNotExposed` (client half: an ingress not marked
for the Uplink is outside the declaration and the exact list),
`CallbackForwardedUndeclared` (the edge's forward of the callback reaches the node
though no rule declares it; the same path from a caller at the app's host is 404).

**Limits.** `RequestBodyPastLimitIs413` (with a length) and `ChunkedBodyPastLimitReset`
(either of §2.3's two refusals of a body past `request_body`; the name says only the
second, and is kept for the records that cite it. Against the reference edge, which
streams: `open`, at most `request_body` of `data`, `reset` `too_large`. Against an edge by
URL the caller sends its finite body to the end, or is answered, and is answered `413`
`req.invalid.too_large`; the node then sees no `open` for the request, or that `open`,
at most `request_body` of `data` and `reset` `too_large`, and anything else fails. The
caller's answer ends the wait for an `open`: a `hello` answered with `welcome` is then the
round trip through the edge that lets one already sent arrive, and none means the edge
refused without a stream), `SlowCallerOverflows` (the edge resets `overflow` at `response_body`;
the other streams continue), `LongStreamUnbounded` (a follower that keeps up reads more
than `response_body` in total).

**The faults.**

- `DroppedSocketMidStream`: the socket is cut with three streams open, one before `head`
  on a `GET`, one before `head` on a `POST`, one after `head`. The `GET` is retried once
  on the node's second socket and succeeds; the `POST` is answered `502`
  `unavailable.uplink` retryable; the third's caller sees an aborted response when its
`head` carried `content-length`, and an ended one otherwise (§3.4). The
  node's client cancels all three handlers' contexts.
- `NoSocketIs503`: the app's only socket dropped; a request is answered `503` with
  `retry-after`; the client redials within its backoff, and the next request succeeds.
- `OversizedFrame`: a message past `frame` from either side closes the socket with
  4413.
- `UnknownFrame`: a text frame with `t: "window"`, a binary frame whose first byte is
  `0x02`, a known frame with a field added, a `reset` with the code `later`: each closes
  the socket with 4002, and the streams on it are lost as by a drop.
- `ResetRace`: both sides reset the same stream at once; then data for it arrives after
  the reset. Nothing more happens: no violation, no frame for a new stream mistaken for
  it, the socket stays up.
- `StaleStreamIdAfterHibernation` (reference edge only): the object is evicted with no
  stream open and woken by a late `data` for an old stream; it is discarded, and the
  next `open` does not reuse the id.
- `TwoFleets`: a node of fleet A is connected; a node of fleet B dials the same app and
  is closed with 4409; after every socket of A closes, B connects.
- `RedeployDropsEverySocket`: the reference edge restarts; every node reconnects with
  jittered backoff (the delays drawn from the injected `domain.Random`, checked against
  the bound, never measured on the wall clock), and no request is routed to a socket
  from before.

### How to run it

`arbor uplink-edge conformance` runs the edge's checks against an edge by its
addresses. It needs only the `arbor` binary and a dial token; it reaches the edge as a
node and a caller would, and nothing else, so it tells an implementation in any
language when it is done.

```
export ARBOR_UPLINK_TOKEN=…   # a dial token for the app (identity-protocol.md §3)
arbor uplink-edge conformance --endpoint https://support--acme.example-tunnel.net
arbor uplink-edge conformance --endpoint https://support--acme.example-tunnel.net --callback https://id.example/t/<tenant id>/callback
arbor uplink-edge conformance --endpoint https://support--acme.example-tunnel.net --check TwoFleets --check UnknownFrame
arbor uplink-edge conformance --endpoint https://support--acme.example-tunnel.net --json
```

| flag | what it is |
|---|---|
| `--endpoint` | the app's tunnel origin, `https://<app>--<tenant>.<tunnel domain>`: the callers' base, and the app and tenant every check names (required) |
| `--dial` | the dial's WebSocket URL; by default the origin's host at `/.well-known/loa-uplink`, `wss` for an `https` origin |
| `--token-env` | the environment variable holding a dial token for the origin's app (audience `edge:uplink`, scope `edge.uplink:connect`), default `ARBOR_UPLINK_TOKEN`; a token is never a flag value |
| `--callback` | the tenant's OAuth callback URL at the edge (`callback/1`); without it the forward half of `CallbackForwardedUndeclared` is skipped |
| `--connect` | open every connection, the callers' and the dials', to this `host:port` whatever its URL's host (an edge before its DNS, or one on this machine); TLS still names the URL's host |
| `--check` | run only this check, repeatable; an unknown name is refused with the suite's list |
| `--timeout` | how long one check may run, default 3 minutes; `IdleStreamReset` waits out the edge's `idle_ms`, so this must exceed it by 20 seconds or the check is skipped |
| `--json` | print `{endpoint, dial, callback, checks: [{name, status, failures, section, about, reason}], passed, failed, skipped}` |

Run it against an app that no real node serves: the suite's nodes dial as that app's,
declare the fleet `uplink-conformance` (and `uplink-conformance-b` for `TwoFleets`),
and take its requests; every socket a check opens is closed when it ends. It also dials
another app's host on the same tunnel domain (`uplink-other--<tenant>`) for
`DialRefusedForAnotherApp`'s `403`.

Each check prints `ok`, `FAIL` with its section and every failure (what the protocol
expected and what the edge did), or `skip` with its reason. **A skip is not a failure**:
it names something this run could not hold the edge to, and why. Against an edge by URL
four checks are always skipped (`GoawayDeployHandled`, `Close1001Handled`,
`StaleStreamIdAfterHibernation`, `RedeployDropsEverySocket`: they need the reference's
side door, and the first two exercise a client), `ResponseBeforeRequestEnds` ends
skipped once its other assertions pass (its request-still-open half is the reference's
alone, §3.2), and three more are skipped when what
they need was not given (`CallbackForwardedUndeclared` without `--callback`,
`DialRefusedForAnotherApp`'s second half when the other app's host does not resolve or
`--dial` names another host, `IdleStreamReset` under too short a `--timeout`). The
command exits 0 when nothing failed, 1 (`conformance.failed`) when a check failed, and 6
(`unavailable.uplink_edge`) when the origin does not answer at all.

`arbor uplink-edge` bare serves the reference edge on `127.0.0.1:7444` over plain HTTP,
its hosts `<app>--<tenant>.uplink.localhost`, its dial tokens
`<app>--<tenant>:<secret>` (the secret the value of `--token-env`, any on loopback when
unset), for a person to try a client against, and for the suite itself:
`arbor uplink-edge conformance --endpoint http://support--acme.uplink.localhost:7444 --connect 127.0.0.1:7444`.

## 13. Arbor's side

### 13.1 The packages

| package | what it is | imports (of ours) |
|---|---|---|
| `uplink` | the contract: the frames and their encoding and decoding, the limits, the close and `reset` codes, the rule syntax and its matcher, the declaration's bounds | nothing |
| `uplink/client` | the node's side: the dial (a token from a `TokenSource` it is handed), `hello` and `welcome`, the socket writer and the per-stream queues, each `open` replayed into an `http.Handler` it is handed (the node's `httpapi` server, wrapped by the root, §13.3), cancellation, `goaway`, reconnect with backoff and jitter on an injected clock, timers and random; the WebSocket the library's (below) | `uplink` |
| `uplink/edge` | the reference edge in Go: an `http.Handler` serving the dial and the public hosts, routing by the hosts' app to the sockets, keeping per socket only an attachment it serializes and bounds at 16,384 bytes, the bound the edge measured on a hibernating object (so that what is legal on the reference is legal there), with the token check behind an interface; forwarding a tenant's callback by its `state` prefix (§10.1) and relaying only a redirect; run by `arbor uplink-edge`; the WebSocket the library's, the strict subprotocol check (`uplink.1` exactly, the library handed only that), the UTF-8 of a text message and the 4413 past `frame` its own (the library's read limit set at `frame`, the edge reading one byte past it so the library never refuses with its own 1009) | `uplink` |
| `uplink/uplinktest` | the conformance suite (§12): `Run(t, open)` against an edge in process (the reference, which its own test hands it), `Check` and `CheckEndpoint` against an edge by its addresses, `RunClient(t, …)` against a client (with `uplink/client`); a scripted node (dialing through the library: every fault the checks inject, an offer of `uplink/1`, a malformed, unknown or oversized frame, a drop, is a handshake header or a message the library sends as given) and a scripted caller; `ManualClock`, the driven clock | `uplink` |

The WebSocket is an established library, `github.com/coder/websocket` (RFC 6455: the
upgrade, the dial, messages, close codes read and written, a read limit, the close
handshake), never one of ours: a standard protocol is not hand-written where real
traffic flows. The node's client, when built, dials through the same library. Only
`uplink/edge`, `uplink/uplinktest` and `uplink/client` import it.

`uplink` imports nothing of ours, like the workspace module's `egress`; `uplink/client` and `uplink/edge` only
`uplink`. Neither takes `domain` types: the clock, timers and random they need are small
interfaces of their own, which the root fills from `domain.Clock` and `domain.Random`, so
`TestNoWallClockOrRandomIDsOutsideTheRoot` holds and the faults' timing is driven, never
waited on. `httpapi` may import `uplink` (for the rule type its derivation returns,
§13.3). The root package wires a client per app (`uplink_module.go`, beside the
modules' files). `internal/boundaries` gains these rules in the same change, and
`CLAUDE.md`'s layout and import paragraph name them. The conformance command, as the
workspace protocol's backlog row has it, is `arbor uplink-edge conformance --endpoint
<url>`: the edge checks run outside a test, a result per check, Loa Edge Services'
acceptance test.

### 13.2 Configuration

| key or flag | scope | meaning |
|---|---|---|
| `ingresses.<name>.uplink` | the ingress, written through the draft (§6.1) | this ingress is also reachable through the app's tunnel. Off by default, `latest` included. The first marked ingress dials; the last unmarked sends `goaway` (`draining`) and closes. There is no app setting: the reach is the ingress's |
| `capability.arbor:uplink` | `env` (the existing `AppSettings.Capabilities`) | `false` refuses the Uplink for the app: a marked ingress blocks the publish, and the node dials nothing for it (§6.1) |
| `--uplink-domain` (`ARBOR_UPLINK_DOMAIN`) | node | the tunnel domain; with the tenant, the app's public host `<app>--<tenant>.<domain>`. Empty: no edge is configured, and the node never dials |
| `--uplink-tenant` (`ARBOR_UPLINK_TENANT`) | node | the tenant's slug, the label's second part (§2.1). One node is one tenant (one issuer per node, `docs/2026-11-11-design-identity.md` §4.1). The node never reads it from a token (`tenant_slug`), since it needs the host before it holds one |
| `--connections-callback` (`ARBOR_CONNECTIONS_CALLBACK`) | node | the tenant's callback URL, looked up from the tenant, never built from its id (`identity-protocol.md` §1, `oauth-callback.md` §1): the callback of the apps reached through the Uplink. The others keep `--public-url` + `/v1/connections/callback`, as today (§10.1) |
| the dial's token | node | from the token source (`docs/2026-11-11-design-identity.md` §9: the fleet's principal, `edge:uplink`, the app, `edge.uplink:connect`) once built; until then `--uplink-token`, a secret reference (`secret:<ref>`, `${NAME}`) resolved at each dial |

App names follow one rule for every app, enforced at publish (the owner's decision;
`docs/2026-11-11-design-identity.md` §1): `^[a-z]([a-z0-9-]{1,28}[a-z0-9])$` with no `--`: 3 to 30
characters of lower-case letters, digits and hyphens, a letter first, never a hyphen
last and never two hyphens together. The edge caps a tenant's slug and an app at 30
each in one label of at most 63 bytes (`uplink-edge.md` §1), and a hyphen last would
make `<app>--<tenant>` split in the wrong place; the edge's Identity enforces the same
rule. The rule is one `domain` function (`domain.CheckAppName`), which
`domain.ParseManifest` calls and `arbor init` takes in place of the pattern it had
(`^[a-z][a-z0-9-]{0,62}$`). So every app can be reached through the Uplink without a
rename, and no name has a `.` to break the `state` prefix (§13.5).

### 13.3 The root's wrapper: exposure

`httpapi` exports the derivation: given an app and its ingresses, the coarse rules
(§6.2) and the exact routes, computed from `routeTable` (each route's pattern and
`Access.Class`) and the ingresses marked for the Uplink, so that a route added to the
table is exposed or not by its class, never by a list kept beside it; a test asserts
the coarse rules admit every exact route, that no `operators` route is exact, and that
every exact route but `GET /v1/me`, `GET /v1/capabilities` and the forwarded callback
names `{app}` in its pattern. The root hands the client a handler that, for each
`open`, matches the exact routes with `{app}` bound to the tunnel's app (`not_exposed`
otherwise) and then calls the `httpapi` server. The tunnel's app travels as the
wrapper's own value, never on the context (`CLAUDE.md`: identity and trace travel in
it, nothing else).

There is no special case for sessions. On the nested paths a session route names its
app, the wrapper admits only the tunnel's, and the route itself makes the ordinary
check that the session is that app's (`usecase.Callers.Session` taking the path's app
and answering `not_found.session` for another app's, so a caller learns nothing of it),
through a tunnel or directly. The outside issuer's `aud` check reads the same `{app}`
where the caller is authenticated (`docs/2026-11-11-design-identity.md` §4.4), so through a tunnel
it is the tunnel's app as well.

### 13.4 The public origin per app

The node's public origin is one value today, `--public-url` (`Config.PublicURL`,
`ARBOR_PUBLIC_URL`). It becomes a value per app: the app's Uplink origin when the app
has an ingress marked for the Uplink, the environment does not refuse it and the node
has an edge configured (`https://<app>--<tenant>.<domain>`, known from the catalog and
the flags whether or not a socket is up, checked against `welcome.origin`), else
`--public-url`. One function in the root answers it (`origin(app)`), and a second the
callback beside it (`callback(app)`: the tenant's callback for an app with an Uplink
origin, else `--public-url` + the path, §10.1). Every reader takes them:

| reader | today | changes to |
|---|---|---|
| `httpapi/a2a.go` `baseURL` (the Agent2Agent card's interface URL) | `--public-url`, else the request's scheme and host by `r.TLS`, which through a tunnel would say `http://` | `Deps.Origin(app)`. For an app reached through the Uplink it is always configuration (§1.1), never the request's; the request's fallback stays only for a node reached directly with no `--public-url`, as today |
| `httpapi/cors.go` `newCORSPolicy` | the public URL's origin admitted once at construction; a request's own host is admitted (`allow`) | through a tunnel the policy admits `origin(app)`, from configuration, in place of the request's own host (§1.1); directly, unchanged. No other app's origin is added: no page is served from it |
| `httpapi/recipes.go` `listRecipes` (`callback_url`) | `--public-url` + the callback path | `callback_urls`: every redirect address the node's apps use, one or two (§10.1); the field renamed everywhere, no alias |
| `module/connections` `CallbackURL`, `Authorize`, `Register` (`flow.go`, `discover.go`; `Deps.PublicURL`, wired in `connections_module.go`) | `--public-url` + the path; unset, `unavailable.public_url` | `Deps.Callback(app)` for a flow, and `Deps.Callbacks()` for a registration (§13.5) |
| `usecase/env_views.go` (`EnvViews.PublicURL`, `origin()`), `usecase/env_settings.go` (`source.public_url`) | the flag | the flag, and the tunnel domain and tenant when set |
| `usecase/app_deployments.go` (`AppDeployments.Origin`) | the flag | `origin(app)` |
| `app.go` (`EnvViews` and `apiDeps.PublicURL` wiring) | the flag | the function |
| the help texts (`cli/commands.go`'s flag, `cli/admin_recipe.go`, `cli/connection.go`) | name `--public-url` + the callback path | name the callback URL's rule |

`httpapi/identities.go` (an invite's URL) and `httpapi/registry.go` (tarball URLs) build
their base from the request with `X-Forwarded-*` and never read the flag; neither route
is exposed.

### 13.5 The callback in `module/connections`

- `Authorize` mints `state` as `<app>.<opaque>` (the holder's app, `cmd.Holder.App`, and
  today's 32 bytes of entropy in base64url, which has no `.`). `StateID` stays the digest
  of the whole state, so the store, the ten-minute expiry and `TakeState` do not change.
- `Deps.PublicURL` becomes two functions the root hands the module: `Callback(app)`,
  the app's redirect address (§10.1), and `Callbacks()`, every address the node's apps
  use. `Authorize` records `Callback(holder's app)` as the state's `RedirectURI`, as it
  records the one URL today, and the code exchange sends it back unchanged. `Register`
  lists `Callbacks()` in `redirect_uris`. The refusal `unavailable.public_url` stays
  for an app with neither address, naming both ways to give it one.
- `Callback` refuses a state whose prefix is not the taken state's holder's app
  (`not_found.connection_state`, as an unknown state is): a state cannot be steered to
  another app's tunnel and still be honoured.
- **A failure ends in a redirect.** Today a callback that fails after the state is
  taken returns the error, and `httpapi/connections.go` `connectionCallback` writes the
  error envelope, though `Callback` already returns the state's `ReturnTo` beside the
  error (`flow.go`: `return out, providerError(…)`). Since the edge relays only a
  redirect (§10.1), the route answers a failure with a `302` to `return_to` when the
  state named one, carrying the error in two query parameters added to it,
  `connection_error` (the error's code: `unavailable.connection_provider` for a
  provider's refusal, `domain.CodeConnectionProvider`, `req.invalid.params` for a redirect
  with no code, …) and `connection` (the connection's name),
  never the provider's `error_description` or the code. With no `return_to` (the state
  unknown or expired, or a flow begun without one) it answers the envelope as today;
  through the edge the browser then sees the edge's fixed page by the status. The same
  holds for a node reached directly, so a page that began a flow reads its outcome one
  way everywhere. `@arbor/client` and the console's flow read the two parameters (a
  `docs/console-handoff.md` row).
- No `response_mode=form_post`: the module sends none (`flow.go` builds the query of a
  code flow) and the route is a `GET`, so the callback is always a `GET` with a query.

### 13.6 The fleet id

A catalog method (`catalog.Config`, beside the tunables): `FleetID(ctx, candidate)`
inserts the candidate if no id is stored and returns the stored one, on every store
(memory, SQLite, Postgres, its contract test in `catalogtest`, its faults). The root
calls it at boot with a UUID it mints, and the node's views show it
(`/v1/admin/nodes`). It is a plane's record beside the kernel, not a kernel method.

### 13.7 The order

0. **Before U3: the session routes under their app** (the backlog row, which moves the
   route table, `@arbor/client`, the CLI, the console, the seeds and the tests in one
   change) **and the app name rule at publish** (§13.2). The protocol's own work, U1
   and U2, does not wait on them.
1. **U1, the contract.** `uplink`, `uplink/edge`, `uplink/uplinktest` with every edge
   check green against the reference edge; `arbor uplink-edge`. No node change.
2. **U2, the fleet id.** The catalog method on every store and its suite; the root's
   boot.
3. **U3, the reach and the client.** `catalog.Ingress.Uplink` on every catalog store
   and its suite, written through the draft; the publish's block under
   `capability.arbor:uplink` and its warning for a node with no edge (§6.1);
   `uplink/client`, the client checks green; the root's wiring per app with a marked
   ingress, with `--uplink-token`; the exposure derivation and the wrapper (§13.3); the
   node's warnings for a refused dial. A live run: a node on loopback behind the
   reference edge, a session opened and followed through it, the edge restarted
   mid-follow, the ingress unmarked and the socket drained.
4. **U4, the origin per app** (§13.4), with the card's URL checked through the tunnel.
5. **U5, the callback** (§13.5): the redirect address per app, both registered by a
   recipe that registers itself, the failure as a redirect; with the connections
   module's fake provider through the reference edge's forward and directly, on one
   node serving an app of each kind.
6. **U6, token acquisition** in place of `--uplink-token` (`docs/2026-11-11-design-identity.md`
   ID6, ID7).
7. **U7, the conformance command**, then Loa Edge Services' Worker run against it.

## 14. Left out

- Streams opened by the node (a node calling through the edge): a node calls out
  directly, and a need for it is a version 2 question.
- Flow control, priorities, trailers, HTTP upgrades through the tunnel (a caller's own
  WebSocket), `CONNECT`: none in version 1.
- An operator's routes through the tunnel (the edge's tokens as operators is a later
  row of `docs/tasks.md`); MCP served by the node (Arbor is an MCP client today and
  serves no MCP route); inbound mail (its route on the node is not designed).
- Large content by reference on the node's side (§9).
- An idempotency key on the native HTTP posts (§7.3), which would let the edge, or a
  caller, repeat a lost post safely.
- `Last-Event-ID` read by the tails, and an event id on the Agent2Agent stream (§7.1,
  §7.2).
- Any check by the client of a fleet's stores (§7.1): a fleet whose nodes keep their
  stream or trace store in memory is the drift view's to flag, not the Uplink's.

## 15. Open, for the owner

Nothing is open. Every question the draft asked, the changes the edge's review asked
for, and the five points its prototype measured in production (`uplink-review.md`,
"Results") are decided and folded into the body.
