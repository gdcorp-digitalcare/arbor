package scenarios_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/usecase"
)

// Seed 25 (examples/seed/25-a2a-coder): an A2A coding agent. The task root, the
// foreman, is a plain actor with a task behavior; it spawns a worker (model role
// fast, the ws_ tools) and a reviewer (model role review, no tools), runs the
// review loop in code, and has the worker push the branch only after the
// reviewer approves, the push itself waiting for a person's approval. These
// tests run it on the memory stores with a scripted model behind each role and a
// local bare repository behind the coding.repo alias the settings name.

const a2aCoderDir = "../../examples/seed/25-a2a-coder"

// a2aCoderEdit is the worker's change for a round: round 1 fixes Add, a later
// round adds a line to its comment, so every round's diff differs.
func a2aCoderEdit(round int) map[string]any {
	if round <= 1 {
		return map[string]any{"path": "calc.go", "old_string": "return a - b", "new_string": "return a + b"}
	}
	return map[string]any{"path": "calc.go", "old_string": "// Add sums two numbers.", "new_string": fmt.Sprintf("// Add sums two numbers (round %d).", round)}
}

var (
	a2aRound   = regexp.MustCompile(`ROUND (\d+)`)
	a2aHexHead = regexp.MustCompile(`"head":"([0-9a-f]{7,40})"`)
	a2aBranch  = regexp.MustCompile(`"branch":"([^"]+)"`)
)

func a2aRoundOf(text string) int {
	m := a2aRound.FindStringSubmatch(text)
	if m == nil {
		return 1
	}
	var n int
	_, _ = fmt.Sscanf(m[1], "%d", &n)
	return n
}

// a2aOutText is the text of a ws_ tool's JSON result, or the output itself.
func a2aOutText(out string) string {
	var r struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(out), &r) == nil && r.Text != "" {
		return r.Text
	}
	return out
}

// a2aWorkerModel is the worker's model: it reads and edits calc.go, shows its
// diff and replies with the typed result; told the review approved, it commits,
// pushes (the push waits for a person), reads the head and replies with the
// branch and the commit.
func a2aWorkerModel(req model.Request) scripted.Reply {
	u := scripted.LastUserText(req)
	if strings.Contains(u, "APPROVED") {
		switch {
		case !scripted.CalledSinceUser(req, "ws_commit"):
			return scripted.Calls(scripted.Call{Name: "ws_commit", Args: map[string]any{"message": "fix Add: it subtracted"}})
		case !scripted.CalledSinceUser(req, "ws_push"):
			return scripted.Calls(scripted.Call{Name: "ws_push", Args: map[string]any{}})
		case !scripted.CalledSinceUser(req, "ws_status"):
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{}})
		}
		out := scripted.LastOutput(req)
		reply := map[string]any{"summary": "pushed", "files": []string{"calc.go"}, "diff": ""}
		if m := a2aHexHead.FindStringSubmatch(out); m != nil {
			reply["commit"] = m[1]
		}
		if m := a2aBranch.FindStringSubmatch(out); m != nil {
			reply["branch"] = m[1]
		}
		b, _ := json.Marshal(reply)
		return scripted.Text(string(b))
	}
	round := a2aRoundOf(u)
	switch {
	case !scripted.CalledSinceUser(req, "ws_read"):
		return scripted.Calls(scripted.Call{Name: "ws_read", Args: map[string]any{"path": "calc.go"}})
	case !scripted.CalledSinceUser(req, "ws_edit"):
		return scripted.Calls(scripted.Call{Name: "ws_edit", Args: a2aCoderEdit(round)})
	case !scripted.CalledSinceUser(req, "ws_diff"):
		return scripted.Calls(scripted.Call{Name: "ws_diff", Args: map[string]any{}})
	}
	b, _ := json.Marshal(map[string]any{"summary": fmt.Sprintf("round %d: fixed calc.go", round), "files": []string{"calc.go"}, "diff": a2aOutText(scripted.LastOutput(req))})
	return scripted.Text(string(b))
}

