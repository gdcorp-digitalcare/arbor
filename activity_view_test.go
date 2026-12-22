package arbor_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	qualitymod "github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
	"github.com/loaapp/workspace/engine"
)

// view/activity through a whole node (docs/2026-11-10-design-activity.md): sessions
// built with the scripted model, each read back as activities and acts and
// checked against what the ledger holds. Every fixture also holds the
// property the view rests on: every step of the session is told by exactly
// one act or one quiet run (activityCovers).
//
// ARBOR_WRITE_ACTIVITY=1 writes each fixture's body to
// cli/testdata/activity/<name>.json, the terminal rendering's golden input.

// activityStart is every fixture node's first instant, so a golden made
// from its body holds the same times on every machine and every day.
var activityStart = arbortest.WithStart(time.Date(2026, 11, 11, 15, 34, 0, 0, time.UTC))

// activityOps is an operator who reads every ledger.
func activityOps(n *arbortest.Node) arbortest.Caller {
	return n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll, domain.ScopeAdminRead)
}

// activityView is the session's view/activity, every activity on one page.
func activityView(t *testing.T, n *arbortest.Node, sid string) usecase.SessionActivityView {
	t.Helper()
	return activityPage(t, n, sid, "?limit=500")
}

func activityPage(t *testing.T, n *arbortest.Node, sid, query string) usecase.SessionActivityView {
	t.Helper()
	code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+sessionAppOf(t, n, sid)+"/sessions/"+sid+"/view/activity"+query, activityOps(n).Token, nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var v usecase.SessionActivityView
	require.NoError(t, json.Unmarshal(body, &v))
	return v
}

// writeActivityFixture writes the view's body as the CLI's golden input
// when ARBOR_WRITE_ACTIVITY is set.
func writeActivityFixture(t *testing.T, n *arbortest.Node, sid, name string, query ...string) {
	t.Helper()
	writeLedgerCapture(t, n, sid, name)
	if os.Getenv("ARBOR_WRITE_ACTIVITY") == "" {
		return
	}
	_, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+sessionAppOf(t, n, sid)+"/sessions/"+sid+"/view/activity?limit=500"+strings.Join(query, ""), activityOps(n).Token, nil)
	body = machineFree(body)
	var v any
	require.NoError(t, json.Unmarshal(body, &v))
	out, err := json.MarshalIndent(v, "", "  ")
	require.NoError(t, err)
	dir := filepath.Join("cli", "testdata", "activity")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".json"), append(out, '\n'), 0o644))
	var view usecase.SessionActivityView
	require.NoError(t, json.Unmarshal(body, &view))
	t.Log("\n" + activityText(view))
}

// capturedLedger is a fixture session's ledger and what the assembly reads
// beside it, as usecase's every-prefix tests take it
// (usecase/testdata/ledgers/<name>.json; docs/2026-11-13-design-activity-assembler.md
// §5): the session's row, its actors, parks and retries as the view's read
// held them, the instant of the read, every row, the grades, and the
// activities and actors the view served, which the inputs must reproduce.
type capturedLedger struct {
	Session    domain.Session                 `json:"session"`
	Agents     []domain.Agent                 `json:"agents"`
	Parks      map[string]domain.Park         `json:"parks,omitempty"`
	Retries    map[string]domain.PendingRetry `json:"retries,omitempty"`
	Now        time.Time                      `json:"now"`
	Rows       []domain.LedgerEntry           `json:"rows"`
	Grades     []usecase.LedgerGrade          `json:"grades,omitempty"`
	Actors     json.RawMessage                `json:"actors"`
	Activities json.RawMessage                `json:"activities"`
}

// writeLedgerCapture writes the session's capturedLedger when
// ARBOR_WRITE_LEDGERS is set: the inputs read through the node's own use
// cases as the operator, the view read over HTTP at the same instant (the
// fixture's node is still: its clock moves only by the test).
func writeLedgerCapture(t *testing.T, n *arbortest.Node, sid, name string) {
	t.Helper()
	if os.Getenv("ARBOR_WRITE_LEDGERS") == "" {
		return
	}
	_, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+sessionAppOf(t, n, sid)+"/sessions/"+sid+"/view/activity?limit=500", activityOps(n).Token, nil)
	var view struct {
		AsOf       time.Time       `json:"as_of"`
		Actors     json.RawMessage `json:"actors"`
		Activities json.RawMessage `json:"activities"`
	}
	require.NoError(t, json.Unmarshal(body, &view))
	ctx, c, err := arbortest.SessionCaller(n.Ctx, n.App, sid)
	require.NoError(t, err)
	v := n.App.SessionViews
	get, err := v.Get(ctx, c)
	require.NoError(t, err)
	out := capturedLedger{Session: get.Session, Agents: get.Agents, Parks: get.Parks, Retries: get.Retries, Now: view.AsOf, Actors: view.Actors, Activities: view.Activities}
	for after := int64(0); ; {
		page, err := v.ReadLedger(ctx, c, usecase.ReadLedgerQuery{AfterPos: after, Limit: 500})
		require.NoError(t, err)
		out.Rows = append(out.Rows, page.Entries...)
		if len(page.Entries) < 500 {
			break
		}
		after = page.Entries[len(page.Entries)-1].Pos
	}
	for i := range out.Rows {
		out.Rows[i].TraceContext = "" // random per run, and the assembly never reads it
	}
	if v.Grades != nil {
		out.Grades, err = v.Grades(ctx, get.Session.App, sid)
		require.NoError(t, err)
	}
	raw, err := json.MarshalIndent(out, "", " ")
	require.NoError(t, err)
	raw = ledgerMachineFree(raw)
	var back capturedLedger
	require.NoError(t, json.Unmarshal(raw, &back))
	again, err := json.MarshalIndent(back, "", " ")
	require.NoError(t, err)
	require.Equal(t, string(raw), string(again), "a captured ledger reads back as it was written")
	dir := filepath.Join("usecase", "testdata", "ledgers")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".json"), append(raw, '\n'), 0o644))
}

// gitCommit is a workspace commit's hash, anywhere in a capture.
var gitCommit = regexp.MustCompile(`\b[0-9a-f]{40}\b`)

// ledgerMachineFree rewrites what a capture holds of the machine that made
// it: a workspace's commit reads as fixedCommit (its 12-character form
// too), a test's temporary directory as a path of the same length, so a
// preview cut from the rewritten rows is cut where the served one was and
// the capture's view still follows from its rows; a path a preview cut
// short ("…") is rewritten as far as it goes.
func ledgerMachineFree(raw []byte) []byte {
	s := string(raw)
	for _, h := range gitCommit.FindAllString(s, -1) {
		s = strings.ReplaceAll(strings.ReplaceAll(s, h, fixedCommit), h[:12], fixedCommit[:12])
	}
	tmp := regexp.MustCompile(`(?:/private)?` + regexp.QuoteMeta(strings.TrimSuffix(os.TempDir(), "/")) + `/Test[A-Za-z_]+[0-9]+`)
	for _, root := range tmp.FindAllString(s, -1) {
		repl := "/tmp/" + strings.Repeat("x", len(root)-5)
		s = strings.ReplaceAll(s, root, repl)
		for k := len(root) - 1; k > len("/tmp/"); k-- {
			s = strings.ReplaceAll(s, root[:k]+"…", repl[:k]+"…")
		}
	}
	return []byte(s)
}

// workspaceRoot is a workspace's root as a refusal names it: a temporary
// directory of the machine that ran the fixture, and the rest of the
// message, cut where its preview was.
var workspaceRoot = regexp.MustCompile(`the workspace's root [^"]*`)

// workspaceCommit is a workspace's commit as its open and its status name
// it: the hash of the fixture repository's commit, which a fixture makes
// anew on every run.
var workspaceCommit = regexp.MustCompile(`("(?:base|head)": ?")[0-9a-f]{40}"|(/repo at )[0-9a-f]{12}(, the tree)`)

// fixedCommit is the hash a body's workspace commits read as.
const fixedCommit = "c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00"

// machineFree rewrites what a body holds of the machine that served it
// before it is stored as a golden's input: a workspace's commit (one fixed
// hash), a workspace refusal's root,
// which names a temporary directory (and, cut to a preview, shows more or
// less of the message after it as that path is shorter or longer), reads
// as one fixed root.
func machineFree(body []byte) []byte {
	body = workspaceCommit.ReplaceAllFunc(body, func(m []byte) []byte {
		g := workspaceCommit.FindSubmatch(m)
		if len(g[1]) > 0 {
			return append(append([]byte{}, g[1]...), fixedCommit+`"`...)
		}
		return append(append(append([]byte{}, g[2]...), fixedCommit[:12]...), g[3]...)
	})
	return workspaceRoot.ReplaceAll(body, []byte("the workspace's root /workspace/repo …"))
}

// activityCovers checks the view's property over the session's whole
// ledger (V2): every step is named by at least one act's steps or a quiet
// run (an inline actor's by the act its steps are folded under), none lost;
// every act names at least one step (a judgement, which tells none, aside);
// and no act has an empty verb. Which act owns a step's link (one, or a
// quiet run) is the ledger rows' activity.act (TestALedgerRowLinksToItsAct).
func activityCovers(t *testing.T, n *arbortest.Node, sid string, v usecase.SessionActivityView) {
	t.Helper()
	r := n.Ledger(sid)
	type step struct {
		n     int64
		agent string
		pos   int64
	}
	var steps []step
	var count, head int64
	for _, e := range r.Entries {
		head = max(head, e.Pos)
		if e.Entry == domain.EntryStep && e.Step != nil {
			count++
			steps = append(steps, step{count, e.Step.AgentID, e.Pos})
		}
	}
	told := map[int64]int{}
	by := map[int64][]string{}
	mark := func(agent string, from, to int64, what string) {
		for _, s := range steps {
			if s.agent == agent && s.n >= from && s.n <= to {
				told[s.n]++
				by[s.n] = append(by[s.n], what)
			}
		}
	}
	for _, a := range v.Activities {
		// S18: an activity's pos is a ledger position, its newest row's
		assert.True(t, a.Pos > 0 && a.Pos <= head, "%s: pos %d is not a position of the ledger (head %d)", a.ID, a.Pos, head)
		for i, act := range a.Acts {
			what := fmt.Sprintf("%s act %d (%s)", a.ID, i, act.Kind)
			// S18: an act's pos is its newest row's, at least its newest
			// step row's, never past its activity's
			assert.True(t, act.Pos > 0 && act.Pos <= a.Pos, "%s: pos %d (its activity's %d)", what, act.Pos, a.Pos)
			if k := len(act.Steps); k > 0 {
				if to := act.Steps[k-1].To; to >= 1 && int(to) <= len(steps) {
					assert.GreaterOrEqual(t, act.Pos, steps[to-1].pos, "%s: pos is at least its newest step row's", what)
				}
			}
			whose := a.Actor
			if act.Kind == usecase.ActNoted && act.From != "" {
				whose = act.From // an inline child's turn of its own: its steps
			}
			for _, run := range act.Steps {
				mark(whose, run.From, run.To, what)
				// V11: a run names only steps of the act's own actor, every
				// session step from its first to its last
				for n := run.From; n <= run.To; n++ {
					if n >= 1 && int(n) <= len(steps) {
						assert.Equal(t, whose, steps[n-1].agent, "%s: step %d of run {%d-%d} is %s's, not its actor's: %s", what, n, run.From, run.To, steps[n-1].agent, activityText(v))
					}
				}
			}
			if s := act.Served; s != nil && s.Steps > 0 && whose == a.Actor {
				mark(s.Actor, s.FromStep, s.ToStep, what+" served")
			}
			if act.Kind != usecase.ActJudged {
				assert.NotEmpty(t, act.Steps, "%s names the steps that recorded it: %s", what, activityText(v))
			}
		}
		for _, q := range a.Quiet {
			mark(a.Actor, q.Steps.From, q.Steps.To, a.ID+" quiet")
			// V12: a quiet run carries its words
			assert.Equal(t, "Took", q.Lead.Verb, "%s's quiet run is told in words", a.ID)
			assert.Contains(t, clauseText(q.Lead), fmt.Sprintf("%d turn", q.Count))
			assert.False(t, q.Lead.Mechanical, "a quiet run is the line that stands in for its turns, always shown")
		}
	}
	for _, s := range steps {
		assert.Positive(t, told[s.n], "step %d (%s) is named by an act or a quiet run: %v\n%s", s.n, s.agent, by[s.n], activityText(v))
	}
	for _, a := range v.Activities {
		var cost int64
		for _, act := range a.Acts {
			cost += act.CostMicros
		}
		assert.Equal(t, a.CostMicros, cost, "%s's cost is its acts' (V1)", a.ID)
		for i, act := range a.Acts {
			assert.NotEmpty(t, act.Lead.Verb, "%s act %d (%s) has a verb: %s", a.ID, i, act.Kind, activityText(v))
		}
	}
}

