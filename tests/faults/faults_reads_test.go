package faults_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/arbortest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The read sweep: the use cases behind an operator's and a participant's
// reads, each with any one of its store calls failing, then made under a
// done context (sweepCells). A read changes nothing, so the rule is the
// writing sweep's narrowed: the failure surfaces as the store's error
// (unavailable, retryable), or the read answers as it does with no fault,
// and the read made again answers the same. It covers the kernel reads no
// writing use case reaches (ListPartitions, FindSessions as a listing,
// TallySessions behind the Sessions view, SessionSnapshot behind the ledger,
// outbox and session reads).

// readCase is one read: prepare builds its world and returns the read,
// its answer as a string.
type readCase struct {
	name    string
	prepare func(t *testing.T, n *sweepNode) func(ctx context.Context) (string, error)
}

// answer is a read's result as compared across runs.
func answer(t *testing.T, v any, err error) (string, error) {
	t.Helper()
	if err != nil {
		return "", err
	}
	raw, merr := json.Marshal(v)
	require.NoError(t, merr)
	return string(raw), nil
}

// readWorld is the sweep app with one session that ran its boot turns and
// a counted message, quiet.
func readWorld(t *testing.T, n *sweepNode) (app, sid string) {
	t.Helper()
	app = publishSweep(t, n)
	sid = n.Open(app, nil).Session.ID
	counter := n.Say(sid, "counter", "count", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return arbortest.AgentOf(t, r, counter).Meter["units"] == 1 })
	n.WaitQuiet(sid)
	return app, sid
}

func readCases() []readCase {
	return []readCase{
		{"ListPartitions", func(t *testing.T, n *sweepNode) func(ctx context.Context) (string, error) {
			app, _ := readWorld(t, n)
			return func(ctx context.Context) (string, error) {
				v, err := n.App.ListPartitions.Do(arbortest.ServiceCaller.Context(ctx), app)
				return answer(t, v, err)
			}
		}},
		{"FindSessions", func(t *testing.T, n *sweepNode) func(ctx context.Context) (string, error) {
			app, _ := readWorld(t, n)
			return func(ctx context.Context) (string, error) {
				v, err := n.App.FindSessions.Do(arbortest.ServiceCaller.Context(ctx), domain.SessionFilter{App: app})
				return answer(t, v, err)
			}
		}},
		// the Sessions view: TallySessions (the oldest, then the counts, the
		// strip and the facets) and FindSessions' page, then each row's snapshot
		{"SessionsView", func(t *testing.T, n *sweepNode) func(ctx context.Context) (string, error) {
			app, _ := readWorld(t, n)
			return func(ctx context.Context) (string, error) {
				v, err := n.App.AppViews.Sessions(arbortest.ServiceCaller.Context(ctx), app, usecase.AppSessionsQuery{})
				return answer(t, v, err)
			}
		}},
		{"ReadLedger", func(t *testing.T, n *sweepNode) func(ctx context.Context) (string, error) {
			_, sid := readWorld(t, n)
			return func(ctx context.Context) (string, error) {
				v, err := arbortest.CallAs(arbortest.ServiceCaller.Context(ctx), n.App.ReadLedger.Coord, sid, "", n.App.ReadLedger.Do, usecase.ReadLedgerQuery{Limit: 1000})
				return answer(t, v, err)
			}
		}},
		{"ReadOutbox", func(t *testing.T, n *sweepNode) func(ctx context.Context) (string, error) {
			_, sid := readWorld(t, n)
			return func(ctx context.Context) (string, error) {
				v, err := arbortest.CallAs(arbortest.ServiceCaller.Context(ctx), n.App.ReadOutbox.Coord, sid, "", n.App.ReadOutbox.Do, usecase.ReadOutboxQuery{})
				return answer(t, v, err)
			}
		}},
		{"GetSession", func(t *testing.T, n *sweepNode) func(ctx context.Context) (string, error) {
			_, sid := readWorld(t, n)
			return func(ctx context.Context) (string, error) {
				v, err := arbortest.Call0(arbortest.ServiceCaller.Context(ctx), n.App.GetSession.Coord, sid, n.App.GetSession.Do)
				return answer(t, v, err)
			}
		}},
	}
}

func TestEveryStoreCallOfAReadMayFail(t *testing.T) {
	for _, c := range readCases() {
		t.Run(c.name, func(t *testing.T) {
			n := bootSweep(t)
			read := c.prepare(t, n)
			n.f.arm(-1)
			_, err := read(sweepCtx(n.Ctx))
			ops := n.f.recorded()
			n.f.disarm()
			require.NoError(t, err, "the read answers with no fault")
			require.NotEmpty(t, ops)
			t.Logf("%s makes %d calls: %s", c.name, len(ops), strings.Join(ops, " "))
			sweepCells(t, ops, func(t *testing.T, k int, op string, arm func(*faults)) {
				// the answer with no fault is this node's (two nodes order
				// their roots' boot turns each their own way)
				n := bootSweep(t)
				read := c.prepare(t, n)
				want, err := read(sweepCtx(n.Ctx))
				require.NoError(t, err)
				arm(n.f)
				got, err := read(sweepCtx(n.Ctx))
				n.f.disarm()
				if err == nil {
					assert.Equal(t, want, got, "%s failed and the read answered: as with no fault", op)
				} else {
					assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the store's error, not another: %v", err)
					assert.True(t, domain.IsRetryable(err), "unavailable is retryable: %v", err)
				}
				again, err := read(sweepCtx(n.Ctx))
				require.NoError(t, err, "the read made again answers")
				assert.Equal(t, want, again, "and answers as with no fault")
			})
		})
	}
}
