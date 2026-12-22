package rediserr_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/rediserr"
)

// replyTo is the error go-redis hands back when a server answers GET with
// the error reply text: the client's own parser makes it (typed for the
// replies it knows, plain for the rest), so the classifier is tried on what
// a call really returns. The server is miniredis in process; nothing here
// needs a real one (the same replies from a real Valkey are in
// store/redis's integration tests).
func replyTo(t *testing.T, text string) error {
	t.Helper()
	mr := miniredis.RunT(t)
	mr.Server().SetPreHook(func(c *server.Peer, cmd string, _ ...string) bool {
		if cmd != "GET" {
			return false
		}
		c.WriteError(text)
		return true
	})
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	err := rdb.Get(context.Background(), "k").Err()
	require.Error(t, err)
	return err
}

func TestNilIsInternalAndNoError(t *testing.T) {
	got, reply := rediserr.Classify(context.Background(), nil)
	assert.Equal(t, storeerr.Internal, got)
	assert.Nil(t, reply)
}

// Every error reply of a server, each by the word it opens with. The
// unavailable ones are the server saying it cannot carry the call now and
// will; the driver ones are its answer to this call, which the same call
// meets again.
func TestServerReplies(t *testing.T) {
	bg := context.Background()
	for _, tc := range []struct {
		text string
		want storeerr.Class
		why  string
	}{
		// unavailable: the server is not ready, and says so
		{"LOADING Redis is loading the dataset in memory", storeerr.Unavailable, "a server loading its dataset after a start"},
		{"BUSY Redis is busy running a script. You can only call SCRIPT KILL or SHUTDOWN NOSAVE.", storeerr.Unavailable, "a script holds the server; it ends or is killed"},
		{"CLUSTERDOWN The cluster is down", storeerr.Unavailable, "the cluster has no quorum or a slot has no owner; it heals"},
		{"TRYAGAIN Multiple keys request during rehashing of slot", storeerr.Unavailable, "the server's own 'try again later'"},
		{"MASTERDOWN Link with MASTER is down and replica-serve-stale-data is set to 'no'.", storeerr.Unavailable, "a replica whose link is down"},
		{"NOREPLICAS Not enough good replicas to write.", storeerr.Unavailable, "min-replicas-to-write unmet; replicas come back"},
		{"ERR max number of clients reached", storeerr.Unavailable, "the server's connection ceiling; others disconnect"},
		{"MOVED 3999 127.0.0.1:6381", storeerr.Unavailable, "a moved slot: the cluster client reloads its map"},
		{"ASK 3999 127.0.0.1:6381", storeerr.Unavailable, "a slot being moved"},
		{"READONLY You can't write against a read only replica.", storeerr.Unavailable, "a write that reached a replica: a failover answers it until the client reconnects"},
		{"OOM command not allowed when used memory > 'maxmemory'.", storeerr.Unavailable, "the server is at maxmemory; its keys expire"},
		// driver: the server's answer to this call
		{"CROSSSLOT Keys in request don't hash to the same slot", storeerr.Driver, "keys of two slots in one command"},
		{"WRONGTYPE Operation against a key holding the wrong kind of value", storeerr.Driver, "a key of another kind"},
		{"NOSCRIPT No matching script. Please use EVAL.", storeerr.Driver, "a script the server does not hold"},
		{"NOAUTH Authentication required.", storeerr.Driver, "no credentials"},
		{"WRONGPASS invalid username-password pair or user is disabled.", storeerr.Driver, "wrong credentials"},
		{"NOPERM User default has no permissions to run the 'get' command", storeerr.Driver, "an ACL refusal"},
		{"EXECABORT Transaction discarded because of previous errors.", storeerr.Driver, "an aborted transaction"},
		{"ERR Error running script (call to f_abc): @user_script:2: boom", storeerr.Driver, "a script's own error"},
		{"ERR unknown command 'FOO'", storeerr.Driver, "a command the server lacks"},
		{"BUSYGROUP Consumer Group name already exists", storeerr.Driver, "BUSY's prefix is not BUSY: a group that exists"},
		{"SOMETHINGNEW a reply this table never heard of", storeerr.Driver, "a server's reply is the server's answer, whatever it opens with"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			err := replyTo(t, tc.text)
			got, reply := rediserr.Classify(bg, err)
			assert.Equal(t, tc.want, got, "%s (%s)", tc.text, tc.why)
			require.NotNil(t, reply, "a server's reply is handed back whatever its class")
			assert.Equal(t, tc.text, reply.Text)
			word, _, _ := cutWord(tc.text)
			assert.Equal(t, word, reply.Word)
		})
	}
}

