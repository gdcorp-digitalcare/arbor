package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The program seed 18's README shows: every page, the top three spenders,
// their names.
const seedRunProgram = `const spent = {};
for (let page = 1; page; ) {
  const { orders, next } = await tools.orders_page({ page });
  for (const o of orders) spent[o.customer] = (spent[o.customer] ?? 0) + o.total;
  page = next;
}
const top = Object.entries(spent).sort((a, b) => b[1] - a[1]).slice(0, 3);
const who = await Promise.all(top.map(([id]) => tools.customer_get({ id })));
return top.map(([, total], i) => ({ name: who[i].name, total }));`

// Seed 18: the analyst answers the README's question with one program of
// seven calls and returns what the README says it returns; the clerk is
// offered no run tool.
func TestSeedRunAnswersWithOneProgram(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, domain.RunToolName) {
			return scripted.Text(scripted.Last(req).OutputText())
		}
		return scripted.Calls(scripted.Call{Name: domain.RunToolName, Args: map[string]any{"code": seedRunProgram}})
	}))
	app := n.PublishDir("examples/seed/18-run")
	settings, err := arbor.ReadSettingsFile("examples/seed/18-run/settings.yaml")
	require.NoError(t, err)
	settings.App = app
	settings.Roles = map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}
	n.PutSettings(settings)

	ses := n.Open(app, nil)
	sid, analyst, clerk := ses.Session.ID, ses.Roots["analyst"], ses.Roots["clerk"]
	n.Say(sid, "analyst", "Who were last month's three biggest spenders, and what did each spend?", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, analyst)) == 1 })
	assert.Equal(t, `{"result":[{"name":"Chen Wei","total":1360},{"name":"Ada Brook","total":1120},{"name":"Ben Ortiz","total":1072}]}`, arbortest.Replies(r, analyst)[0])
	var inner []string
	for _, st := range r.Steps {
		if st.AgentID != analyst {
			continue
		}
		var raws []json.RawMessage
		_ = json.Unmarshal(st.Entries, &raws)
		for _, raw := range raws {
			var e runEntry
			if json.Unmarshal(raw, &e) == nil && e.Role == "run" && e.Kind == "call" && e.Phase == "done" {
				inner = append(inner, e.Name)
			}
		}
	}
	assert.Equal(t, []string{"orders_page", "orders_page", "orders_page", "orders_page", "customer_get", "customer_get", "customer_get"}, inner,
		"four pages and three customers, each a step entry")

	n.Say(sid, "clerk", "Who were last month's three biggest spenders?", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, clerk)) == 1 })
	clerkAsked := 0
	for _, req := range n.Model.Requests() {
		if strings.Contains(req.Instructions, "write one program") {
			continue // the analyst's
		}
		clerkAsked++
		for _, tool := range req.Tools {
			assert.NotEqual(t, domain.RunToolName, tool.Name, "the clerk is offered no run tool")
		}
	}
	assert.Positive(t, clerkAsked)
}