// a2aVerdict is one reviewer reply.
type a2aVerdict struct {
	Approve  bool             `json:"approve"`
	Findings []map[string]any `json:"findings"`
}

var (
	a2aApprove = a2aVerdict{Approve: true, Findings: []map[string]any{}}
	a2aFinding = a2aVerdict{Findings: []map[string]any{{"file": "calc.go", "line": 4, "issue": "the comment does not say what Add returns"}}}
)

// a2aReviewerModel answers round n with verdicts[n-1] (the last one past the end).
func a2aReviewerModel(verdicts []a2aVerdict) scripted.Responder {
	return func(req model.Request) scripted.Reply {
		i := a2aRoundOf(scripted.LastUserText(req)) - 1
		if i >= len(verdicts) {
			i = len(verdicts) - 1
		}
		b, _ := json.Marshal(verdicts[i])
		return scripted.Text(string(b))
	}
}

type a2aPricer struct{ micros int64 }

func (p a2aPricer) Price(context.Context, price.Request) (domain.Cost, error) {
	return domain.Priced(p.micros, "test_pricer", ""), nil
}

// a2aRig is one node with the seed published and a session open.
type a2aRig struct {
	t        *testing.T
	n        *arbortest.Node
	remote   string
	app      string
	cust     arbortest.Caller
	ops      arbortest.Caller
	sid      string
	worker   *scripted.Provider
	reviewer *scripted.Provider
	fast     domain.ModelConfig
	review   domain.ModelConfig
	mu       sync.Mutex
}

func newA2ARig(t *testing.T, verdicts []a2aVerdict, pricePerCall int64) *a2aRig {
	t.Helper()
	return newA2ARigModels(t, a2aWorkerModel, a2aReviewerModel(verdicts), pricePerCall)
}

func newA2ARigModels(t *testing.T, worker, reviewer scripted.Responder, pricePerCall int64) *a2aRig {
	t.Helper()
	remote := seedCodingRemote(t)
	home := t.TempDir()
	r := &a2aRig{t: t, remote: remote}
	r.worker = scripted.New("responses", worker)
	r.reviewer = scripted.New("anthropic", reviewer)
	reg := providers.Default()
	reg.Register(arbortest.ModelAPI, func(model.Endpoint) (model.Provider, error) { return scripted.New(arbortest.ModelAPI, nil), nil })
	reg.Register("responses", func(model.Endpoint) (model.Provider, error) { return r.worker, nil })
	reg.Register("anthropic", func(model.Endpoint) (model.Provider, error) { return r.reviewer, nil })
	opts := []arbor.Option{arbor.WithProviders(reg)}
	if pricePerCall > 0 {
		opts = append(opts, arbor.WithPricer(a2aPricer{micros: pricePerCall}))
	}
	r.n = arbortest.New(t, arbortest.WithRealCodingTick(), arbortest.WithArborOptions(opts...),
		arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome, c.CodingSandbox = home, []string{"none"} }))
	r.app = r.n.PublishDir(a2aCoderDir)
	settings, err := arbor.ReadSettingsFile(a2aCoderDir + "/settings.yaml")
	require.NoError(t, err)
	settings.App = r.app
	settings.Models = a2aModels(t)
	// the seed names its repository alias; the story's bare remote is behind it
	c, err := codingmod.ConfigOf(&settings, "")
	require.NoError(t, err)
	require.Contains(t, c.Repos, "app", "the seed's settings name the repository alias app")
	c.Repos["app"] = codingmod.Repo{URL: remote, Push: codingmod.PushBranch}
	c.Sandbox = codingmod.SandboxNone
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	settings = settings.WithSection(codingmod.Name, raw)
	// each role keeps the model the seed names; only the address is the scripted one
	r.fast, r.review = settings.Models["fast"], settings.Models["review"]
	require.NotEmpty(t, r.fast.Model, "the seed maps the role fast")
	require.NotEmpty(t, r.review.Model, "the seed maps the role review")
	require.NotEqual(t, r.fast.Model, r.review.Model)
	for role, m := range settings.Models {
		m.BaseURL, m.APIKey = "http://scripted.invalid", ""
		settings.Models[role] = m
	}
	r.n.PutSettings(settings)
	r.cust = r.n.Identity("client", domain.AudienceCustomer)
	// the worker is not exposed, so only an operator reaches its held push: the person who approves it
	r.ops = r.n.Identity("ops", domain.AudienceEmployee)
	r.sid = r.n.OpenAs(r.cust, r.app, nil).Session.ID
	return r
}

