# Live run: connections against Atlassian's remote MCP server (2026-11-10)

The checklist for the N4 proof (`docs/connections-design.md` §9 "N4"): a fresh node, the
`atlassian-mcp` recipe, seed 23 (`examples/seed/23-connections`), two people in one session
each connecting their own Atlassian account from the hold's link and each seeing only their
own Jira issues, and a schedule-woken turn acting for a person through her worker. The main
session runs every command; the owner clicks "connect" twice in a browser. Fill in each
**Observed** line as you go; a step whose observation differs from **Expect** is a finding
for §8 below, never a reason to edit the code mid-run.

No secret value is written here or anywhere else: the run names environment variables and
files, never their contents. Never `cat` a token file; pass it with `$(cat …)` inside a
command, or by `--token-file` where a command takes one.

## 1. What Atlassian documents (read 2026-11-10)

Read from Atlassian's public documentation and its MCP server's public issue tracker, with
no request to the server itself. Where the documents are silent, the item says so and the
run observes it.

| fact | what the sources say | source |
|---|---|---|
| The endpoint | `https://mcp.atlassian.com/v2/mcp`, "recommended for all clients"; `https://mcp.atlassian.com/v1/mcp/authv2` and `https://mcp.atlassian.com/v1/mcp` "still supported" (v1 is moved to v2's tools automatically); `?tools=all` on v2 is for gateways that want the whole list flat and paginated. The SSE endpoint (`/v1/sse`) is unsupported after 2026-06-30. | [Getting started](https://developer.atlassian.com/cloud/rovo-mcp/guides/getting-started/), [atlassian/atlassian-mcp-server README](https://github.com/atlassian/atlassian-mcp-server) |
| The transport | Streamable HTTP: the README's own client line is `claude mcp add --transport http atlassian https://mcp.atlassian.com/v2/mcp`; HTTPS, TLS 1.2 or later. | [README](https://github.com/atlassian/atlassian-mcp-server) |
| Authentication | OAuth 2.1 ("the primary authentication mechanism"), the token sent as `Authorization: Bearer <access_token>`; an API token (Basic, or a service account's Bearer key) only when an organization admin enables it. Tokens are per user and "typically consented for a specific cloud ID (site)". | [Authentication and authorization](https://developer.atlassian.com/cloud/rovo-mcp/guides/authentication-and-authorization/), [Configuring OAuth 2.1](https://developer.atlassian.com/cloud/rovo-mcp/guides/configuring-oauth-2-1/) |
| Dynamic client registration | Yes, and the only way for an OAuth client: the server "exclusively uses" OAuth 2.1 with DCR (RFC 7591); a client made in the developer console is not accepted (the open request for bring-your-own OAuth apps, ROVO-870, is "Gathering Interest"). Since 2026-05-27 the authorization server is Atlassian Identity; custom clients must not cache a `client_id` or a discovery document from before. | [ROVO-870](https://jira.atlassian.com/browse/ROVO-870), [Atlassian Rovo MCP OAuth Updates](https://community.atlassian.com/forums/Atlassian-Remote-MCP-Server/Atlassian-Rovo-MCP-OAuth-Updates/ba-p/3227514) |
| Protected-resource metadata (RFC 9728) | Published at the path-inserted well-known URL: for `/v1/mcp/authv2` it is `https://mcp.atlassian.com/.well-known/oauth-protected-resource/v1/mcp/authv2`, also named by the 401's `WWW-Authenticate: … resource_metadata=`. It names an authorization server with a path, `https://auth.atlassian.com/<tenant id>`. A report of 2026-09-02 says `/v1/mcp` answers its 401 with no metadata reference, so `/v1/mcp/authv2` (or v2) is the endpoint discovery works on. The v2 endpoint's metadata path is not written down anywhere: by RFC 9728 it is `https://mcp.atlassian.com/.well-known/oauth-protected-resource/v2/mcp`, which the run confirms (step 5). | [atlassian-mcp-server#205](https://github.com/atlassian/atlassian-mcp-server/issues/205) |
| Authorization server metadata (RFC 8414) | At the path-inserted URL `https://auth.atlassian.com/.well-known/oauth-authorization-server/<tenant id>` (and the path-appended one), its `registration_endpoint` under the tenant path (`…/<tenant id>/dcr/register`), `authorization_endpoint` `https://auth.atlassian.com/authorize`, `token_endpoint` `https://auth.atlassian.com/oauth/token`. Until 2026-08/10 its `issuer` was the bare `https://auth.atlassian.com` (and the root `mcp.atlassian.com` document's `https://cf.mcp.atlassian.com`), which strict clients refuse; the 2026-10-23 comment reports both path-scoped documents now answer the full tenant issuer. The ID token's `iss` is still the bare origin (Arbor reads no ID token). The issue is still open. | [atlassian-mcp-server#205](https://github.com/atlassian/atlassian-mcp-server/issues/205), [opencode#39332](https://github.com/anomalyco/opencode/issues/39332) |
| PKCE, resource indicator | S256 PKCE is reported supported; the `resource` parameter (RFC 8707) is not documented either way. Arbor always sends both. | [Scalekit's write-up](https://www.scalekit.com/blog/atlassian-mcp-server) (secondary) |
| Redirect URIs | Governed by the organization's Rovo MCP server domain rules, which "only apply to tools connecting via OAuth 2.1" and decide "which client origins can receive OAuth 2.1 redirects and tokens". Allowed by default: Atlassian-supported domains, among them `localhost` and `127.0.0.1` over HTTP, any port, any path. "`http://` is only valid for `localhost` or `127.0.0.1`"; anything else needs HTTPS and, unless it is a supported partner domain, an admin adding it (Atlassian Administration, Rovo, Rovo MCP server, domains). So `http://127.0.0.1:8791/v1/connections/callback` is allowed by default; a tunnel's `https://…trycloudflare.com` is not until an admin allows it. | [Available Atlassian Rovo MCP server domains](https://support.atlassian.com/security-and-access-policies/docs/available-atlassian-rovo-mcp-server-domains/), [Getting started](https://developer.atlassian.com/cloud/rovo-mcp/guides/getting-started/) |
| Scopes the Jira tools need | Permission groups, each a scope: `read_jira` → `read:jira:agent-interface` (`getJiraIssue`, `getJiraCurrentUser`, `listJiraProjects`, …), `search_jira` → `search:jira:agent-interface` (`searchJiraIssuesUsingJql`), `write_jira` → `write:jira:agent-interface`; `delete_jira` and `manage_jira` are off until an admin enables them. Common tools: `atlassianUserInfo` (who the token is), `getAccessibleAtlassianResources` (the sites and their `cloudId`). The consent screen decides the apps and scopes; a change of scopes needs a new consent. The `<action>:jira-work` scopes are the REST API's (the `atlassian` oauth2 recipe), not the MCP server's. | [Supported tools](https://developer.atlassian.com/cloud/rovo-mcp/guides/supported-tools/), [Configuring OAuth 2.1](https://developer.atlassian.com/cloud/rovo-mcp/guides/configuring-oauth-2-1/) |
| Token lifetime, refresh | Not documented for the MCP server. The run records `expires_at` from the token answer (step 9) and whether a refresh token came (`refresh` in the status). | none |
| The consent block | An OAuth consent that fails with a redirect or consent error is most often the organization's domain rules or its authentication setting; the fix is the admin's, on the Rovo MCP server settings page. | [Fix OAuth consent block](https://support.atlassian.com/rovo/kb/fix-oauth-consent-block-for-atlassian-rovo-mcp-server-in-atlassian-cloud/) |

What this changed in the code (N4's first commit):

- The shipped `atlassian-mcp` recipe's URL is `https://mcp.atlassian.com/v2/mcp` (it was
  `…/v1/mcp`, which N2 left for N4 to confirm, and whose 401 is reported to carry no metadata).
  If discovery fails on v2 (step 5), the fallback is `https://mcp.atlassian.com/v1/mcp/authv2`,
  whose metadata is documented; the tools file's `url` must then be the same string, because
  the MCP source binds a server to the recipe by its exact URL.
- A test of discovery against Atlassian's documented shape (an issuer with a path, its
  metadata at the path-inserted URL, its registration under the path; the bare-origin issuer
  refused with both named): `TestRegisterAgainstAnIssuerWithAPath`. It passed on the built
  code; nothing in discovery had to change.

What the facts leave for the run to watch:

- **The issuer check.** Arbor refuses a metadata `issuer` that is not the authorization
  server's URL (RFC 8414 §3.3), as the strict clients of #205 did. If step 5 answers
  `names issuer "https://auth.atlassian.com", not "https://auth.atlassian.com/<tenant>"`,
  Atlassian has regressed; record it, and stop the run there (relaxing the check is a
  decision for the owner, not a run-time edit).
- **No `scope` is sent.** Arbor sends the declaration's scopes on authorize, and seed 23
  declares none, so Atlassian's registered client's defaults apply. Arbor does not read the
  metadata's `scopes_supported` or the 401's `scope` (the MCP spec's suggestion when the
  client has none of its own). If the consent screen offers no Jira, or the tools listed
  after it lack `searchJiraIssuesUsingJql`, record it; the seed's declaration then gains
  `scopes: ['read:jira:agent-interface', 'search:jira:agent-interface']` (a redeploy).
- **The resource indicator.** Arbor sends `resource=https://mcp.atlassian.com/v2/mcp` on
  authorize, token and refresh. A refusal naming `resource` or `invalid_target` is a finding.
- **The cloud ID.** A token is consented for one site; with one account that sees several
  sites the model calls `getAccessibleAtlassianResources` first (the worker's instructions say
  so).

## 2. Before the run

- [ ] Main has the N4 merge, and `bin/arbor` is built from it (`make build`). The run uses
  the repository's binary, `$REPO/bin/arbor`, below written `arbor`.
- [ ] The owner has an Atlassian Cloud site with Jira and at least one issue assigned to him
  that is not done; for the two-account variant (§5), a second Atlassian account on the same
  site with an issue of its own, signed in in a second browser profile.
- [ ] The site's organization allows OAuth 2.1 for the Rovo MCP server and its domain rules
  still allow `http://127.0.0.1` (the default; Atlassian Administration, Rovo, Rovo MCP
  server). If an admin removed the localhost entries, §3's tunnel is the way.
- [ ] No other node on port 8791: `lsof -nP -iTCP:8791 -sTCP:LISTEN` prints nothing. The
  owner's play node (8787) and the design-kit node (8790) are not touched.

Every command below runs from `$N4`, a directory outside any project (so no `arbor.yaml` and
no `.env` is picked up by accident), in one shell with these set:

```sh
export REPO=/Users/rclayton/Development/loaapp/arbor
export N4="$TMPDIR/arbor-n4-2026-11-10"         # fresh: delete it first if it exists
export N4_URL=http://127.0.0.1:8791
export ARBOR_DATA_DIR="$N4/data"                # every command's data dir: never ~/.arbor
export PATH="$REPO/bin:$PATH"
umask 077
mkdir -p "$N4/data" && cd "$N4"
# Two keys for this run only, never printed, never written to a file:
export ARBOR_SECRET="$(openssl rand -base64 32)"       # signs the run's tokens (serve and admin token read it)
export ARBOR_MASTER_KEY="$(openssl rand -base64 32)"   # the secret plane's root key (--master-key-ref)
```

The model is the gateway the play node uses; its three values (`CLOUDFLARE_ACCOUNT_ID`,
`CLOUDFLARE_GW_ID`, `CLOUDFLARE_GW_API_TOKEN`) come from the repository's `.env`, which the
node loads with `--env-file` and resolves in the `${…}` references; nothing here repeats them.

The tools file, the MCP server by the recipe's URL exactly (so the node binds it to the app's
declared `jira` connection):

```sh
cat > "$N4/tools.yaml" <<'YAML'
mcp:
  - name: jira
    url: https://mcp.atlassian.com/v2/mcp
YAML
```

## 3. The node

```sh
nohup arbor serve --env-file "$REPO/.env" \
  --listen 127.0.0.1:8791 --tls off --public-url "$N4_URL" \
  --data-dir "$N4/data" --auth local,jwt --no-quality-app \
  --tools "$N4/tools.yaml" --master-key-ref '${ARBOR_MASTER_KEY}' \
  --behavior script --model '@cf/qwen/qwen3-30b-a3b-fp8' --model-api chat \
  --model-base-url 'https://gateway.ai.cloudflare.com/v1/${CLOUDFLARE_ACCOUNT_ID}/${CLOUDFLARE_GW_ID}/workers-ai/v1' \
  --model-header 'cf-aig-authorization=Bearer ${CLOUDFLARE_GW_API_TOKEN}' --model-idle-timeout 2m \
  > "$N4/serve.log" 2>&1 &
echo $! > "$N4/serve.pid"
curl -s -o /dev/null -w '%{http_code}\n' "$N4_URL/healthz"
```

**Expect:** `200`; the log has no `secrets are stored in clear` warning (the root key
resolved) and lists the tools file's server `jira`. Stop the node only by its pid
(`kill "$(cat "$N4/serve.pid")"`), never by name.
**Observed:**

`--auth local,jwt` on a loopback listen trusts a request with no credentials as the local
operator, so the owner's browser can watch the console at `$N4_URL/ui/` without a sign-in;
everything the run does as a person goes with that person's token. No bootstrap is needed;
for a managed admin identity instead, start with `--auth users,local,jwt` and mint its setup
link with `arbor admin bootstrap --base "$N4_URL" > "$N4/setup-url.txt"` (open it, never
print it).

**If Atlassian refuses the http redirect** (the consent page or the registration says the
redirect URI or the domain is not allowed): the callback must be HTTPS on a domain the
organization allows. Run a tunnel, `cloudflared tunnel --url http://127.0.0.1:8791`, which
prints `https://<words>.trycloudflare.com`; have an organization admin add that origin to the
Rovo MCP server's domains; restart the node (same data dir) with `--public-url
https://<words>.trycloudflare.com` **and `--auth jwt`** (through a tunnel every request
arrives from loopback, so `local` would trust the internet as the operator); then register
again (§4), since the registered redirect URI changed.

The tokens of the run, each into a file and never printed (customers bound to the team `n4`,
the partition the seed's sessions take from the token):

```sh
arbor admin token --subject n4-ops --audience employee --scope admin:write --scope sessions:read_all --ttl 12h > "$N4/ops.token"
arbor admin token --subject alice --audience customer --partition n4 --ttl 12h > "$N4/alice.token"
arbor admin token --subject bob --audience customer --partition n4 --ttl 12h > "$N4/bob.token"
ops()    { arbor "$@" --server "$N4_URL" --token "$(cat "$N4/ops.token")"; }                     # the operator's
person() { local who=$1; shift; arbor "$@" --server "$N4_URL" --token "$(cat "$N4/$who.token")"; }   # alice's or bob's
```

Always `--server` and `--token` as flags: the session, connections and schedules commands
outside a project read only the flags (`ARBOR_SERVER` and `ARBOR_TOKEN` in the environment
would leave them on the local default, the owner's play node's port). The token is in that
command's argv for its life; this is a single-user machine.

## 4. The recipe

```sh
ops admin recipe get atlassian-mcp
ops admin recipe set atlassian-mcp --kind mcp --url https://mcp.atlassian.com/v2/mcp --note "N4 live run 2026-11-10"
ops admin recipe register atlassian-mcp
```

**Expect:** the `get` shows the shipped template: `kind: mcp`, `url:
https://mcp.atlassian.com/v2/mcp`, `shipped: true`, `complete: true`, no `client`. The `put`
makes it the admin's (`shipped` gone). The `register` answers the recipe with a `client`:
`client_id` (Atlassian's, a dynamic registration), `issuer`
`https://auth.atlassian.com/<tenant id>`, `authorize_url`
`https://auth.atlassian.com/authorize`, `token_url` `https://auth.atlassian.com/oauth/token`,
`registration_url` ending `/dcr/register`, and `revoke_url` if Atlassian's metadata names one.
The node's log has `connections: registered with an MCP server's authorization server`.
**Observed:**

What a refusal means and what to do (record it either way):

| the register answers | it means | do |
|---|---|---|
| `the MCP server's protected-resource metadata is not where the spec puts it (… answered 404)` | v2 publishes no RFC 9728 metadata at `/.well-known/oauth-protected-resource/v2/mcp` | fall back to the documented endpoint: `ops admin recipe set atlassian-mcp --url https://mcp.atlassian.com/v1/mcp/authv2`, the same URL in `tools.yaml`, restart the node (§3), register again |
| `names resource "…", not the recipe's url` | the metadata's `resource` is another spelling of the server | record the spelling; put the recipe's and the tools file's URL to exactly it, restart, register again |
| `names issuer "https://auth.atlassian.com", not "https://auth.atlassian.com/<tenant>"` | Atlassian's issuer bug (#205) is back | stop the run: a finding (§8) |
| `does not offer PKCE with S256` | the metadata lacks `code_challenge_methods_supported` | stop: a finding |
| `refused to register this node (…)` or `offers no dynamic client registration` | Atlassian refused the registration (the redirect URI's domain, or DCR off for the org) | the words after the code say which; the domain: §3's tunnel; anything else: a finding (no developer-console client works with this server) |
| `unavailable.connection_provider` | a network failure or a 5xx | retry once; then a finding |

## 5. The seed and the session

```sh
ops seed --dir "$REPO/examples/seed" --only 23-connections
ops release capabilities latest --app seed-connections
```

**Expect:** `seed-connections  v1  http://127.0.0.1:8791/ui/apps/seed-connections` (the build,
the settings `examples/seed/23-connections/settings.yaml`, which give the role map `user:
[customer, employee]`, the budget and the paused `checkin` schedule, and a revision with
them; no model block, so the node's `--model` applies). The capabilities list the connection
`jira`, recipe `atlassian-mcp`, `present`, holder `participant`.
**Observed:**

```sh
SID=$(person alice session open --app seed-connections)
echo "$SID"
person bob session join --session "$SID" --role user
```

**Expect:** a session id; its roots `desk` and `worker` on stderr; the join prints `p2` (alice
is `p1`). `ops session get --session "$SID"` shows partition `n4`, two participants.
**Observed:**

Who the two people are. The node's holders are the two Arbor identities, `alice` and `bob`,
whatever Atlassian account each connects. **One Atlassian account** (both links opened in
the same browser profile; Atlassian may skip the consent screen the second time): proves two
token records, two MCP sessions and every call acting for its own person, with the same issues
on both sides. **Two Atlassian accounts** (alice's link in the profile signed in as the first,
bob's in the second): proves that too, and that each person sees only their own issues. Do the
second if a second account exists.

## 6. The flow

Each read of the outbox below is as the person: what they see.

1. **The desk.** `person alice session send --session "$SID" --root desk "hello"`
   **Expect:** `person alice session outbox --session "$SID" | jq -c 'select(.kind=="reply") | .payload.text'`
   ends with the desk's `Hello p1. Your own Jira assistant is the worker root: …`.
   **Observed:**
2. **Alice asks her worker.** `person alice session send --session "$SID" --root worker "What are my open Jira issues?"`
   **Expect:** within a model call, the worker calls `jira.connect` (the only jira tool before
   anyone connected) and the call holds:
   `person alice session outbox --session "$SID" | jq -c 'select(.kind=="call_waiting") | .payload | {connection, to, prompt, url_present: (.url != null)}'`
   prints `{"connection":"jira","to":{"participant":"p1"},"prompt":"connect jira","url_present":true}`.
   The same read person bob shows no `url` (`person bob session outbox … | jq 'select(.kind=="call_waiting") | .payload.url'` is
   `null` or nothing). The console's session page shows the waiting call where it renders
   `call_waiting` (the handoff's "connect jira" item, if built). The node's log shows the
   discovery and, had §4 not registered, the registration.
   **Observed:**
3. **The first click.** Hand the owner alice's link, read only into his browser, never into
   this document (its `state` is a bearer for ten minutes):
   `person alice session outbox --session "$SID" | jq -r 'select(.kind=="call_waiting" and .payload.connection=="jira") | .payload.url' | tail -1 | pbcopy`.
   The owner pastes it in the browser (the first profile), signs in to Atlassian if asked,
   picks the site if asked, and approves.
   **Expect:** the browser lands on `http://127.0.0.1:8791/v1/connections/callback?code=…&state=…`
   and reads `connected jira` (plain text). Then the worker's call is answered, the tools are
   listed (the `jira.connect` result names them; look for `jira.searchJiraIssuesUsingJql`,
   `jira.getAccessibleAtlassianResources`, `jira.atlassianUserInfo`), the worker searches
   (calling `getAccessibleAtlassianResources` first for the `cloudId`) and replies:
   `person alice session outbox --session "$SID" | jq -r 'select(.kind=="reply") | .payload.text' | tail -1`
   is the count of alice's open issues and their keys and summaries.
   If the link expired (ten minutes): `person alice connection authorize jira --app seed-connections --session "$SID" --json | jq -r .url | pbcopy`
   mints a fresh one; its callback answers the waiting call all the same.
   **Observed:** (the consent screen's apps and scopes; the tools listed; the reply)
4. **Bob.** `person bob session send --session "$SID" --root worker "What are my open Jira issues?"`
   **Expect:** the listing is known now, so his worker calls `jira.searchJiraIssuesUsingJql`
   (or `getAccessibleAtlassianResources`) directly, and it holds for him: a `call_waiting`
   with `"to":{"participant":"p2"}` in bob's outbox, its `url` in his alone. Copy it the same
   way (`person bob …`) and hand it to the owner for the second click (the second profile for two
   accounts). The callback reads `connected jira`; bob's reply lists his issues.
   **Observed:**
5. **The desk routes.** `person alice session send --session "$SID" --root desk "Anything new on my issues?"`
   **Expect:** the desk replies `Sent to your own assistant, worker[p1]: …`; alice's worker
   searches again and replies to her alone (bob's outbox has no new reply).
   **Observed:**
6. **The schedule.** `ops schedule resume checkin --app seed-connections`, then
   `ops schedule list --app seed-connections --json | jq '.schedules[0] | {armed, paused, next_run, last_run}'`
   until `last_run.outcome` is `fired` (at most five minutes), then
   `ops schedule pause checkin --app seed-connections`.
   **Expect:** `last_run.session` is `$SID` (the partition's running session, `overlap:
   allow`); the desk's reply `Check-in 1: asked 2 assistant(s).`; each worker searched as its
   person with no message from them, each reply in its person's outbox only.
   **Observed:**

## 7. The checks after

```sh
"$REPO/scripts/live/connections-check.sh" --explain        # what each check reads
"$REPO/scripts/live/connections-check.sh" --session "$SID" \
  --holder alice="$N4/alice.token" --holder bob="$N4/bob.token" \
  --data-dir "$N4/data" --log "$N4/serve.log" "$N4_URL" "$N4/ops.token"
```

**Expect:** every line `PASS`: the node; the session; alice's and bob's `jira` connected (each
status line with `expires_at` and the scopes Atlassian granted); two participant-scope
records, `app/seed-connections/participant/alice/jira` and `…/bob/jira`, no value; the
`mcp.call` events, each `holder=participant` with `acted_for=alice` for alice's worker and
`acted_for=bob` for bob's (the schedule's turn's calls among them); no `access_token`,
`refresh_token`, `Bearer `, `client_secret` or JWT in the ledger, any exchange, the database
or the log. A FAIL on `eyJ` in an exchange may be a JWT in an issue's own text: look at the
hit before calling it a leak. `Bearer ` counts only with a value after it: a reference (`Bearer ${NAME}`,
`Bearer secret:<name>`, the model configuration's header in the pinned params) and a bare
prefix are exempt (since N5; `--explain` says so, and `--scan <file>` shows what a file holds).
**Observed:** (paste the script's output)

The same by hand, where a check needs a second look:

```sh
person alice connection list --app seed-connections --session "$SID"     # jira connected, expires_at, scopes; never a token
person bob   connection list --app seed-connections --session "$SID"
ops admin secret list --scope app/seed-connections --under             # the two records, versions, no value
ops admin recipe get atlassian-mcp                                     # the registered client, no secret
/usr/bin/grep -c -e access_token -e 'Bearer ' -e eyJ "$N4/serve.log"   # 0
```

**Revoke, and the hold again.**

```sh
person alice connection revoke jira --app seed-connections --session "$SID" --json
person alice session send --session "$SID" --root worker "And now?"
```

**Expect:** the revoke answers `{"name":"jira","holder":"participant","at_provider":…}`
(`true` when Atlassian's metadata named a revocation endpoint, else `false` and only the record
is removed); `ops admin secret list --scope app/seed-connections --under` shows bob's record
alone; alice's next search holds again with a fresh `call_waiting` and link (her MCP session
closed: the seam had no token for her). Bob's worker still answers him. Leave the hold to time
out, or click it to end with both connected.
**Observed:**

**The token's life.** From the listing: `expires_at` minus `obtained_at` is Atlassian's
access-token lifetime; `refresh` held or not shows whether a refresh token came. If the run
lasts past `expires_at`, the next call refreshes (the log's refresh line; `obtained_at`
moves) or, refused, the connection reads `expired` and the next call holds.
**Observed:**

Then stop the node by its pid, and keep `$N4` (the log and the database) until §8 is written;
delete it after. Nothing of the run reaches `~/.arbor`.

## 8. What happened

Run 2026-11-10, 08:34 to 09:05 Pacific, first on a fresh node on port 8791 (discovery and
registration), then on the owner's play node (port 8787, wiped the same morning onto main
`520c0780`) for the people's flow. The owner clicked both links. No code was changed mid-run.

- **Discovery and registration on `https://mcp.atlassian.com/v2/mcp` worked first time.** The
  protected-resource metadata was at the path-inserted well-known URL, it named a tenant-path
  issuer (`https://auth.atlassian.com/<tenant>`), the authorization-server document matched it
  (the issuer bug of #205 did not show), S256 was offered, dynamic registration answered a
  client id, and the metadata named a revocation endpoint (`/oauth/revoke`). Registered twice
  (both nodes), both times in under a second.
- **The consent granted far more than the app needs.** Seed 23 declared no scopes, so Atlassian
  applied its defaults: twenty scopes, among them `write:*:agent-interface` for Jira,
  Confluence, goals and projects, and `offline_access`. The finding: a connection should
  declare the scopes it needs (`read:jira:agent-interface`, `search:jira:agent-interface` here),
  and Arbor should warn at publish when a connection to a recipe declares none.
- **The token.** Lifetime eight hours (`expires_at` minus `obtained_at`). `offline_access` was
  granted and the status shows `refresh: null`: whether a refresh token came is the next thing to
  read from the record, not the status (the status never carries token material); the refresh
  path was not exercised in a 30-minute run.
- **The resource indicator** (`resource=https://mcp.atlassian.com/v2/mcp` on authorize and
  token) was accepted silently.
- **Both people, each their own.** Each worker's `jira.connect` held for its own person with a
  link only that person could read; the callback answered the call; the tools listed; each
  worker called `getAccessibleAtlassianResources` then `searchJiraIssuesUsingJql` and replied to
  its person alone (the other's outbox carried no such reply). The model handled the `cloudId`
  without prompting. With one Atlassian account for both, the two records, the two MCP sessions
  and the per-person `acted_for` were proven; "each sees only their own issues" needs two
  accounts and was not.
- **The schedule-woken turn.** `checkin` fired into the running session (`overlap: allow`), the
  desk asked both workers, each searched as its person with no message from them, each
  replied in its person's outbox only.
- **The checks.** The verification script passed every check but one false positive: the
  ledger's `Bearer ` hit is the model configuration's header *reference*
  (`Bearer ${CLOUDFLARE_GW_API_TOKEN}`) in the session's pinned params, never a value; the
  script should exempt `${…}` references. Two participant-scope records without values; four
  `mcp.call` events each naming whom it acted for; no token in the exchanges, the database, the
  artifacts or the log.
- **Revoke and the hold again.** Alice's revoke answered `at_provider: true` (Atlassian's
  revocation endpoint accepted it) and removed her record alone; her next plain message got a
  plain answer (the model chose no tool), and an explicit Jira question held again on the real
  tool (`jira.searchJiraIssuesUsingJql`) with a fresh link. Bob's worker kept answering.
- **Clean-up.** Nothing of the session's contents is written here or anywhere in the repository:
  the session was terminated, archived with `--force` and purged, both connections revoked at
  the provider, and both people's secret scopes destroyed (`key_destroyed: true`).
- **Found beside the run:** the old console's session page crashed on
  `GET /v1/admin/sessions/{id}/outbound` because it still read `gateways` where the API has said
  `ingresses` since the exposure design; fixed in the three places that read it (listed in the
  console handoff). The operator cannot terminate a session through the API (the terminate
  route is a participant's with the `terminate` action; the creator's token worked); an
  operator's terminate is a gap to record.