// activityText is the view in lines, for a failure message and the
// assertions: an activity's head, then each act's lead and rest.
func activityText(v usecase.SessionActivityView) string {
	var b strings.Builder
	for _, a := range v.Activities {
		fmt.Fprintf(&b, "== %s #%d %s (%d steps, %d turns) causes=%v\n", a.Name, a.N, a.Outcome, a.Steps, len(a.Turns), a.Causes)
		for _, act := range a.Acts {
			mech := ""
			if act.Mechanical {
				mech = " [mech]"
			}
			span := ""
			for _, run := range act.Steps {
				span += fmt.Sprintf(" {%d-%d}", run.From, run.To)
			}
			fmt.Fprintf(&b, "  %s:%s %s%s\n", act.Kind, span, clauseText(act.Lead), mech)
			for _, c := range act.Rest {
				fmt.Fprintf(&b, "      ; %s\n", clauseText(c))
			}
		}
		for _, q := range a.Quiet {
			fmt.Fprintf(&b, "  (quiet %s %d turns {%d-%d})\n", q.Kind, q.Count, q.Steps.From, q.Steps.To)
		}
	}
	return b.String()
}

func clauseText(c usecase.Clause) string {
	var parts strings.Builder
	for _, p := range c.Parts {
		switch p.K {
		case "quote":
			parts.WriteString("“" + p.V + "”")
		case "code":
			parts.WriteString("`" + p.V + "`")
		default:
			parts.WriteString(p.V)
		}
	}
	s := parts.String()
	if c.Verb == "" {
		return s
	}
	if s == "" || strings.HasPrefix(s, ":") || strings.HasPrefix(s, "(") || strings.HasPrefix(s, ",") {
		return c.Verb + s
	}
	return c.Verb + " " + s
}

// activitiesOf is the view's activities of the actor named name.
func activitiesOf(v usecase.SessionActivityView, name string) []usecase.Activity {
	var out []usecase.Activity
	for _, a := range v.Activities {
		if a.Name == name {
			out = append(out, a)
		}
	}
	return out
}

// actsOf is an activity's acts of kind.
func actsOf(a usecase.Activity, kind string) []usecase.Act {
	var out []usecase.Act
	for _, act := range a.Acts {
		if act.Kind == kind {
			out = append(out, act)
		}
	}
	return out
}

// ---- one request, one turn --------------------------------------------------

const activityDeskApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'DESK: you help.' }).wake('chat').describe({ summary: 'Answers questions.' });

