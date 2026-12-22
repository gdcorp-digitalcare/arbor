// Package rediserr classifies an error from go-redis (v9) by the rule of
// package storeerr, so that the Redis store answers a failure as every SQL
// store does. It imports go-redis alone, never a SQL driver, and no SQL
// driver's package imports it.
//
// The line between the first two outcomes (the coordinator's ruling,
// 2026-11-16): Unavailable is a call that the same node with the same
// configuration can make again and expect to succeed; a refusal (Driver) is
// one that fails until someone changes the call or the configuration.
//
// Three outcomes, as storeerr states them:
//
//   - Unavailable (retryable): the server could not be reached or the call
//     could not be carried (a refused dial, a closed client or pool, a pool
//     that timed out, a reset, a cut or timed-out connection, EOF, a done
//     context), and the server's own "not now" replies, each of which says
//     the call was not applied and a later one will be: LOADING (the dataset
//     is loading after a start), BUSY (a script holds the server and ends or
//     is killed), CLUSTERDOWN (no quorum, or a slot without an owner; it
//     heals), TRYAGAIN (the server's own "try again later"), MASTERDOWN (a
//     replica whose link to its primary is down), NOREPLICAS (fewer replicas
//     than min-replicas-to-write; they return), the client ceiling ("ERR max
//     number of clients reached": other clients disconnect), and MOVED and
//     ASK (the slot lives elsewhere: the cluster client, which follows them
//     where it can, reloads its map on one, so the next call is routed
//     right). A MOVED or ASK that reaches a client that is not a cluster
//     client never heals; the store, which knows its client, decides that
//     (Reply.Redirect). And two replies that read like refusals and are not:
//     READONLY (a write that reached a replica: a failover answers it on
//     the old primary until the client has reconnected to the new one) and
//     OOM (the server is at maxmemory: every key this store writes has an
//     expiry, so the server takes the same call later with nobody changing
//     the call or the configuration). A node pointed at a replica for good,
//     or a server that stays full, is then an outage that does not end; the
//     reply's word, which the store keeps in the error's details, tells an
//     operator which.
//   - Driver: the server's own answer to this call, which the same call
//     meets again until the call or the configuration changes:
//     CROSSSLOT, WRONGTYPE, NOSCRIPT, NOAUTH, WRONGPASS, NOPERM, EXECABORT, a
//     script's error, and every other reply that opens with a word nobody
//     listed (an error reply is the server's answer by definition). The
//     store maps it and hands back the reply.
//   - Internal: anything else (a failure of the client's own that is not the
//     connection, a parse failure, a conversion): a bug to be seen, never
//     retried.
//
// What is matched on: a done context and the I/O errors by type
// (storeerr.Done, errors.Is on go-redis's ErrClosed, ErrPoolTimeout and
// ErrPoolExhausted, on io.EOF and io.ErrUnexpectedEOF, net.Error, the
// syscalls ECONNREFUSED, ECONNRESET and EPIPE); a server's error reply by the
// client's own typed checks where it offers one (IsLoadingError,
// IsClusterDownError, IsTryAgainError, IsMasterDownError, IsMaxClientsError,
// IsNoReplicasError, IsMovedError, IsAskError, IsReadOnlyError,
// IsOOMError, IsAuthError, IsPermissionError, IsExecAbortError) and, for a
// reply the client does not type (BUSY, CROSSSLOT, WRONGTYPE, NOSCRIPT, an
// ERR), by the stable word every Redis error reply opens with, never by its
// sentence. The reply itself is any error that has go-redis's RedisError
// marker, found through any wrapping.
package rediserr

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"

	goredis "github.com/redis/go-redis/v9"

	"github.com/loaapp/arbor/storeerr"
)

// Reply is a server's error reply.
type Reply struct {
	// Word is the reply's first word, which every Redis error reply opens
	// with: READONLY, OOM, WRONGTYPE, ERR, ...
	Word string
	// Text is the whole reply as the server sent it.
	Text string
}

// Redirect says the reply sends the client to another node of a cluster
// (MOVED, ASK).
func (r *Reply) Redirect() bool { return r.Word == "MOVED" || r.Word == "ASK" }

// ReplyOf is the server's error reply in err, found through any wrapping,
// or nil when err is not one.
func ReplyOf(err error) *Reply {
	var re goredis.Error
	if !errors.As(err, &re) {
		return nil
	}
	text := re.Error()
	word, _, _ := strings.Cut(text, " ")
	return &Reply{Word: word, Text: text}
}

// Classify says what a store does with err, an error from go-redis, from a
// call made under ctx (the call's context: a done one is Unavailable
// whatever the client made of it). The second result is the server's error
// reply when err is one, whatever the class (a LOADING is Unavailable and
// still has its reply), and nil otherwise.
//
// A nil err, and goredis.Nil (a key that is not there), are not errors of
// the store: callers handle them first and never ask. Asked anyway it
// answers Internal, the zero class, and no reply.
func Classify(ctx context.Context, err error) (storeerr.Class, *Reply) {
	if err == nil || errors.Is(err, goredis.Nil) { // a missing key is no failure of the store
		return storeerr.Internal, nil
	}
	if storeerr.Done(ctx, err) {
		// the caller's context, before or during the call, or a deadline
		// the I/O reported
		return storeerr.Unavailable, ReplyOf(err)
	}
	if reply := ReplyOf(err); reply != nil {
		if notNow(err, reply) {
			return storeerr.Unavailable, reply
		}
		return storeerr.Driver, reply
	}
	if connection(err) {
		return storeerr.Unavailable, nil
	}
	return storeerr.Internal, nil
}

// notNow is a reply that says the call was not applied and that the same
// node with the same configuration can expect a later one to be.
func notNow(err error, r *Reply) bool {
	if goredis.IsLoadingError(err) || goredis.IsClusterDownError(err) || goredis.IsTryAgainError(err) ||
		goredis.IsMasterDownError(err) || goredis.IsMaxClientsError(err) || goredis.IsNoReplicasError(err) ||
		goredis.IsReadOnlyError(err) || goredis.IsOOMError(err) {
		return true
	}
	if _, ok := goredis.IsMovedError(err); ok {
		return true
	}
	if _, ok := goredis.IsAskError(err); ok {
		return true
	}
	switch r.Word { // what the client does not type, and what an untyped reply says
	case "BUSY", "LOADING", "CLUSTERDOWN", "TRYAGAIN", "MASTERDOWN", "NOREPLICAS", "MOVED", "ASK", "READONLY", "OOM":
		return true
	}
	return false
}

// connection reports a failure that is recognisably the connection or the
// client being shut: go-redis's closed client and pool errors, an EOF (a
// connection cut under the call), the network underneath (net.Error: a
// refused dial, a reset, a timeout on the socket; the syscalls ECONNREFUSED,
// ECONNRESET, EPIPE).
func connection(err error) bool {
	if errors.Is(err, goredis.ErrClosed) || errors.Is(err, goredis.ErrPoolTimeout) || errors.Is(err, goredis.ErrPoolExhausted) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}
