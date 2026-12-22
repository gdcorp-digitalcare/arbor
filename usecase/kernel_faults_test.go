package usecase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// armed records what a use case armed and disarmed (domain.KernelFaults),
// and whether the session already stood when it was armed.
type armed struct {
	coord  *memory.CoordinationStore
	armed  map[string]domain.Intercepts
	stood  map[string]bool
	disarm []string
}

func newArmed(coord *memory.CoordinationStore) *armed {
	return &armed{coord: coord, armed: map[string]domain.Intercepts{}, stood: map[string]bool{}}
}

func (a *armed) Arm(sessionID string, rows domain.Intercepts) {
	a.armed[sessionID] = rows
	_, err := a.coord.GetSession(context.Background(), sessionID)
	a.stood[sessionID] = err == nil
}

func (a *armed) Disarm(sessionID string) {
	a.disarm = append(a.disarm, sessionID)
	delete(a.armed, sessionID)
}

// refusingWrites is the store with the writes of a session refused.
type refusingWrites struct{ *memory.CoordinationStore }

func (refusingWrites) ForkSession(context.Context, domain.ForkCmd, time.Time) (domain.Session, error) {
	return domain.Session{}, domain.Unavailable("refused", nil)
}

func (refusingWrites) ImportSession(context.Context, domain.ImportCmd, time.Time) (domain.Session, error) {
	return domain.Session{}, domain.Unavailable("refused", nil)
}

func (refusingWrites) CreateSession(context.Context, domain.Session, []domain.Agent, []domain.Message, []domain.Binding) error {
	return domain.Unavailable("refused", nil)
}

// A replay's kernel rows (kernel:<fault>, docs/2026-10-21-design-eval.md §10) are
// armed with the node's chaos decorator (domain.KernelFaults, a --dev
// node's) before the session is written, so its first step is already
// under them: a fork's, an import's and a fresh replay's alike, the kernel
// rows alone and keyed by the session written; a table without one arms
// nothing; a write the store refuses disarms what it armed. With no
// decorator (any node not --dev) the row is refused unavailable.intercept.
func TestKernelRowsAreArmedBeforeTheReplayIsWritten(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid := created.Session.ID
	at := forkPointOf(t, e, sid)
	faults := newArmed(e.coord)
	table := []domain.Intercept{{Cutpoint: "tool", Mode: "live"}, {Cutpoint: "kernel:commit", Mode: "fault", Every: 2}, {Cutpoint: "kernel:lease", Mode: "fault", After: 3}}
	kernel := domain.Intercepts(table).Kernel()

	fork := e.forker(false)
	fork.Faults = faults
	res, err := call(as(employee), fork.Coord, sid, "", fork.Do, usecase.ForkSessionCmd{At: at, Replay: true, Intercepts: table})
	require.NoError(t, err)
	assert.Equal(t, kernel, faults.armed[res.Session.ID], "the kernel rows, keyed by the fork")
	assert.False(t, faults.stood[res.Session.ID], "armed before the fork was written")
	assert.Equal(t, domain.Intercepts(table), domain.InterceptsOf(res.Session.Params), "the whole table on the session")

	imp := e.importer(false)
	imp.Faults = faults
	ir, err := imp.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(fileOf(t, e, sid, at)), Kind: domain.SessionReplay, Intercepts: table})
	require.NoError(t, err)
	assert.Equal(t, kernel, faults.armed[ir.Session.ID])
	assert.False(t, faults.stood[ir.Session.ID])

	create := e.create
	create.Faults = faults
	cr, err := create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), Kind: domain.SessionReplay, Intercepts: table})
	require.NoError(t, err)
	assert.Equal(t, kernel, faults.armed[cr.Session.ID])
	assert.False(t, faults.stood[cr.Session.ID])
	require.Len(t, faults.armed, 3)

	// no kernel row: nothing armed
	res, err = call(as(employee), fork.Coord, sid, "", fork.Do, usecase.ForkSessionCmd{At: at, Replay: true, Intercepts: table[:1]})
	require.NoError(t, err)
	assert.NotContains(t, faults.armed, res.Session.ID)

	// a write the store refuses disarms what was armed
	refusing := refusingWrites{e.coord}
	fork.Coord, imp.Coord, create.Coord = refusing, refusing, refusing
	_, err = call(as(employee), fork.Coord, sid, "", fork.Do, usecase.ForkSessionCmd{At: at, Replay: true, Intercepts: table})
	require.Error(t, err)
	require.Len(t, faults.disarm, 1)
	assert.NotContains(t, faults.armed, faults.disarm[0], "the refused fork's rows are dropped")
	_, err = imp.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(fileOf(t, e, sid, at)), Kind: domain.SessionReplay, Intercepts: table})
	require.Error(t, err)
	require.Len(t, faults.disarm, 2)
	_, err = create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), Kind: domain.SessionReplay, Intercepts: table})
	require.Error(t, err)
	require.Len(t, faults.disarm, 3)
	assert.Len(t, faults.armed, 3, "only the replays that stand stay armed")

	// no decorator: refused, naming --dev
	for _, err := range []error{
		func() error {
			_, err := call(as(employee), e.forker(false).Coord, sid, "", e.forker(false).Do, usecase.ForkSessionCmd{At: at, Replay: true, Intercepts: table})
			return err
		}(),
		func() error {
			_, err := e.importer(false).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(fileOf(t, e, sid, at)), Kind: domain.SessionReplay, Intercepts: table})
			return err
		}(),
		func() error {
			_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), Kind: domain.SessionReplay, Intercepts: table})
			return err
		}(),
	} {
		require.True(t, domain.HasCode(err, domain.CodeInterceptUnavailable), "%v", err)
		assert.Contains(t, domain.As(err).Reason, "--dev")
	}
}
