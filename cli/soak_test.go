package cli

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/cli/soak"
	"github.com/loaapp/arbor/domain"
)

// A node that is not on loopback is refused without --live, before any
// request (the server name does not even resolve), and maps to exit 2.
func TestSoakRefusesARemoteNodeWithoutLive(t *testing.T) {
	c := newSoakCmd(&cliConfig{Server: "https://arbor.invalid"})
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs([]string{"--app", "care", "--root", "front", "--out", t.TempDir()})
	err := c.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, soak.CodeLiveRequired), err)
	assert.Equal(t, 2, ExitCode(err))
}

func TestSoakReadsTheTurnsFileAndParams(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "turns.txt")
	require.NoError(t, os.WriteFile(empty, []byte("# nothing but a comment\n\n"), 0o644))

	c := newSoakCmd(&cliConfig{Server: "http://127.0.0.1:1"})
	c.SetArgs([]string{"--app", "care", "--root", "front", "--turns", empty, "--out", dir})
	err := c.ExecuteContext(context.Background())
	assert.True(t, domain.HasCode(err, "req.invalid"), err)
	assert.Contains(t, err.Error(), "no turns")

	c = newSoakCmd(&cliConfig{Server: "http://127.0.0.1:1"})
	c.SetArgs([]string{"--app", "care", "--root", "front", "--params", "[1]", "--out", dir})
	err = c.ExecuteContext(context.Background())
	assert.True(t, domain.HasCode(err, "req.invalid"), err)
	assert.Contains(t, err.Error(), "params")
}

// The load mode refuses an extra node off loopback without --live as the
// soak does, before any request, and a load without turns.
func TestSoakLoadKeepsTheGuardOnEveryNode(t *testing.T) {
	c := newSoakCmd(&cliConfig{Server: "http://127.0.0.1:1"})
	c.SetArgs([]string{"--load", "--app", "care", "--servers", "https://arbor.invalid", "--out", t.TempDir()})
	err := c.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, soak.CodeLiveRequired), err)

	empty := filepath.Join(t.TempDir(), "turns.txt")
	require.NoError(t, os.WriteFile(empty, []byte("# nothing\n"), 0o644))
	c = newSoakCmd(&cliConfig{Server: "http://127.0.0.1:1"})
	c.SetArgs([]string{"--load", "--app", "care", "--turns", empty, "--out", t.TempDir()})
	err = c.ExecuteContext(context.Background())
	assert.True(t, domain.HasCode(err, "req.invalid"), err)
}

// The load's client keeps a connection per session, follower and spare
// for every node instead of the default two idle per host.
func TestSoakLoadPoolsConnections(t *testing.T) {
	c := pooled(&http.Client{}, 300)
	tr, ok := c.Transport.(*http.Transport)
	require.True(t, ok)
	assert.Equal(t, 300, tr.MaxIdleConnsPerHost)
	assert.Equal(t, 300, tr.MaxIdleConns)
}

// The load's client connects at most n at a time: two hundred drivers
// dialing at once overflow the node's listen backlog (128 on macOS) and
// are reset. The fake dial holds each connect until two are in flight.
func TestSoakLoadLimitsConcurrentDials(t *testing.T) {
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	inflight, most := 0, 0
	dial := limitDials(func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		inflight++
		most = max(most, inflight)
		cond.Broadcast()
		for most < 2 {
			cond.Wait()
		}
		inflight--
		mu.Unlock()
		return nil, nil
	}, 2)
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = dial(context.Background(), "tcp", "127.0.0.1:1")
		}()
	}
	wg.Wait()
	assert.Equal(t, 2, most)
	tr := pooled(&http.Client{}, 10).Transport.(*http.Transport)
	assert.NotNil(t, tr.DialContext)
}
