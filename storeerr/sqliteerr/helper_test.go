package sqliteerr_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

// fail is a store's helper in the shape the stores' will take once they
// move onto the classifier: the class decides, the store maps its driver's
// answers, and anything else is internal.
func fail(ctx context.Context, op string, err error) error {
	if err == nil || domain.As(err) != nil {
		return err
	}
	switch class, se := sqliteerr.Classify(ctx, err); class {
	case storeerr.Unavailable:
		return domain.Unavailable("example sqlite: "+op, err)
	case storeerr.Driver:
		if se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE || se.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY {
			return domain.New(domain.CodeDuplicate, "example sqlite: "+op+": "+se.Error())
		}
	}
	return domain.Internal("example sqlite: "+op, err)
}

func TestAStoresHelperOverTheClassifier(t *testing.T) {
	ctx := context.Background()
	db, _ := fresh(t)

	_, err := db.Exec(`INSERT INTO p VALUES ('a', 9)`)
	de := domain.As(fail(ctx, "put", err))
	require.NotNil(t, de)
	assert.Equal(t, domain.CodeDuplicate, de.Code)
	assert.False(t, de.Retryable)

	var v int
	err = db.QueryRow(`SELECT n FROM p`).Scan(&v)
	de = domain.As(fail(ctx, "get", err))
	require.NotNil(t, de)
	assert.True(t, domain.HasCode(de, "internal"), "a Scan error is a bug: %s", de.Code)
	assert.False(t, de.Retryable)

	other, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "x.sqlite"))
	require.NoError(t, err)
	require.NoError(t, other.Close())
	_, err = other.Exec(`SELECT 1`)
	de = domain.As(fail(ctx, "get", err))
	require.NotNil(t, de)
	assert.True(t, domain.HasCode(de, "unavailable"), "a closed database: %s", de.Code)
	assert.True(t, de.Retryable)

	// a domain error the store's own code returned passes through
	refused := domain.New("not_found.thing", "no such thing")
	assert.Same(t, refused, fail(ctx, "get", refused))
}