export default bundle({ app: 'activity-desk', roots: [desk], session: { exposed: [desk] } });
`

func activityDeskNode(t testing.TB, respond scripted.Responder) (*arbortest.Node, string) {
	n := arbortest.New(t, arbortest.WithResponder(respond), activityStart)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(activityDeskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	return n, app
}

// One request, one turn: a person's message is the activity's cause, the
// reply its last act, carried whole; the activity is one turn, replied.
func TestActivityOneRequestOneTurn(t *testing.T) {
	n, app := activityDeskNode(t, func(model.Request) scripted.Reply { return scripted.Text("We open at nine.") })
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	desk := n.Say(ses.Session.ID, "desk", "When do you open?", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) > 0 })
	n.WaitQuiet(ses.Session.ID)

	v := activityView(t, n, ses.Session.ID)
	writeActivityFixture(t, n, ses.Session.ID, "one-turn")
	activityCovers(t, n, ses.Session.ID, v)
	require.Len(t, v.Actors, 1)
	assert.Equal(t, usecase.ActivityActor{ID: desk, Name: "desk", Kind: "agent", Description: "Answers questions."}, v.Actors[0])
	require.Len(t, v.People, 1)
	assert.Equal(t, domain.AudienceCustomer, v.People[0].Audience)

	acts := activitiesOf(v, "desk")
	require.Len(t, acts, 2, activityText(v))
	boot := acts[0]
	assert.Equal(t, []usecase.ActivityCause{{Kind: "start", Type: "boot"}}, boot.Causes, "a root's boot starts it with the session")
	asked := acts[1]
	assert.Equal(t, desk+":2", asked.ID, "the actor and the epoch of its first turn")
	assert.Equal(t, 2, asked.N)
	require.Len(t, asked.Causes, 1)
	assert.Equal(t, "person", asked.Causes[0].Kind)
	assert.Equal(t, v.People[0].ID, asked.Causes[0].From)
	assert.Equal(t, "When do you open?", asked.Causes[0].Preview)
	assert.Equal(t, usecase.OutcomeReplied, asked.Outcome)
	require.Len(t, asked.Turns, 1, "one request, one turn")
	assert.Equal(t, usecase.OutcomeReplied, asked.Turns[0].Outcome)
	assert.NotNil(t, asked.EndedAt)
	require.Len(t, asked.Acts, 3, "the message, the model call, the reply: %s", activityText(v))
	assert.Equal(t, usecase.ActHeard, asked.Acts[0].Kind)
	assert.Equal(t, "Read a message from a user: “When do you open?”", clauseText(asked.Acts[0].Lead))
	assert.Contains(t, asked.Acts[0].Lead.Parts, usecase.Part{K: "person", V: "a user", ID: v.People[0].ID}, "a person is a part of their own (V3)")
	assert.Equal(t, "cust", v.People[0].Subject)
	model := asked.Acts[1]
	assert.Equal(t, usecase.ActSaid, model.Kind, "a model call is an act every time (V1)")
	assert.Equal(t, "scripted-1", model.Model)
	assert.Equal(t, "scripted", model.Provider)
	assert.Positive(t, model.TokensIn)
	assert.Positive(t, model.TokensOut)
	assert.Empty(t, model.Text, "its text is the reply's (part c)")
	assert.Empty(t, model.Calls)
	require.NotNil(t, model.Refs)
	assert.NotEmpty(t, model.Refs.Exchange)
	assert.Equal(t, "Asked the model → replied", clauseText(model.Lead), "the final text is told once, by the reply")
	assert.Equal(t, 1, asked.ModelCalls, "V9")
	assert.Equal(t, model.TokensIn, asked.TokensIn)
	assert.Equal(t, model.TokensOut, asked.TokensOut)
	require.NotNil(t, asked.DurationMS)
	reply := asked.Acts[2]
	assert.Equal(t, usecase.ActReplied, reply.Kind)
	assert.Equal(t, "We open at nine.", reply.Text)
	assert.Equal(t, "Replied “We open at nine.”", clauseText(reply.Lead))
	require.NotNil(t, reply.Refs, "the model exchange that wrote it")
	assert.NotEmpty(t, reply.Refs.Exchange)
}

// A final reply past 64 KiB is cut and says so; every other text is short.
func TestActivityAFinalReplyOver64KiBIsCut(t *testing.T) {
	long := strings.Repeat("word ", 15000) // 75,000 bytes
	n, app := activityDeskNode(t, func(model.Request) scripted.Reply { return scripted.Text(long) })
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	desk := n.Say(ses.Session.ID, "desk", "tell me everything", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) > 0 })
	v := activityView(t, n, ses.Session.ID)
	reply := actsOf(activitiesOf(v, "desk")[1], usecase.ActReplied)
	require.Len(t, reply, 1)
	assert.True(t, reply[0].TextCut)
	assert.Equal(t, usecase.ReplyTextMax, len(reply[0].Text))
	assert.LessOrEqual(t, len([]rune(reply[0].Preview)), usecase.PreviewMax)
	activityCovers(t, n, ses.Session.ID, v)
}

// Paging by activities, newest last: a page of one, its cursor the
// activity it ends before; the ids stay as they were when the session
// grows.
func TestActivityPagesAcrossActivitiesWithStableIDs(t *testing.T) {
	n, app := activityDeskNode(t, func(req model.Request) scripted.Reply {
		return scripted.Text("answer to " + scripted.LastUserText(req))
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	var desk string
	for i, q := range []string{"one", "two", "three"} {
		desk = n.Say(ses.Session.ID, "desk", q, cust)
		want := i + 1
		n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) >= want })
		n.WaitQuiet(ses.Session.ID)
	}
	all := activityView(t, n, ses.Session.ID)
	require.Len(t, all.Activities, 4, activityText(all))
	var ids []string
	for _, a := range all.Activities {
		ids = append(ids, a.ID)
	}
	// V13: every page says how many activities there are in all, and how
	// many are bookkeeping (the boot)
	assert.Equal(t, usecase.ActivityTotal{Activities: 4, Mechanical: 1}, all.Total)
	var paged []string
	q := "?limit=1"
	for i := 0; i < 10; i++ {
		p := activityPage(t, n, ses.Session.ID, q)
		require.Len(t, p.Activities, 1)
		assert.Equal(t, all.Total, p.Total, "the total is the read's, not the page's")
		paged = append([]string{p.Activities[0].ID}, paged...)
		if p.Next == nil {
			break
		}
		q = "?limit=1&before_activity=" + p.Next.BeforeActivity
	}
	assert.Equal(t, ids, paged, "every activity once, newest last")

	n.Say(ses.Session.ID, "desk", "four", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) >= 4 })
	again := activityView(t, n, ses.Session.ID)
	require.Len(t, again.Activities, 5)
	for i, id := range ids {
		assert.Equal(t, id, again.Activities[i].ID, "an activity's id does not move")
	}
	code, _ := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/view/activity?before_activity=nope", activityOps(n).Token, nil)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/view/activity?limit=501", activityOps(n).Token, nil)
	assert.Equal(t, http.StatusBadRequest, code)
	activityCovers(t, n, ses.Session.ID, again)
}

// view/activity read forward (S17) through a node: the newest page says
// where to follow from; a read from there is empty until the session
// grows, then holds the new activity; the cursor's shape and its
// exclusivity with before_activity are refused at the edge, naming after.
func TestActivityReadsForwardThroughANode(t *testing.T) {
	n, app := activityDeskNode(t, func(req model.Request) scripted.Reply {
		return scripted.Text("answer to " + scripted.LastUserText(req))
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid := ses.Session.ID
	desk := n.Say(sid, "desk", "one", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) >= 1 })
	n.WaitQuiet(sid)
	first := activityView(t, n, sid)
	require.NotNil(t, first.Newer, "the newest page")
	require.NotEmpty(t, first.Newer.State, "the cursor carries its state")
	at := strconv.FormatInt(first.Newer.After, 10) + "&state=" + first.Newer.State
	none := activityPage(t, n, sid, "?after="+at)
	assert.Empty(t, none.Activities)
	assert.Equal(t, first.Newer, none.Newer)
	assert.Equal(t, first.Total, none.Total)

	n.Say(sid, "desk", "two", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) >= 2 })
	n.WaitQuiet(sid)
	fwd := activityPage(t, n, sid, "?after="+at)
	whole := activityView(t, n, sid)
	require.Len(t, fwd.Activities, 2, activityText(fwd))
	assert.Equal(t, whole.Activities[len(whole.Activities)-2:], fwd.Activities, "the actor's last at the cursor (its claim moved the state), then the new activity, whole")
	assert.Equal(t, whole.Newer, fwd.Newer)
	assert.Nil(t, fwd.Next)

	for _, q := range []string{"after=x", "after=-1", "after=1&before_activity=" + whole.Activities[0].ID} {
		code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+sid+"/view/activity?"+q, activityOps(n).Token, nil)
		assert.Equal(t, http.StatusBadRequest, code, q)
		assert.Contains(t, string(body), `"field":"after"`, q)
	}
	// the state goes with after alone; at_least is a ledger position
	for q, field := range map[string]string{"state=" + whole.Newer.State: "state", "at_least=x": "at_least", "at_least=-1": "at_least"} {
		code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+sid+"/view/activity?"+q, activityOps(n).Token, nil)
		assert.Equal(t, http.StatusBadRequest, code, q)
		assert.Contains(t, string(body), `"code":"req.invalid.params"`, q)
		assert.Contains(t, string(body), `"field":"`+field+`"`, q)
	}
	// count=true: the same forward read counted, no rows, the cursor as it is
	{
		path := "/v1/apps/" + ses.Session.App + "/sessions/" + sid + "/view/activity?after=" + at + "&count=true"
		code, body := arbortest.HTTP(t, n, http.MethodGet, path, activityOps(n).Token, nil)
		require.Equal(t, http.StatusOK, code, body)
		var raw map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(body), &raw))
		assert.NotContains(t, raw, "activities", "no rows")
		var counted usecase.SessionActivityCount
		require.NoError(t, json.Unmarshal([]byte(body), &counted))
		assert.Equal(t, len(fwd.Activities), counted.Count.Activities)
		assert.Equal(t, fwd.Newer, counted.Newer)
		assert.Positive(t, counted.Count.Acts)
		code, _ = arbortest.HTTP(t, n, http.MethodGet, path+"x", cust.Token, nil)
		assert.Equal(t, http.StatusForbidden, code, "the view's own access")
		for _, q := range []string{"count=true", "after=1&count=1", "after=1&count=yes"} {
			code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+sid+"/view/activity?"+q, activityOps(n).Token, nil)
			assert.Equal(t, http.StatusBadRequest, code, q)
			assert.Contains(t, string(body), `"field":"count"`, q)
		}
		// count=false is the read itself
		fwd2 := activityPage(t, n, sid, "?after="+at+"&count=false")
		assert.Equal(t, fwd.Activities, fwd2.Activities)
	}
	// with no state, a forward read sends what the overlay touches: each
	// actor's last activity, whatever its position
	bare := activityPage(t, n, sid, "?after="+strconv.FormatInt(whole.Newer.After, 10))
	require.NotEmpty(t, bare.Activities, "a page that holds no state is sent the overlay's activities")
	assert.Equal(t, whole.Activities[len(whole.Activities)-1], bare.Activities[len(bare.Activities)-1])
	code, _ := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+sid+"/view/activity?after=0", cust.Token, nil)
	assert.Equal(t, http.StatusForbidden, code, "a ledger reader's, as the page is")
}

// The view is a ledger reader's: a participant who reads no ledger is
// refused it, as view/ledger refuses them.
func TestActivityIsALedgerReaders(t *testing.T) {
	n, app := activityDeskNode(t, nil)
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/view/activity", cust.Token, nil)
	assert.Equal(t, http.StatusForbidden, code, string(body))
}

// ---- a workspace ------------------------------------------------------------

// An agent with a workspace: the workspace is told inline under the acts
// that asked it (the spawn's act holds its first turn, each ws_ call's
// asked act its serving turn), its output's first lines on the act, a
// refusal a failed call; it has no activities of its own.
func TestActivityAWorkspaceIsToldInline(t *testing.T) {
	n, app := codingShellNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_shell"):
			return scripted.Reply{Text: "Let me run it.", Calls: []scripted.Call{{Name: "ws_shell", Args: map[string]any{"workspace": "repo", "command": "printf 'one\\ntwo\\nthree\\nfour\\nfive\\n'; exit 1"}}}}
		case !scripted.CalledSinceUser(req, "ws_read"):
			return scripted.Calls(scripted.Call{Name: "ws_read", Args: map[string]any{"workspace": "repo", "path": "../../etc/passwd"}})
		}
		return scripted.Text("done")
	}, activityStart)
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	fixer := n.Say(ses.Session.ID, "fixer", "run the script", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, fixer)) > 0 })
	n.WaitQuiet(ses.Session.ID)

	v := activityView(t, n, ses.Session.ID)
	writeActivityFixture(t, n, ses.Session.ID, "workspace")
	activityCovers(t, n, ses.Session.ID, v)
	var repo usecase.ActivityActor
	for _, a := range v.Actors {
		if a.Name == "repo" {
			repo = a
		}
	}
	assert.Equal(t, "workspace", repo.Kind)
	assert.True(t, repo.Inline)
	assert.Equal(t, fixer, repo.ParentID)
	assert.Empty(t, activitiesOf(v, "repo"), "a workspace has no activities of its own")

	acts := activitiesOf(v, "fixer")
	require.Len(t, acts, 2, activityText(v))
	a := acts[1]
	assert.Equal(t, usecase.OutcomeReplied, a.Outcome, activityText(v))
	started := actsOf(a, usecase.ActStarted)
	require.Len(t, started, 1)
	assert.Equal(t, repo.ID, started[0].To)
	assert.Equal(t, "workspace", started[0].Type)
	assert.Empty(t, started[0].Activity, "an inline child has no activity to name")
	require.NotNil(t, started[0].Workspace, "a workspace's open is told as what it is (V6): %s", activityText(v))
	assert.Equal(t, "app", started[0].Workspace.Repo)
	assert.NotEmpty(t, started[0].Workspace.Branch)
	assert.Empty(t, started[0].Preview, "app is the repository, not a task")
	assert.Equal(t, "Opened the workspace repo on `app` at `"+started[0].Workspace.Branch+"`", clauseText(started[0].Lead))
	assert.Equal(t, engine.FactOpen, usecase.WorkspaceOpenFact, "the view reads the coding module's open fact")
	require.NotNil(t, started[0].Served, "its first turn is the spawn's: %s", activityText(v))
	assert.Equal(t, repo.ID, started[0].Served.Actor)

	said := actsOf(a, usecase.ActSaid)
	require.Len(t, said, 4, "a model call is an act every time: spawn, the shell, the read, the reply: %s", activityText(v))
	assert.Equal(t, "Asked the model → called spawn", clauseText(said[0].Lead))
	assert.Equal(t, "Let me run it.", said[1].Text)
	assert.Equal(t, []string{"ws_shell"}, said[1].Calls)
	assert.Equal(t, "Asked the model → “Let me run it.”, then called ws_shell", clauseText(said[1].Lead))
	assert.Equal(t, 4, a.ModelCalls)
	assert.Equal(t, 3, a.ToolCalls, "spawn, ws_shell, ws_read")
	asked := actsOf(a, usecase.ActAsked)
	require.Len(t, asked, 2, activityText(v))
	shell := asked[0]
	assert.Equal(t, "ws_shell", shell.Tool)
	assert.Equal(t, "shell", shell.Type, "the operation as the send named it")
	assert.Equal(t, repo.ID, shell.To)
	assert.Equal(t, []string{"one", "two", "three"}, shell.Output)
	assert.Equal(t, 2, shell.OutputMore)
	require.NotNil(t, shell.Served)
	assert.Positive(t, shell.Served.Steps)
	assert.Equal(t, "Asked repo: shell `printf 'one\\ntwo\\nthree\\nfour\\nfive\\n'; exit 1` → exit `1`", clauseText(shell.Lead))
	assert.NotNil(t, shell.DurationMS)
	refusal := asked[1]
	assert.Equal(t, "ws_read", refusal.Tool)
	assert.NotEmpty(t, refusal.Error, "a refusal is a failed call: %s", activityText(v))
	assert.True(t, refusal.Served.Failed)
	assert.Equal(t, "bad", refusal.Lead.Tone)
	reply := actsOf(a, usecase.ActReplied)
	require.Len(t, reply, 1)
	assert.Equal(t, "done", reply[0].Text)
}

// ---- held calls -------------------------------------------------------------

// An approval answered: the call is asked of a person, approved by whom
// after how long, then run; its timeout withdrawn with the answer (a
// mechanical clause). One still waiting: the activity needs a person.
func TestActivityAHeldApprovalAnsweredAndOneStillWaiting(t *testing.T) {
	f := newWithdrawFixture(t, activityStart)
	f.n.Say(f.sid, "desk", "refund please", arbortest.ServiceCaller)
	f.answer(t, map[string]any{"approved": true})
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	f.n.WaitQuiet(f.sid)
	v := activityView(t, f.n, f.sid)
	writeActivityFixture(t, f.n, f.sid, "approval")
	activityCovers(t, f.n, f.sid, v)
	a := activitiesOf(v, "desk")[1]
	assert.Equal(t, usecase.OutcomeReplied, a.Outcome, activityText(v))
	person := actsOf(a, usecase.ActAskedPerson)
	require.Len(t, person, 1, activityText(v))
	assert.Equal(t, "refund", person[0].Tool)
	assert.Equal(t, domain.CallSettledApproved, person[0].Answer)
	assert.NotEmpty(t, person[0].AnsweredBy)
	require.NotNil(t, person[0].WaitedMS)
	assert.Nil(t, person[0].Needs)
	// V15: the approval and the call are one act, completed with its result
	assert.Empty(t, actsOf(a, usecase.ActCalled), "no second act runs the call: %s", activityText(v))
	assert.Contains(t, person[0].ResultPreview, "refunded")
	assert.Equal(t, "Asked a person to approve refund → “{\"refunded\":true}”", clauseText(person[0].Lead))
	assert.Contains(t, clausesOf(person[0]), "Approved by arbortest after 0ms", "who and how long")
	assert.Equal(t, 1, a.ToolCalls, "one call, counted once")
	assert.Contains(t, activityText(v), "Withdrew refund's timeout", "the answered approval's timeout taken back")

	g := newWithdrawFixture(t, activityStart)
	g.n.Say(g.sid, "desk", "refund please", arbortest.ServiceCaller)
	g.n.WaitLedger(g.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, g.desk, domain.OutboxCallWaiting)
	})
	g.n.WaitQuiet(g.sid)
	w := activityView(t, g.n, g.sid)
	writeActivityFixture(t, g.n, g.sid, "approval-waiting")
	activityCovers(t, g.n, g.sid, w)
	b := activitiesOf(w, "desk")[1]
	assert.Equal(t, usecase.OutcomeWaitingOnPerson, b.Outcome, activityText(w))
	require.NotNil(t, b.Needs)
	assert.Equal(t, "approval", b.Needs.Kind)
	assert.Equal(t, "refund", b.Needs.Tool)
	assert.NotNil(t, b.Needs.Since)
	assert.Nil(t, b.EndedAt, "it has not ended")
	waiting := actsOf(b, usecase.ActAskedPerson)
	require.Len(t, waiting, 1)
	assert.Equal(t, b.Needs, waiting[0].Needs, "the act that holds it says so too")
	assert.True(t, strings.HasPrefix(clauseText(waiting[0].Lead), "Waiting on a person to approve refund"), clauseText(waiting[0].Lead))
	// V15: a held call reads as waiting, once: nothing says it is running
	assert.Empty(t, actsOf(b, usecase.ActCalled), activityText(w))
	assert.NotContains(t, activityText(w), "Running", "a held call does not read as running")
	// V18: declared on the tool (needsApproval: true) with no reason, in an
	// app that declares no participants: the node's words, and anyone who
	// may post to it answers
	assert.Equal(t, "refund needs a person's approval before it runs", b.Needs.Prompt)
	assert.Equal(t, "node", b.Needs.PromptBy)
	assert.Equal(t, &usecase.NeedAddressee{Anyone: true}, b.Needs.To)
}

// heldDeskFixture is the withdraw app's desk with a lifetime out of reach
// (thirty days, never idle), so a test that advances the clock to an
// approval's timeout exercises that timeout and no lifetime rule.
func heldDeskFixture(t *testing.T) withdrawFixture {
	n := arbortest.New(t, arbortest.WithResponder(withdrawResponder), activityStart)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(withdrawApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)},
		Lifetime: &domain.LifetimeConfig{Max: domain.Duration(30 * 24 * time.Hour)}})
	ses := n.Open(app, nil)
	return withdrawFixture{n: n, sid: ses.Session.ID, desk: ses.Roots["desk"]}
}

// heldApprovalOf is desk's one approval act in its second activity, with
// that activity, once the shapes every served approval carries are there:
// a total, a step on every act.
func heldApprovalOf(t *testing.T, v usecase.SessionActivityView) (usecase.Activity, usecase.Act) {
	t.Helper()
	acts := activitiesOf(v, "desk")
	require.Len(t, acts, 2, activityText(v))
	a := acts[1]
	for _, act := range a.Acts {
		assert.NotEmpty(t, act.Steps, "%s has its steps: %s", act.Kind, activityText(v))
	}
	person := actsOf(a, usecase.ActAskedPerson)
	require.Len(t, person, 1, activityText(v))
	assert.Equal(t, "approval", person[0].Type)
	assert.Nil(t, person[0].Needs, "answered: it needs no one")
	assert.Nil(t, a.Needs, "answered: the activity needs no one")
	assert.Empty(t, actsOf(a, usecase.ActCalled), "a refused call is never run: %s", activityText(v))
	return a, person[0]
}

// An approval an operator denied with a note, and one nobody answered,
// timed out by the clock: each the call's own act, its answer as its rest
// ("Denied by ops after 0ms", "Timed out: nobody answered after 1h00m"),
// the call never run, and the model told it was refused.
func TestActivityADeniedApprovalAndOneThatTimedOut(t *testing.T) {
	f := heldDeskFixture(t)
	ops := f.n.Identity("ops", domain.AudienceEmployee)
	f.n.Say(f.sid, "desk", "refund please", arbortest.ServiceCaller)
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, f.desk, domain.OutboxCallWaiting)
	})
	calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(f.n.Ctx), f.n.App.ListCalls.Coord, f.sid, f.n.App.ListCalls.Do)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	raw, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": calls[0].Call.CallID, "approved": false,
		"note": "refunds over $100 go to billing"})
	require.NoError(t, err)
	_, err = arbortest.CallAs(ops.Context(f.n.Ctx), f.n.App.PostMessage.Coord, f.sid, "", f.n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: f.desk, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	f.n.WaitQuiet(f.sid)
	v := activityView(t, f.n, f.sid)
	writeActivityFixture(t, f.n, f.sid, "approval-denied")
	activityCovers(t, f.n, f.sid, v)
	a, denied := heldApprovalOf(t, v)
	assert.Equal(t, usecase.OutcomeReplied, a.Outcome, activityText(v))
	assert.Equal(t, domain.CallSettledDenied, denied.Answer)
	assert.Equal(t, "ops", denied.AnsweredBy)
	assert.Contains(t, denied.Error, "refunds over $100 go to billing", "the operator's note is the refusal the call returns")
	require.NotNil(t, denied.WaitedMS)
	assert.Contains(t, clausesOf(denied), "Denied by ops after 0ms", activityText(v))
	assert.Equal(t, "warn", denied.Rest[0].Tone)

	g := heldDeskFixture(t)
	g.n.Say(g.sid, "desk", "refund please", arbortest.ServiceCaller)
	g.n.WaitLedger(g.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, g.desk, domain.OutboxCallWaiting)
	})
	g.n.WaitQuiet(g.sid)
	g.n.Clock.Advance(domain.DefaultApprovalTimeout)
	g.n.Kick()
	g.n.WaitLedger(g.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, g.desk)) == 1 })
	g.n.WaitQuiet(g.sid)
	w := activityView(t, g.n, g.sid)
	writeActivityFixture(t, g.n, g.sid, "approval-timed-out")
	activityCovers(t, g.n, g.sid, w)
	b, lapsed := heldApprovalOf(t, w)
	assert.Equal(t, usecase.OutcomeReplied, b.Outcome, activityText(w))
	assert.Equal(t, domain.CallSettledTimedOut, lapsed.Answer)
	require.NotNil(t, lapsed.WaitedMS)
	assert.Equal(t, domain.DefaultApprovalTimeout.Milliseconds(), *lapsed.WaitedMS)
	assert.Contains(t, clausesOf(lapsed), "Timed out: nobody answered after 1h00m", activityText(w))
	assert.Equal(t, "warn", lapsed.Rest[0].Tone)
}

const activityHeldReasonApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'DESK: you help.' }).wake('chat').participants(['customer'])
  .tool({ name: 'refund', description: 'Refunds an order.', params: { type: 'object' },
    handler: (args, ctx) => (ctx.approved ? { refunded: true } : ctx.needsApproval('a refund of $250 is over $100')) });

export default bundle({ app: 'held-reason', roots: [desk], session: { roles: { customer: { max: 1, principal: true } }, exposed: [desk] } });
`

