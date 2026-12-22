# 23 connections

A team desk where each person's own assistant reads their own Jira through
Atlassian's remote MCP server, with their own Atlassian authorization
(docs/scripting.md "Connections" and "Principals"). It builds on
`12-instances` (a root per participant) and `17-router` (a plain actor that
routes over a peer edge).

- `worker` is an agent instanced per participant (`.instance('participant')`)
  and bound to that person (`.principal('opener')`): one row per person, made
  the first time they post to it, whose MCP calls carry that person's token
  and no one else's. Its tools are the MCP server's (`.tools('jira.*')`).
- `desk` is a plain actor acting for the app. A person's message to it is sent
  on to their own worker (a send reaches an open instance only, so before
  they have one it tells them to post to `worker`). The `checkin` schedule's
  post wakes it with no person behind it, and it asks each present person's
  worker for their open issues: a turn acting for a person with no message
  from her.
- `uses: { connections: { jira: { provider: 'atlassian-mcp', scopes:
  ['read:jira:agent-interface', 'search:jira:agent-interface'] } } }` declares
  the connection by the app's own name; `as` is the default, `participant`.
  The scopes are the MCP server's permission groups for reading an issue and
  searching (`getJiraIssue`, `searchJiraIssuesUsingJql`;
  docs/live/connections-atlassian-2026-11-10.md §1), the least the workers
  need. A connection that declares none gets the provider's defaults: in the
  live test Atlassian granted twenty, `write:*` for Jira and Confluence among
  them (§8 there), which is why the publish warns
  (`connections.jira.scopes none`) when a declaration has no `scopes`. A change
  of scopes needs each person's new consent: revoke and connect again.

## What the environment needs

1. **The recipe.** Arbor ships `atlassian-mcp`, an `mcp` recipe of
   `https://mcp.atlassian.com/v2/mcp` (`arbor admin recipe get atlassian-mcp`).
   Nothing to complete: on the first authorize the node discovers Atlassian's
   authorization server and registers itself there (`arbor admin recipe
   register atlassian-mcp` does it ahead and shows the result).
2. **The node's public URL.** The callback Atlassian redirects the browser to
   is `--public-url` + `/v1/connections/callback`. Atlassian allows
   `http://127.0.0.1` and `http://localhost` on any port by default; any other
   origin needs HTTPS and an organization admin adding its domain (Atlassian
   Administration, Rovo, Rovo MCP server).
3. **The tools file** (`--tools tools.yaml`), the server by the recipe's URL
   exactly, so the node binds it to the app's `jira` connection:

   ```yaml
   mcp:
     - name: jira
       url: https://mcp.atlassian.com/v2/mcp
   ```

4. **A root key** for the secret plane (`--master-key-ref '${ARBOR_MASTER_KEY}'`,
   32 random bytes in base64), or the tokens are stored in clear and the node
   warns. The node reads it itself: no app's reference can (`--env-refs`
   never lists `ARBOR_*` or the root key's variable).
5. **Tokens bound to the team.** The session's partition is the caller's
   token's partition claim: `arbor admin token --subject alice --audience
   customer --partition n4`.

## What to do

1. Open the session as one person and join it as another (a second token,
   `arbor session join --session $SID --role user`).
2. Post to the desk ("hello"): it says to post to `worker` first.
3. Post to `worker` as the first person ("What are my open Jira issues?").
   Nobody has listed the server yet, so the worker has one tool,
   `jira.connect`; its call holds. The outbox (`arbor session outbox`, the
   console's session page) shows `call_waiting` with `connection: "jira"` and
   `url`, the authorize link, which only that person reads. Open it, consent,
   and Atlassian sends the browser back to the node's callback, which answers
   `connected jira`; the call runs again and the worker lists her issues.
4. Do the same as the second person: their search holds for them, they open
   their own link, and they see their own issues.
5. Post to the desk as either: it routes to their worker.
6. `arbor schedule resume checkin --app seed-connections`: within five
   minutes the desk asks each present person's worker; each answers its own
   person. `arbor schedule pause checkin` stops it.
7. `arbor connection list --app seed-connections --session $SID` as each
   person: `jira` connected. The ledger's `mcp.call` events carry `acted_for`,
   the person's subject; no token is anywhere in the ledger or the exchanges.
8. `arbor connection revoke jira --app seed-connections --session $SID --yes`: the
   person's next ask holds again.

With one Atlassian account, both people connect the same account: the proof
is that each holds a token of their own (two records, two MCP sessions, each
call acting for its person), not that the issues differ. With two accounts
(two browser profiles), each sees only their own issues.

The settings ship the schedule paused, so seeding this app calls nothing.
