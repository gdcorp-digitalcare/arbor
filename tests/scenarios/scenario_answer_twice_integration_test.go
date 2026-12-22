//go:build integration

package scenarios_test

import (
	"testing"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
)

// postgresShared is one Postgres database (embedded; the catalog in it)
// and one Redis (a miniredis) both nodes of a case share, beside the
// in-memory artifact store.
func postgresShared(t *testing.T) []arbor.Option {
	coord := integtest.NewCoordinationStore(t, pgAdminURL)
	eph, _ := integtest.NewEphemeralStore(t, arbortest.Start)
	return []arbor.Option{arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil)}
}

func TestAHeldCallAnsweredTwiceOnPostgres(t *testing.T) { runAnswerTwice(t, postgresShared) }
