// Package pgerr classifies an error from pgx or pgxpool by the rule of
// package storeerr. It imports pgx's connection layer (pgconn) and its
// pool's (puddle) alone, never SQLite.
//
// Every case below was produced for real on an embedded Postgres 17
// (pgerr_integration_test.go, build tag integration, logs each as
// CASE|postgres|…); the type and text are what the run observed:
//
//	case                                          %T                      %v                                                            class
//	closed pool: Exec, Query, QueryRow.Scan,      *errors.errorString     closed pool (puddle.ErrClosedPool)                             unavailable
//	  Begin, Acquire; wrapped (%w)
//	tx and rows held across pool.Close            (no error: Close waits for them to be released; their calls and the commit succeed)
//	tx after Commit (pool closed meanwhile)       *errors.errorString     tx is closed (pgx.ErrTxClosed)                                 internal
//	context cancelled before Exec, Begin          *errors.errorString     context canceled                                               unavailable
//	deadline already past                         context.deadlineExceededError context deadline exceeded                                 unavailable
//	cancelled during pg_sleep                     *errors.errorString     context canceled                                               unavailable
//	connection refused (a closed port), Ping      *pgconn.ConnectError    failed to connect to `user=… database=…`: … connect: connection refused unavailable
//	backend terminated under a live call          *pgconn.PgError         FATAL: terminating connection due to administrator command (SQLSTATE 57P01) unavailable
//	the next call on that connection              *pgconn.connLockError   conn closed (pgconn.ErrConnClosed)                             unavailable
//	the pool's next call, its idle conn terminated *pgconn.PgError        FATAL: terminating connection … (SQLSTATE 57P01)               unavailable
//	server stopped: next call on an idle conn     *pgconn.PgError         FATAL: terminating connection … (SQLSTATE 57P01)               unavailable
//	server stopped: a call that must connect      *pgconn.ConnectError    failed to connect to …: connect: connection refused            unavailable
//	connection dropped by the network (a proxy    *pgconn.connLockError   conn closed                                                    unavailable
//	  cut under a live call), and the next call
//	too many connections (role CONNECTION LIMIT 1) *pgconn.ConnectError   … server error: FATAL: too many connections for role … (SQLSTATE 53300) unavailable
//	Scan text into int                            pgx.ScanArgError        can't scan into dest[0] (col: n): cannot scan text (OID 25) …  internal
//	wrong number of Scan destinations             *errors.errorString     number of field descriptions must equal number of destinations, got 2 and 1 internal
//	too few or too many arguments                 *errors.errorString     mismatched param and argument count                            internal
//	an argument that cannot be encoded            *fmt.wrapError          failed to encode args[1]: … cannot find encode plan            internal
//	pgx.ErrNoRows reaching the helper             *pgx.proxyError         no rows in result set                                          internal
//	tx used after Commit, committed twice         *errors.errorString     tx is closed                                                   internal
//	Rows.Scan after Rows.Close                    *errors.errorString     number of field descriptions must equal number of values, got 1 and 0 internal
//	pgx.ErrTooManyRows                            *errors.errorString     too many rows in result set                                    internal
//	unique violation                              *pgconn.PgError         ERROR: duplicate key value violates unique constraint … (SQLSTATE 23505) driver
//	a raised exception (DO … RAISE EXCEPTION)     *pgconn.PgError         ERROR: not_found.thing: no such thing (SQLSTATE P0001)         driver
//	syntax error; undefined table                 *pgconn.PgError         … (SQLSTATE 42601); … (SQLSTATE 42P01)                         driver
//	statement_timeout (context live)              *pgconn.PgError         ERROR: canceling statement due to statement timeout (SQLSTATE 57014) driver
//	serialization failure; deadlock               *pgconn.PgError         … (SQLSTATE 40001); ERROR: deadlock detected (SQLSTATE 40P01)  driver
//
// A done context is covered by a deadline already past before the call and
// a cancel during pg_sleep once it is visibly running (no wall-clock wait).
//
// CONSTRUCTED, not staged (pgerr_test.go builds the server's error with the
// code): class 08, 57P02, 57P03 (unavailable; they need a protocol fault, a
// crash or a server starting up); a bare io.EOF (internal: never what a
// dropped connection reached the caller as). No text is matched: every
// value is exported.
package pgerr

import (
	"context"
	"errors"
	"net"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/puddle/v2"

	"github.com/loaapp/arbor/storeerr"
)

// Classify says what a store's helper does with err, an error from pgx or
// pgxpool, from a call made under ctx (the call's context: a done one is
// Unavailable whatever the driver made of it). For Driver it also hands
// back the server's error, the store's to map by its SQLSTATE (Code); for
// every other class that is nil.
//
// A failure with a SQLSTATE is decided by it: class 08 (connection
// exception), 57P01, 57P02, 57P03 (the server going away or not ready) and
// 53300 (too many connections) are Unavailable, though they are the
// server's own error type; every other code, 40001 and 40P01 among them,
// is Driver. A failure with no code is Unavailable only when it is
// recognisably the connection or the context; anything else (a Scan, an
// argument count, an encode failure, pgx.ErrTxClosed, pgx.ErrNoRows
// reaching the helper) is Internal.
//
// A nil err is not an error: callers check err != nil first and never ask.
// Asked anyway, it answers Internal, the zero class, and a nil error.
func Classify(ctx context.Context, err error) (storeerr.Class, *pgconn.PgError) {
	if err == nil {
		return storeerr.Internal, nil
	}
	if storeerr.Done(ctx, err) {
		// the caller's context, before or during the call (pgx reports a
		// cancel mid-statement as a timeout over the context's error, or
		// the server's 57014 query_canceled while ctx is done)
		return storeerr.Unavailable, nil
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		if unreachable(pe.Code) {
			return storeerr.Unavailable, nil
		}
		return storeerr.Driver, pe
	}
	if connection(err) {
		return storeerr.Unavailable, nil
	}
	return storeerr.Internal, nil
}

// unreachable is a SQLSTATE that says the server could not carry the call:
// class 08 (connection exception), 57P01 admin_shutdown (a backend
// terminated: pg_terminate_backend, a fast shutdown), 57P02 crash_shutdown,
// 57P03 cannot_connect_now (starting up, shutting down, in recovery), 53300
// too_many_connections.
func unreachable(code string) bool {
	if len(code) == 5 && code[:2] == "08" {
		return true
	}
	switch code {
	case "57P01", "57P02", "57P03", "53300":
		return true
	}
	return false
}

// connection reports a failure with no SQLSTATE that is recognisably the
// connection's: the pool closed (puddle.ErrClosedPool), a connect that
// failed with no SQLSTATE (*pgconn.ConnectError: refused, a name that does
// not resolve; a connect the server refused with a code, 53300 or 28P01,
// was decided by its code above), a connection pgx already closed
// (pgconn.ErrConnClosed: its socket went away, or a cancel left it
// unusable), the network underneath (net.Error: a reset, a timeout on the
// socket; a refused, reset or broken syscall). A bare io.EOF is not one: a
// dropped connection reaches the caller as pgconn.ErrConnClosed or the
// server's 57P01 (the runs in pgerr_integration_test.go), and an EOF the
// store's own code met (a decoder's) would otherwise read as an outage.
func connection(err error) bool {
	if errors.Is(err, puddle.ErrClosedPool) || errors.Is(err, pgconn.ErrConnClosed) {
		return true
	}
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}
