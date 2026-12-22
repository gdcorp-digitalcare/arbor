package sqliteerr_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

// The store's pragmas (store/sqlite's open), on the driver it registers.
const pragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"

// started is a SQL function a long statement calls on every row: the first
// call says the statement is running (so a cancel lands during it, not
// before), with no sleep.
var (
	startedOnce sync.Once
	startedCh   = map[int64]chan struct{}{}
	startedMu   sync.Mutex
)

func registerStarted(t *testing.T) {
	startedOnce.Do(func() {
		require.NoError(t, sqlite.RegisterScalarFunction("storeerr_started", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			key := args[0].(int64)
			startedMu.Lock()
			if ch, ok := startedCh[key]; ok {
				close(ch)
				delete(startedCh, key)
			}
			startedMu.Unlock()
			return int64(1), nil
		}))
	})
}

func open(t *testing.T, path, extra string) *sql.DB {
	t.Helper()
	dsn := "file:" + path + "?" + pragmas
	if extra != "" {
		dsn += "&" + extra
	}
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func fresh(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "db.sqlite")
	db := open(t, path, "")
	_, err := db.Exec(`CREATE TABLE p (n TEXT PRIMARY KEY, v INTEGER UNIQUE)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO p VALUES ('a', 1)`)
	require.NoError(t, err)
	return db, path
}

// expect classifies a real error under ctx and checks its class; the line
// it logs (CASE|name|%T|%v|class) is the package doc's table.
func expect(t *testing.T, ctx context.Context, name string, err error, want storeerr.Class) *sqlite.Error {
	t.Helper()
	require.Error(t, err, "%s: no error was produced", name)
	got, se := sqliteerr.Classify(ctx, err)
	t.Logf("CASE|sqlite|%s|%T|%v|%s", name, err, err, got)
	require.Equal(t, want, got, "%s: %T %v", name, err, err)
	if got == storeerr.Driver {
		require.NotNil(t, se, "%s: Driver hands back SQLite's error", name)
	} else {
		require.Nil(t, se, "%s: only Driver hands back an error", name)
	}
	return se
}

func TestNilIsInternalAndNoError(t *testing.T) {
	got, se := sqliteerr.Classify(context.Background(), nil)
	require.Equal(t, storeerr.Internal, got)
	require.Nil(t, se)
}

func TestClosedDatabase(t *testing.T) {
	ctx := context.Background()
	db, _ := fresh(t)
	stmt, err := db.Prepare(`SELECT v FROM p WHERE n = ?`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	_, err = db.Exec(`INSERT INTO p VALUES ('b', 2)`)
	expect(t, ctx, "closed db: Exec", err, storeerr.Unavailable)
	_, err = db.Query(`SELECT v FROM p`)
	expect(t, ctx, "closed db: Query", err, storeerr.Unavailable)
	var v int
	err = db.QueryRow(`SELECT v FROM p`).Scan(&v)
	expect(t, ctx, "closed db: QueryRow.Scan", err, storeerr.Unavailable)
	_, err = db.BeginTx(ctx, nil)
	expect(t, ctx, "closed db: BeginTx", err, storeerr.Unavailable)
	err = db.PingContext(ctx)
	expect(t, ctx, "closed db: Ping", err, storeerr.Unavailable)
	_, err = stmt.Exec("a")
	expect(t, ctx, "closed db: Stmt prepared before the close", err, storeerr.Unavailable)
	_, err = db.Conn(ctx)
	expect(t, ctx, "closed db: Conn", err, storeerr.Unavailable)
	// a store's helper wraps it; still recognised
	expect(t, ctx, "closed db: wrapped by %w", fmt.Errorf("catalog sqlite: put: %w", err), storeerr.Unavailable)
	expect(t, ctx, "closed db: in errors.Join", errors.Join(errors.New("rollback"), err), storeerr.Unavailable)
}

// A transaction or rows held across db.Close keep their connection: Close
// waits for them, so their calls succeed and no closed-database error comes
// from them. What a transaction says after its end is sql.ErrTxDone, which
// a use after Commit (a bug) also says: they cannot be told apart, so it is
// internal.
func TestTxAndRowsHeldAcrossClose(t *testing.T) {
	ctx := context.Background()
	db, _ := fresh(t)
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	rows, err := tx.Query(`SELECT n FROM p`)
	require.NoError(t, err)
	closed := make(chan error, 1)
	go func() { closed <- db.Close() }()

	require.True(t, rows.Next(), "rows held across Close still read")
	require.NoError(t, rows.Close())
	_, err = tx.Exec(`INSERT INTO p VALUES ('b', 2)`)
	require.NoError(t, err, "a transaction held across Close still writes")
	require.NoError(t, tx.Commit())
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("db.Close did not return once the transaction ended")
	}
	_, err = tx.Exec(`INSERT INTO p VALUES ('c', 3)`)
	expect(t, ctx, "tx after Commit, db closed", err, storeerr.Internal)
	require.ErrorIs(t, err, sql.ErrTxDone)
}

