// Package sqliteerr classifies an error from database/sql over
// modernc.org/sqlite by the rule of package storeerr. It imports the SQLite
// driver alone (a SQLite store already links it), never pgx.
//
// Every case below was produced for real (sqliteerr_test.go logs each as
// CASE|sqlite|…); the type and text are what the run observed:
//
//	case                                         %T                       %v                                                        class
//	closed *sql.DB: Exec, Query, QueryRow.Scan,  *errors.errorString      sql: database is closed                                    unavailable
//	  BeginTx, Ping, Conn, a Stmt prepared
//	  before the close; wrapped (%w), joined
//	tx and rows held across db.Close             (no error: Close waits for them; their calls and the commit succeed)
//	tx after Commit (db closed meanwhile)        *errors.errorString      sql: transaction has already been committed or rolled back internal
//	context cancelled before Exec, BeginTx       *errors.errorString      context canceled                                           unavailable
//	deadline already past                        context.deadlineExceededError context deadline exceeded                             unavailable
//	tx whose context was cancelled               *errors.errorString      sql: transaction has already been committed or rolled back unavailable (the call's context is done)
//	cancelled during a long statement            *errors.errorString      context canceled                                           unavailable
//	Scan text into int                           *fmt.wrapError           sql: Scan error on column index 0, name "n": converting …  internal
//	wrong number of Scan destinations            *errors.errorString      sql: expected 2 destination arguments in Scan, not 1      internal
//	too few bind arguments                       *errors.errorString      missing argument with index 2                              internal
//	too many bind arguments                      (no error: the driver ignores the extras)
//	unsupported argument type                    *fmt.wrapError           sql: converting argument $2 type: unsupported type struct {}, a struct internal
//	sql.ErrNoRows reaching the helper            *errors.errorString      sql: no rows in result set                                 internal
//	tx used after Commit, committed twice        *errors.errorString      sql: transaction has already been committed or rolled back internal
//	sql.Conn used after its Close                *errors.errorString      sql: connection is already closed                          internal
//	Rows.Scan after Rows.Close                   *errors.errorString      sql: Rows are closed                                       internal
//	UNIQUE, PRIMARY KEY, NOT NULL constraint     *sqlite.Error            constraint failed: UNIQUE constraint failed: p.v (2067)   driver
//	syntax error, no such table, raise()         *sqlite.Error            SQL logic error: no such table: nope (1)                   driver
//	busy (another connection's write tx; a write *sqlite.Error            database is locked (5) (SQLITE_BUSY)                       driver (left to the store, as 40001/40P01;
//	  and a BEGIN IMMEDIATE, busy_timeout 0)                                                                                         the kernel's store: busy_timeout 5000, one
//	                                                                                                                                  connection, its mutex, no retry: internal)
//	locked (a table dropped under its own read)  *sqlite.Error            database table is locked (6)                               driver (the same; the kernel's store: internal)
//	write to a database opened read-only         *sqlite.Error            attempt to write a readonly database (8)                   driver
//	database full (max_page_count)               *sqlite.Error            database or disk is full (13)                              driver
//	not a database (a garbage file)              *sqlite.Error            file is not a database (26)                                driver
//	corrupt pages                                *sqlite.Error            database disk image is malformed (11)                      driver
//	path is a directory; missing directory       *sqlite.Error            unable to open database file (14)                          unavailable
//	driver.ErrBadConn (CONSTRUCTED, not staged)  *fmt.wrapError           query: driver: bad connection                              unavailable
//	SQLITE_IOERR (NOT STAGED and untested: no run on a healthy machine produced one; truncating the file answers CORRUPT)   unavailable
//
// Every row is staged for real but the two marked CONSTRUCTED or NOT STAGED.
//
// Text is matched in one place only, closedText (database/sql's closed
// database, which has no exported value), guarded by
// TestClosedDatabaseTextIsDatabaseSQLs.
package sqliteerr

