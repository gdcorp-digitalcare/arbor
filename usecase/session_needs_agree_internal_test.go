package usecase

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The stores answer "needs me" in their own statement
// (domain.SessionNeedsMe, SessionFilter.NeedsMe); the views' sessionNeeds is
// the definition they must agree with: a session needs someone exactly when
// its list is not empty, and the state a view names is the domain's.
func TestSessionNeedsMeAgreesWithSessionNeeds(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	holding := []byte(`{"held":[{"call_id":"c1","tool":"ask"}]}`)
	lease := now.Add(time.Minute)
	agents := map[string][]domain.Agent{
		"none":           nil,
		"idle":           {{ID: "a", Status: domain.AgentRunning}},
		"held":           {{ID: "a", Status: domain.AgentRunning, Projection: holding}},
		"held child":     {{ID: "a", Status: domain.AgentRunning}, {ID: "b", ParentID: "a", Status: domain.AgentRunning, Projection: holding}},
		"parked":         {{ID: "a", Status: domain.AgentParked}},
		"parked child":   {{ID: "a", Status: domain.AgentRunning}, {ID: "b", ParentID: "a", Status: domain.AgentParked}},
		"closed, held":   {{ID: "a", Status: domain.AgentClosed, Projection: holding}},
		"a turn open":    {{ID: "a", Status: domain.AgentRunning, LeaseHolder: "n", LeaseExpiresAt: &lease, Epoch: 2, FinalEpoch: 1}},
		"parked + held":  {{ID: "a", Status: domain.AgentParked}, {ID: "b", ParentID: "a", Status: domain.AgentRunning, Projection: holding}},
		"a closing park": {{ID: "a", Status: domain.AgentClosing}},
	}
	for _, status := range []domain.SessionStatus{domain.SessionRunning, domain.SessionClosing, domain.SessionClosed, domain.SessionArchived} {
		for name, as := range agents {
			s := domain.Session{Status: status}
			assert.Equal(t, len(sessionNeeds(s, as, nil, nil)) > 0, domain.SessionNeedsMe(s, as), "%s, %s", status, name)
			assert.Equal(t, domain.SessionStateOf(s, as, now), sessionStateOf(s, as, now), "%s, %s", status, name)
		}
	}
}