// task opens a task root and posts the A2A message the edge would: text and one data part.
func (r *a2aRig) task(text string, data map[string]any) string {
	r.t.Helper()
	ctx := r.cust.Context(r.n.Ctx)
	c, err := r.n.App.Callers.Session(ctx, r.sid)
	require.NoError(r.t, err)
	tgt, err := r.n.App.Roots.OpenInstance(ctx, c, "foreman", "")
	require.NoError(r.t, err)
	body := map[string]any{"text": text}
	if data != nil {
		body["data"] = data
	}
	b, _ := json.Marshal(body)
	_, err = r.n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: tgt.Agent.ID, Payload: b})
	require.NoError(r.t, err)
	r.n.Kick()
	return tgt.Agent.ID
}

// a2aTaskOf is the task the foreman shows (arbor.a2a.task).
func a2aTaskOf(t *testing.T, r usecase.ReadLedgerResult, id string) (state string, task map[string]any) {
	t.Helper()
	for _, a := range r.Agents {
		if a.ID != id {
			continue
		}
		raw, ok := domain.ShownValue(a.Projection, "arbor.a2a.task")
		if !ok {
			return "", nil
		}
		require.NoError(t, json.Unmarshal(raw, &task))
		s, _ := task["state"].(string)
		return s, task
	}
	t.Fatalf("no agent %s", id)
	return "", nil
}

// artifactOf is the task's artifact of that name (nil when it has none).
func artifactOf(task map[string]any, name string) map[string]any {
	arts, _ := task["artifacts"].([]any)
	for _, a := range arts {
		m, _ := a.(map[string]any)
		if m["artifactId"] == name {
			return m
		}
	}
	return nil
}

// textOf is an artifact's or a message's first text part.
func partText(v map[string]any) string {
	parts, _ := v["parts"].([]any)
	for _, p := range parts {
		if m, _ := p.(map[string]any); m != nil {
			if s, ok := m["text"].(string); ok {
				return s
			}
		}
	}
	return ""
}

func (r *a2aRig) waitState(id string, states ...string) (usecase.ReadLedgerResult, map[string]any) {
	r.t.Helper()
	var task map[string]any
	res := r.n.WaitLedger(r.sid, func(l usecase.ReadLedgerResult) bool {
		var s string
		s, task = a2aTaskOf(r.t, l, id)
		for _, w := range states {
			if s == w {
				return true
			}
		}
		return false
	})
	return res, task
}

// waitAsk waits for the task to ask its caller about the held push (input-required) and returns the question.
func (r *a2aRig) waitAsk(id string) (res usecase.ReadLedgerResult, question string) {
	r.t.Helper()
	res, task := r.waitState(id, "input-required")
	msg, _ := task["message"].(map[string]any)
	require.NotNil(r.t, msg, "the task asks a question: %v", task)
	return res, partText(msg)
}

// reply posts the A2A client's next message to the task, as the edge would (a SendMessage with the taskId).
func (r *a2aRig) reply(id string, body map[string]any) {
	r.t.Helper()
	ctx := r.cust.Context(r.n.Ctx)
	c, err := r.n.App.Callers.Session(ctx, r.sid)
	require.NoError(r.t, err)
	b, _ := json.Marshal(body)
	_, err = r.n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: id, Payload: b})
	require.NoError(r.t, err)
	r.n.Kick()
}

