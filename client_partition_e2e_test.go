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

// The partition address end to end (docs/model.md §2.1): the client built
// from client/src posts to a one partition twice, as a customer whose
// partition is their own subject; the first post opens the session and the
// second reaches it; the partition's state names it; another customer's
// partition is not theirs.

const partitionE2EApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'desk: ' + m.body.text });
    }
  });

export default bundle({ app: 'deskapp', roots: [desk], session: { partition: { by: 'customer', mode: 'one', from: 'identity.subject' }, exposed: [desk] }, inputs: { customer: 'string' } });
`

const partitionE2EScript = `
const { connect, ArborError } = await import(process.env.ARBOR_CLIENT);
const arbor = connect({ url: process.env.ARBOR_URL, token: process.env.ARBOR_TOKEN });
const out = {};
const ac = new AbortController();
const timer = setTimeout(() => ac.abort(), 20000);

const first = await arbor.partitions.send('deskapp', 'cust-1', 'hello', { root: 'desk' });
out.firstOpened = first.opened;
out.mode = first.mode;
out.firstSession = first.session.id;
for await (const f of first.session.follow({ signal: ac.signal })) {
  if (f.type === 'message' && f.kind === 'reply') { out.reply = f.payload.text; break; }
}
const second = await arbor.partitions.send('deskapp', 'cust-1', 'again', { root: 'desk' });
out.secondOpened = second.opened;
out.secondSession = second.session.id;
const state = await arbor.partitions.get('deskapp', 'cust-1');
out.running = state.runningSession;
out.stateMode = state.mode;
const view = await second.session.describe();
out.viewPartition = view.partition;
out.viewMode = view.partitionMode;
out.viewIngress = view.ingress;
const through = await arbor.partitions.send('deskapp', 'cust-1', 'by name', { ingress: 'latest', root: 'desk' });
out.throughSession = through.session.id;
try {
  await arbor.partitions.send('deskapp', 'cust-1', 'nowhere', { root: 'nope' });
} catch (e) {
  out.nowhere = e instanceof ArborError ? e.code : String(e);
}
try {
  await arbor.partitions.send('deskapp', 'cust-2', 'not mine', { root: 'desk' });
} catch (e) {
  out.other = e instanceof ArborError ? e.code : String(e);
}
clearTimeout(timer);
console.log(JSON.stringify(out));
`

func TestTheClientSDKPartitionAddress(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	require.NoError(t, err, "node is required on PATH to run the client SDK end to end")
	dist := t.TempDir()
	buildClient(t, dist)

	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(partitionE2EApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.Identity("cust-1", domain.AudienceCustomer)

	script := filepath.Join(t.TempDir(), "partition.mjs")
	require.NoError(t, os.WriteFile(script, []byte(partitionE2EScript), 0o644))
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
	cmd.Env = append(os.Environ(), "ARBOR_URL="+n.URL(), "ARBOR_TOKEN="+cust.Token, "ARBOR_CLIENT=file://"+filepath.ToSlash(filepath.Join(dist, "index.js")))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoError(t, cmd.Run(), "node: %s\n%s", stderr.String(), stdout.String())

	var out struct {
		FirstOpened   bool   `json:"firstOpened"`
		Mode          string `json:"mode"`
		FirstSession  string `json:"firstSession"`
		Reply         string `json:"reply"`
		SecondOpened  bool   `json:"secondOpened"`
		SecondSession string `json:"secondSession"`
		Running       string `json:"running"`
		StateMode     string `json:"stateMode"`
		ViewPartition string `json:"viewPartition"`
		ViewMode      string `json:"viewMode"`
		Other         string `json:"other"`
		ViewIngress   string `json:"viewIngress"`
		Through       string `json:"throughSession"`
		Nowhere       string `json:"nowhere"`
	}
	line := strings.TrimSpace(stdout.String())
	require.NoError(t, json.Unmarshal([]byte(line[strings.LastIndex(line, "\n")+1:]), &out), stdout.String())
	assert.True(t, out.FirstOpened, "the first post opened the session")
	assert.Equal(t, "one", out.Mode)
	assert.Equal(t, "desk: hello", out.Reply)
	assert.False(t, out.SecondOpened, "the second reached it")
	assert.Equal(t, out.FirstSession, out.SecondSession)
	assert.Equal(t, out.FirstSession, out.Running, "the partition's running session")
	assert.Equal(t, "one", out.StateMode)
	assert.Equal(t, "cust-1", out.ViewPartition)
	assert.Equal(t, "one", out.ViewMode)
	assert.Equal(t, "latest", out.ViewIngress, "the session came through latest (docs/2026-10-23-design-ingress.md §3.5)")
	assert.Equal(t, out.FirstSession, out.Through, "a post to the root named reaches the running session")
	assert.Equal(t, "conflict.partition_root", out.Nowhere, "a root the running session's revision has not is refused")
	assert.Equal(t, "auth.forbidden", out.Other, "another customer's partition is not the caller's")
}