// V18: a need says why and who can answer, whichever way the hold was
// declared: a tool that asks at run time gives its reason (the app's), and
// in an app that declares participants the loop's default addressee is
// the operators; the act waiting names them too.
func TestActivityANeedSaysWhyAndWhoCanAnswer(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(withdrawResponder), activityStart)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(activityHeldReasonApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	desk := n.Say(ses.Session.ID, "desk", "refund please", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting)
	})
	n.WaitQuiet(ses.Session.ID)
	v := activityView(t, n, ses.Session.ID)
	writeActivityFixture(t, n, ses.Session.ID, "approval-reason")
	activityCovers(t, n, ses.Session.ID, v)
	a := activitiesOf(v, "desk")[1]
	require.NotNil(t, a.Needs, activityText(v))
	assert.Equal(t, "approval", a.Needs.Kind)
	assert.Equal(t, "a refund of $250 is over $100", a.Needs.Prompt)
	assert.Equal(t, "app", a.Needs.PromptBy)
	assert.Equal(t, &usecase.NeedAddressee{Operators: true}, a.Needs.To)
	waiting := actsOf(a, usecase.ActAskedPerson)
	require.Len(t, waiting, 1, activityText(v))
	assert.Equal(t, "Waiting on an operator to approve refund: “a refund of $250 is over $100”", clauseText(waiting[0].Lead))
}

// A message that arrives while the actor is busy (a client call held) is
// heard in the activity in progress, not a new one.
func TestActivityAMessageArrivingMidActivityIsHeard(t *testing.T) {
	f := newWithdrawFixture(t, activityStart)
	f.n.Say(f.sid, "desk", "pick_slot please", arbortest.ServiceCaller)
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, f.desk, domain.OutboxCallWaiting)
	})
	f.n.WaitQuiet(f.sid)
	f.n.Say(f.sid, "desk", "are you there?", arbortest.ServiceCaller)
	f.n.WaitQuiet(f.sid)
	f.answer(t, map[string]any{"kind": "result", "result": map[string]any{"slot": "fri"}})
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) >= 1 })
	f.n.WaitQuiet(f.sid)
	v := activityView(t, f.n, f.sid)
	writeActivityFixture(t, f.n, f.sid, "mid-activity")
	activityCovers(t, f.n, f.sid, v)
	acts := activitiesOf(v, "desk")
	require.Len(t, acts, 2, "the message mid-way joins the activity in progress: %s", activityText(v))
	a := acts[1]
	require.Len(t, a.Causes, 1, "the cause is the batch that began it")
	heard := actsOf(a, usecase.ActHeard)
	require.Len(t, heard, 2, activityText(v))
	assert.Equal(t, "are you there?", heard[1].Preview)
	person := actsOf(a, usecase.ActAskedPerson)
	require.Len(t, person, 1, activityText(v))
	assert.Equal(t, "pick_slot", person[0].Tool)
	assert.Equal(t, domain.CallSettledAnswered, person[0].Answer)
	assert.Greater(t, len(a.Turns), 1)
}

// ---- children ---------------------------------------------------------------

const activityTeamApp = `import { actor, agent, bundle } from '@arbor/sdk';

const researcher = agent('researcher', { instructions: 'RESEARCHER: you answer one question.' });
const silent = actor('silent', { receive() {} });

const front = agent('front', { instructions: 'FRONT: you coordinate.' }).wake('chat').subagents(researcher, silent);

export default bundle({ app: 'activity-team', roots: [front], session: { exposed: [front] } });
`

// teamResponder: front spawns the researchers (or a silent child) the
// message names and joins them; each researcher answers its task.
func teamResponder(req model.Request) scripted.Reply {
	if strings.HasPrefix(req.Instructions, "RESEARCHER") {
		return scripted.Text("answer: " + scripted.LastUserText(req))
	}
	user := scripted.LastUserText(req)
	if strings.Contains(user, "fire and forget") {
		if !scripted.CalledSinceUser(req, "spawn") {
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "silent", "name": "quiet", "task": "nothing"}})
		}
		return scripted.Text("started quiet; it will report")
	}
	// a child's report is a user message too, and it may land between front's
	// spawns and its join: what was asked and what was spawned are read off
	// the whole request, never off the newest user message
	joined, spawned, silent := false, false, false
	for _, it := range req.Items {
		joined = joined || (it.Kind() == domain.ItemFunctionCall && it.Name == "join")
		spawned = spawned || (it.Kind() == domain.ItemFunctionCall && it.Name == "spawn")
		silent = silent || (it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && strings.Contains(it.Text(), "silent"))
	}
	if silent || strings.Contains(scripted.LastOutput(req), "join-timeout") {
		switch {
		case joined:
			return scripted.Text("gave up on the silent one")
		case !spawned:
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "silent", "name": "quiet", "task": "nothing"}},
				scripted.Call{Name: "spawn", Args: map[string]any{"template": "researcher", "name": "loud", "task": "q0"}})
		}
		return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"quiet", "loud"}, "timeout_seconds": 60}})
	}
	switch {
	case joined:
		return scripted.Text("combined the three reports")
	case !scripted.CalledSinceUser(req, "spawn"):
		return scripted.Calls(
			scripted.Call{Name: "spawn", Args: map[string]any{"template": "researcher", "name": "r1", "task": "q1"}},
			scripted.Call{Name: "spawn", Args: map[string]any{"template": "researcher", "name": "r2", "task": "q2"}},
			scripted.Call{Name: "spawn", Args: map[string]any{"template": "researcher", "name": "r3", "task": "q3"}},
			scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"r1", "r2", "r3"}, "timeout_seconds": 600}})
	}
	return scripted.Text("waiting")
}

// The order a loaded runner produced (2026-11-11): loud's report reached front
// before front's second model call. The responder still joins the two it
// spawned; it once read the report as the newest user message and started the
// three researchers.
func TestTeamResponderJoinsAfterAReportLandsFirst(t *testing.T) {
	reply := teamResponder(model.Request{Instructions: "FRONT: you coordinate.", Items: []domain.Item{
		domain.UserText("ask the silent one"),
		domain.FunctionCall("c1", "spawn", `{"template":"silent","name":"quiet","task":"nothing"}`),
		domain.FunctionCall("c2", "spawn", `{"template":"researcher","name":"loud","task":"q0"}`),
		domain.FunctionResult("c1", "spawn", "{}"),
		domain.FunctionResult("c2", "spawn", "{}"),
		domain.UserText("answer: Task from activity-team:front:0.1.0-dev.1: q0"),
	}})
	require.Len(t, reply.Calls, 1)
	assert.Equal(t, "join", reply.Calls[0].Name)
	assert.Equal(t, []string{"quiet", "loud"}, reply.Calls[0].Args.(map[string]any)["child_ids"])
}

func activityTeamNode(t *testing.T) (*arbortest.Node, string, string) {
	n := arbortest.New(t, arbortest.WithResponder(teamResponder), activityStart)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(activityTeamApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	return n, ses.Session.ID, ses.Roots["front"]
}

// Three children spawned and joined: each child has its own activity,
// named by the act that started it; the join ends reported, its deadline
// withdrawn.
func TestActivitySpawnThreeAndJoin(t *testing.T) {
	n, sid, front := activityTeamNode(t)
	cust := n.Identity("cust", domain.AudienceCustomer)
	n.Say(sid, "front", "three questions", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	n.WaitQuiet(sid)
	v := activityView(t, n, sid)
	writeActivityFixture(t, n, sid, "team")
	activityCovers(t, n, sid, v)
	a := activitiesOf(v, "front")[1]
	assert.Equal(t, usecase.OutcomeReplied, a.Outcome, activityText(v))
	started := actsOf(a, usecase.ActStarted)
	require.Len(t, started, 3, activityText(v))
	for i, s := range started {
		name := fmt.Sprintf("r%d", i+1)
		kid := activitiesOf(v, name)
		require.Len(t, kid, 1, "%s has its own activity: %s", name, activityText(v))
		assert.Equal(t, kid[0].ID, s.Activity, "the act that started it names it")
		assert.Equal(t, "researcher", s.Type)
		assert.Equal(t, fmt.Sprintf("q%d", i+1), s.Preview, "its task")
		require.Len(t, kid[0].Causes, 1)
		assert.Equal(t, usecase.ActivityCause{Kind: "actor", From: front, Type: "boot", Preview: s.Preview}, kid[0].Causes[0])
		assert.Equal(t, usecase.OutcomeReplied, kid[0].Outcome)
		rep := actsOf(kid[0], usecase.ActReplied)
		require.Len(t, rep, 1, activityText(v))
		assert.Equal(t, front, rep[0].To, "a child's report is its reply to its parent")
	}
	// V2: one response's three spawns and its join each name the step that
	// recorded them; the join also the step its last report landed in
	spawned := started[0].SessionStep
	for _, st := range started {
		_, ok := actOfStep(usecase.Activity{Acts: []usecase.Act{st}}, spawned)
		assert.True(t, ok, "every act of one step lists it: %s", activityText(v))
	}
	waited := actsOf(a, usecase.ActWaited)
	require.Len(t, waited, 1)
	_, ok := actOfStep(usecase.Activity{Acts: []usecase.Act{waited[0]}}, spawned)
	assert.True(t, ok, "the join lists the step that recorded it")
	assert.Greater(t, len(waited[0].Steps), 1, "and the step its answer landed in: %v", waited[0].Steps)
	assert.Equal(t, "reported", waited[0].Ended, activityText(v))
	assert.Equal(t, []string{"r1", "r2", "r3"}, waited[0].Children)
	var kids []string
	for _, p := range waited[0].Lead.Parts {
		if p.K == "actor" {
			kids = append(kids, p.ID)
		}
	}
	assert.Len(t, kids, 3, "the children in the lead are actor parts (V4): %v", waited[0].Lead.Parts)
	assert.Len(t, actsOf(a, usecase.ActHeard), 4, "the message and the three reports: %s", activityText(v))
}

// A join that timed out names who never reported.
func TestActivityAJoinThatTimedOutNamesTheMissing(t *testing.T) {
	n, sid, front := activityTeamNode(t)
	cust := n.Identity("cust", domain.AudienceCustomer)
	n.Say(sid, "front", "ask the silent one", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindWake) && e.FromAgent == front {
				return true
			}
		}
		return false
	})
	n.WaitQuiet(sid)
	n.Clock.Advance(2 * time.Minute)
	n.Kick()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	n.WaitQuiet(sid)
	v := activityView(t, n, sid)
	writeActivityFixture(t, n, sid, "join-timed-out")
	activityCovers(t, n, sid, v)
	a := activitiesOf(v, "front")[1]
	waited := actsOf(a, usecase.ActWaited)
	require.Len(t, waited, 1, activityText(v))
	assert.Equal(t, "timed_out", waited[0].Ended)
	require.Len(t, waited[0].Missing, 1, activityText(v))
	quiet := activitiesOf(v, "quiet")
	require.Len(t, quiet, 1)
	assert.Equal(t, quiet[0].Actor, waited[0].Missing[0])
	assert.Contains(t, activityText(v), "Gave up after")
}