// approvePush is the whole decision: the task asks, the client says approve.
func (r *a2aRig) approvePush(id string) {
	r.t.Helper()
	r.waitAsk(id)
	r.reply(id, map[string]any{"text": "approve"})
}

// heldPush is the worker's push as an operator lists it (an operator reaches every hold: the floor).
func (r *a2aRig) heldPush() (agentID, callID string) {
	r.t.Helper()
	code, body := arbortest.HTTPGet(r.t, r.n, "/v1/apps/"+r.app+"/sessions/"+r.sid+"/calls", r.ops.Token)
	require.Equal(r.t, http.StatusOK, code, body)
	var calls struct {
		Calls []struct {
			AgentID string `json:"agent_id"`
			CallID  string `json:"call_id"`
			Tool    string `json:"tool"`
			Reason  string `json:"reason"`
			To      struct {
				Parent bool `json:"parent"`
			} `json:"to"`
		} `json:"calls"`
	}
	require.NoError(r.t, json.Unmarshal([]byte(body), &calls))
	for _, c := range calls.Calls {
		if c.Tool == "ws_push" {
			require.Equal(r.t, string(domain.HoldApproval), c.Reason)
			require.True(r.t, c.To.Parent, "the push waits on the worker's parent: %s", body)
			return c.AgentID, c.CallID
		}
	}
	r.t.Fatalf("no ws_push call is held: %s\n%s", body, arbortest.Dump(r.n.Ledger(r.sid)))
	return "", ""
}

func (r *a2aRig) branches() string {
	return seedCodingGit(r.t, r.remote, "branch", "--list", "arbor/*", "feature/*")
}

// waitChildrenGone waits until the task's workers are gone: a task that ends leaves nothing running.
func (r *a2aRig) waitChildrenGone() {
	r.t.Helper()
	r.n.WaitLedger(r.sid, func(l usecase.ReadLedgerResult) bool {
		for _, a := range l.Agents {
			if a.ParentID != "" && a.Status.Live() {
				return false
			}
		}
		return true
	})
}

const a2aInstruction = "Fix Add in calc.go: it subtracts."

// (a) The reviewer approves in round one; the push waits for a person (the task
// asks its caller, input-required); once the caller approves the task completes with
// its artifacts and the branch, and the branch holds the fix.
func TestSeedA2ACoderApprovedInRoundOne(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aApprove}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/fix-add", "instruction": a2aInstruction})

	_, question := rig.waitAsk(id)
	_, task := rig.waitState(id, "input-required")
	assert.Empty(t, rig.branches(), "nothing is pushed before the approval")
	assert.Contains(t, question, "push", "the question says what is asked: %s", question)
	assert.Nil(t, artifactOf(task, "push-status"), "the held push is the task's question, not a note: %v", task)

	rig.reply(id, map[string]any{"text": "approve"})
	res, task := rig.waitState(id, "completed")
	require.Equal(t, "completed", task["state"], arbortest.Dump(res))

	assert.Equal(t, "feature/fix-add", strings.TrimSpace(rig.branches()), "the caller's branch name is the pushed branch")
	assert.Contains(t, seedCodingGit(t, rig.remote, "show", "feature/fix-add:calc.go"), "return a + b")

	diff := artifactOf(task, "diff")
	require.NotNil(t, diff, "the diff is an artifact: %v", task)
	assert.Contains(t, partText(diff), "return a + b")
	assert.Equal(t, "diff", diff["kind"])
	sum := artifactOf(task, "summary")
	require.NotNil(t, sum)
	assert.NotEmpty(t, partText(sum))
	result := artifactOf(task, "result")
	require.NotNil(t, result)
	data := (result["parts"].([]any)[0].(map[string]any))["data"].(map[string]any)
	assert.Equal(t, "feature/fix-add", data["branch"])
	assert.EqualValues(t, 1, data["rounds"])
	assert.Equal(t, "approved", data["verdict"])
	head := seedCodingGit(t, rig.remote, "rev-parse", "feature/fix-add")
	assert.True(t, strings.HasPrefix(head, fmt.Sprint(data["commit"])), "the commit the task names is the branch's head: %v vs %s", data["commit"], head)
	// the diff artifact is not carried by the reply: the data names no diff text
	_, hasDiff := data["diff"]
	assert.False(t, hasDiff)
}

