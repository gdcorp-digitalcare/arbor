package runtime

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// A resident whose lease is lost after its claim and before its turn starts
// (the renewal's verdict, a re-host's: lose) runs no turn: runTurn reads the
// mark under its lock and ends lease_lost, the behavior never called and the
// batch left unconsumed for whoever holds the lease next.
func TestAResidentLostBeforeItsTurnStartsRunsNoTurn(t *testing.T) {
	h, cc, _ := newCountingHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.node.hooks.turnStarting = func(id string) {
		if id != f.root.ID {
			return
		}
		h.node.mu.Lock()
		r := h.node.residents[id]
		h.node.mu.Unlock()
		h.node.lose(r)
	}
	h.start()
	seq := h.post(f, "hi", h.clock.Now())

	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndLeaseLost), end.Outcome)
	select {
	case <-h.beh.started:
		t.Fatal("the behavior ran a turn for a resident already lost")
	default:
	}
	assert.Empty(t, cc.calls(), "no commit reaches the store")
	assert.Equal(t, 0, processed(t, h, f, seq), "the batch stays for the lease's next holder")
}

// No resident leaves the table with its turn still running: unregister is
// its host's, after runTurn has returned. A resident unregistered while its
// turn runs (no path does: forced here) is logged at Error and told to
// Deps.UnregisteredInTurn, on which the runtime's and arbortest's harnesses
// fail the test.
func TestAResidentUnregisteredWithItsTurnRunningIsReported(t *testing.T) {
	told := make(chan string, 1)
	logs := &lockedBuffer{}
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Logger = slog.New(slog.NewTextHandler(logs, nil))
		d.UnregisteredInTurn = func(id string) { told <- id }
	})
	h.start()
	r := &resident{id: "a1", epoch: 3, turn: true, lostCh: make(chan struct{})}
	h.node.mu.Lock()
	h.node.residents[r.id] = r
	h.node.mu.Unlock()

	h.node.unregister(r)
	assert.Equal(t, "a1", recv(t, told, "the check fires"))
	assert.Contains(t, logs.String(), "level=ERROR")
	assert.Contains(t, logs.String(), "a resident left the table with its turn still running")

	// a resident between turns leaves quietly
	q := &resident{id: "a2", lostCh: make(chan struct{})}
	h.node.mu.Lock()
	h.node.residents[q.id] = q
	h.node.mu.Unlock()
	h.node.unregister(q)
	select {
	case id := <-told:
		t.Fatalf("%s reported though no turn ran", id)
	default:
	}
}
