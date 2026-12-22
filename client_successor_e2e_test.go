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

// The successor end to end through the client (docs/model.md §2.1 "The
// successor"): a customer talks to their one partition; the root ends the
// session naming its successor; the next post to the partition lands in
// the successor, which names its predecessor, and the ended session reads
// as continued.

const successorE2EApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {}, endsSession: true })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      if (m.body.text === 'next') {
        ctx.emit('reply', { text: 'onward' });
        ctx.endSession({ summary: 'first visit', successor: { params: { visit: 'second' } } });
        return;
      }
      ctx.emit('reply', { text: String(ctx.session.inputs.visit ?? 'first') + ': ' + m.body.text });
    }
  });

export default bundle({ app: 'deskapp', roots: [desk], session: { partition: { by: 'customer', mode: 'one', from: 'identity.subject' }, exposed: [desk] }, inputs: { customer: 'string', visit: 'string' } });
`

const successorE2EScript = `
const { connect } = await import(process.env.ARBOR_CLIENT);
const arbor = connect({ url: process.env.ARBOR_URL, token: process.env.ARBOR_TOKEN });
const out = {};
const ac = new AbortController();
const timer = setTimeout(() => ac.abort(), 20000);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const first = await arbor.partitions.send('deskapp', 'cust-1', 'next', { root: 'desk' });
out.first = first.session.id;
for await (const f of first.session.follow({ signal: ac.signal })) {
  if (f.type === 'message' && f.kind === 'reply') { out.firstReply = f.payload.text; break; }
}
for (let i = 0; i < 400; i++) {
  const st = await arbor.partitions.get('deskapp', 'cust-1');
  if (st.runningSession && st.runningSession !== out.first) { out.running = st.runningSession; break; }
  await sleep(10);
}
const second = await arbor.partitions.send('deskapp', 'cust-1', 'hello', { root: 'desk' });
out.second = second.session.id;
out.predecessor = second.predecessor;
out.opened = second.opened;
for await (const f of second.session.follow({ signal: ac.signal })) {
  if (f.type === 'message' && f.kind === 'reply') { out.secondReply = f.payload.text; break; }
}
const ended = await first.session.describe();
out.endedStatus = ended.status;
out.successor = ended.successor;
const view = await second.session.describe();
out.viewPredecessor = view.predecessor;
clearTimeout(timer);
console.log(JSON.stringify(out));
`

func TestTheClientSDKReachesASuccessor(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	require.NoError(t, err, "node is required on PATH to run the client SDK end to end")
	dist := t.TempDir()
	buildClient(t, dist)

	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(successorE2EApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.Identity("cust-1", domain.AudienceCustomer)

	script := filepath.Join(t.TempDir(), "successor.mjs")
	require.NoError(t, os.WriteFile(script, []byte(successorE2EScript), 0o644))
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
		First           string `json:"first"`
		FirstReply      string `json:"firstReply"`
		Running         string `json:"running"`
		Second          string `json:"second"`
		Predecessor     string `json:"predecessor"`
		Opened          bool   `json:"opened"`
		SecondReply     string `json:"secondReply"`
		EndedStatus     string `json:"endedStatus"`
		Successor       string `json:"successor"`
		ViewPredecessor string `json:"viewPredecessor"`
	}
	line := strings.TrimSpace(stdout.String())
	require.NoError(t, json.Unmarshal([]byte(line[strings.LastIndex(line, "\n")+1:]), &out), stdout.String())
	assert.Equal(t, "onward", out.FirstReply)
	require.NotEmpty(t, out.Running, "the successor runs in the partition")
	assert.Equal(t, out.Running, out.Second, "the next post lands in the successor")
	assert.False(t, out.Opened, "the post opened nothing: the node had")
	assert.Equal(t, out.First, out.Predecessor)
	assert.Equal(t, "second: hello", out.SecondReply, "the successor runs with the inputs its predecessor named")
	assert.Equal(t, "closed", out.EndedStatus)
	assert.Equal(t, out.Second, out.Successor, "the ended session reads as continued")
	assert.Equal(t, out.First, out.ViewPredecessor)
}
