// The ingress verification's tests in the root package
// (docs/2026-10-23-report-ingress-verification.md): an assumption of docs/2026-10-23-design-ingress.md
// §4 that V0 found red, turned green by I2 and moved from under the build
// tag ingress_red.

package arbor_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/apps"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

// A12, docs/2026-10-23-design-ingress.md §4: a replay of arbor-quality for the simulated
// user is opened at the user root and has it as its
// entry (§3.8: the simulated user's replay names "user"; a replay is the
// explicit open and carries no ingress). A simulated case is run with
// keep, so the user's replay is still there to read. (Before I2 the evals
// host's Open named no entrance, so the replay took the bundle's default,
// rubric, and the rubric root as its entry.)
func TestASimulatedUsersReplayIsOpenedAtTheUserRoot(t *testing.T) {
	n, app, _, _, ops := qualityNode(t, arbortest.WithResponder(simulatedModel), arbortest.WithArborOptions(arbor.WithAppSource(apps.Quality())))
	require.NoError(t, n.App.Boot(n.Ctx), "the test asks for the quality app at boot")
	qualityCase(t, n, app, ops, map[string]any{
		"name": "ann asks", "origin": map[string]any{}, "until": map[string]any{"kind": "rest"},
		"feed": map[string]any{"kind": "simulated", "items": []any{"hi, it is about my order"}, "persona": "Ann", "goal": "learn when order A1 ships"}})
	run, results := benchRun(t, n, app, ops, map[string]any{"keep": true})
	runID := run["id"].(string)
	require.Len(t, results, 1)
	res := results[0]
	require.NotNil(t, res.Simulated, "%+v", res)
	require.NotEmpty(t, res.Simulated.Session, "kept")

	var user *domain.Session
	for _, s := range arbortest.ReplaysOf(t, n, runID) {
		if s.ID == res.Simulated.Session {
			user = &s
		}
	}
	require.NotNil(t, user, "the user's replay is the run's")
	require.Equal(t, apps.QualityApp, user.App)
	require.Equal(t, quality.RoleUser, user.Labels["quality.role"])
	_, gateway := user.Labels["arbor.gateway"]
	assert.False(t, gateway, "no gateway is stamped")
	_, stamped := user.Labels[domain.LabelIngress]
	assert.False(t, stamped, "a replay is the explicit open: no ingress")
	// the kept replay is archived: its actors are read from the archive file
	svc := domain.WithIdentity(n.Ctx, arbor.QualityIdentity())
	caller, err := n.App.Callers.Session(svc, user.ID)
	require.NoError(t, err)
	snap, err := n.App.ReadSnapshot.Do(svc, caller, domain.SnapshotQuery{})
	require.NoError(t, err)
	entry := ""
	for _, a := range snap.Agents {
		if a.ID == user.EntryAgent {
			entry = a.Template()
		}
	}
	assert.Equal(t, "user", entry, "the simulated user's replay has the user root as its entry")
}
