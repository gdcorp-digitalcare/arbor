package arbor_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/connections/fakemcp"
	"github.com/loaapp/arbor/usecase"
)

// Seed 23 (examples/seed/23-connections), the Atlassian live test's app
// (docs/2026-11-10-design-connections.md §9 N4, docs/live/connections-atlassian-2026-11-10.md),
// end to end on the in-memory stores and SQLite against the in-process
// fake MCP server standing in for Atlassian's: the environment's
// atlassian-mcp recipe pointed at the fake, a tools file naming the
// server jira by the recipe's URL, the seed's settings as shipped.

const seedSearch = "jira.searchJiraIssuesUsingJql"

// seedConnResponder is the workers' model: search the person's issues
// (connecting first when the server's tools are not known yet), then
// answer with what the search returned.
func seedConnResponder(req model.Request) scripted.Reply {
	if !strings.Contains(req.Instructions, "Jira assistant") {
		return scripted.Text("ok")
	}
	switch {
	case scripted.Offers(req, seedSearch) && !scripted.CalledSinceUser(req, seedSearch):
		return scripted.Calls(scripted.Call{Name: seedSearch, Args: map[string]any{"jql": "assignee = currentUser() AND statusCategory != Done"}})
	case scripted.Offers(req, "jira.connect") && !scripted.CalledSinceUser(req, "jira.connect"):
		return scripted.Calls(scripted.Call{Name: "jira.connect", Args: map[string]any{}})
	}
	return scripted.Text("answer: " + scripted.LastOutput(req))
}

func newSeedConnections(t *testing.T, stores func(t *testing.T) []arbortest.Option) (*n3E2E, domain.AppSettings) {
	t.Helper()
	var n *arbortest.Node
	fm := fakemcp.New(nodeClock{&n})
	fm.SetIssues("alice@work", fakemcp.JiraIssue{Key: "ALI-1", Summary: "Alice's login bug", Status: "In Progress"},
		fakemcp.JiraIssue{Key: "ALI-2", Summary: "Alice's release notes", Status: "To Do"})
	fm.SetIssues("bob@work", fakemcp.JiraIssue{Key: "BOB-7", Summary: "Bob's flaky test", Status: "In Progress"})
	tools := filepath.Join(t.TempDir(), "tools.yaml")
	require.NoError(t, os.WriteFile(tools, []byte("mcp:\n  - name: jira\n    url: "+fakemcp.MCPURL+"\n"), 0o600))
	conns := hostMux{"auth.mcp.fake.invalid": fm.Transport(), "mcp.fake.invalid": fm.Transport()}
	opts := append(stores(t),
		arbortest.WithResponder(seedConnResponder),
		arbortest.WithConfig(func(c *arbor.Config) { c.PublicURL, c.Tools = "http://127.0.0.1:8791", tools }),
		arbortest.WithArborOptions(arbor.WithConnectionsTransport(conns), arbor.WithMCPTransport(fm.Transport())))
	n = arbortest.New(t, opts...)
	e := &n3E2E{n: n, fm: fm}
	e.ctlr = &connE2E{n: n}

	// the shipped recipe, as the node loaded it at boot, then pointed at
	// the fake: the run's `arbor admin recipe set atlassian-mcp --url`
	shipped, err := n.App.Stores.Catalog.GetConnectionRecipe(n.Ctx, "atlassian-mcp")
	require.NoError(t, err)
	assert.Equal(t, "https://mcp.atlassian.com/v2/mcp", shipped.URL)
	r := fakemcp.Recipe("atlassian-mcp")
	r.Note = shipped.Note
	require.NoError(t, n.App.Stores.Catalog.PutConnectionRecipe(n.Ctx, r))

	e.app = n.PublishDir("examples/seed/23-connections")
	settings, err := arbor.ReadSettingsFile("examples/seed/23-connections/settings.yaml")
	require.NoError(t, err)
	require.Equal(t, e.app, settings.App)
	return e, settings
}

