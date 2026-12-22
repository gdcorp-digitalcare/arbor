package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// The partition claim through the client built from client/src
// (docs/2026-10-04-design-access.md §6): a BFF minted the token bound to acme; the
// client's me() shows it, a post to acme's address opens a session there,
// and acme's neighbour is refused, as is the neighbour's session.

const partitionClaimE2EScript = `
const { connect, ArborError } = await import(process.env.ARBOR_CLIENT);
const arbor = connect({ url: process.env.ARBOR_URL, token: process.env.ARBOR_TOKEN });
const out = {};
const code = async (p) => { try { await p; return 'ok'; } catch (e) { return e instanceof ArborError ? e.code : String(e); } };
const me = await arbor.me();
out.partition = me.partition;
const sent = await arbor.partitions.send('deskapp', 'acme', 'hello', { root: 'desk' });
out.opened = sent.opened;
const view = await sent.session.describe();
out.viewPartition = view.partition;
out.other = await code(arbor.partitions.send('deskapp', 'globex', 'not mine', { root: 'desk' }));
out.otherState = await code(arbor.partitions.get('deskapp', 'globex'));
out.otherSession = await code(arbor.sessions.get(process.env.OTHER_APP, process.env.OTHER_SESSION).describe());
console.log(JSON.stringify(out));
`

func TestTheClientSDKPartitionClaim(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	require.NoError(t, err, "node is required on PATH to run the client SDK end to end")
	dist := t.TempDir()
	buildClient(t, dist)

	n := arbortest.New(t)
	// the partition from the token's claim (session.partition.from)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(strings.Replace(partitionE2EApp, "from: 'identity.subject'", "from: 'identity.partition'", 1))}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.IdentityIn("acme", "cust-1", domain.AudienceCustomer)
	other := n.OpenAs(n.IdentityIn("globex", "cust-2", domain.AudienceCustomer), app, nil)

	script := filepath.Join(t.TempDir(), "claim.mjs")
	require.NoError(t, os.WriteFile(script, []byte(partitionClaimE2EScript), 0o644))
	ctx, stop := context.WithCancel(n.Ctx)
	defer stop()
	go func() {
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				n.Kick()
			}
		}
	}()

	cmd := exec.CommandContext(ctx, nodeBin, script)
	cmd.Env = append(os.Environ(), "ARBOR_URL="+n.URL(), "ARBOR_TOKEN="+cust.Token, "OTHER_SESSION="+other.Session.ID, "OTHER_APP="+other.Session.App,
		"ARBOR_CLIENT=file://"+filepath.ToSlash(filepath.Join(dist, "index.js")))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoError(t, cmd.Run(), "node: %s\n%s", stderr.String(), stdout.String())

	var out struct {
		Partition     string `json:"partition"`
		Opened        bool   `json:"opened"`
		ViewPartition string `json:"viewPartition"`
		Other         string `json:"other"`
		OtherState    string `json:"otherState"`
		OtherSession  string `json:"otherSession"`
	}
	line := strings.TrimSpace(stdout.String())
	require.NoError(t, json.Unmarshal([]byte(line[strings.LastIndex(line, "\n")+1:]), &out), stdout.String())
	assert.Equal(t, "acme", out.Partition, "me() carries the claim")
	assert.True(t, out.Opened)
	assert.Equal(t, "acme", out.ViewPartition)
	assert.Equal(t, "auth.forbidden", out.Other, "another partition's address")
	assert.Equal(t, "auth.forbidden", out.OtherState, "another partition's state")
	assert.Equal(t, "auth.forbidden", out.OtherSession, "another partition's session")
}
