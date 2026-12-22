// Package storeerr is the one classifier of a SQL driver's errors that every
// store's error helper calls (its fail or mapErr), so that every store, on
// every technology, answers the same failure the same way.
//
// The rule:
//
//   - Unavailable means exactly one thing: the store could not be reached or
//     the call could not be carried (a closed database or pool; a connection
//     that failed, was refused or dropped; a done context, before or during
//     the call; an I/O error underneath). It is retryable: callers and the
//     runtime retry it.
//   - Driver is the driver's own answer (SQLite's result code, Postgres's
//     SQLSTATE: a constraint, a serialization failure, a busy database, an
//     exception a procedure raised). It is the store's to map, as it does
//     today; the driver's packages hand it the typed error to do so.
//   - Internal is everything else: a Scan or conversion error, a wrong number
//     of arguments or destinations, a transaction used after its commit,
//     anything nobody recognised. A deterministic programming error reported
//     as unavailable would be retried forever and read as an outage, so when
//     in doubt the answer is Internal: an unrecognised error is a bug to be
//     seen.
//
// This package holds the classes and the rule every driver shares (a done
// context); the drivers' rules are in storeerr/sqliteerr (modernc.org/sqlite
// through database/sql) and storeerr/pgerr (pgx and pgxpool), each importing
// its own driver alone, so a SQLite store never links pgx and a Postgres
// store never links SQLite. It imports nothing of ours and returns a class:
// the store builds the domain.Error.
package storeerr

import (
	"context"
	"errors"
	"os"
)

// Class is what a store's helper does with a driver's error.
type Class int

const (
	// Internal: nobody recognised it, or a programming error. Fail loudly,
	// never retry. It is the zero value, so a forgotten case is internal.
	Internal Class = iota
	// Unavailable: the store could not be reached or the call could not be
	// carried. Retryable.
	Unavailable
	// Driver: the driver's own answer. The store maps it.
	Driver
)

func (c Class) String() string {
	switch c {
	case Unavailable:
		return "unavailable"
	case Driver:
		return "driver"
	}
	return "internal"
}

// Done reports whether the call could not be carried because its context
// is done: the caller's context is cancelled or past its deadline (before
// the call or during it, whatever the driver made of it), or the error is a
// context's error or a deadline the I/O underneath reported
// (os.ErrDeadlineExceeded) however the driver wrapped it. It is the rule
// both drivers apply first.
func Done(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded)
}
