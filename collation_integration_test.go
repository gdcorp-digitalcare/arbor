//go:build integration

package arbor_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	catalogpg "github.com/loaapp/arbor/catalog/store/postgres"
	directorypg "github.com/loaapp/arbor/directory/store/postgres"
	artifactspg "github.com/loaapp/arbor/module/artifacts/store/postgres"
	codingpg "github.com/loaapp/arbor/module/coding/store/postgres"
	connectionspg "github.com/loaapp/arbor/module/connections/store/postgres"
	memorypg "github.com/loaapp/arbor/module/memory/store/postgres"
	outboundpg "github.com/loaapp/arbor/module/outbound/store/postgres"
	qualitypg "github.com/loaapp/arbor/module/quality/store/postgres"
	schedulespg "github.com/loaapp/arbor/module/schedules/store/postgres"
	secretspg "github.com/loaapp/arbor/secrets/store/postgres"
	"github.com/loaapp/arbor/store/integtest"
)

// TestEveryIDColumnOfEverySchemaHasItsKeysCollation creates every Postgres
// schema on one database, as a node's database holds them (the kernel's,
// the catalog's, the directory's, the secret plane's and each module's,
// each by its store's New), and holds every id column to its key's
// collation (integtest.CheckIDCollations, every entry of
// integtest.IDColumns present): a module's column that names a session or
// an actor has the kernel's key's collation, as a catalog column names
// the catalog's.
func TestEveryIDColumnOfEverySchemaHasItsKeysCollation(t *testing.T) {
	ctx := context.Background()
	pool := integtest.NewPool(t, pgAdminURL)
	for name, create := range map[string]func(context.Context, *pgxpool.Pool) error{
		"catalog":     func(ctx context.Context, p *pgxpool.Pool) error { _, err := catalogpg.New(ctx, p); return err },
		"directory":   func(ctx context.Context, p *pgxpool.Pool) error { _, err := directorypg.New(ctx, p); return err },
		"secrets":     func(ctx context.Context, p *pgxpool.Pool) error { _, err := secretspg.New(ctx, p); return err },
		"artifacts":   func(ctx context.Context, p *pgxpool.Pool) error { _, err := artifactspg.New(ctx, p); return err },
		"memory":      func(ctx context.Context, p *pgxpool.Pool) error { _, err := memorypg.New(ctx, p); return err },
		"connections": func(ctx context.Context, p *pgxpool.Pool) error { _, err := connectionspg.New(ctx, p); return err },
		"schedules":   func(ctx context.Context, p *pgxpool.Pool) error { _, err := schedulespg.New(ctx, p); return err },
		"outbound":    func(ctx context.Context, p *pgxpool.Pool) error { _, err := outboundpg.New(ctx, p); return err },
		"quality":     func(ctx context.Context, p *pgxpool.Pool) error { _, err := qualitypg.New(ctx, p); return err },
		"coding":      func(ctx context.Context, p *pgxpool.Pool) error { _, err := codingpg.New(ctx, p); return err },
	} {
		require.NoError(t, create(ctx, pool), "the %s schema", name)
	}
	integtest.CheckIDCollations(t, pool, integtest.IDColumns(), true)
}
