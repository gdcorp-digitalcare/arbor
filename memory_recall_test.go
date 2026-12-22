package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// recallOutputs is every recall's result a session's steps recorded.
func recallOutputs(t *testing.T, r usecase.ReadLedgerResult) []string {
	t.Helper()
	var out []string
	for _, e := range r.Entries {
		if e.Entry != domain.EntryStep || e.Step == nil {
			continue
		}
		var items []domain.Item
		if json.Unmarshal(e.Step.Entries, &items) != nil {
			continue
		}
		for _, it := range items {
			if it.Type == domain.ItemFunctionCallResult && it.Name == "recall" {
				out = append(out, it.OutputText())
			}
		}
	}
	return out
}

// A recall after a remember in the same turn finds the note: in a later
// step of the turn, and in the same model response, whose calls run
// together (the loop runs a recall after a remember beside it).
func TestARecallAfterARememberInOneTurnFindsTheNote(t *testing.T) {
	for _, same := range []bool{true, false} {
		name := map[bool]string{true: "one response", false: "two steps"}[same]
		t.Run(name, func(t *testing.T) {
			n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
				remember := scripted.Call{Name: "remember", Args: map[string]any{"key": "pet", "text": "a cat called Mog"}}
				recall := scripted.Call{Name: "recall", Args: map[string]any{"key": "pet"}}
				switch {
				case same && !scripted.CalledSinceUser(req, "remember"):
					return scripted.Calls(remember, recall)
				case !same && !scripted.CalledSinceUser(req, "remember"):
					return scripted.Calls(remember)
				case !same && !scripted.CalledSinceUser(req, "recall"):
					return scripted.Calls(recall)
				}
				return scripted.Text("noted")
			}))
			app := n.Publish(restartApp)
			n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
			cust := n.Identity("cust", domain.AudienceCustomer)
			for i := 0; i < 8; i++ { // the calls of one response run together: more than once, to catch an order
				ses := n.OpenAs(cust, app, nil)
				table := n.Say(ses.Session.ID, "table", "remember my pet", cust)
				r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) > 0 })
				outs := recallOutputs(t, r)
				require.Len(t, outs, 1)
				assert.Contains(t, outs[0], "Mog", "the recall found the note remembered before it in the turn: %s", outs[0])
				assert.False(t, strings.Contains(outs[0], `"found":false`), outs[0])
			}
		})
	}
}