// (b) The reviewer finds a flaw in round one and approves in round two: the
// worker is told the findings, fixes, and the task completes in two rounds.
func TestSeedA2ACoderFindingsThenApproval(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aFinding, a2aApprove}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/two-rounds", "instruction": a2aInstruction})
	rig.approvePush(id)
	res, task := rig.waitState(id, "completed")
	require.Equal(t, "completed", task["state"], arbortest.Dump(res))
	data := (artifactOf(task, "result")["parts"].([]any)[0].(map[string]any))["data"].(map[string]any)
	assert.EqualValues(t, 2, data["rounds"])
	// the worker read the finding in its second round
	var told bool
	for _, req := range rig.worker.Requests() {
		if strings.Contains(scripted.LastUserText(req), "the comment does not say what Add returns") {
			told = true
		}
	}
	assert.True(t, told, "the worker is told the reviewer's findings")
	assert.Contains(t, seedCodingGit(t, rig.remote, "show", "feature/two-rounds:calc.go"), "(round 2)", "the second round's change is pushed")
	// the reviewer saw the second round's diff, too
	var saw bool
	for _, req := range rig.reviewer.Requests() {
		if strings.Contains(scripted.LastUserText(req), "(round 2)") {
			saw = true
		}
	}
	assert.True(t, saw, "the reviewer read the second diff")
}

// (c) The reviewer rejects every round: the task fails after the rounds, with
// the findings, and nothing is pushed.
func TestSeedA2ACoderRejectedEveryRound(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aFinding}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/never", "instruction": a2aInstruction})
	res, task := rig.waitState(id, "failed", "completed")
	require.Equal(t, "failed", task["state"], arbortest.Dump(res))
	msg, _ := task["message"].(map[string]any)
	assert.Contains(t, partText(msg), "the comment does not say what Add returns", "the failure carries the last findings")
	assert.Contains(t, partText(msg), "3 rounds")
	assert.Empty(t, rig.branches(), "nothing is pushed")
	assert.NotNil(t, artifactOf(task, "diff"), "the last diff is kept as an artifact")
	// the worker never tried a push
	for _, req := range rig.worker.Requests() {
		assert.False(t, strings.Contains(scripted.LastUserText(req), "APPROVED"))
	}
	assert.Len(t, rig.reviewer.Requests(), 3, "one review a round")
	rig.waitChildrenGone()
}

// A message may lower or raise the rounds, up to the seed's limit.
func TestSeedA2ACoderMaxRoundsFromTheMessage(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aFinding}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "instruction": a2aInstruction, "max_rounds": 1})
	res, task := rig.waitState(id, "failed", "completed")
	require.Equal(t, "failed", task["state"], arbortest.Dump(res))
	assert.Len(t, rig.reviewer.Requests(), 1)

	rig2 := newA2ARig(t, []a2aVerdict{a2aFinding}, 0)
	id2 := rig2.task(a2aInstruction, map[string]any{"repo": "app", "instruction": a2aInstruction, "max_rounds": 99})
	res2, task2 := rig2.waitState(id2, "failed", "completed")
	require.Equal(t, "failed", task2["state"], arbortest.Dump(res2))
	assert.Len(t, rig2.reviewer.Requests(), 5, "the limit is five rounds")
}

