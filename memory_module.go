package arbor

import (
	"context"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	memmod "github.com/loaapp/arbor/module/memory"
	memmem "github.com/loaapp/arbor/module/memory/store/memory"
	mempg "github.com/loaapp/arbor/module/memory/store/postgres"
	memsqlite "github.com/loaapp/arbor/module/memory/store/sqlite"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/usecase"
)

// The memory module (docs/2026-10-04-design-resource.md §3) is every node's: a bundle
// declares `uses: { memory: … }` and its agents get remember, recall,
// forget and their notes in the tail. It brings its own storage, in the
// node's database when there is one: its own memory_ tables beside the
// kernel's, migrated here, after the kernel's, at node start.

// standardModules is the composer's modules plus the memory module over
// the node's database, unless the composer registered a module named
// memory itself (then that one is the node's and mem is nil).
func standardModules(ctx context.Context, given []module.Module, stores Stores, clock domain.Clock) ([]module.Module, *memmod.Module, error) {
	for _, m := range given {
		if m != nil && m.Name() == memmod.Name {
			return given, nil, nil
		}
	}
	store, err := MemoryStore(ctx, stores.Coord)
	if err != nil {
		return nil, nil, err
	}
	mem := memmod.New(store, clock)
	return append(append([]module.Module{}, given...), mem), mem, nil
}

// MemoryStore is the memory module's store for a coordination store: its
// tables in the same database (SQLite through the kernel store's handle,
// Postgres through its pool), each migrated here; in process for any other
// store (the in-memory profile, a test's wrapper).
func MemoryStore(ctx context.Context, coord domain.CoordinationStore) (memmod.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := memsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "memory"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := mempg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "memory"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return memmem.New(), nil
}

// partitionNotes is the memory module as the partitions listing counts
// notes (usecase.PartitionNotes).
type partitionNotes struct{ m *memmod.Module }

func (p partitionNotes) PartitionNotes(ctx context.Context, app string) ([]usecase.PartitionNoteCount, error) {
	counts, err := p.m.PartitionNotes(ctx, app)
	if err != nil {
		return nil, err
	}
	out := make([]usecase.PartitionNoteCount, 0, len(counts))
	for _, c := range counts {
		out = append(out, usecase.PartitionNoteCount{Partition: c.Partition, Notes: c.Notes, LastAt: c.LastAt})
	}
	return out, nil
}

// actorNotes is the memory module as the actor page reads it
// (usecase.SessionViews.Notes): the notes the actor sees, by the module's
// own visibility rule over the session's pinned declaration; nil for an
// app that does not use memory.
func actorNotes(m *memmod.Module) func(context.Context, domain.Session, domain.Agent) ([]usecase.ActorNote, error) {
	return func(ctx context.Context, s domain.Session, a domain.Agent) ([]usecase.ActorNote, error) {
		raw, ok := domain.ParamsOf(s).Uses[memmod.Name]
		if !ok {
			return nil, nil
		}
		d, err := memmod.Check(raw)
		if err != nil {
			return nil, err
		}
		notes, err := m.List(ctx, memmod.ActorViewer(scopeOf(s, a, "", memmod.Name)), d, "", "")
		if err != nil {
			return nil, err
		}
		out := make([]usecase.ActorNote, 0, len(notes))
		for _, n := range notes {
			out = append(out, usecase.ActorNote{Key: n.Key, Scope: n.Scope().String(), Owner: n.Owner, Description: n.Description, Text: n.Text,
				By: n.By, Version: n.Version, UpdatedAt: n.UpdatedAt})
		}
		return out, nil
	}
}