import (
	"context"
	"database/sql/driver"
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/loaapp/arbor/storeerr"
)

// Classify says what a store's helper does with err, an error from
// database/sql over modernc.org/sqlite, from a call made under ctx (the
// call's context: a done one is Unavailable whatever the driver made of it).
// For Driver it also hands back SQLite's own error, the store's to map
// (Code() is the extended result code; Code()&0xff the primary one); for
// every other class that is nil.
//
// A nil err is not an error: callers check err != nil first and never ask.
// Asked anyway, it answers Internal, the zero class, and a nil error, so a
// forgotten check fails loudly rather than being retried.
func Classify(ctx context.Context, err error) (storeerr.Class, *sqlite.Error) {
	if err == nil {
		return storeerr.Internal, nil
	}
	if storeerr.Done(ctx, err) {
		return storeerr.Unavailable, nil
	}
	if closedDatabase(err) {
		// a closed *sql.DB: the store cannot be reached
		return storeerr.Unavailable, nil
	}
	if errors.Is(err, driver.ErrBadConn) {
		// the driver says the connection is unusable: the call was not carried
		return storeerr.Unavailable, nil
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_IOERR:
			// an I/O error underneath (the disk, the file system): the call
			// could not be carried. Untested: no run on a healthy machine
			// produced one (truncating the file answers CORRUPT) and a
			// *sqlite.Error cannot be built outside the driver.
			return storeerr.Unavailable, nil
		case sqlite3.SQLITE_CANTOPEN:
			// the database file cannot be opened: the store cannot be
			// reached, as a refused connection is on Postgres
			return storeerr.Unavailable, nil
		}
		// SQLite's own answer, every other code (constraint, busy, locked,
		// full, read-only, corrupt, not a database, syntax, no such table):
		// the store maps it. BUSY and LOCKED are a lock SQLite did not get
		// (BUSY within busy_timeout): the database answered, so they are left
		// to the store exactly as 40001 and 40P01 are on Postgres, since a
		// store may have its own retry for them. The kernel's store today
		// (store/sqlite/sqlite.go) opens with busy_timeout(5000), WAL and
		// _txlock=immediate (:85), one connection (:90), every call under
		// its single-writer mutex in run (:377) and one process per file
		// (the lock beside it), and retries neither: a BUSY or LOCKED there
		// is internal (:390 begin, :402 the call, :405 commit).
		// FULL, READONLY, CORRUPT and NOTADB are a broken environment no
		// retry mends: the store maps them as internal.
		return storeerr.Driver, se
	}
	// a Scan or conversion error, a wrong number of arguments or
	// destinations, an unsupported argument type, a transaction used after
	// its end (sql.ErrTxDone), a connection used after its Close
	// (sql.ErrConnDone), sql.ErrNoRows reaching the helper, anything else:
	// a bug to be seen, never retried
	return storeerr.Internal, nil
}

// closedText is database/sql's error for a call on a closed *sql.DB. It has
// no exported value (database/sql's errDBClosed), so its text is matched
// here and only here; TestClosedDatabaseTextIsDatabaseSQLs produces the real
// error from a closed *sql.DB and fails if the text ever changes, so a Go
// upgrade that changes it fails that test, not production.
const closedText = "sql: database is closed"

// closedDatabase reports whether err, or an error it wraps, is
// database/sql's closed-database error.
func closedDatabase(err error) bool {
	for _, e := range chain(err) {
		if e.Error() == closedText {
			return true
		}
	}
	return false
}

// chain is err and every error it wraps, depth first (Unwrap() error and
// Unwrap() []error both).
func chain(err error) []error {
	var out []error
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		out = append(out, e)
		switch u := e.(type) {
		case interface{ Unwrap() error }:
			walk(u.Unwrap())
		case interface{ Unwrap() []error }:
			for _, x := range u.Unwrap() {
				walk(x)
			}
		}
	}
	walk(err)
	return out
}
