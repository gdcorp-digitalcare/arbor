package arbor_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// cohortService stands in for seed 17's experiments service: GET /cohort
// answers cohort "b" and counts who asked.
type cohortService struct {
	mu       sync.Mutex
	sessions []string // the session query of each call
}

func (c *cohortService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/cohort" {
		http.NotFound(w, r)
		return
	}
	c.mu.Lock()
	c.sessions = append(c.sessions, r.URL.Query().Get("session"))
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"cohort":"b"}`))
}

func (c *cohortService) calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sessions...)
}

type routerSeed struct {
	n     *arbortest.Node
	coord *memory.CoordinationStore
	svc   *cohortService
	app   string
}

// newRouterSeed publishes examples/seed/17-router on a node that allows
// loopback addresses (--http-allow), its settings pointing the
// experiments endpoint at the stand-in.
func newRouterSeed(t *testing.T) *routerSeed {
	t.Helper()
	s := &routerSeed{coord: memory.NewCoordinationStore(), svc: &cohortService{}}
	srv := httptest.NewServer(s.svc)
	t.Cleanup(srv.Close)
	s.n = arbortest.New(t, arbortest.WithConfig(allowLoopback),
		arbortest.WithArborOptions(arbor.WithStores(s.coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if strings.HasPrefix(req.Instructions, "Give two short reasons") {
				return scripted.Text("careful: " + scripted.LastUserText(req))
			}
			return scripted.Text("quick: " + scripted.LastUserText(req))
		}))
	s.app = s.n.PublishDir("examples/seed/17-router")
	settings, err := arbor.ReadSettingsFile("examples/seed/17-router/settings.yaml")
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:8795", settings.HTTP["experiments"].URL, "the seed's settings name the stand-in's address")
	settings.HTTP["experiments"] = domain.HTTPEndpointSettings{URL: srv.URL}
	s.n.PutSettings(settings)
	return s
}

// delivered is the user messages the session's ledger shows reaching each
// agent.
func delivered(r usecase.ReadLedgerResult) map[string]int {
	out := map[string]int{}
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) && e.FromAgent != "" {
			out[e.ToAgent]++
		}
	}
	return out
}

// checkIns is the check_in messages the router sent itself, and how many
// it has processed.
func checkIns(r usecase.ReadLedgerResult, router string) (sent, processed int) {
	for _, e := range r.Entries {
		if e.Kind != "check_in" || e.ToAgent != router {
			continue
		}
		switch e.Entry {
		case "message":
			sent++
		case "processed":
			processed++
		}
	}
	return sent, processed
}

// Seed 17: the router asks the experiments service once per conversation,
// keeps the cohort in its state and a label, queues a check_in for itself
// ten minutes on, and forwards every user message to the cohort's agent
// over a peer edge. A second conversation asks for its own cohort.
func TestSeedRouterRoutesByARecordedDecision(t *testing.T) {
	s := newRouterSeed(t)
	n := s.n
	user := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(user, s.app, nil)
	sid := ses.Session.ID
	roots := n.Roots(sid) // careful and quick are internal: the open answers router alone
	router, careful, quick := roots["router"], roots["careful"], roots["quick"]
	require.NotEmpty(t, router)

	n.Say(sid, "router", "which plan suits me?", user)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, careful)) == 1 })
	n.Say(sid, "router", "and the price?", user)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, careful)) == 2 })

	assert.Equal(t, []string{sid}, s.svc.calls(), "one request to /cohort for two messages")
	assert.Equal(t, "b", r.Session.Labels["cohort"], "the session's label")
	assert.Equal(t, map[string]int{careful: 2}, delivered(r), "both messages reached the same agent, the cohort's")
	assert.Empty(t, arbortest.Replies(r, quick))
	var state struct {
		Cohort string `json:"cohort"`
		Routed int    `json:"routed"`
	}
	for _, a := range r.Agents {
		if a.ID == router {
			require.NoError(t, json.Unmarshal(a.State, &state))
		}
	}
	assert.Equal(t, "b", state.Cohort)
	assert.Equal(t, 2, state.Routed)

	sent, processed := checkIns(r, router)
	assert.Equal(t, 1, sent, "a check_in queued for the router\n%s", arbortest.Dump(r))
	assert.Equal(t, 0, processed, "not due yet")
	n.Clock.Advance(11 * time.Minute)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { _, p := checkIns(r, router); return p == 1 })
	assert.Len(t, s.svc.calls(), 1, "the check_in asks nothing")

	other := n.OpenAs(user, s.app, nil)
	n.Say(other.Session.ID, "router", "hello", user)
	n.WaitLedger(other.Session.ID, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, n.Roots(other.Session.ID)["careful"])) == 1
	})
	assert.Equal(t, []string{sid, other.Session.ID}, s.svc.calls(), "a second conversation gets its own cohort call")
}

// A crash between the call and the step's end: the call's record commits,
// the turn's own commit fails (the node died there), and the resumed turn
// reads the recorded answer instead of asking the service again.
func TestSeedRouterDoesNotAskAgainAfterACrash(t *testing.T) {
	s := newRouterSeed(t)
	n := s.n
	user := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(user, s.app, nil)
	sid := ses.Session.ID
	roots := n.Roots(sid)
	router, careful := roots["router"], roots["careful"]
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(r.Steps) >= 1 })
	failed := false
	s.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		if failed || c.AgentID != router || !c.Out.Done {
			return false
		}
		failed = true
		return true
	}, errors.New("the node died here"))

	n.Say(sid, "router", "which plan suits me?", user)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, careful)) == 1 })
	require.True(t, failed, "the turn's commit was refused once")
	assert.Equal(t, []string{sid}, s.svc.calls(), "the resumed turn did not call the service again\n%s", arbortest.Dump(r))
	assert.Equal(t, "b", r.Session.Labels["cohort"])
	assert.Equal(t, map[string]int{careful: 1}, delivered(r), "routed once")
}