func cutWord(s string) (string, string, bool) {
	for i, r := range s {
		if r == ' ' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

// A reply the client's parser did not type is read by its word, and one a
// hook wrapped is read through the wrapping.
func TestUntypedAndWrappedReplies(t *testing.T) {
	bg := context.Background()
	got, reply := rediserr.Classify(bg, fmt.Errorf("hook: %w", plainReply("LOADING still")))
	assert.Equal(t, storeerr.Unavailable, got)
	require.NotNil(t, reply)
	assert.Equal(t, "LOADING", reply.Word)

	got, _ = rediserr.Classify(bg, fmt.Errorf("redis hset: %w", replyTo(t, "WRONGTYPE no")))
	assert.Equal(t, storeerr.Driver, got)
}

type plainReply string

func (e plainReply) Error() string { return string(e) }
func (plainReply) RedisError()     {}

func TestRedirect(t *testing.T) {
	for text, want := range map[string]bool{
		"MOVED 1 h:1": true, "ASK 1 h:1": true, "READONLY x": false, "LOADING x": false,
	} {
		_, reply := rediserr.Classify(context.Background(), replyTo(t, text))
		require.NotNil(t, reply)
		assert.Equal(t, want, reply.Redirect(), text)
	}
}

// What the connection and the client say when the server cannot be reached
// or the call could not be carried.
func TestCouldNotBeCarried(t *testing.T) {
	bg := context.Background()
	cancelled, cancel := context.WithCancel(bg)
	cancel()
	for name, tc := range map[string]struct {
		ctx context.Context
		err error
	}{
		"closed client":             {bg, goredis.ErrClosed},
		"pool timeout":              {bg, goredis.ErrPoolTimeout},
		"pool exhausted":            {bg, goredis.ErrPoolExhausted},
		"EOF (a cut connection)":    {bg, io.EOF},
		"unexpected EOF":            {bg, io.ErrUnexpectedEOF},
		"dial refused":              {bg, &net.OpError{Op: "dial", Net: "tcp", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}},
		"reset":                     {bg, &net.OpError{Op: "read", Net: "tcp", Err: &os.SyscallError{Syscall: "read", Err: syscall.ECONNRESET}}},
		"broken pipe":               {bg, fmt.Errorf("write: %w", syscall.EPIPE)},
		"use of closed connection":  {bg, &net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}},
		"read timeout":              {bg, &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}},
		"wrapped":                   {bg, fmt.Errorf("redis get: %w", io.EOF)},
		"a done context":            {cancelled, errors.New("whatever the client made of it")},
		"context.Canceled":          {bg, fmt.Errorf("x: %w", context.Canceled)},
		"context.DeadlineExceeded":  {bg, fmt.Errorf("x: %w", context.DeadlineExceeded)},
		"a deadline the I/O raised": {bg, fmt.Errorf("read tcp: %w", os.ErrDeadlineExceeded)},
	} {
		got, reply := rediserr.Classify(tc.ctx, tc.err)
		assert.Equal(t, storeerr.Unavailable, got, name)
		assert.Nil(t, reply, name)
	}
}

// What nobody recognised is a bug to be seen: never unavailable, never
// retried.
func TestUnrecognisedIsInternal(t *testing.T) {
	bg := context.Background()
	for name, err := range map[string]error{
		"a parse failure":      errors.New("redis: can't parse reply=\"$x\""),
		"a conversion":         errors.New("strconv.ParseInt: parsing \"x\": invalid syntax"),
		"a script's own error": errors.New("redis: script failed"),
	} {
		got, reply := rediserr.Classify(bg, err)
		assert.Equal(t, storeerr.Internal, got, name)
		assert.Nil(t, reply, name)
	}
	// goredis.Nil is a missing key, never an error of the store: a store that
	// asks anyway gets the zero class
	got, _ := rediserr.Classify(bg, goredis.Nil)
	assert.Equal(t, storeerr.Internal, got)
}