// A task that names no repository alias, or a URL, is rejected before any model runs.
func TestSeedA2ACoderRejectsABadRequest(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aApprove}, 0)
	id := rig.task("do it", map[string]any{"repo": "https://example.invalid/x.git", "instruction": "do it"})
	res, task := rig.waitState(id, "rejected")
	require.Equal(t, "rejected", task["state"], arbortest.Dump(res))
	assert.Empty(t, rig.worker.Requests())
	assert.Empty(t, rig.reviewer.Requests())

	id = rig.task("do it", map[string]any{"instruction": "do it"})
	_, task = rig.waitState(id, "rejected")
	assert.Equal(t, "rejected", task["state"])
}

// a2aModels reads the seed's two model roles (models.yaml): the settings file leaves them to the node, since they name endpoints
// a node may not have.
func a2aModels(t *testing.T) map[string]domain.ModelConfig {
	t.Helper()
	m, err := arbor.ReadSettingsFile(a2aCoderDir + "/models.yaml")
	require.NoError(t, err)
	return m.Models
}

// (d) The two agents run on different model roles: the worker's calls reach the
// endpoint the role fast maps, the reviewer's the role review's, with its model
// id; the reviewer is offered no tool and the worker the ws_ tools.
func TestSeedA2ACoderRolesUseDifferentModels(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aApprove}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "instruction": a2aInstruction})
	rig.approvePush(id)
	rig.waitState(id, "completed")

	require.NotEmpty(t, rig.worker.Requests())
	require.NotEmpty(t, rig.reviewer.Requests())
	for _, req := range rig.worker.Requests() {
		assert.Equal(t, rig.fast.Model, req.Model, "the worker is on the role fast")
		assert.True(t, scripted.Offers(req, "ws_edit"), "the worker has the workspace's tools")
	}
	for _, req := range rig.reviewer.Requests() {
		assert.Equal(t, rig.review.Model, req.Model, "the reviewer is on the role review")
		assert.False(t, scripted.Offers(req, "ws_edit") || scripted.Offers(req, "ws_push") || scripted.Offers(req, "spawn"), "the reviewer has no tools to change or push")
		assert.Contains(t, scripted.LastUserText(req), "return a + b", "the reviewer is shown the diff")
		assert.Contains(t, scripted.LastUserText(req), a2aInstruction, "and the instruction")
	}
}

// (e) The spend guard: with every model call priced, the task's cap stops it
// before a long review loop ends; nothing is pushed and the task does not complete.
func TestSeedA2ACoderStopsAtItsSpendCap(t *testing.T) {
	// $0.60 a call against the seed's $2 cap: the fourth call or so crosses it, and
	// the reviewer would reject for five rounds
	rig := newA2ARig(t, []a2aVerdict{a2aFinding}, 600_000)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/costly", "instruction": a2aInstruction, "max_rounds": 5})
	res, task := rig.waitState(id, "failed", "completed")
	msg, _ := task["message"].(map[string]any)
	assert.Contains(t, partText(msg), "spend cap")
	require.Equal(t, "failed", task["state"], arbortest.Dump(res))
	assert.Empty(t, rig.branches(), "nothing is pushed")
	assert.Less(t, len(rig.worker.Requests())+len(rig.reviewer.Requests()), 14, "the cap cut the loop: %d calls", len(rig.worker.Requests())+len(rig.reviewer.Requests()))
	rig.waitChildrenGone()
}

// The seed's settings are put as they are written (the placeholder endpoint and the
// secret reference of the reviewer's key, the local worker's address), a session
// opens on them, and the file holds no key: the reviewer's is a reference.
func TestSeedA2ACoderSettingsAsWritten(t *testing.T) {
	n := arbortest.New(t)
	app := n.PublishDir(a2aCoderDir)
	settings, err := arbor.ReadSettingsFile(a2aCoderDir + "/settings.yaml")
	require.NoError(t, err)
	settings.App = app
	settings.Models = a2aModels(t)
	require.True(t, strings.HasPrefix(settings.Models["review"].APIKey, "secret:"), "the reviewer's key is a reference, never a value")
	n.PutSettings(settings)
	c := n.Identity("client", domain.AudienceCustomer)
	assert.NotEmpty(t, n.OpenAs(c, app, nil).Session.ID)
}

