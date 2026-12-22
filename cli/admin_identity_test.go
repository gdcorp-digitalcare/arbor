package cli

import (
	"bytes"
	"context"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// syncBuffer is a stderr the test can read while the command writes.
type syncBuffer struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	line chan struct{}
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, err := b.buf.Write(p)
	select {
	case b.line <- struct{}{}:
	default:
	}
	return n, err
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var setupURL = regexp.MustCompile(`setup: (https?://[^ ]+/ui/join\?code=[A-Za-z0-9_-]{32}) \(one time, expires [^)]+\)\n`)

// `arbor serve --auth users,…` on an empty data dir prints one setup URL on
// stderr; `arbor admin bootstrap` mints another from the box (the data
// dir, not the API) and prints it on stdout.
func TestServePrintsTheSetupURLAndAdminBootstrapMintsAnother(t *testing.T) {
	dir := t.TempDir()
	stderr := &syncBuffer{line: make(chan struct{}, 1)}
	root := newRoot()
	root.SetErr(stderr)
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"serve", "--data-dir", dir, "--listen", "127.0.0.1:0", "--auth", "users,local,jwt", "--behavior", "echo", "--secret", "test", "--node-id", "cli-test"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	deadline := time.After(30 * time.Second)
	for !setupURL.MatchString(stderr.String()) {
		select {
		case <-stderr.line:
		case err := <-done:
			t.Fatalf("serve returned before printing a setup URL: %v", err)
		case <-deadline:
			t.Fatalf("no setup URL; stderr: %q", stderr.String())
		}
	}
	cancel()
	require.NoError(t, <-done)
	assert.Len(t, setupURL.FindAllString(stderr.String(), -1), 1, "printed once")
	assert.Regexp(t, `setup: http://127\.0\.0\.1:\d+/ui/join`, stderr.String(), "on the address it listens on")

	var stdout bytes.Buffer
	root = newRoot()
	root.SetOut(&stdout)
	root.SetArgs([]string{"admin", "bootstrap", "--data-dir", dir, "--base", "https://arbor.box:8443"})
	require.NoError(t, root.ExecuteContext(context.Background()))
	assert.Regexp(t, `^setup: https://arbor\.box:8443/ui/join\?code=[A-Za-z0-9_-]{32} \(one time, expires \S+\)\n$`, stdout.String())
}
