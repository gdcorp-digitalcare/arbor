package scenarios_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
)

// Two one-agent apps for the soak: one keeps notes (uses the memory
// module), one uses no module.
const soakNotesApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You answer in one line.' }).wake('chat');

export default bundle({ app: 'soak-notes', roots: [desk], session: { exposed: [desk] }, uses: { memory: {} } });
`

const soakPlainApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You answer in one line.' }).wake('chat');

export default bundle({ app: 'soak-plain', roots: [desk], session: { exposed: [desk] } });
`

// `arbor soak` end to end against a real node, through the command tree a
// binary runs: it opens a session, sends its turns, waits for each reply,
// and snapshots the session through the node's own routes. Its unit tests
// answer from a server written for them, so when memory became a module
// and the session's memory route went away they stayed green while every
// real soak failed at the snapshot. An app that keeps notes has them in
// the snapshot; an app that uses no memory still snapshots.
func TestArborSoakEndToEnd(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if !scripted.CalledSinceUser(req, "remember") && offers(req, "remember") {
			return scripted.Calls(scripted.Call{Name: "remember", Args: map[string]any{"key": "topic", "text": "Wants the opening hours."}})
		}
		return scripted.Text("noted: " + scripted.LastUserText(req))
	}))
	soaker := n.Identity("soaker", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead)
	turns := filepath.Join(t.TempDir(), "turns.txt")
	require.NoError(t, os.WriteFile(turns, []byte("when do you open?\nand on sunday?\n"), 0o644))

	for _, tc := range []struct {
		name, src string
		notes     bool
	}{{"an app that keeps notes", soakNotesApp, true}, {"an app with no module", soakPlainApp, false}} {
		t.Run(tc.name, func(t *testing.T) {
			app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(tc.src)}})
			n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}})
			out := t.TempDir()
			root := cli.NewRoot()
			root.SetArgs([]string{"soak", "--server", n.URL(), "--token", soaker.Token, "--app", app, "--turns", turns, "--out", out, "--turn-timeout", "30s"})
			captureStdout(t, func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				require.NoError(t, root.ExecuteContext(ctx), "a soak whose turns were all answered returns no error")
			})
			sessions, err := filepath.Glob(filepath.Join(out, "*", "session.json"))
			require.NoError(t, err)
			require.Len(t, sessions, 1, "one session, snapshotted")
			dir := filepath.Dir(sessions[0])
			for _, f := range []string{"ledger.json", "costs.json", "memory.json", "session.json", "turns.json"} {
				_, err := os.Stat(filepath.Join(dir, f))
				assert.NoError(t, err, f)
			}
			var recs []struct {
				Reply string `json:"reply"`
			}
			raw, err := os.ReadFile(filepath.Join(dir, "turns.json"))
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(raw, &recs))
			require.Len(t, recs, 2)
			assert.Equal(t, "noted: and on sunday?", recs[1].Reply)
			mem, err := os.ReadFile(filepath.Join(dir, "memory.json"))
			require.NoError(t, err)
			if tc.notes {
				assert.Contains(t, string(mem), "Wants the opening hours.", "the note the agent kept is in the snapshot")
			} else {
				assert.NotContains(t, string(mem), "topic")
			}
			_, err = os.Stat(filepath.Join(out, "report.md"))
			assert.NoError(t, err, "the report")
		})
	}
}

// offers says the request offers the model a tool of that name.
func offers(req model.Request, tool string) bool {
	for _, t := range req.Tools {
		if t.Name == tool {
			return true
		}
	}
	return false
}