// prose is a reply that is not the JSON object the agent's schema asks for.
func a2aProse(model.Request) scripted.Reply {
	return scripted.Text("I cannot do that; it would be destructive. Here is why in plain words.")
}

// A reviewer whose reply never fits its schema is parked by the node after its retries:
// the foreman fails the task, naming the reviewer, with nothing pushed and the diff kept.
func TestSeedA2ACoderReviewerWithoutAUsableReplyFailsTheTask(t *testing.T) {
	rig := newA2ARigModels(t, a2aWorkerModel, a2aProse, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/mute", "instruction": a2aInstruction})
	res, task := rig.waitState(id, "failed", "completed")
	require.Equal(t, "failed", task["state"], arbortest.Dump(res))
	msg, _ := task["message"].(map[string]any)
	assert.Contains(t, partText(msg), "reviewer")
	assert.Empty(t, rig.branches(), "nothing is pushed")
	assert.NotNil(t, artifactOf(task, "diff"), "the last diff is kept")
	rig.waitChildrenGone()
}

// The same for the worker: a reply that is never the object, so the task fails naming the worker.
func TestSeedA2ACoderWorkerWithoutAUsableReplyFailsTheTask(t *testing.T) {
	rig := newA2ARigModels(t, a2aProse, a2aReviewerModel([]a2aVerdict{a2aApprove}), 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/mute", "instruction": a2aInstruction})
	res, task := rig.waitState(id, "failed", "completed")
	require.Equal(t, "failed", task["state"], arbortest.Dump(res))
	msg, _ := task["message"].(map[string]any)
	assert.Contains(t, partText(msg), "worker")
	assert.Empty(t, rig.branches(), "nothing is pushed")
	assert.Empty(t, rig.reviewer.Requests(), "no review of nothing")
	rig.waitChildrenGone()
}

// A worker that tries to spawn a workspace of its own (the live run saw repo2) is refused by the
// seed's settings: the workspace the boot hook opened stays the only one, and the push is held on it.
func TestSeedA2ACoderWorkerCannotSpawnASecondWorkspace(t *testing.T) {
	spawning := func(req model.Request) scripted.Reply {
		if !strings.Contains(scripted.LastUserText(req), "APPROVED") && !scripted.CalledSinceUser(req, "spawn") {
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo2"}})
		}
		return a2aWorkerModel(req)
	}
	rig := newA2ARigModels(t, spawning, a2aReviewerModel([]a2aVerdict{a2aApprove}), 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/one-tree", "instruction": a2aInstruction})
	rig.waitAsk(id)
	var workspaces []string
	for _, a := range rig.n.Ledger(rig.sid).Agents {
		if strings.Contains(a.DefinitionURN, ":workspace:") {
			workspaces = append(workspaces, a.Name)
		}
	}
	assert.Equal(t, []string{"repo"}, workspaces, "the worker has the one workspace the boot hook opened")
	rig.reply(id, map[string]any{"text": "approve"})
	_, task := rig.waitState(id, "completed")
	assert.Equal(t, "completed", task["state"])
	assert.Contains(t, seedCodingGit(t, rig.remote, "show", "feature/one-tree:calc.go"), "return a + b")
}

// (e) The client says no: the worker's push is refused with the client's note, nothing is pushed, and the
// task fails saying the branch was not pushed.
func TestSeedA2ACoderTheCallerRejectsThePush(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aApprove}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/no", "instruction": a2aInstruction})
	rig.waitAsk(id)
	rig.reply(id, map[string]any{"data": map[string]any{"approve": false, "note": "not on this branch"}})
	res, task := rig.waitState(id, "failed")
	require.Equal(t, "failed", task["state"], arbortest.Dump(res))
	assert.Contains(t, partText(task["message"].(map[string]any)), "not on this branch", "the caller's reason is the task's failure")
	assert.Contains(t, partText(task["message"].(map[string]any)), "nothing was pushed")
	assert.Empty(t, rig.branches(), "a refused push writes no branch")
	rig.waitChildrenGone()
}

// (f) A reply that is no decision is asked again, and the same push is still the question.
func TestSeedA2ACoderAnUnclearReplyIsAskedAgain(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aApprove}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/unclear", "instruction": a2aInstruction})
	_, first := rig.waitAsk(id)
	rig.reply(id, map[string]any{"text": "what does it push?"})
	rig.n.WaitLedger(rig.sid, func(l usecase.ReadLedgerResult) bool {
		return countStates(l, id, "input-required") >= 2
	})
	_, again := rig.waitAsk(id)
	assert.Equal(t, first, again, "the same push is asked again")
	assert.Empty(t, rig.branches())
	rig.reply(id, map[string]any{"text": "approve"})
	_, task := rig.waitState(id, "completed")
	assert.Equal(t, "completed", task["state"])
}

// countStates is how many a2a.status entries of the task moved it to state.
func countStates(l usecase.ReadLedgerResult, id, state string) int {
	n := 0
	for _, e := range l.Entries {
		if e.Entry != "outbox" || e.Kind != "a2a.status" || e.FromAgent != id {
			continue
		}
		var p struct {
			State string `json:"state"`
		}
		if json.Unmarshal(e.Payload, &p) == nil && p.State == state {
			n++
		}
	}
	return n
}

// (g) The client cancels while the push waits: the hold is refused, the task is canceled, nothing is pushed.
func TestSeedA2ACoderCancelWhileAskedRefusesThePush(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aApprove}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/cancel", "instruction": a2aInstruction})
	rig.waitAsk(id)
	ctx := rig.cust.Context(rig.n.Ctx)
	c, err := rig.n.App.Callers.Session(ctx, rig.sid)
	require.NoError(t, err)
	raw, _ := json.Marshal(map[string]any{"subtype": "cancel", "task": id})
	_, err = rig.n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: id, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
	rig.n.Kick()
	res, task := rig.waitState(id, "canceled")
	require.Equal(t, "canceled", task["state"], arbortest.Dump(res))
	assert.Empty(t, rig.branches())
	rig.waitChildrenGone()
}

