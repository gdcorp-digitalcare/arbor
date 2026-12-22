package arbor_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// ledgerReads is the memory store recording each read of an actor's own
// ledger: its limit, and whether it walked back from the head.
type ledgerReads struct {
	*memory.CoordinationStore
	mu    sync.Mutex
	reads []ledgerRead
}

type ledgerRead struct {
	limit    int
	fromHead bool
}

func (s *ledgerReads) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	s.mu.Lock()
	s.reads = append(s.reads, ledgerRead{limit: limit, fromHead: backward && from <= 0})
	s.mu.Unlock()
	return s.CoordinationStore.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
}

func (s *ledgerReads) take() []ledgerRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.reads
	s.reads = nil
	return out
}

// A turn of a long conversation reads no history from the ledger (K-60): the
// context cache holds the epochs before the last one, and the runtime hands
// the turn the steps its resident committed at the last one
// (Activation.Prior), so the walk has nothing to read. Before the prior, the
// walk read the last epoch back from the head (one read of the first page,
// 16 entries; before 2026-11-20 a whole page of 200, 6 of them used).
func TestALongConversationsTurnReadsNoHistoryFromItsLedger(t *testing.T) {
	coord := &ledgerReads{CoordinationStore: memory.NewCoordinationStore()}
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") }),
		arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	app := n.PublishDir("examples/seed/03-labels")
	n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	say := func() {
		front := n.Say(ses.Session.ID, "front", "hello", cust)
		n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
		n.WaitQuiet(ses.Session.ID)
	}
	for range 60 { // past a whole page of the root's ledger: four entries a turn
		say()
	}
	coord.take()
	say()
	var head []int
	for _, r := range coord.take() {
		if r.fromHead {
			head = append(head, r.limit)
		}
	}
	assert.Empty(t, head, "the turn walked none of its history back from the head: the prior and the cache hold it")
}
