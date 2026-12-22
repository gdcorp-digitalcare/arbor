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
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
)

// The client SDK end to end (docs/2026-10-10-design-application.md §9): the package
// built from client/src with the workspace's tsc, run in node against a
// node over HTTP, as a web app above Arbor runs it. A plain actor replies;
// an agent asks the speaker to roll through a client tool, which the
// client answers while it follows.

const clientE2EApp = `import { actor, agent, bundle, clientTool, isMessage } from '@arbor/sdk';

const echo = actor('echo', { state: {} })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'echo: ' + m.body.text });
    }
  });

const dice = agent('dice', { instructions: 'You roll dice for the player.' })
  .wake('chat')
  .tool(clientTool({
    name: 'roll',
    description: 'Roll a die on the player device.',
    params: { type: 'object', properties: { sides: { type: 'number' } }, required: ['sides'] },
    to: 'speaker',
    timeout: '10m',
  }));

export default bundle({ app: 'clientsdk', roots: [echo, dice], session: { exposed: [echo, dice] } });
`

const clientE2EScript = `
const { connect, ArborError } = await import(process.env.ARBOR_CLIENT);
const arbor = connect({ url: process.env.ARBOR_URL, token: process.env.ARBOR_TOKEN });
const out = {};
const ac = new AbortController();
const timer = setTimeout(() => ac.abort(), 20000);

const session = await arbor.sessions.open('clientsdk');
out.roots = Object.keys(session.roots).sort();
out.ingress = session.ingress;
out.entry = (await session.describe()).entry;
const through = await arbor.sessions.open('clientsdk', { ingress: 'latest', root: 'dice' });
out.throughEntry = (await through.describe()).entry;

await session.send('hello');
for await (const f of session.follow({ signal: ac.signal })) {
  if (f.type === 'message' && f.kind === 'reply' && f.root === 'echo') { out.echo = f.payload.text; break; }
}

session.tools.on('roll', async ({ sides }) => { out.asked = sides; return { total: 4 }; });
await session.send('roll a d6 for me', { root: 'dice' });
for await (const f of session.follow({ signal: ac.signal })) {
  if (f.type === 'tool_error') throw f.error;
  if (f.type === 'call_waiting') out.call = f.call.tool;
  if (f.type === 'message' && f.kind === 'reply' && f.root === 'dice') { out.dice = f.payload.text; break; }
}

const view = await session.describe();
out.status = view.status;
out.role = view.me.participant && view.me.participant.role;
out.waiting = (await session.calls()).length;
try {
  await arbor.sessions.get('clientsdk', 'no-such-session').describe();
} catch (e) {
  out.missing = e instanceof ArborError ? e.code : String(e);
}
try {
  await arbor.sessions.get('elsewhere', session.id).describe();
} catch (e) {
  out.otherApp = e instanceof ArborError ? e.code : String(e);
}
out.aborted = ac.signal.aborted;
clearTimeout(timer);
console.log(JSON.stringify(out));
`

// buildClient compiles client/src into dir with the workspace's tsc (the
// one the SDK uses: node_modules/.bin/tsc under client/ or sdk/, from
// pnpm install), as the package's build script does.
func buildClient(t *testing.T, dir string) {
	t.Helper()
	tsc := ""
	for _, p := range []string{filepath.Join("client", "node_modules", ".bin", "tsc"), filepath.Join("sdk", "node_modules", ".bin", "tsc")} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			tsc = p
			break
		}
	}
	require.NotEmpty(t, tsc, "tsc not found under client/ or sdk/ node_modules: run pnpm install at the repo root")
	cmd := exec.Command(tsc, "-p", filepath.Join("client", "tsconfig.build.json"), "--outDir", dir)
	outb, err := cmd.CombinedOutput()
	require.NoError(t, err, "tsc: %s", outb)
	require.FileExists(t, filepath.Join(dir, "index.js"))
}

func TestTheClientSDKEndToEnd(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	require.NoError(t, err, "node is required on PATH to run the client SDK end to end")
	dist := t.TempDir()
	buildClient(t, dist)

	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "roll") {
			return scripted.Text("you rolled a 4")
		}
		return scripted.Calls(scripted.Call{Name: "roll", Args: map[string]any{"sides": 6}})
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(clientE2EApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.Identity("cust-1", domain.AudienceCustomer)

	script := filepath.Join(t.TempDir(), "e2e.mjs")
	require.NoError(t, os.WriteFile(script, []byte(clientE2EScript), 0o644))

	// the node's claim loop is kicked while the script runs, as WaitLedger
	// does between reads: the harness's clock does not move by itself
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
		Roots   []string `json:"roots"`
		Echo    string   `json:"echo"`
		Asked   float64  `json:"asked"`
		Call    string   `json:"call"`
		Dice    string   `json:"dice"`
		Status  string   `json:"status"`
		Role    string   `json:"role"`
		Waiting int      `json:"waiting"`
		Missing string   `json:"missing"`
		Other   string   `json:"otherApp"`
		Aborted bool     `json:"aborted"`
		Ingress string   `json:"ingress"`
		Entry   string   `json:"entry"`
		Through string   `json:"throughEntry"`
	}
	line := strings.TrimSpace(stdout.String())
	require.NoError(t, json.Unmarshal([]byte(line[strings.LastIndex(line, "\n")+1:]), &out), stdout.String())
	assert.Equal(t, []string{"dice", "echo"}, out.Roots)
	assert.Equal(t, "latest", out.Ingress, "an open names no ingress: latest (docs/2026-10-23-design-ingress.md §3.3)")
	assert.Equal(t, "echo", out.Entry, "an open naming no root talks to the first exposed")
	assert.Equal(t, "dice", out.Through, "an open at the root named, as the session read says")
	assert.Equal(t, "echo: hello", out.Echo, "the plain actor's reply, followed")
	assert.Equal(t, "roll", out.Call, "the call_waiting frame")
	assert.EqualValues(t, 6, out.Asked, "the client tool ran with the model's arguments")
	assert.Equal(t, "you rolled a 4", out.Dice, "the agent's reply after the client's answer")
	assert.Equal(t, "running", out.Status)
	assert.NotEmpty(t, out.Role, "the creator is a participant")
	assert.Zero(t, out.Waiting, "the call was answered")
	assert.Equal(t, "not_found.session", out.Missing, "the error envelope as an ArborError")
	assert.Equal(t, "not_found.session", out.Other, "a session named under another app is not found there")
	assert.False(t, out.Aborted, "nothing timed out")

	// the model read the client's answer as the tool's result
	answered := false
	for _, req := range n.Model.Requests() {
		raw, _ := json.Marshal(req)
		answered = answered || strings.Contains(string(raw), `\"total\":4`) || strings.Contains(string(raw), `"total":4`)
	}
	assert.True(t, answered, "the roll's result reached the model")
}
