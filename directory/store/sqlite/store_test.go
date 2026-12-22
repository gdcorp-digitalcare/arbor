package sqlite_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/directory/directorytest"
	"github.com/loaapp/arbor/directory/store/sqlite"
	"github.com/loaapp/arbor/domain"
	kernel "github.com/loaapp/arbor/store/sqlite"
)

// openKernel opens the node's store on a fresh file (the kernel's ":memory:"
// is one shared cache, which would leak rows between scenarios).
func openKernel(t *testing.T) *kernel.Store {
	t.Helper()
	k, err := kernel.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = k.DB().Close() })
	return k
}

func TestContract(t *testing.T) {
	directorytest.Run(t, func(t *testing.T) directory.Store {
		s, err := sqlite.New(openKernel(t).DB())
		require.NoError(t, err)
		return s
	})
}

func TestDown(t *testing.T) {
	directorytest.RunDown(t, func(t *testing.T) (directory.Store, func()) {
		db := openKernel(t).DB()
		s, err := sqlite.New(db)
		require.NoError(t, err)
		return s, func() { require.NoError(t, db.Close()) }
	})
}

func TestProgrammingError(t *testing.T) {
	directorytest.RunProgrammingError(t, func(t *testing.T) (directory.Store, func(t *testing.T)) {
		db := openKernel(t).DB()
		s, err := sqlite.New(db)
		require.NoError(t, err)
		return s, func(t *testing.T) {
			// SQLite keeps a text in an INTEGER column that is no number: the
			// store's Scan into an int64 fails in Go
			_, err := db.Exec(`UPDATE directory_identity SET created_at = 'oops'`)
			require.NoError(t, err)
		}
	})
}

func TestNew_Idempotent(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	t0 := directorytest.T0
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "c", Subject: "u_a", Name: "A", Audience: domain.AudienceCustomer, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}, t0))

	s, err = sqlite.New(db)
	require.NoError(t, err, "a second migration on one database")
	m, err := s.RedeemInvite(ctx, "c", "", t0.Add(time.Minute))
	require.NoError(t, err, "and it keeps what is there")
	assert.Equal(t, "A", m.Name)
}

// dumpInvite is every column of every invite row as text, plus the column names.
func dumpInvite(t *testing.T, db *sql.DB) (cols []string, text string) {
	t.Helper()
	rows, err := db.Query(`SELECT * FROM directory_invite`)
	require.NoError(t, err)
	defer rows.Close()
	cols, err = rows.Columns()
	require.NoError(t, err)
	var sb strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		for _, v := range vals {
			switch x := v.(type) {
			case []byte:
				sb.Write(x)
			case string:
				sb.WriteString(x)
			}
			sb.WriteString("|")
		}
	}
	require.NoError(t, rows.Err())
	return cols, sb.String()
}

// The invite table keeps the code's hash and never the code.
func TestInviteCodeIsKeptHashed(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	t0 := directorytest.T0
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "clear-code-xyz", Subject: "u_a", Audience: domain.AudienceCustomer, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}, t0))

	cols, text := dumpInvite(t, db)
	assert.Contains(t, cols, "code_hash")
	assert.NotContains(t, cols, "code")
	assert.Contains(t, text, directory.HashInviteCode("clear-code-xyz"))
	assert.NotContains(t, text, "clear-code-xyz")
}