// Two people in one session, each through their own worker, each
// connecting their own account from the hold's link and each seeing only
// their own issues; the desk greeting a person and routing her to her
// worker; the check-in schedule waking the desk, which asks each present
// person's worker for their open issues with no message from them; a
// revoke, and the next ask holding again. No token anywhere.
func TestSeedConnectionsEachPersonTheirOwnJira(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e, settings := newSeedConnections(t, stores)
			n := e.n
			check, ok := settings.Schedules["checkin"]
			require.True(t, ok, "the seed's settings arm the check-in")
			require.True(t, check.Paused, "shipped paused: the run resumes it")
			assert.Equal(t, "n4", check.Partition)
			assert.Equal(t, domain.ScheduleOverlapAllow, check.Overlap)
			check.Paused = false
			settings.Schedules["checkin"] = check
			n.PutSettings(settings)

			alice := n.IdentityIn("n4", "cust-alice", domain.AudienceCustomer)
			bob := n.IdentityIn("n4", "cust-bob", domain.AudienceCustomer)
			e.sid = n.OpenAs(alice, e.app, nil).Session.ID
			code, body := e.ctlr.call(t, bob.Token, http.MethodPost, "/v1/apps/"+e.app+"/sessions/"+e.sid+"/participants", map[string]any{"role": "user"})
			require.Equal(t, http.StatusCreated, code, "%v", body)

			// the desk greets: her worker is not open yet
			n.Say(e.sid, "desk", "hello", alice)
			e.waitReply(t, alice, "worker")

			// alice asks her own worker; nobody has listed the server, so it
			// offers jira.connect, which holds for her with the link
			aw := n.Say(e.sid, "worker", "What are my open Jira issues?", alice)
			held := e.waitHeld(t, alice, "jira", 1)
			assert.Equal(t, map[string]any{"participant": "p1"}, held["to"])
			link, _ := held["url"].(string)
			require.True(t, strings.HasPrefix(link, fakemcp.Issuer+"/authorize?"), "%v", held)
			assert.Contains(t, link, "redirect_uri=http%3A%2F%2F127.0.0.1%3A8791%2Fv1%2Fconnections%2Fcallback", "the node's public callback")
			for _, w := range waiting(e, bob) {
				assert.Nil(t, w["url"], "bob never reads alice's link")
			}
			back, err := e.fm.Consent(link, "alice@work")
			require.NoError(t, err)
			resp, text := e.ctlr.callback(t, back)
			require.Equal(t, http.StatusOK, resp.StatusCode, text)
			assert.Contains(t, text, "connected jira")
			e.waitReply(t, alice, "ALI-1")
			code, list := e.ctlr.call(t, alice.Token, http.MethodGet, "/v1/apps/"+e.app+"/connections?session="+e.sid, nil)
			require.Equal(t, http.StatusOK, code, "%v", list)
			assert.Equal(t, []any{"read:jira:agent-interface", "search:jira:agent-interface"}, connStatusOf(t, list, "jira")["scopes"],
				"the declared read scopes asked for and granted, not the provider's defaults")

			// bob: the listing is known, his search holds for him
			bw := n.Say(e.sid, "worker", "What are my open Jira issues?", bob)
			require.NotEqual(t, aw, bw)
			bheld := e.waitHeld(t, bob, "jira", 1)
			assert.Equal(t, map[string]any{"participant": "p2"}, bheld["to"])
			back, err = e.fm.Consent(bheld["url"].(string), "bob@work")
			require.NoError(t, err)
			resp, text = e.ctlr.callback(t, back)
			require.Equal(t, http.StatusOK, resp.StatusCode, text)
			e.waitReply(t, bob, "BOB-7")

			// the desk routes a person's message to her own worker now
			n.Say(e.sid, "desk", "Anything new on my issues?", alice)
			e.n.WaitLedger(e.sid, func(r usecase.ReadLedgerResult) bool { return searchesBy(r)[aw] >= 2 })
			e.waitReply(t, alice, "ALI-2")

			// the check-in: the schedule wakes the desk, which asks each
			// present person's worker; each searches as its person
			sched := n.App.Schedules
			sched.Pass(n.Ctx)
			n.Clock.Advance(15*time.Minute + time.Minute)
			sched.Pass(n.Ctx)
			read, err := n.App.ReadSchedules.Do(n.Ctx, e.app)
			require.NoError(t, err)
			require.Len(t, read.Schedules, 1)
			require.NotNil(t, read.Schedules[0].LastRun)
			require.Equal(t, domain.ScheduleFired, read.Schedules[0].LastRun.Outcome, read.Schedules[0].LastRun.Error)
			assert.Equal(t, e.sid, read.Schedules[0].LastRun.Session, "into the running session")
			n.Kick()
			led := n.WaitLedger(e.sid, func(r usecase.ReadLedgerResult) bool {
				s := searchesBy(r)
				return s[aw] >= 3 && s[bw] >= 2
			})
			e.waitReply(t, bob, "BOB-7")
			acted := map[string][]string{}
			for _, c := range events(led, "mcp.call") {
				if c["tool"] == "searchJiraIssuesUsingJql" {
					who, _ := c["acted_for"].(string)
					acted[c["_agent"].(string)] = append(acted[c["_agent"].(string)], who)
				}
			}
			assert.Equal(t, []string{"cust-alice", "cust-alice", "cust-alice"}, acted[aw], "every search of hers acted for her")
			assert.Equal(t, []string{"cust-bob", "cust-bob"}, acted[bw], "every one of his for him")
			for _, r := range replies(e, alice) {
				assert.NotContains(t, r, "BOB-", "alice never sees bob's issues")
			}
			for _, r := range replies(e, bob) {
				assert.NotContains(t, r, "ALI-", "bob never sees alice's")
			}

			// two participant-scope records, one per person, never a value
			recs, err := n.App.SecretPlane.List(n.Ctx, domain.AppScope(e.app), true)
			require.NoError(t, err)
			var scopes []string
			for _, rec := range recs {
				if rec.Name == "jira" {
					scopes = append(scopes, string(rec.Scope))
				}
			}
			assert.ElementsMatch(t, []string{string(domain.ParticipantScope(e.app, "cust-alice")), string(domain.ParticipantScope(e.app, "cust-bob"))}, scopes)

			// alice revokes; her next ask holds again, bob's still runs
			code, body = e.ctlr.call(t, alice.Token, http.MethodDelete, "/v1/apps/"+e.app+"/connections/jira?session="+e.sid, nil)
			require.Equal(t, http.StatusOK, code, "%v", body)
			n.Say(e.sid, "worker", "And now?", alice)
			e.waitHeld(t, alice, "jira", 2)
			e.assertNoTokens(t)
		})
	}
}

