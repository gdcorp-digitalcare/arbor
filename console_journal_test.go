package arbor_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/usecase"
)

// The session's journal views through a whole node (docs/2026-11-08-design-console-views.md
// §6.1): view/ledger, a ledger reader's, one row a step numbered across
// the session, paged from now backwards; a participant is refused.
func TestTheSessionLedgerViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.say(t, s.desk, "again", s.ops)
	s.n.WaitAtRest(s.sid)

	code, v := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var steps usecase.SessionSteps
	require.NoError(t, json.Unmarshal(v["steps"], &steps))
	var rows []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(v["rows"], &rows))
	require.Len(t, rows, int(steps.Count), "every step on the first page")
	for i, r := range rows {
		assert.EqualValues(t, i+1, r.SessionStep)
	}
	assert.Equal(t, "replied", rows[len(rows)-1].Kind, "the desk's reply")
	assert.NotContains(t, v, "next")
	assert.Contains(t, v, "as_of")

	// a small page from now, then the one before it
	code, p1 := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?limit=4", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var next usecase.LedgerNext
	require.NoError(t, json.Unmarshal(p1["next"], &next))
	var first []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(p1["rows"], &first))
	code, p2 := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?limit=4&before_step="+strconv.FormatInt(next.BeforeStep, 10), s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var second []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(p2["rows"], &second))
	require.NotEmpty(t, first)
	require.NotEmpty(t, second)
	assert.Equal(t, first[0].SessionStep-1, second[len(second)-1].SessionStep, "the pages meet")

	require.Len(t, first, 4, "a page of four steps")
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?before_step=x", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code)

	// read forward (S17): from the newest page's newer, nothing; from 0,
	// every step; the cursor's shape and its exclusivity with before_step
	var newer usecase.LedgerNewer
	require.NoError(t, json.Unmarshal(v["newer"], &newer))
	require.NotEmpty(t, newer.State, "the newest page's cursor carries its state")
	code, f := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?after="+strconv.FormatInt(newer.After, 10)+"&state="+newer.State, s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `[]`, string(f["rows"]))
	assert.JSONEq(t, `{"after":`+strconv.FormatInt(newer.After, 10)+`,"state":"`+newer.State+`"}`, string(f["newer"]))
	code, f = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?after=0", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var all []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(f["rows"], &all))
	assert.Equal(t, rows, all, "a forward read from the start is the whole page")
	for _, q := range []string{"after=x", "after=-1", "after=1&before_step=2"} {
		code, e := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?"+q, s.ops.Token)
		assert.Equal(t, http.StatusBadRequest, code, q)
		assert.Contains(t, string(e["details"]), `"field":"after"`, q)
	}
	// the state goes with after alone; at_least is a ledger position, and
	// one past the head is no error
	for q, field := range map[string]string{"state=" + newer.State: "state", "before_step=2&state=x": "state", "at_least=x": "at_least", "at_least=-1": "at_least", "after=0&at_least=1.5": "at_least"} {
		code, e := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?"+q, s.ops.Token)
		assert.Equal(t, http.StatusBadRequest, code, q)
		assert.Contains(t, string(e["code"]), "req.invalid.params", q)
		assert.Contains(t, string(e["details"]), `"field":"`+field+`"`, q)
	}
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?at_least="+strconv.FormatInt(newer.After+1000, 10), s.ops.Token)
	assert.Equal(t, http.StatusOK, code, "a position past the head is served the book in hand")
	// the page around a step (S16)
	code, a := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?limit=2&around_step=2", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var around []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(a["rows"], &around))
	assert.Contains(t, []int64{around[0].SessionStep, around[len(around)-1].SessionStep}, int64(2))
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?around_step="+strconv.FormatInt(steps.Count+1, 10), s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code, "a step past the session's")
	for _, q := range []string{"around_step=x", "around_step=-1", "around_step=1&before_step=2", "around_step=1&after=2"} {
		code, e := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger?"+q, s.ops.Token)
		assert.Equal(t, http.StatusBadRequest, code, q)
		assert.Contains(t, string(e["details"]), `"field":"around_step"`, q)
	}
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code, "the journal is a ledger reader's")
}