// A reply is a reply: an activity that replied and is open only because a
// child still owes it a report reads replied, expecting that child; it has
// not ended.
func TestActivityThatRepliedAndAwaitsAChildReadsReplied(t *testing.T) {
	n, sid, front := activityTeamNode(t)
	cust := n.Identity("cust", domain.AudienceCustomer)
	n.Say(sid, "front", "fire and forget", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	n.WaitQuiet(sid)
	v := activityView(t, n, sid)
	writeActivityFixture(t, n, sid, "replied-expecting")
	activityCovers(t, n, sid, v)
	a := activitiesOf(v, "front")[1]
	assert.Equal(t, usecase.OutcomeReplied, a.Outcome, "it replied: a child's report outstanding does not make it waiting: %s", activityText(v))
	quiet := activitiesOf(v, "quiet")
	require.Len(t, quiet, 1)
	assert.Equal(t, []usecase.ActivityExpected{{Actor: quiet[0].Actor, Name: "quiet"}}, a.Expecting)
	assert.Nil(t, a.EndedAt, "it is still open")

	// one that has not replied is waiting, and expects nothing by name
	m, sid2, front2 := activityTeamNode(t)
	m.Say(sid2, "front", "ask the silent one", m.Identity("cust", domain.AudienceCustomer))
	m.WaitLedger(sid2, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindWake) && e.FromAgent == front2 {
				return true
			}
		}
		return false
	})
	m.WaitQuiet(sid2)
	w := activitiesOf(activityView(t, m, sid2), "front")[1]
	assert.Equal(t, usecase.OutcomeWaiting, w.Outcome)
	assert.Empty(t, w.Expecting)
}

// ---- failures ---------------------------------------------------------------

// A turn that crashed and was retried: the failure on the activity in
// progress, retried; the retry answers.
func TestActivityACrashAndItsRetry(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	n, app := activityDeskNode(t, func(model.Request) scripted.Reply {
		if down.Load() {
			return scripted.Reply{Err: errors.New("the model fell over")}
		}
		return scripted.Text("back on my feet")
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	desk := n.Say(ses.Session.ID, "desk", "hello", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Kind == domain.LedgerEventTurnCrashed {
				return true
			}
		}
		return false
	})
	down.Store(false)
	for i := 0; i < 20; i++ {
		r := n.Ledger(ses.Session.ID)
		if len(arbortest.Replies(r, desk)) > 0 {
			break
		}
		n.Clock.Advance(time.Minute)
		n.Kick()
		n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
			return len(arbortest.Replies(r, desk)) > 0 || len(r.Retries) > 0
		})
	}
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) > 0 })
	n.WaitQuiet(ses.Session.ID)
	v := activityView(t, n, ses.Session.ID)
	writeActivityFixture(t, n, ses.Session.ID, "crash-retry")
	activityCovers(t, n, ses.Session.ID, v)
	acts := activitiesOf(v, "desk")
	require.Len(t, acts, 2, activityText(v))
	a := acts[1]
	crashed := actsOf(a, usecase.ActCrashed)
	require.Len(t, crashed, 1, activityText(v))
	require.NotNil(t, crashed[0].Failure)
	assert.Contains(t, crashed[0].Failure.Reason, "the model fell over")
	assert.True(t, crashed[0].Failure.Retrying)
	assert.Equal(t, 1, crashed[0].Failure.Attempt)
	assert.Equal(t, usecase.OutcomeReplied, a.Outcome)
	assert.Len(t, actsOf(a, usecase.ActReplied), 1)
}

// A crash names what the turn held: a turn that crashes before its first
// step consumes nothing, so the turn_crashed row records the batch it was
// claimed with, and an activity that has not recovered takes its causes
// from those messages' rows; the crashed act names them. A retry that
// consumes the batch adds no second cause.
func TestActivityACrashNamesWhatTheTurnHeld(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	n, app := activityDeskNode(t, func(model.Request) scripted.Reply {
		if down.Load() {
			return scripted.Reply{Err: errors.New("the model fell over")}
		}
		return scripted.Text("back on my feet")
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	desk := n.Say(ses.Session.ID, "desk", "hello", cust)
	crashed := func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Kind == domain.LedgerEventTurnCrashed {
				return true
			}
		}
		return false
	}
	r := n.WaitLedger(ses.Session.ID, crashed)
	var p domain.TurnCrashedPayload
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventTurnCrashed {
			require.NoError(t, json.Unmarshal(e.Payload, &p))
		}
	}
	require.Len(t, p.Batch, 1, "the row records the batch the turn was claimed with")
	assert.Zero(t, p.BatchMore)
	v := activityView(t, n, ses.Session.ID)
	activityCovers(t, n, ses.Session.ID, v)
	a := activitiesOf(v, "desk")[1]
	require.Len(t, a.Causes, 1, "the cause is what the crashed turn held: %s", activityText(v))
	assert.Equal(t, usecase.ActivityCause{Kind: "person", From: v.People[0].ID, Type: "user_msg", Preview: "hello"}, a.Causes[0])
	acts := actsOf(a, usecase.ActCrashed)
	require.Len(t, acts, 1, activityText(v))
	assert.Equal(t, a.Causes, acts[0].Batch)
	assert.Contains(t, clausesOf(acts[0]), "Was handling a message from a user: “hello”")

	down.Store(false)
	n.Clock.Advance(time.Minute)
	n.Kick()
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) > 0 })
	n.WaitQuiet(ses.Session.ID)
	v = activityView(t, n, ses.Session.ID)
	activityCovers(t, n, ses.Session.ID, v)
	a = activitiesOf(v, "desk")[1]
	assert.Len(t, a.Causes, 1, "the retry's consumption is the same cause: %s", activityText(v))
	heard := actsOf(a, usecase.ActHeard)
	require.Len(t, heard, 1)
	assert.True(t, heard[0].Cause)
	assert.Equal(t, usecase.OutcomeReplied, a.Outcome)
}

// A turn's batch is bounded on the row: the first few seqs and how many
// more.
func TestACrashedTurnsBatchIsBounded(t *testing.T) {
	seqs := make([]int64, domain.TurnCrashedBatchMax+3)
	for i := range seqs {
		seqs[i] = int64(i + 1)
	}
	batch, more := domain.CrashBatch(seqs)
	assert.Equal(t, seqs[:domain.TurnCrashedBatchMax], batch)
	assert.Equal(t, 3, more)
	batch, more = domain.CrashBatch(seqs[:2])
	assert.Equal(t, seqs[:2], batch)
	assert.Zero(t, more)
}

// A turn that crashed past its retries parks its actor: the activity
// failed, with the reason.
func TestActivityAParkedActor(t *testing.T) {
	n, app := activityDeskNode(t, func(model.Request) scripted.Reply { return scripted.Reply{Err: errors.New("always down")} })
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	desk := n.Say(ses.Session.ID, "desk", "hello", cust)
	parked := func(r usecase.ReadLedgerResult) bool {
		for _, a := range r.Agents {
			if a.ID == desk && a.Status == domain.AgentParked {
				return true
			}
		}
		return false
	}
	for i := 0; i < 30; i++ {
		if parked(n.Ledger(ses.Session.ID)) {
			break
		}
		n.Clock.Advance(time.Minute)
		n.Kick()
		// this waited with one advance a round, the repeated crashes retried at once: a repeated crash waits its backoff (K-40)
		n.WaitLedgerAdvancing(ses.Session.ID, desk, func(r usecase.ReadLedgerResult) bool { return parked(r) || len(r.Retries) > 0 })
	}
	n.WaitLedgerAdvancing(ses.Session.ID, desk, parked)
	v := activityView(t, n, ses.Session.ID)
	writeActivityFixture(t, n, ses.Session.ID, "parked")
	activityCovers(t, n, ses.Session.ID, v)
	acts := activitiesOf(v, "desk")
	a := acts[len(acts)-1]
	assert.Equal(t, usecase.OutcomeParked, a.Outcome, activityText(v))
	require.NotNil(t, a.Failure)
	assert.NotEmpty(t, a.Failure.Reason)
	assert.NotEmpty(t, actsOf(a, usecase.ActParked), activityText(v))
	crashed := actsOf(a, usecase.ActCrashed)
	require.NotEmpty(t, crashed)
	assert.False(t, crashed[len(crashed)-1].Failure.Retrying, "the last crash was not retried: %s\n%s", activityText(v), arbortest.Dump(n.Ledger(ses.Session.ID)))
}

// ---- a relay, a schedule, timers --------------------------------------------

// A relay's own activity: a post to it, its kind relay.
func TestActivityARelay(t *testing.T) {
	s := relayNode(t, activityStart)
	s.say(t, "text", "hello lobby", s.ana)
	v := activityView(t, s.n, s.sid)
	writeActivityFixture(t, s.n, s.sid, "relay")
	activityCovers(t, s.n, s.sid, v)
	var kind string
	for _, a := range v.Actors {
		if a.ID == s.lobby {
			kind = a.Kind
		}
	}
	assert.Equal(t, "relay", kind)
	lobby := activitiesOf(v, "lobby")
	require.NotEmpty(t, lobby)
	last := lobby[len(lobby)-1]
	require.NotEmpty(t, last.Causes, activityText(v))
	assert.Equal(t, "person", last.Causes[0].Kind)
	assert.Equal(t, s.seat["ana"], last.Causes[0].From)
}

// A schedule's tick is the cause of the activity it wakes: the post of the
// app's own identity (domain.ScheduleIdentity), a schedule.
func TestActivityAScheduleTickAsCause(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 59, 0, 0, time.UTC)
	n := arbortest.New(t, arbortest.WithStart(start))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(scheduledApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}},
		Schedules: map[string]domain.ScheduleSettings{"morning": {Spec: "0 7 * * 1-5", Partition: "acme"}}})
	n.App.Schedules.Pass(n.Ctx)
	n.Clock.Set(start.Add(time.Minute))
	n.App.Schedules.Pass(n.Ctx)
	read, err := n.App.ReadSchedules.Do(n.Ctx, app)
	require.NoError(t, err)
	sid := read.Schedules[0].LastRun.Session
	n.Kick()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, n.Roots(sid)["desk"], "reply")
	})
	n.WaitQuiet(sid)
	v := activityView(t, n, sid)
	writeActivityFixture(t, n, sid, "schedule")
	activityCovers(t, n, sid, v)
	desk := activitiesOf(v, "desk")
	last := desk[len(desk)-1]
	require.Len(t, last.Causes, 1, activityText(v))
	assert.Equal(t, "schedule", last.Causes[0].Kind)
	assert.Equal(t, "morning", last.Causes[0].Schedule, "a tick names its schedule")
	assert.Equal(t, "brief me", last.Causes[0].Preview)
	heard := actsOf(last, usecase.ActHeard)
	require.Len(t, heard, 1)
	assert.Equal(t, "Read the schedule `morning`'s `user_msg`: “brief me”", clauseText(heard[0].Lead))
	// the ledger's own fact: the firing, the schedule, the message it posted
	var fired []domain.LedgerEntry
	for _, e := range n.Ledger(sid).Entries {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventScheduleFired {
			fired = append(fired, e)
		}
	}
	require.Len(t, fired, 1)
	var p domain.ScheduleFiredPayload
	require.NoError(t, json.Unmarshal(fired[0].Payload, &p))
	assert.Equal(t, "morning", p.Schedule)
	assert.Equal(t, start.Add(time.Minute), p.Tick)
	assert.Positive(t, p.Seq)
	assert.Equal(t, usecase.OutcomeReplied, last.Outcome)
}

const activityTimerApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const probe = actor('probe', { state: { h: '' } })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      const text = isMessage(m, 'user_msg') ? m.body.text : '';
      if (text === 'set') {
        ctx.state.h = ctx.send(ctx.self, 'ping', {}, { in: '1h' });
        ctx.emit('reply', { text: 'set' });
      } else if (text === 'withdraw') {
        ctx.emit('reply', { text: 'withdrawn: ' + ctx.withdraw(ctx.state.h).withdrawn });
      }
    }
  });

export default bundle({ app: 'activity-timer', roots: [probe], session: { exposed: [probe] } });
`

// A timer set and withdrawn: the withdrawal is mechanical; and an actor
// closed with its own timer still pending says so on its last activity.
func TestActivityAWithdrawnTimerAndACloseWithTimersPending(t *testing.T) {
	n, sid, roots := withdrawNode(t, fstest.MapFS{"app.ts": {Data: []byte(activityTimerApp)}}, "", activityStart)
	tell(t, n, sid, "probe", "set", 1)
	tell(t, n, sid, "probe", "withdraw", 2)
	v := activityView(t, n, sid)
	activityCovers(t, n, sid, v)
	acts := activitiesOf(v, "probe")
	assert.Contains(t, activityText(v), "Withdrew a timer")
	_ = acts

	tell(t, n, sid, "probe", "set", 3)
	arbortest.CloseAndWait(t, n, sid, arbortest.ServiceCaller)
	v = activityView(t, n, sid)
	writeActivityFixture(t, n, sid, "timers")
	activityCovers(t, n, sid, v)
	acts = activitiesOf(v, "probe")
	last := acts[len(acts)-1]
	var closed []usecase.Clause
	for _, act := range last.Acts {
		if act.Kind == usecase.ActClosed {
			closed = append(closed, act.Lead)
		}
		for _, c := range act.Rest {
			if c.Act == usecase.ActClosed {
				closed = append(closed, c)
			}
		}
	}
	require.Len(t, closed, 1, activityText(v))
	assert.Equal(t, "Closed with 1 timer still pending", clauseText(closed[0]))
	assert.Len(t, acts, 5, "a timer of its own holds no activity open: the boot, set, withdraw, set, the close: %s", activityText(v))
	for _, a := range acts {
		assert.Nil(t, a.Follows, "no timer of its own was delivered: %s", activityText(v))
	}
	_ = roots
}

// timerCause is the activity's cause that is its own timer, if any.
func timerCause(a usecase.Activity) (usecase.ActivityCause, bool) {
	for _, c := range a.Causes {
		if c.Kind == "timer" {
			return c, true
		}
	}
	return usecase.ActivityCause{}, false
}

// actOfStep is the activity's act whose steps hold the session step.
func actOfStep(a usecase.Activity, step int64) (usecase.Act, bool) {
	for _, act := range a.Acts {
		for _, run := range act.Steps {
			if step >= run.From && step <= run.To {
				return act, true
			}
		}
	}
	return usecase.Act{}, false
}

// The debounce seed (examples/seed/24-debounce): three messages, each its
// own activity that withdraws the last wake and sets a fresh one; a timer
// of the actor's own holds none of them open. When the last wake is
// delivered to the idle actor it begins an activity of its own, caused by
// the timer and following the activity and the step that set it; it
// replies once.
func TestActivityADebouncesTimerBeginsALinkedActivity(t *testing.T) {
	n, sid, roots := withdrawNode(t, nil, "examples/seed/24-debounce", activityStart)
	desk := roots["desk"]
	for i, text := range []string{"I want", "a book", "about bees"} {
		n.Say(sid, "desk", text, arbortest.ServiceCaller)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
			n := 0
			for _, e := range r.Entries {
				if e.Entry == "processed" && e.ToAgent == desk && e.Kind == string(domain.KindUserMsg) {
					n++
				}
			}
			return n == i+1 && stepped(r, desk)
		})
		n.Clock.Advance(2 * time.Second)
	}
	n.Clock.Advance(10 * time.Second)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 && stepped(r, desk) })
	v := activityPage(t, n, sid, "?limit=500&actor=desk")
	writeActivityFixture(t, n, sid, "debounce", "&actor=desk")
	activityCovers(t, n, sid, activityView(t, n, sid))
	acts := activitiesOf(v, "desk")
	require.Len(t, acts, 5, "the boot, three messages heard, the timer's: %s", activityText(v))
	assert.Equal(t, 5, v.Total.Activities, "with an actor named, the total is that actor's (V13)")
	assert.Greater(t, activityView(t, n, sid).Total.Activities, 5, "the session's own counts the ticker's too")
	for i, a := range acts[1:4] {
		assert.Equal(t, usecase.OutcomeDone, a.Outcome, "message %d: %s", i+1, activityText(v))
		assert.NotNil(t, a.EndedAt, "a pending timer of its own does not hold it open")
		assert.Nil(t, a.Follows)
		require.Len(t, a.Causes, 1)
		assert.Equal(t, "person", a.Causes[0].Kind)
		heard := actsOf(a, usecase.ActHeard)
		require.Len(t, heard, 1)
		require.Len(t, heard[0].Timers, 1, "the act that set the timer names it: %s", activityText(v))
		assert.Contains(t, clausesOf(heard[0]), "Set a timer for "+heard[0].Timers[0].UTC().Format("15:04:05"))
	}
	third := acts[3]
	fired := acts[4]
	c, ok := timerCause(fired)
	require.True(t, ok, "the timer is its cause: %s", activityText(v))
	assert.Equal(t, desk, c.From)
	assert.Equal(t, "settled", c.Type)
	require.NotNil(t, fired.Follows, activityText(v))
	assert.Equal(t, third.ID, fired.Follows.Activity, "it follows the activity that set the timer")
	set, ok := actOfStep(third, fired.Follows.Step)
	require.True(t, ok, "the step it follows is the third activity's: %s", activityText(v))
	assert.Len(t, set.Timers, 1)
	assert.Equal(t, usecase.OutcomeReplied, fired.Outcome)
	reply := actsOf(fired, usecase.ActReplied)
	require.Len(t, reply, 1)
	assert.Equal(t, "Got 3 messages: I want / a book / about bees", reply[0].Text)
}

// The ticker of the same seed: one activity a tick, each following the
// last; stop withdraws the next tick and is an activity of its own.
func TestActivityATickerIsAnActivityATickEachFollowingTheLast(t *testing.T) {
	n, sid, roots := withdrawNode(t, nil, "examples/seed/24-debounce", activityStart)
	ticker := roots["ticker"]
	tell(t, n, sid, "ticker", "start", 1)
	for i := 2; i <= 3; i++ {
		n.Clock.Advance(time.Minute)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
			return len(arbortest.Replies(r, ticker)) == i && stepped(r, ticker)
		})
	}
	tell(t, n, sid, "ticker", "stop", 4)
	v := activityPage(t, n, sid, "?limit=500&actor=ticker")
	writeActivityFixture(t, n, sid, "ticker", "&actor=ticker")
	activityCovers(t, n, sid, activityView(t, n, sid))
	acts := activitiesOf(v, "ticker")
	require.Len(t, acts, 5, "the boot, start, two ticks, stop: %s", activityText(v))
	start, tick1, tick2, stop := acts[1], acts[2], acts[3], acts[4]
	assert.Nil(t, start.Follows)
	assert.Equal(t, usecase.OutcomeReplied, start.Outcome)
	for i, pair := range [][2]usecase.Activity{{start, tick1}, {tick1, tick2}} {
		_, ok := timerCause(pair[1])
		assert.True(t, ok, "tick %d is caused by its timer", i+1)
		require.NotNil(t, pair[1].Follows, "tick %d: %s", i+1, activityText(v))
		assert.Equal(t, pair[0].ID, pair[1].Follows.Activity, "tick %d follows the activity before it", i+1)
		_, ok = actOfStep(pair[0], pair[1].Follows.Step)
		assert.True(t, ok, "tick %d: the step it follows is the last activity's", i+1)
		assert.Equal(t, usecase.OutcomeReplied, pair[1].Outcome)
		assert.NotNil(t, pair[1].EndedAt)
	}
	assert.Nil(t, stop.Follows, "stop is the person's")
	assert.Contains(t, activityText(v), "Withdrew a timer")
}

// clausesOf is an act's lead and rest as text.
func clausesOf(a usecase.Act) []string {
	out := []string{clauseText(a.Lead)}
	for _, c := range a.Rest {
		out = append(out, clauseText(c))
	}
	return out
}

// A ledger row links to the act that tells it (docs/2026-11-10-design-activity.md §6):
// view/ledger's rows and the step read's row carry {id, key}, the key the
// act carries on view/activity at the same head (never its index, which
// moves as the ledger grows); a served call's rows name the asker's
// activity and its asked act, a quiet step its activity alone.
func TestALedgerRowLinksToItsAct(t *testing.T) {
	n, app := codingShellNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_status"):
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{"workspace": "repo"}})
		}
		return scripted.Text("clean")
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	fixer := n.Say(ses.Session.ID, "fixer", "status?", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, fixer)) > 0 })
	n.WaitQuiet(ses.Session.ID)
	v := activityView(t, n, ses.Session.ID)
	code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/view/ledger", activityOps(n).Token, nil)
	require.Equal(t, http.StatusOK, code)
	var led usecase.SessionLedgerView
	require.NoError(t, json.Unmarshal(body, &led))
	var raw struct {
		Rows []struct {
			Activity map[string]json.RawMessage `json:"activity"`
		} `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(body, &raw))
	for _, row := range raw.Rows {
		assert.NotContains(t, row.Activity, "act", "the link names its act by key, not index")
	}
	byID := map[string]usecase.Activity{}
	for _, a := range v.Activities {
		byID[a.ID] = a
	}
	servedRows := 0
	for _, row := range led.Rows {
		require.NotNil(t, row.Activity, "step %d links to its activity", row.SessionStep)
		a, ok := byID[row.Activity.ID]
		require.True(t, ok, "step %d: %s is an activity of the view", row.SessionStep, row.Activity.ID)
		if row.Activity.Key == "" {
			continue
		}
		var act usecase.Act
		found := false
		for _, x := range a.Acts {
			if x.Key == row.Activity.Key {
				act, found = x, true
			}
		}
		require.True(t, found, "step %d: %s is the key of an act of %s", row.SessionStep, row.Activity.Key, a.ID)
		if row.Agent != a.Actor {
			servedRows++
			require.NotNil(t, act.Served, "step %d of %s is folded under %s's %s", row.SessionStep, row.Actor, a.Name, act.Kind)
			assert.Equal(t, row.Agent, act.Served.Actor)
			continue
		}
		told := false
		for _, run := range act.Steps {
			told = told || (row.SessionStep >= run.From && row.SessionStep <= run.To)
		}
		assert.True(t, told, "step %d is in its act's steps", row.SessionStep)
	}
	assert.Positive(t, servedRows, "the workspace's rows name the asker's acts")
	last := led.Rows[len(led.Rows)-1]
	code, body = arbortest.HTTP(t, n, http.MethodGet, fmt.Sprintf("/v1/apps/%s/sessions/%s/view/ledger/%d", ses.Session.App, ses.Session.ID, last.SessionStep), activityOps(n).Token, nil)
	require.Equal(t, http.StatusOK, code)
	var step usecase.SessionStepView
	require.NoError(t, json.Unmarshal(body, &step))
	assert.Equal(t, last.Activity, step.Row.Activity, "the step read's row links the same")
}