// Seed 23 declares the MCP server's read scopes, so its publish carries no
// warning that the provider's defaults apply (the live test's finding:
// with none, Atlassian granted twenty, write among them).
func TestSeedConnectionsDeclaresItsReadScopes(t *testing.T) {
	e, _ := newSeedConnections(t, e2eStores["memory"])
	_, m, err := usecase.ReadReleaseManifest{Catalog: e.n.App.Stores.Catalog}.Do(e.n.Ctx, e.app, "")
	require.NoError(t, err)
	decls, err := m.Connections()
	require.NoError(t, err)
	assert.Equal(t, []string{"read:jira:agent-interface", "search:jira:agent-interface"}, decls["jira"].Scopes)
	recipes, err := e.n.App.Stores.Catalog.ListConnectionRecipes(e.n.Ctx)
	require.NoError(t, err)
	blocking, warnings := catalog.CheckConnections(m, recipes)
	assert.Empty(t, blocking)
	assert.Empty(t, warnings, "no connections.jira.scopes none")
}

// searchesBy is how many searches each worker's MCP calls made.
func searchesBy(r usecase.ReadLedgerResult) map[string]int {
	out := map[string]int{}
	for _, c := range events(r, "mcp.call") {
		if c["tool"] == "searchJiraIssuesUsingJql" {
			out[c["_agent"].(string)]++
		}
	}
	return out
}