func TestDoneContext(t *testing.T) {
	db, _ := fresh(t)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := db.ExecContext(cancelled, `INSERT INTO p VALUES ('b', 2)`)
	expect(t, cancelled, "context cancelled before Exec", err, storeerr.Unavailable)
	expect(t, context.Background(), "context cancelled before Exec, classified without the call's context", err, storeerr.Unavailable)
	_, err = db.BeginTx(cancelled, nil)
	expect(t, cancelled, "context cancelled before BeginTx", err, storeerr.Unavailable)

	past, cancel2 := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel2()
	var v int
	err = db.QueryRowContext(past, `SELECT v FROM p`).Scan(&v)
	expect(t, past, "deadline already past: QueryRow.Scan", err, storeerr.Unavailable)
	expect(t, context.Background(), "deadline already past, classified without the call's context", err, storeerr.Unavailable)

	// a transaction whose context is cancelled after it began
	txCtx, cancel3 := context.WithCancel(context.Background())
	tx, err := db.BeginTx(txCtx, nil)
	require.NoError(t, err)
	cancel3()
	// database/sql rolls the transaction back once its context is done; the
	// rollback runs on its own goroutine, so wait for it to be seen
	deadline := time.After(10 * time.Second)
	for i := 100; ; i++ {
		_, err = tx.Exec(`INSERT INTO p VALUES (?, ?)`, fmt.Sprint("c", i), i)
		if err != nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the cancelled transaction kept accepting statements")
		default:
		}
	}
	expect(t, txCtx, "tx whose context was cancelled", err, storeerr.Unavailable)
}

func TestCancelledDuringALongStatement(t *testing.T) {
	registerStarted(t)
	db, _ := fresh(t)
	ch := make(chan struct{})
	startedMu.Lock()
	startedCh[7] = ch
	startedMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-ch:
			cancel() // the statement is running: cancel it mid-way
		case <-time.After(10 * time.Second):
		}
	}()
	var n int64
	err := db.QueryRowContext(ctx, `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + storeerr_started(7) FROM c WHERE x < 1000000000000)
		SELECT count(*) FROM c`).Scan(&n)
	expect(t, ctx, "context cancelled during a long statement", err, storeerr.Unavailable)
	expect(t, context.Background(), "context cancelled during a long statement, classified without the call's context", err, storeerr.Unavailable)

	dctx, dcancel := context.WithCancel(context.Background())
	defer dcancel()
	ch2 := make(chan struct{})
	startedMu.Lock()
	startedCh[8] = ch2
	startedMu.Unlock()
	go func() {
		select {
		case <-ch2:
			dcancel()
		case <-time.After(10 * time.Second):
		}
	}()
	_, err = db.Exec(`CREATE TABLE big (x INTEGER)`)
	require.NoError(t, err)
	_, err = db.ExecContext(dctx, `INSERT INTO big SELECT x FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + storeerr_started(8) FROM c WHERE x < 1000000000000) SELECT x FROM c)`)
	expect(t, dctx, "context cancelled during a long Exec", err, storeerr.Unavailable)
}

