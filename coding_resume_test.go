package arbor_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
	"github.com/loaapp/workspace/engine"
)

const fixedCalc = "package calc\n\n// Add sums two numbers.\nfunc Add(a, b int) int { return a + b }\n"

// codingMovePatch fixes Add while moving calc.go to add.go, and adds a file.
const codingMovePatch = "*** Begin Patch\n*** Update File: calc.go\n*** Move to: add.go\n@@\n" +
	"-func Add(a, b int) int { return a - b }\n+func Add(a, b int) int { return a + b }\n" +
	"*** Add File: notes.txt\n+fixed\n*** End Patch\n"

// codingChange is one change the agent makes through its workspace: the
// tool, its arguments, the recorded call's name, the facts' kind, and the
// files it leaves (path to content).
type codingChange struct {
	tool   string
	args   map[string]any
	method string
	fact   string
	files  map[string]string
	patch  bool
}

// codingChangeRun is what a session that made the change shows: the
// workspace's facts of the change's kind on the ledger (their bodies), what
// the agent read back, whether the record was lost once, and the tree.
type codingChangeRun struct {
	facts  []map[string]any
	output string
	lost   bool
	clone  string
}

// runCodingChange runs a session whose agent reads calc.go and makes c,
// with the first commit that records c's result lost when lose is set (the
// node died after the engine's change and before the step committed).
func runCodingChange(t *testing.T, c codingChange, lose bool) codingChangeRun {
	t.Helper()
	codingGitBin(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	coord := memory.NewCoordinationStore()
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_read"):
			return scripted.Calls(scripted.Call{Name: "ws_read", Args: map[string]any{"path": "calc.go"}})
		case !scripted.CalledSinceUser(req, c.tool):
			return scripted.Calls(scripted.Call{Name: c.tool, Args: c.args})
		}
		return scripted.Text("changed")
	}), arbortest.WithConfig(func(cf *arbor.Config) { cf.CodingHome = home }),
		arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	remote := codingRemote(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(codingApp)}})
	section := `{"repo":{"app":{"url":` + strconv.Quote(remote) + `}}` + map[bool]string{true: `,"tool":{"patch":{"enabled":true}}`}[c.patch] + `}`
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(codingmod.Name, json.RawMessage(section)))

	var lost atomic.Bool
	if lose {
		coord.FailCommitWhen(func(sc domain.StepCommit) bool {
			return bytes.Contains(sc.Out.Recorded, []byte(c.method)) && lost.CompareAndSwap(false, true)
		}, errors.New("the node died here"))
	}

	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	root := n.Say(ses.Session.ID, "fixer", "fix Add", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	r := n.WaitAtRest(ses.Session.ID)
	require.Equal(t, []string{"changed"}, arbortest.Replies(r, root), arbortest.Dump(r))

	outs := toolOutputs(n.Model.Requests())
	require.Len(t, outs[c.tool], 1, arbortest.Dump(r))
	ws := codingWorkspaceOf(t, r)
	run := codingChangeRun{output: outs[c.tool][0], lost: lost.Load()}
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.FromAgent == ws.ID && e.Kind == c.fact {
			run.facts = append(run.facts, outboxBody(e.Payload))
		}
	}
	sort.Slice(run.facts, func(i, j int) bool { return run.facts[i]["path"].(string) < run.facts[j]["path"].(string) })
	row, err := n.App.Coding.Store().Get(n.Ctx, ws.ID)
	require.NoError(t, err)
	run.clone = row.Clone
	return run
}

// without is a fact's body with keys left out.
func without(body map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for k, v := range body {
		out[k] = v
	}
	for _, k := range keys {
		delete(out, k)
	}
	return out
}

// A workspace's change whose record is lost (the node died after the
// engine changed the files and before the step holding the recorded call
// committed) is made again by the resumed turn under the same call id and
// the same arguments: the SDK's workspace builds them from the actor's
// committed book and the message, so engine.Asked gives the first send's
// hash, and the engine answers the repeat from its receipt (never
// files.OtherCall, req.invalid.params). The files are changed once, the
// agent reads a change, not a refusal, and the ledger records the change
// once: the lost step's fact was never committed, and the repeat's answer
// carries the fact again from the receipt (the workspace module v0.8.1),
// equal to what a change that committed the first time records but for
// repeated: true (and, an edit's, the fields saying how it matched; a
// patch's, its chunks' tiers).
func TestCodingAResumedChangeIsTheEnginesRepeatAndRecordedOnce(t *testing.T) {
	for name, c := range map[string]codingChange{
		"write": {tool: "ws_write", args: map[string]any{"path": "calc.go", "content": fixedCalc}, method: "coding.write", fact: engine.FactWrite,
			files: map[string]string{"calc.go": fixedCalc}},
		"edit": {tool: "ws_edit", args: map[string]any{"path": "calc.go", "old_string": "a - b", "new_string": "a + b"}, method: "coding.edit", fact: engine.FactEdit,
			files: map[string]string{"calc.go": fixedCalc}},
		"patch": {tool: "ws_patch", args: map[string]any{"patch": codingMovePatch}, method: "coding.patch", fact: engine.FactEdit, patch: true,
			files: map[string]string{"add.go": fixedCalc, "notes.txt": "fixed\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			first := runCodingChange(t, c, false)
			resumed := runCodingChange(t, c, true)
			require.True(t, resumed.lost, "the change's record was lost once")

			assert.Contains(t, resumed.output, "a repeated call", "the resumed call was answered from the engine's receipt: %s", resumed.output)
			assert.NotContains(t, resumed.output, `"error"`, resumed.output)
			for path, want := range c.files {
				b, err := os.ReadFile(filepath.Join(resumed.clone, path))
				require.NoError(t, err, path)
				assert.Equal(t, want, string(b), path)
			}

			require.Len(t, resumed.facts, len(first.facts), "one fact per file changed: %v", resumed.facts)
			require.NotEmpty(t, first.facts)
			for i, got := range resumed.facts {
				assert.Equal(t, true, got["repeated"], "the repeat's fact says so: %v", got)
				assert.Nil(t, got["diff_unavailable"], "the receipt kept what the diff needs: %v", got)
				matched := []string{"repeated", "replaced", "tier", "drifted", "tiers"}
				assert.Equal(t, without(first.facts[i], matched...), without(got, matched...), "the fact a first-time change records, but for repeated")
			}
			if name == "patch" {
				ops := []any{resumed.facts[0]["op"], resumed.facts[1]["op"]}
				assert.Equal(t, []any{"R", "A"}, ops, "a move is R")
				assert.Equal(t, "calc.go", resumed.facts[0]["from"])
			}
		})
	}
}