// S25: view/ledger and view/activity say which path served the read, on
// every page and the forward read, as {by, cause?}: the fold's here.
func TestTheSessionViewsSayWhatServedThemThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.say(t, s.desk, "again", s.ops)
	s.n.WaitAtRest(s.sid)
	base := "/v1/apps/" + s.app + "/sessions/" + s.sid + "/view/"
	code, v := getView(t, s.n, base+"ledger", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var newer usecase.LedgerNewer
	require.NoError(t, json.Unmarshal(v["newer"], &newer))
	code, act := getView(t, s.n, base+"activity", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var actNewer usecase.LedgerNewer
	require.NoError(t, json.Unmarshal(act["newer"], &actNewer))
	for _, q := range []string{"ledger", "ledger?limit=2&before_step=3", "ledger?limit=2&around_step=2",
		"ledger?after=" + strconv.FormatInt(newer.After, 10) + "&state=" + newer.State, "ledger?after=0",
		"activity", "activity?after=" + strconv.FormatInt(actNewer.After, 10) + "&state=" + actNewer.State, "activity?after=0"} {
		code, got := getView(t, s.n, base+q, s.ops.Token)
		require.Equal(t, http.StatusOK, code, q)
		assert.JSONEq(t, `{"by":"fold"}`, string(got["served"]), q)
	}
}

// view/chat through a whole node: the board's roots, the conversation at
// the desk with what was said and the desk's replies, a ledger reader's.
func TestTheSessionChatViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)

	code, v := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/chat", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var roots []usecase.ChatRoot
	require.NoError(t, json.Unmarshal(v["roots"], &roots))
	require.NotEmpty(t, roots)
	assert.Equal(t, "desk", roots[0].Name)
	var convs []usecase.ChatConversation
	require.NoError(t, json.Unmarshal(v["conversations"], &convs))
	require.NotEmpty(t, convs)
	var whats []string
	for _, it := range convs[0].Items {
		whats = append(whats, it.What)
	}
	assert.Contains(t, whats, "said")
	assert.Contains(t, whats, "joined")
	var parts []usecase.SessionParticipant
	require.NoError(t, json.Unmarshal(v["participants"], &parts))
	assert.Len(t, parts, 3, "the opener and the two who joined")
	assert.JSONEq(t, `{"on":false}`, string(v["dev"]))

	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/chat", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// view/diagnostics through a whole node: this node's turns as traces with
// their session steps, the log lines, and a turn's spans.
func TestTheSessionDiagnosticsViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)

	code, v := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/diagnostics", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var turns []usecase.DiagTurn
	require.NoError(t, json.Unmarshal(v["turns"], &turns))
	require.NotEmpty(t, turns, "this node ran the turns")
	withSteps := false
	for _, tr := range turns {
		if len(tr.SessionSteps) > 0 {
			withSteps = true
		}
	}
	assert.True(t, withSteps, "a turn names the session steps it committed")
	var counts usecase.DiagCounts
	require.NoError(t, json.Unmarshal(v["counts"], &counts))
	assert.Equal(t, len(turns), counts.Turns)
	assert.Contains(t, v, "logs")
	assert.Contains(t, v, "deliveries")

	code, tr := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/diagnostics/turns/"+turns[0].TraceID, s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var spans []usecase.DiagSpan
	require.NoError(t, json.Unmarshal(tr["spans"], &spans))
	assert.NotEmpty(t, spans)
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/diagnostics/turns/0123", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/diagnostics", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// The actor's page through a whole node: the desk whole for an operator,
// by its display name; a participant reads it without the journal's parts.
func TestTheSessionActorViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)

	code, v := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/topology/actors/desk", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var actor usecase.SessionActor
	require.NoError(t, json.Unmarshal(v["actor"], &actor))
	assert.Equal(t, s.desk, actor.ID)
	var led usecase.ActorLedger
	require.NoError(t, json.Unmarshal(v["ledger"], &led))
	assert.Positive(t, led.Steps)
	assert.NotEmpty(t, led.Recent)
	assert.Contains(t, v, "state")
	assert.Contains(t, v, "claim")

	code, mine := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/topology/actors/desk", s.ana.Token)
	require.Equal(t, http.StatusOK, code, "a session reader's")
	assert.NotContains(t, mine, "ledger")
	assert.NotContains(t, mine, "state")
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/topology/actors/nobody", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
}

// A session's view/quality through a whole node: the module's reading
// (no grades yet) beside the head; a participant is refused.
func TestTheSessionQualityViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	code, v := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/quality", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var q struct {
		Grades []any    `json:"grades"`
		Evals  []string `json:"evals"`
	}
	require.NoError(t, json.Unmarshal(v["quality"], &q))
	assert.Empty(t, q.Grades)
	assert.Contains(t, v, "head")
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/quality", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}