func TestProgrammingErrorsAreInternal(t *testing.T) {
	ctx := context.Background()
	db, _ := fresh(t)
	var v int
	var s string

	err := db.QueryRow(`SELECT n FROM p`).Scan(&v)
	expect(t, ctx, "Scan text into int", err, storeerr.Internal)
	err = db.QueryRow(`SELECT n, v FROM p`).Scan(&s)
	expect(t, ctx, "wrong number of Scan destinations", err, storeerr.Internal)
	_, err = db.Exec(`INSERT INTO p VALUES (?, ?)`, "b")
	expect(t, ctx, "too few bind arguments", err, storeerr.Internal)
	// too many bind arguments is no error at all: the driver binds the
	// statement's parameters and ignores the rest
	_, err = db.Exec(`INSERT INTO p VALUES (?, ?)`, "b", 2, 3)
	require.NoError(t, err, "modernc.org/sqlite ignores extra bind arguments")
	t.Logf("CASE|sqlite|too many bind arguments|<nil>|no error: the driver ignores the extras|-")
	_, err = db.Exec(`INSERT INTO p VALUES (?, ?)`, "b", struct{}{})
	expect(t, ctx, "unsupported argument type", err, storeerr.Internal)
	err = db.QueryRow(`SELECT v FROM p WHERE n = 'none'`).Scan(&v)
	expect(t, ctx, "sql.ErrNoRows reaching the helper", err, storeerr.Internal)
	require.ErrorIs(t, err, sql.ErrNoRows)

	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	_, err = tx.Exec(`INSERT INTO p VALUES ('b', 2)`)
	expect(t, ctx, "tx used after Commit", err, storeerr.Internal)
	err = tx.Commit()
	expect(t, ctx, "tx committed twice", err, storeerr.Internal)

	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	_, err = conn.ExecContext(ctx, `SELECT 1`)
	expect(t, ctx, "sql.Conn used after its Close", err, storeerr.Internal)
	require.ErrorIs(t, err, sql.ErrConnDone)

	rows, err := db.Query(`SELECT v FROM p`)
	require.NoError(t, err)
	require.NoError(t, rows.Close())
	err = rows.Scan(&v)
	expect(t, ctx, "Rows.Scan after Rows.Close", err, storeerr.Internal)

	expect(t, ctx, "an unrecognised error", errors.New("something nobody knows"), storeerr.Internal)
}

