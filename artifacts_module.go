package arbor

import (
	"context"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	artmod "github.com/loaapp/arbor/module/artifacts"
	artmem "github.com/loaapp/arbor/module/artifacts/store/memory"
	artpg "github.com/loaapp/arbor/module/artifacts/store/postgres"
	artsqlite "github.com/loaapp/arbor/module/artifacts/store/sqlite"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The artifacts module (docs/2026-10-04-design-resource.md §4) is one of the node's
// standard modules: registered on every node with an artifact store, so
// every app may declare uses.artifacts, unless the composer registered
// another module of the name (WithModule). Its index lives beside the
// kernel's tables (ArtifactsStore); its content in the node's
// ArtifactStore.

// withArtifactsModule adds the artifacts module to mods, and returns it
// (nil when a composer gave its own, or the node keeps no artifacts).
func withArtifactsModule(ctx context.Context, mods []module.Module, stores Stores, clock domain.Clock) ([]module.Module, *artmod.Module, error) {
	for _, m := range mods {
		if m != nil && m.Name() == artmod.Name {
			return mods, nil, nil
		}
	}
	if stores.Artifacts == nil {
		return mods, nil, nil
	}
	store, err := ArtifactsStore(ctx, stores.Coord)
	if err != nil {
		return nil, nil, err
	}
	m := artmod.New(artmod.Deps{Store: store, Blobs: stores.Artifacts, Kernel: artifactsKernel{Sessions: stores.Coord, Settings: stores.Catalog}, Clock: clock})
	return append(append([]module.Module{}, mods...), m), m, nil
}

// ArtifactsStore is the artifacts module's store for a coordination store:
// its table in the same database (SQLite through the kernel store's
// handle, Postgres through its pool), each migrated here; in process for
// any other store (the in-memory profile, a test's wrapper).
func ArtifactsStore(ctx context.Context, coord domain.CoordinationStore) (artmod.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := artsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "artifacts"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := artpg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "artifacts"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return artmem.New(), nil
}