// A framework lifecycle message is told in words, never as its JSON: a
// child's close as "r1 closed", the child's own side as "Told front it
// closed", a stop with its reason, the session's outcome as how it ended;
// an activity that is only bookkeeping says so (mechanical), and one that
// started with the session and then did something does not.
//
// The researchers close on their report, so their closes race front's turn
// that reads the reports: the node is right in either order, and each order
// has a test of its own (docs/flakes.md, 2026-11-12). This one is the order
// of a quiet machine, the closes read after the reply, as an activity of
// their own; the next one holds front until every close has landed. The
// order is forced: the store holds each researcher's closing commit until
// front's reply is in the ledger (docs/flakes.md, 2026-11-14).
func TestActivityLifecycleIsToldInWords(t *testing.T) {
	hold := &closeHold{CoordinationStore: memory.NewCoordinationStore(), gate: newLifecycleGate(t)}
	n, sid, front, cust := lifecycleNode(t, teamResponder,
		arbortest.WithArborOptions(arbor.WithStores(hold, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	hold.front.Store(front)
	n.Say(sid, "front", "three questions", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	hold.gate.open()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return childEventsTo(r, front) == 3 })
	n.WaitQuiet(sid)
	arbortest.CloseAndWait(t, n, sid, arbortest.ServiceCaller)
	v := activityView(t, n, sid)
	writeActivityFixture(t, n, sid, "team-closed")
	text := lifecycleToldInWords(t, n, sid, v)
	var closes []usecase.Activity
	for _, a := range activitiesOf(v, "front") {
		if len(actsOf(a, usecase.ActHeard)) > 0 && actsOf(a, usecase.ActHeard)[0].Type == string(domain.KindChildEvent) {
			closes = append(closes, a)
		}
	}
	require.Len(t, closes, 1, text)
	assert.True(t, closes[0].Mechanical, "an activity that only read its children's closes is bookkeeping")
	assert.Equal(t, "closed", closes[0].Causes[0].Preview, "a cause in words, never its JSON")
}

// The order a loaded runner produced (2026-11-12): every researcher reported
// and closed before front took the reports, so front heard the three closes
// in the activity that replied, told there in words, and read no closes on
// their own afterwards. The order is forced: the researchers' model calls
// wait until front is inside its join call, and that call waits until the
// ledger holds the three closes, so the reports and the closes are all in
// front's inbox before the turn that reads them is claimed.
func TestActivityLifecycleClosesHeardBeforeTheReplyAreToldThere(t *testing.T) {
	joining, researchers, closed := newLifecycleGate(t), newLifecycleGate(t), newLifecycleGate(t)
	n, sid, front, cust := lifecycleNode(t, func(req model.Request) scripted.Reply {
		if strings.HasPrefix(req.Instructions, "RESEARCHER") {
			researchers.wait()
			return teamResponder(req)
		}
		// spawn, then join, then answer: read off the whole request, since
		// nothing may be read off the newest message once children run
		spawned, joined := false, false
		for _, it := range req.Items {
			spawned = spawned || (it.Kind() == domain.ItemFunctionCall && it.Name == "spawn")
			joined = joined || (it.Kind() == domain.ItemFunctionCall && it.Name == "join")
		}
		switch {
		case !spawned:
			return scripted.Calls(
				scripted.Call{Name: "spawn", Args: map[string]any{"template": "researcher", "name": "r1", "task": "q1"}},
				scripted.Call{Name: "spawn", Args: map[string]any{"template": "researcher", "name": "r2", "task": "q2"}},
				scripted.Call{Name: "spawn", Args: map[string]any{"template": "researcher", "name": "r3", "task": "q3"}})
		case !joined:
			joining.open()
			closed.wait()
			return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"r1", "r2", "r3"}, "timeout_seconds": 600}})
		}
		return scripted.Text("combined the three reports")
	})
	n.Say(sid, "front", "three questions", cust)
	joining.await(t, "front asking the model for its join")
	researchers.open()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return childEventsTo(r, front) == 3 })
	closed.open()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	n.WaitQuiet(sid)
	arbortest.CloseAndWait(t, n, sid, arbortest.ServiceCaller)
	v := activityView(t, n, sid)
	text := lifecycleToldInWords(t, n, sid, v)
	fronts := activitiesOf(v, "front")
	require.Len(t, fronts, 3, "the start, the activity that replied, the stop; no activity of closes alone: %s", text)
	replied := fronts[1]
	assert.Equal(t, usecase.OutcomeReplied, replied.Outcome, text)
	var heard []string
	for _, act := range actsOf(replied, usecase.ActHeard) {
		if act.Type == string(domain.KindChildEvent) {
			heard = append(heard, clauseText(act.Lead))
		}
	}
	assert.ElementsMatch(t, []string{"Heard r1 closed", "Heard r2 closed", "Heard r3 closed"}, heard, "each close is told in the activity that replied, in words: %s", text)
	for _, a := range fronts {
		if h := actsOf(a, usecase.ActHeard); len(h) > 0 {
			assert.NotEqual(t, string(domain.KindChildEvent), h[0].Type, "no activity of front's begins with a close: %s", text)
		}
	}
}

// childEventsTo counts the lifecycle messages (a child's close) the ledger
// holds addressed to the actor.
func childEventsTo(r usecase.ReadLedgerResult, actor string) int {
	c := 0
	for _, e := range r.Entries {
		if e.Entry == "message" && e.ToAgent == actor && e.Kind == string(domain.KindChildEvent) {
			c++
		}
	}
	return c
}

// closeHold is the kernel's store with every closing commit of an actor
// other than front held until the gate opens: a researcher's close, a turn
// of its own that makes no model call, cannot land before the test says.
type closeHold struct {
	domain.CoordinationStore
	front atomic.Value // string: front's id, set once the session is open
	gate  *lifecycleGate
}

func (s *closeHold) CommitStep(ctx context.Context, cm domain.StepCommit, now time.Time) error {
	if front, _ := s.front.Load().(string); front != "" && cm.AgentID != front && cm.Out.Status == domain.AgentClosed {
		s.gate.wait()
	}
	return s.CoordinationStore.CommitStep(ctx, cm, now)
}

// lifecycleNode boots a node on the team app whose researchers close on their
// report, and opens a session of it for a customer.
func lifecycleNode(t *testing.T, responder scripted.Responder, opts ...arbortest.Option) (n *arbortest.Node, sid, front string, cust arbortest.Caller) {
	t.Helper()
	n = arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(responder), activityStart}, opts...)...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(strings.Replace(activityTeamApp, ".subagents(researcher, silent)", ".subagents({ template: researcher, closeOnReport: true }, silent)", 1))}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust = n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	return n, ses.Session.ID, ses.Roots["front"], cust
}

// lifecycleToldInWords is what holds of the closed team session in either
// order of the closes and the reply, and returns the view's text: no
// lifecycle message or outcome as JSON, every close heard told as "Heard rN
// closed", a researcher's close on its report in its one activity, front's
// start and stop bookkeeping and its reply not, the session's outcome as how
// it ended.
func lifecycleToldInWords(t *testing.T, n *arbortest.Node, sid string, v usecase.SessionActivityView) string {
	t.Helper()
	activityCovers(t, n, sid, v)
	text := activityText(v)
	assert.NotContains(t, text, `{"child"`, "no lifecycle message as its JSON:\n%s", text)
	assert.NotContains(t, text, `{"status"`, "no outcome as its JSON:\n%s", text)
	for _, a := range v.Activities {
		for _, act := range a.Acts {
			if act.Kind == usecase.ActHeard && act.Type == string(domain.KindChildEvent) {
				assert.Equal(t, domain.ChildEventClosed, act.Event, text)
				assert.Regexp(t, `^Heard r[123] closed`, clauseText(act.Lead))
			}
		}
	}
	r1 := activitiesOf(v, "r1")
	require.Len(t, r1, 1, "its close on its report is the same activity: %s", text)
	assert.False(t, r1[0].Mechanical, "r1 reported back")
	assert.Contains(t, text, "Told front it closed")
	fronts := activitiesOf(v, "front")
	require.GreaterOrEqual(t, len(fronts), 3, text)
	assert.True(t, fronts[0].Mechanical, "started with the session and nothing else")
	assert.False(t, fronts[1].Mechanical)
	stop := fronts[len(fronts)-1]
	var stopped []usecase.Act
	for _, act := range stop.Acts {
		if act.Type == string(domain.KindTerminate) && act.Kind == usecase.ActHeard {
			stopped = append(stopped, act)
		}
	}
	require.Len(t, stopped, 1, text)
	assert.True(t, stop.Mechanical, "a stop and its close are bookkeeping")
	assert.Equal(t, domain.EndReasonClosedByClient, stopped[0].EndReason)
	assert.Equal(t, "Was asked to stop: the session was closed", clauseText(stopped[0].Lead))
	var ended []usecase.Act
	for _, a := range v.Activities {
		for _, act := range a.Acts {
			if act.Outcome != nil {
				ended = append(ended, act)
			}
		}
	}
	require.Len(t, ended, 1, "the close that wrote the session's outcome: %s", text)
	assert.Equal(t, "cancelled", ended[0].Outcome.Status)
	assert.Contains(t, clausesOf(ended[0]), "Ended `cancelled`: the session was closed")
	return text
}

// lifecycleGate holds a model call until the test opens it. It is opened at
// the test's end whatever happened, so a failing test never leaves a call
// blocked; a wait also gives up after the node's wait bound (a hang guard:
// the test's own waits fail first and say why).
type lifecycleGate struct {
	once sync.Once
	ch   chan struct{}
}

func newLifecycleGate(t *testing.T) *lifecycleGate {
	g := &lifecycleGate{ch: make(chan struct{})}
	t.Cleanup(g.open)
	return g
}

func (g *lifecycleGate) open() { g.once.Do(func() { close(g.ch) }) }

// wait is the held call's side.
func (g *lifecycleGate) wait() {
	select {
	case <-g.ch:
	case <-time.After(20 * time.Second):
	}
}

// await is the test's side: it fails the test if the gate is not opened.
func (g *lifecycleGate) await(t *testing.T, what string) {
	t.Helper()
	select {
	case <-g.ch:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// V5: an act sits in the activity it happened in. A workspace that closes
// on its idle limit long after its agent's activity ended is told in the
// agent's activity that reads the close, never at the end of the one that
// was over; no act has an empty verb.
func TestActivityAWorkspacesLateCloseSitsInTheActivityThatReadsIt(t *testing.T) {
	n, app := codingShellNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_status"):
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{"workspace": "repo"}})
		}
		return scripted.Text("clean")
	}, activityStart)
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid := ses.Session.ID
	fixer := n.Say(sid, "fixer", "status?", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, fixer)) > 0 })
	n.WaitQuiet(sid)
	closed := func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "processed" && e.ToAgent == fixer && e.Kind == string(domain.KindChildEvent) {
				return true
			}
		}
		return false
	}
	for i := 0; i < 10 && !closed(n.Ledger(sid)); i++ {
		n.Clock.Advance(time.Hour)
		n.App.Node.Sweep()
		n.Kick()
		n.WaitQuiet(sid)
	}
	require.True(t, closed(n.Ledger(sid)), "the workspace closed on its idle limit: %s", arbortest.Dump(n.Ledger(sid)))
	v := activityView(t, n, sid)
	writeActivityFixture(t, n, sid, "workspace-late-close")
	activityCovers(t, n, sid, v)
	for _, a := range activitiesOf(v, "fixer") {
		for _, act := range a.Acts {
			if a.EndedAt != nil && act.Kind != usecase.ActJudged {
				assert.False(t, act.At.After(*a.EndedAt), "%s's act %s at %s is after the activity ended at %s: %s", a.ID, act.Kind, act.At, *a.EndedAt, activityText(v))
			}
		}
	}
}