func TestTheDriversOwnAnswer(t *testing.T) {
	ctx := context.Background()
	db, path := fresh(t)

	_, err := db.Exec(`INSERT INTO p VALUES ('z', 1)`)
	se := expect(t, ctx, "UNIQUE constraint", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_CONSTRAINT_UNIQUE, se.Code())
	_, err = db.Exec(`INSERT INTO p VALUES ('a', 2)`)
	se = expect(t, ctx, "PRIMARY KEY constraint", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, se.Code())
	_, err = db.Exec(`CREATE TABLE q (x TEXT NOT NULL)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO q VALUES (NULL)`)
	se = expect(t, ctx, "NOT NULL constraint", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_CONSTRAINT, se.Code()&0xff)
	_, err = db.Exec(`INSER INTO p VALUES ('b', 2)`)
	se = expect(t, ctx, "syntax error", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_ERROR, se.Code())
	_, err = db.Exec(`SELECT * FROM nope`)
	se = expect(t, ctx, "no such table", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_ERROR, se.Code())
	_, err = db.Exec(`SELECT raise(ABORT, 'refused')`)
	expect(t, ctx, "raise(ABORT) outside a trigger", err, storeerr.Driver)

	// busy, staged for real as asked: two connections (two *sql.DB on one
	// file), the first holding a write transaction (BEGIN IMMEDIATE, the
	// store's _txlock, and a write), the second writing with busy_timeout 0;
	// then the second beginning its own BEGIN IMMEDIATE, the kernel's
	// store's path (its run's BeginTx)
	tx, err := db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO p VALUES ('b', 2)`)
	require.NoError(t, err)
	// the store's pragmas but no busy timeout (the first busy_timeout in a
	// DSN wins, so it is not appended)
	other, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(0)&_pragma=journal_mode(WAL)&_txlock=immediate")
	require.NoError(t, err)
	defer other.Close()
	_, err = other.Exec(`INSERT INTO p VALUES ('c', 3)`)
	se = expect(t, ctx, "busy: a write while another connection holds a write transaction (busy_timeout 0)", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_BUSY, se.Code()&0xff)
	_, err = other.Begin()
	se = expect(t, ctx, "busy: BEGIN IMMEDIATE while another connection holds a write transaction (busy_timeout 0)", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_BUSY, se.Code()&0xff)
	require.NoError(t, tx.Rollback())
}

// LOCKED, staged for real: one connection drops a table while its own read
// of that table is still open ("database table is locked"). (Two connections on a
// shared cache do not answer LOCKED under this driver: the second waits.)
func TestLocked(t *testing.T) {
	ctx := context.Background()
	db, _ := fresh(t)
	_, err := db.Exec(`INSERT INTO p VALUES ('b', 2), ('c', 3)`)
	require.NoError(t, err)
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	rows, err := conn.QueryContext(ctx, `SELECT n FROM p`)
	require.NoError(t, err)
	require.True(t, rows.Next())
	_, err = conn.ExecContext(ctx, `DROP TABLE p`)
	se := expect(t, ctx, "locked (a table dropped under its own open read)", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_LOCKED, se.Code()&0xff)
	require.NoError(t, rows.Close())
}

func TestReadOnlyFullCorrupt(t *testing.T) {
	ctx := context.Background()
	_, path := fresh(t)

	ro := open(t, path, "mode=ro")
	_, err := ro.Exec(`INSERT INTO p VALUES ('b', 2)`)
	se := expect(t, ctx, "write to a database opened read-only", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_READONLY, se.Code()&0xff)

	full := open(t, filepath.Join(t.TempDir(), "full.sqlite"), "")
	_, err = full.Exec(`CREATE TABLE b (x BLOB)`)
	require.NoError(t, err)
	_, err = full.Exec(`PRAGMA max_page_count = 8`)
	require.NoError(t, err)
	_, err = full.Exec(`INSERT INTO b VALUES (zeroblob(1000000))`)
	se = expect(t, ctx, "database full (max_page_count)", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_FULL, se.Code()&0xff)

	garbage := filepath.Join(t.TempDir(), "garbage.sqlite")
	require.NoError(t, os.WriteFile(garbage, []byte("this is not a database, not at all, not even close to one........"), 0o600))
	notadb := open(t, garbage, "")
	_, err = notadb.Exec(`SELECT * FROM sqlite_master`)
	se = expect(t, ctx, "not a database", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_NOTADB, se.Code()&0xff)

	// corrupt: a database whose table pages are overwritten
	cpath := filepath.Join(t.TempDir(), "corrupt.sqlite")
	c, err := sql.Open("sqlite", "file:"+cpath+"?_pragma=journal_mode(DELETE)")
	require.NoError(t, err)
	_, err = c.Exec(`CREATE TABLE t (x TEXT); CREATE INDEX t_x ON t (x)`)
	require.NoError(t, err)
	for i := range 200 {
		_, err = c.Exec(`INSERT INTO t VALUES (?)`, fmt.Sprintf("row %d %0100d", i, i))
		require.NoError(t, err)
	}
	require.NoError(t, c.Close())
	f, err := os.OpenFile(cpath, os.O_RDWR, 0)
	require.NoError(t, err)
	junk := make([]byte, 4096*3)
	for i := range junk {
		junk[i] = 0xA5
	}
	_, err = f.WriteAt(junk, 4096)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	corrupt := open(t, cpath, "")
	_, err = corrupt.Exec(`SELECT count(*) FROM t WHERE x > 'row'`)
	se = expect(t, ctx, "corrupt pages", err, storeerr.Driver)
	require.Equal(t, sqlite3.SQLITE_CORRUPT, se.Code()&0xff)
}

func TestCannotOpenIsUnavailable(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir() // a directory where the file should be
	db := open(t, dir, "")
	err := db.PingContext(ctx)
	expect(t, ctx, "database path is a directory: Ping", err, storeerr.Unavailable)
	_, err = db.Exec(`SELECT 1`)
	expect(t, ctx, "database path is a directory: Exec", err, storeerr.Unavailable)

	missing := open(t, filepath.Join(t.TempDir(), "no", "such", "dir", "db.sqlite"), "")
	err = missing.PingContext(ctx)
	expect(t, ctx, "database in a directory that does not exist", err, storeerr.Unavailable)
}

// CONSTRUCTED, not staged: driver.ErrBadConn (database/sql retries it
// itself; no run surfaces it), checked as the driver would hand it over.
// SQLITE_IOERR is neither staged nor constructed (the comment at its branch
// says why).
func TestConstructedNotStaged(t *testing.T) {
	ctx := context.Background()
	expect(t, ctx, "driver.ErrBadConn (database/sql retries it; surfaces after its retries)", fmt.Errorf("query: %w", driver.ErrBadConn), storeerr.Unavailable)
}

// The text of database/sql's closed-database error is matched in one place
// (closedText); this produces the real error and fails if the text ever
// changes, so a Go upgrade that changes it fails here, not in production.
func TestClosedDatabaseTextIsDatabaseSQLs(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	err = db.Ping()
	require.Error(t, err)
	require.Equal(t, "sql: database is closed", err.Error(),
		"database/sql's closed-database text changed (%T): update sqliteerr's closedText", err)
	got, _ := sqliteerr.Classify(context.Background(), err)
	require.Equal(t, storeerr.Unavailable, got)
	// and nothing that merely contains it is mistaken for it
	got, _ = sqliteerr.Classify(context.Background(), errors.New("note: sql: database is closed"))
	require.Equal(t, storeerr.Internal, got)
}
