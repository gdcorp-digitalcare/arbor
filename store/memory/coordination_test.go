package memory_test

import (
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
)

func TestCoordinationStore_Contract(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		return memory.NewCoordinationStore()
	})
}

// Each interface's group runs on a value that has only what the group
// declares: a kernel group on its own store type.
// (The memory store's fault hooks are out of reach through these values, so
// the scenarios that use them when present run without them here; Run
// above runs them with.)
func TestCoordinationStore_GroupsOnTheirInterfacesAlone(t *testing.T) {
	coordtest.SessionsGroup().Run(t, func(*testing.T) coordtest.SessionsStore {
		return struct{ coordtest.SessionsStore }{memory.NewCoordinationStore()}
	})
	coordtest.ActorsGroup().Run(t, func(*testing.T) coordtest.ActorsStore {
		return struct{ coordtest.ActorsStore }{memory.NewCoordinationStore()}
	})
	coordtest.ParticipantsGroup().Run(t, func(*testing.T) coordtest.ParticipantsStore {
		return struct{ coordtest.ParticipantsStore }{memory.NewCoordinationStore()}
	})
	coordtest.InboxGroup().Run(t, func(*testing.T) coordtest.InboxStore {
		return struct{ coordtest.InboxStore }{memory.NewCoordinationStore()}
	})
	coordtest.BindingsGroup().Run(t, func(*testing.T) coordtest.BindingsStore {
		return struct{ coordtest.BindingsStore }{memory.NewCoordinationStore()}
	})
	coordtest.ClaimsGroup().Run(t, func(*testing.T) coordtest.ClaimsStore {
		return struct{ coordtest.ClaimsStore }{memory.NewCoordinationStore()}
	})
	coordtest.StepsGroup().Run(t, func(*testing.T) coordtest.StepsStore {
		return struct{ coordtest.StepsStore }{memory.NewCoordinationStore()}
	})
	coordtest.LedgerGroup().Run(t, func(*testing.T) coordtest.LedgerStore {
		return struct{ coordtest.LedgerStore }{memory.NewCoordinationStore()}
	})
}

// The ledger's bytes are stored once and shared by a fork (coordtest
// LedgerBlobs), counted as the databases count their ledger_blob rows.
func TestLedgerBlobs(t *testing.T) {
	s := memory.NewCoordinationStore()
	coordtest.LedgerBlobs(t, s, s.BlobCount)
}

// An outbox row sent with no body keeps no ledger blob (coordtest
// OutboxNoBodyBlobs).
func TestAnOutboxRowWithNoBodyKeepsNoBlob(t *testing.T) {
	s := memory.NewCoordinationStore()
	coordtest.OutboxNoBodyBlobs(t, s, s.BlobCount)
}

// A store that is down answers every call unavailable, as a SQLite store
// whose database is closed and a Postgres store whose pool is closed do.
func TestCoordinationStore_Down(t *testing.T) {
	coordtest.RunDown(t, func(*testing.T) (domain.CoordinationStore, func()) {
		s := memory.NewCoordinationStore()
		return s, func() { s.Unavailable(true) }
	})
}
