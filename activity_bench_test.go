package arbor_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The link's cost on a long session (docs/2026-11-10-design-activity.md §8): a
// session of activityBenchTurns requests, closed, then view/ledger's first
// page and the step read of its last step, read again and again. Run with
// go test -run '^$' -bench ActivityLink -benchtime 50x .
const activityBenchTurns = 200

func activityBenchSession(b *testing.B) (*arbortest.Node, string, string, int64) {
	n, app := activityDeskNode(b, func(req model.Request) scripted.Reply {
		return scripted.Text("answer to " + scripted.LastUserText(req))
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	var desk string
	for i := 0; i < activityBenchTurns; i++ {
		desk = n.Say(ses.Session.ID, "desk", fmt.Sprintf("question %d", i), cust)
		want := i + 1
		n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) >= want })
	}
	n.WaitQuiet(ses.Session.ID)
	arbortest.CloseAndWait(b, n, ses.Session.ID, arbortest.ServiceCaller)
	r := n.Ledger(ses.Session.ID)
	var steps int64
	for _, e := range r.Entries {
		if e.Entry == domain.EntryStep {
			steps++
		}
	}
	return n, app, ses.Session.ID, steps
}

func BenchmarkActivityLinkLedgerView(b *testing.B) {
	n, app, sid, _ := activityBenchSession(b)
	token := activityOps(n).Token
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		code, body := arbortest.HTTP(b, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger", token, nil)
		require.Equal(b, http.StatusOK, code, string(body))
	}
}

func BenchmarkActivityLinkStepRead(b *testing.B) {
	n, app, sid, steps := activityBenchSession(b)
	token := activityOps(n).Token
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		code, body := arbortest.HTTP(b, n, http.MethodGet, fmt.Sprintf("/v1/apps/%s/sessions/%s/view/ledger/%d", app, sid, steps), token, nil)
		require.Equal(b, http.StatusOK, code, string(body))
	}
}