// (h) The client reaches the push only through the task: it is not listed to them, and answering it
// directly is refused. An operator still reaches it (the floor every hold has) and may answer it.
func TestSeedA2ACoderTheCallerReachesThePushOnlyThroughTheTask(t *testing.T) {
	rig := newA2ARig(t, []a2aVerdict{a2aApprove}, 0)
	id := rig.task(a2aInstruction, map[string]any{"repo": "app", "branch": "feature/floor", "instruction": a2aInstruction})
	rig.waitAsk(id)
	agentID, callID := rig.heldPush()

	code, body := arbortest.HTTPGet(t, rig.n, "/v1/apps/"+rig.app+"/sessions/"+rig.sid+"/calls", rig.cust.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, callID, "the client is not shown the worker's hold")
	posted := arbortest.HTTPPost(t, rig.n, "/v1/apps/"+rig.app+"/sessions/"+rig.sid+"/agents/"+agentID+"/calls/"+callID, `{"approved":true}`, rig.cust.Token)
	assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, posted.Code, "the client may not answer it: %s", posted.Body)

	approved := arbortest.HTTPPost(t, rig.n, "/v1/apps/"+rig.app+"/sessions/"+rig.sid+"/agents/"+agentID+"/calls/"+callID, `{"approved":true}`, rig.ops.Token)
	require.Equal(t, http.StatusAccepted, approved.Code, approved.Body)
	res, task := rig.waitState(id, "completed")
	require.Equal(t, "completed", task["state"], arbortest.Dump(res))
	assert.Equal(t, "feature/floor", strings.TrimSpace(rig.branches()))
}