// V7: a framework tool is told by what it did, the same at every depth: a
// child's set_status reads "Set its status “…”", bookkeeping, its JSON
// result behind mechanics, and no second clause says it again.
func TestActivityAFrameworkToolIsToldByWhatItDid(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if strings.HasPrefix(req.Instructions, "RESEARCHER") && !scripted.CalledSinceUser(req, "set_status") {
			return scripted.Calls(scripted.Call{Name: "set_status", Args: map[string]any{"text": "reading the sources"}})
		}
		return teamResponder(req)
	}), activityStart)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(activityTeamApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid, front := ses.Session.ID, ses.Roots["front"]
	n.Say(sid, "front", "three questions", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	n.WaitQuiet(sid)
	v := activityView(t, n, sid)
	activityCovers(t, n, sid, v)
	r1 := activitiesOf(v, "r1")
	require.NotEmpty(t, r1)
	called := actsOf(r1[0], usecase.ActCalled)
	require.Len(t, called, 1, activityText(v))
	st := called[0]
	assert.Equal(t, "set_status", st.Tool)
	assert.Equal(t, "Set its status “reading the sources”", clauseText(st.Lead))
	assert.True(t, st.Mechanical, "a status is bookkeeping at every depth")
	var told, again int
	for _, c := range st.Rest {
		if c.Verb == "Was told" {
			told++
			assert.True(t, c.Mechanical, "the tool's JSON result is behind mechanics")
		}
		if c.Verb == "Set its status" {
			again++
		}
	}
	assert.Equal(t, 1, told)
	assert.Zero(t, again, "said once: %s", activityText(v))
}

// V8: a stop says who asked and why: an actor the sweeper stopped on its
// idle limit reads "Was stopped: idle for 15m00s", its reason and the limit
// typed beside.
func TestActivityAStopSaysWhyAndTheLimit(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("hi") }), activityStart)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(activityDeskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Lifetime: &domain.LifetimeConfig{Idle: domain.Duration(15 * time.Minute)}})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid := ses.Session.ID
	desk := n.Say(sid, "desk", "hello", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) > 0 })
	n.WaitQuiet(sid)
	n.Clock.Advance(time.Hour)
	n.App.Node.Sweep()
	n.Kick()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "processed" && e.Kind == string(domain.KindTerminate) {
				return true
			}
		}
		return false
	})
	n.WaitQuiet(sid)
	v := activityView(t, n, sid)
	activityCovers(t, n, sid, v)
	var stops []usecase.Act
	for _, a := range v.Activities {
		for _, act := range a.Acts {
			if act.Kind == usecase.ActHeard && act.Type == string(domain.KindTerminate) {
				stops = append(stops, act)
			}
		}
	}
	require.Len(t, stops, 1, activityText(v))
	assert.Equal(t, domain.EndReasonIdle, stops[0].EndReason)
	assert.Equal(t, "15m00s", stops[0].Limit)
	assert.Equal(t, "Was stopped: idle for `15m00s`", clauseText(stops[0].Lead))
}

// V16, V14: a judgement sits in the activity holding the last step it
// judged, tells that window's steps and names its turn, the window in
// words and the grade it reads. An eval whose matcher fires once on the
// actor's first run judges its boot turn: that grade is the boot
// activity's, said so ("over its first turn"), never the refund's; an
// eval of the refund call is the refund's activity's. A judgement is not
// bookkeeping, so the boot activity holding one is not mechanical.
func TestActivityAJudgementSitsInTheActivityItJudged(t *testing.T) {
	f := newWithdrawFixture(t, activityStart)
	f.n.Say(f.sid, "desk", "refund please", arbortest.ServiceCaller)
	f.answer(t, map[string]any{"approved": true})
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	f.n.WaitQuiet(f.sid)
	q := f.n.App.Quality
	_, err := q.PutEval(f.n.Ctx, "withdraw", "ops", "asks-before-refund", qualitymod.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"desk"}},"once":true}`),
		Checks: []json.RawMessage{json.RawMessage(`{"slot":"recorded","call":"refund"}`)}})
	require.NoError(t, err)
	_, err = q.PutEval(f.n.Ctx, "withdraw", "ops", "refunds", qualitymod.EvalBody{Matcher: json.RawMessage(`{"when":{"tool_called":{"name":"refund"}}}`)})
	require.NoError(t, err)
	for _, e := range []string{"asks-before-refund", "refunds"} {
		gs, err := q.GradeSession(f.n.Ctx, "withdraw", e, f.sid)
		require.NoError(t, err)
		require.Len(t, gs, 1, e)
	}
	v := activityView(t, f.n, f.sid)
	writeActivityFixture(t, f.n, f.sid, "judged")
	activityCovers(t, f.n, f.sid, v)
	desk := activitiesOf(v, "desk")
	require.Len(t, desk, 2, activityText(v))
	boot, asked := desk[0], desk[1]
	judged := actsOf(boot, usecase.ActJudged)
	require.Len(t, judged, 1, "the first run is the boot turn: its grade is the boot's: %s", activityText(v))
	j := judged[0]
	assert.Equal(t, "asks-before-refund", j.Eval)
	assert.Equal(t, int64(1), j.Turn, "it names its turn")
	require.NotEmpty(t, j.Steps, "it tells the window's steps")
	require.NotNil(t, j.Window)
	assert.Equal(t, f.desk, j.Window.Actor)
	assert.Equal(t, []int64{1}, j.Window.Turns)
	assert.False(t, j.Window.Whole)
	assert.Regexp(t, "^Judged by `asks-before-refund` v1 over its first turn \\(step", clauseText(j.Lead))
	require.NotNil(t, j.Grade)
	assert.NotEmpty(t, j.Grade.ID)
	require.NotNil(t, j.Grade.Source)
	assert.Equal(t, "on_demand", j.Grade.Source.Kind)
	require.NotNil(t, j.Refs)
	assert.Equal(t, j.Grade.ID, j.Refs.Grade)
	assert.False(t, boot.Mechanical, "a judgement is not bookkeeping")
	// the quality module's session view names the grade by the same id
	code, body := arbortest.HTTP(t, f.n, http.MethodGet, "/v1/admin/apps/withdraw/view/quality/sessions/"+f.sid, activityOps(f.n).Token, nil)
	require.Equal(t, http.StatusOK, code, string(body))
	assert.Contains(t, string(body), `"id":"`+j.Grade.ID+`"`)

	refund := actsOf(asked, usecase.ActJudged)
	require.Len(t, refund, 1, activityText(v))
	assert.Equal(t, "refunds", refund[0].Eval)
	assert.Greater(t, refund[0].Turn, int64(1))
	assert.NotEmpty(t, refund[0].Steps)
	for _, run := range refund[0].Steps {
		assert.GreaterOrEqual(t, run.From, refund[0].Window.FromStep)
		assert.LessOrEqual(t, run.To, refund[0].Window.ToStep)
	}
}

const activityWiretapApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'DESK: you help.' }).wake('chat');
// the watcher of seed 08: it hears what desk heard and said, and does nothing
const watcher = agent('watcher')
  .wiretap(desk, { inbound: ['user_msg'], outbound: ['reply'] })
  .wake({ on: ['wiretap'] })
  .hooks({ beforeTurn: (ctx) => ctx.answer('') });

export default bundle({ app: 'activity-wiretap', roots: [desk, watcher], session: { exposed: [desk] } });
`

// V17: a copy of a message is told in words: an agent's copy of what it
// heard for its listeners (a heard entry) and a relay's re-emission name
// who said it, to whom it went and its text, never its JSON; an activity
// that only read a copy and did nothing is bookkeeping.
func TestActivityACopyIsToldInWords(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("We open at nine.") }), activityStart)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(activityWiretapApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	desk := n.Say(ses.Session.ID, "desk", "When do you open?", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) > 0 })
	n.WaitQuiet(ses.Session.ID)
	v := activityView(t, n, ses.Session.ID)
	writeActivityFixture(t, n, ses.Session.ID, "wiretap")
	activityCovers(t, n, ses.Session.ID, v)
	text := activityText(v)
	assert.NotContains(t, text, `{"type"`, "no copy as its JSON:\n%s", text)
	assert.Contains(t, text, "Copied a message from a user to watcher: “When do you open?”", text)
	var watched []usecase.Activity
	for _, a := range activitiesOf(v, "watcher") {
		for _, act := range a.Acts {
			if act.Copy != nil && act.Kind == usecase.ActHeard {
				watched = append(watched, a)
				break
			}
		}
	}
	require.NotEmpty(t, watched, text)
	for _, a := range watched {
		assert.True(t, a.Mechanical, "%s only read a copy: %s", a.ID, text)
	}
	assert.Contains(t, text, "Read desk's copy of a message from a user: “When do you open?”")

	// the relay's copy: who it relayed, to whom, the text
	s := relayNode(t, activityStart)
	s.say(t, "text", "hello lobby", s.ana)
	r := activityView(t, s.n, s.sid)
	rt := activityText(r)
	assert.Contains(t, rt, "Copied `text` from ana to coach: “hello lobby”", rt)
	assert.Contains(t, rt, "Read lobby's copy of `text` from ana: “hello lobby”", rt)
	coach := activitiesOf(r, "coach")
	assert.True(t, coach[len(coach)-1].Mechanical, "the coach only read the copy: %s", rt)
}

// Part (a): an operator's inbox control is told in words: who set it, to
// refuse whom and why, and cleared, to accept everyone again; the actor's
// own inbox entry is bookkeeping beside it.
func TestActivityAnOperatorsInboxControlIsToldInWords(t *testing.T) {
	s := inboxNode(t, activityStart)
	path := "/v1/apps/" + s.app + "/sessions/" + s.sid + "/agents/" + s.desk + "/inbox"
	code, body := arbortest.HTTP(t, s.n, http.MethodPost, path, s.ops.Token, map[string]any{"refuse": []string{"customer"}, "reason": "handed to a person"})
	require.Equal(t, http.StatusAccepted, code, string(body))
	s.n.Kick()
	s.waitInbox(t, s.desk, 1)
	code, body = arbortest.HTTP(t, s.n, http.MethodPost, path, s.ops.Token, map[string]any{"refuse": []string{}})
	require.Equal(t, http.StatusAccepted, code, string(body))
	s.n.Kick()
	s.waitInbox(t, s.desk, 2)
	// the actor's own: ctx.refuse in its step
	require.NoError(t, s.post(s.desk, "", `{"text":"close"}`, s.ana))
	s.waitInbox(t, s.desk, 3)
	// part (b): a post the door refuses is told, who and why, never its text
	err := s.post(s.desk, "", `{"text":"one more thing"}`, s.ana)
	require.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))
	s.n.Kick()
	s.n.WaitQuiet(s.sid)
	v := activityPage(t, s.n, s.sid, "?limit=500&actor=desk")
	writeActivityFixture(t, s.n, s.sid, "inbox", "&actor=desk")
	activityCovers(t, s.n, s.sid, activityView(t, s.n, s.sid))
	text := activityText(v)
	assert.Contains(t, text, "An operator set desk to refuse the role `customer`: “handed to a person”", text)
	assert.Contains(t, text, "An operator set desk to accept everyone again", text)
	assert.Contains(t, text, "Set its inbox to refuse the role `customer`: “resolved”", text)
	assert.Contains(t, text, "Refused a message from ana at the door: “resolved”", text)
	assert.NotContains(t, text, "one more thing", "never the refused text")
	var door []usecase.Act
	for _, a := range v.Activities {
		for _, act := range actsOf(a, usecase.ActRefused) {
			door = append(door, act)
			assert.Equal(t, "customer", act.Role)
			assert.NotEmpty(t, act.Steps, "the step that counted it")
			assert.True(t, a.Mechanical, "a refusal and its count are bookkeeping: %s", text)
		}
	}
	require.Len(t, door, 1, text)
	assert.NotContains(t, text, `{"`, "no inbox control as its JSON:\n%s", text)
}

// A spent budget parks its actor with no retry: the activity failed (the
// model's, and the next message brings it back), its parked act's failure
// the code limit.budget with the words the person was told, the
// provider's details kept; the CLI's printout says the same.
func TestActivityASpentBudget(t *testing.T) {
	refusal := model.FromStatus("scripted", 402, nil, `{"error": {"code": "limit.budget", "message": "The app's monthly budget is spent.", "details": [{"field": "limit", "value": "app_budget"}, {"field": "resets_at", "value": "2026-12-01T00:00:00Z"}]}}`)
	n, app := activityDeskNode(t, func(model.Request) scripted.Reply { return scripted.Reply{Err: refusal} })
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	desk := n.Say(ses.Session.ID, "desk", "hello", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return r.Parks[desk].Code == domain.CodeLimitBudget })
	v := activityView(t, n, ses.Session.ID)
	acts := activitiesOf(v, "desk")
	a := acts[len(acts)-1]
	assert.Equal(t, usecase.OutcomeFailed, a.Outcome, activityText(v))
	want := "This app's model budget is spent: The app's monthly budget is spent. An operator can raise it, or it resets at 2026-12-01T00:00:00Z."
	require.NotNil(t, a.Failure)
	assert.Equal(t, domain.CodeLimitBudget, a.Failure.Code)
	assert.Equal(t, want, a.Failure.Reason)
	parked := actsOf(a, usecase.ActParked)
	require.Len(t, parked, 1, activityText(v))
	assert.Equal(t, &usecase.ActivityFailure{Code: domain.CodeLimitBudget, Reason: want,
		Details: []domain.Detail{{Field: "limit", Value: "app_budget"}, {Field: "resets_at", Value: "2026-12-01T00:00:00Z"}}}, parked[0].Failure)
	assert.Empty(t, actsOf(a, usecase.ActCrashed), "nothing crashed: %s", activityText(v))
}
