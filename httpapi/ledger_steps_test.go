package httpapi_test

import (
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A ledger follow has one cursor, the position of the last `ledger` frame
// it was sent, and sends rows alone: a step is its `step` row's `step`
// field, once (docs/read-write.md W8, §4.4). A step committed after another
// but stamped before it is sent, connected or across a reconnect, and never
// twice.

// stepsEnv is a session of two running roots, s1-a1 and s1-a2, read by
// the real ReadLedger over the memory store.
func stepsEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.deps.ReadLedger = usecase.ReadLedger{Coord: e.coord}
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0", Params: json.RawMessage(`{}`)}, Status: domain.SessionRunning, CreatedAt: t0}
	var agents []domain.Agent
	for _, id := range []string{"s1-a1", "s1-a2"} {
		agents = append(agents, domain.Agent{ID: id, SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
			MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0})
	}
	require.NoError(t, e.coord.CreateSession(ctx, ses, agents, nil, nil))
	return e
}

// stepAt commits one step of agent stamped at, the store's order of
// commits whatever the times: a message for it, its claim, the step, the
// lease released. It returns the step's (agent, epoch) key.
func stepAt(t *testing.T, e *env, agent string, at time.Time) string {
	t.Helper()
	seq, _, err := e.coord.InsertMessage(ctx, domain.Message{ID: agent + "-" + at.Format(time.RFC3339Nano), SessionID: "s1", ToAgent: agent, Kind: domain.KindUserMsg,
		Payload: json.RawMessage(`{"text":"hi"}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	c, ok, err := e.coord.ClaimAgent(ctx, agent, "node-a", time.Minute, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: []int64{seq}, Done: true}}, at))
	require.NoError(t, e.coord.ReleaseLease(ctx, agent, c.Agent.Epoch))
	return stepKey(agent, c.Agent.Epoch)
}

func stepKey(agent string, epoch int64) string { return agent + "/" + strconv.FormatInt(epoch, 10) }

// stepFrame is what a test reads of a step row's `step` field.
type stepFrame struct {
	AgentID string `json:"agent_id"`
	Epoch   int64  `json:"epoch"`
	Pos     int64  `json:"pos"`
}

// stepOfRow reads a frame: when it is a `ledger` frame of a "step" row, the
// step it carries and ok; any other frame is not a step.
func stepOfRow(t *testing.T, f string) (st stepFrame, ok bool) {
	t.Helper()
	lines := strings.Split(f, "\n")
	if lines[0] != "event: ledger" {
		return st, false
	}
	for _, l := range lines[1:] {
		if data, found := strings.CutPrefix(l, "data: "); found {
			var row struct {
				Entry string     `json:"entry"`
				Step  *stepFrame `json:"step"`
			}
			require.NoError(t, json.Unmarshal([]byte(data), &row))
			if row.Entry == domain.EntryStep && row.Step != nil {
				return *row.Step, true
			}
		}
	}
	return st, false
}

// readSteps reads c's frames until the step until's row is sent, and returns
// the steps' keys in the order their rows came, their positions by key, and
// the id of the last `ledger` frame. A `step` frame fails the test: a
// follow sends rows alone.
func readSteps(t *testing.T, c *sseClient, until string) ([]string, map[string]int64, string) {
	t.Helper()
	var keys []string
	pos := map[string]int64{}
	last := ""
	for range 200 {
		f := c.next(t)
		lines := strings.Split(f, "\n")
		require.NotEqual(t, "event: step", lines[0], "a ledger follow sends rows alone")
		if lines[0] != "event: ledger" {
			continue
		}
		for _, l := range lines[1:] {
			if id, ok := strings.CutPrefix(l, "id: "); ok {
				last = id
			}
		}
		if st, ok := stepOfRow(t, f); ok {
			k := stepKey(st.AgentID, st.Epoch)
			keys, pos[k] = append(keys, k), st.Pos
			if k == until {
				return keys, pos, last
			}
		}
	}
	t.Fatalf("no step row for %s", until)
	return nil, nil, ""
}

// The ledger's steps by key, with their positions, in position order.
func ledgerStepKeys(t *testing.T, e *env) ([]string, map[string]int64) {
	t.Helper()
	rows, err := e.coord.LedgerSince(ctx, "s1", 0, 0)
	require.NoError(t, err)
	var keys []string
	pos := map[string]int64{}
	for _, r := range rows {
		if r.Entry == domain.EntryStep && r.Step != nil {
			k := stepKey(r.Step.AgentID, r.Step.Epoch)
			keys, pos[k] = append(keys, k), r.Pos
		}
	}
	return keys, pos
}

func TestALedgerFollowLosesNoStepConnectedOrAcrossAReconnect(t *testing.T) {
	e := stepsEnv(t)
	e.deps.LedgerPoll = 5 * time.Millisecond
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)

	first := stepAt(t, e, "s1-a1", t0.Add(10*time.Second))
	c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms&limit=1", tok)
	require.Equal(t, http.StatusOK, c.resp.StatusCode)
	sent, sentPos, _ := readSteps(t, c, first)
	late := stepAt(t, e, "s1-a2", t0.Add(9*time.Second)) // committed later, stamped earlier
	third := stepAt(t, e, "s1-a1", t0.Add(11*time.Second))
	more, morePos, cursor := readSteps(t, c, third)
	sent = append(sent, more...)
	for k, p := range morePos {
		sentPos[k] = p
	}
	assert.Equal(t, []string{first, late, third}, sent, "every step once, in position order, the late one among them")
	require.NoError(t, c.resp.Body.Close())

	// away: two more, the first stamped before everything sent
	away := stepAt(t, e, "s1-a2", t0.Add(5*time.Second))
	last := stepAt(t, e, "s1-a1", t0.Add(12*time.Second))
	require.NotEmpty(t, cursor)
	again := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms&limit=1&after="+cursor, tok)
	require.Equal(t, http.StatusOK, again.resp.StatusCode)
	resumed, resumedPos, _ := readSteps(t, again, last)
	assert.Equal(t, []string{away, last}, resumed, "from the cursor: what came while away, once, and nothing sent before")
	for k, p := range resumedPos {
		sentPos[k] = p
	}

	want, wantPos := ledgerStepKeys(t, e)
	assert.Equal(t, want, append(sent, resumed...), "the follow and its reconnect: every step of the ledger once")
	assert.Equal(t, wantPos, sentPos, "a step carries its position, the position of its own ledger row")
}

// The ledger read has one cursor: a request that still names after_step is
// refused, naming the field.
func TestALedgerReadRefusesAfterStep(t *testing.T) {
	e := stepsEnv(t)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	for _, path := range []string{
		"/v1/apps/demo/sessions/s1/ledger?after=3&after_step=2026-10-04T12:00:13Z",
		"/v1/apps/demo/sessions/s1/ledger?follow=true&after_step=2026-10-04T12:00:13Z",
		"/v1/apps/demo/sessions/s1/ledger?after_step=",
	} {
		rec := do(t, e.handler(), http.MethodGet, path, nil, bearer(tok))
		require.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", path, rec.Body.String())
		var body struct {
			Code    string          `json:"code"`
			Reason  string          `json:"reason"`
			Details []domain.Detail `json:"details"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, domain.CodeInvalidParams, body.Code)
		require.Len(t, body.Details, 1)
		assert.Equal(t, "after_step", body.Details[0].Field)
		assert.Contains(t, body.Reason, "one cursor")
		assert.Contains(t, body.Reason, "after")
	}
}

// ledgerReaders are the tokens of the callers this edge's tests can mint
// that read the ledger. Every admitted reader is given the same rows and
// steps (usecase's TestEveryLedgerReaderIsSentEveryStepOnce: an operator,
// a service, a participant granted ledger.read and a service acting for
// one, each sent every step with its own row), and the order of frames is
// a function of the read's result alone, so what holds here for these
// holds for those.
func ledgerReaders(t *testing.T, e *env) map[string]string {
	t.Helper()
	return map[string]string{
		"an operator": e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll),
		"a service":   e.token(t, "svc", domain.AudienceService, domain.ScopeSessionsReadAll),
	}
}

// pageOfSteps commits four steps of two actors, one stamped before an
// earlier commit, and returns the ledger's steps and the last one's key.
func pageOfSteps(t *testing.T, e *env) ([]string, map[string]int64, string) {
	t.Helper()
	stepAt(t, e, "s1-a1", t0.Add(10*time.Second))
	stepAt(t, e, "s1-a2", t0.Add(9*time.Second))
	stepAt(t, e, "s1-a1", t0.Add(11*time.Second))
	last := stepAt(t, e, "s1-a2", t0.Add(12*time.Second))
	want, wantPos := ledgerStepKeys(t, e)
	require.Len(t, want, 4)
	return want, wantPos, last
}

// frameOf is a frame's event and its id (0 for none).
func frameOf(t *testing.T, f string) (event string, id int64) {
	t.Helper()
	lines := strings.Split(f, "\n")
	event = strings.TrimPrefix(lines[0], "event: ")
	for _, l := range lines[1:] {
		if raw, ok := strings.CutPrefix(l, "id: "); ok {
			var err error
			id, err = strconv.ParseInt(raw, 10, 64)
			require.NoError(t, err)
		}
	}
	return event, id
}

// A ledger follow sends rows alone: no `step` frame, and each step once,
// as its row's `step` field, at the row's position.
func TestALedgerFollowSendsNoStepFrameAndEachStepOnceAsItsRow(t *testing.T) {
	e := stepsEnv(t)
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	want, wantPos, lastKey := pageOfSteps(t, e)
	for name, tok := range ledgerReaders(t, e) {
		t.Run(name, func(t *testing.T) {
			c := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
			require.Equal(t, http.StatusOK, c.resp.StatusCode)
			defer c.resp.Body.Close()
			var got []string
			gotPos := map[string]int64{}
			rows := 0
			for range 200 {
				f := c.next(t)
				event, id := frameOf(t, f)
				require.NotEqual(t, "step", event, "a ledger follow sends rows alone: %s", f)
				if event != "ledger" {
					continue
				}
				rows++
				if st, ok := stepOfRow(t, f); ok {
					k := stepKey(st.AgentID, st.Epoch)
					got, gotPos[k] = append(got, k), st.Pos
					assert.Equal(t, id, st.Pos, "a step's row is at the step's position")
				}
				if id == wantPos[lastKey] {
					assert.Equal(t, want, got, "every step once, in position order")
					assert.Equal(t, wantPos, gotPos)
					assert.Greater(t, rows, 4, "the page held rows that are not steps too")
					return
				}
			}
			t.Fatal("the last step's row never came")
		})
	}
}

// The property the cursor keeps: a connection cut after any frame of a
// page and resumed from the last `ledger` id it received (none: from the
// start) has received, over the two connections, every step of the ledger
// once, as its row, never missing and never repeated.
func TestALedgerFollowCutAfterAnyFrameAndResumedHoldsEveryStepOnce(t *testing.T) {
	e := stepsEnv(t)
	srv := httptest.NewServer(e.handler())
	t.Cleanup(srv.Close)
	want, wantPos, lastKey := pageOfSteps(t, e)
	end := wantPos[lastKey]
	var all []int64
	for _, k := range want {
		all = append(all, wantPos[k])
	}
	for name, tok := range ledgerReaders(t, e) {
		t.Run(name, func(t *testing.T) {
			// the whole page's frames, to know how many there are
			whole := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
			frames := 0
			for range 200 {
				frames++
				if event, id := frameOf(t, whole.next(t)); event == "ledger" && id == end {
					break
				}
			}
			require.NoError(t, whole.resp.Body.Close())
			require.Greater(t, frames, 6)

			for cut := 0; cut <= frames; cut++ {
				got := map[int64]int{}
				var cursor int64
				first := openSSE(t, srv, "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms", tok)
				for range cut {
					f := first.next(t)
					if event, id := frameOf(t, f); event == "ledger" {
						cursor = id
						if st, ok := stepOfRow(t, f); ok {
							got[st.Pos]++
						}
					}
				}
				require.NoError(t, first.resp.Body.Close())
				if cursor < end {
					path := "/v1/apps/demo/sessions/s1/ledger?follow=true&poll=50ms"
					if cursor > 0 {
						path += "&after=" + strconv.FormatInt(cursor, 10)
					}
					again := openSSE(t, srv, path, tok)
					for range 200 {
						f := again.next(t)
						event, id := frameOf(t, f)
						require.NotEqual(t, "step", event, "a ledger follow sends rows alone")
						if event == "ledger" {
							require.Greater(t, id, cursor, "a resume sends rows past the cursor alone")
							if st, ok := stepOfRow(t, f); ok {
								got[st.Pos]++
							}
							if id == end {
								break
							}
						}
					}
					require.NoError(t, again.resp.Body.Close())
				}
				for _, p := range all {
					assert.Equal(t, 1, got[p], "cut after frame %d, resumed after %d: the step at %d once", cut, cursor, p)
				}
				assert.Len(t, got, len(all), "cut after frame %d: no step that is not the ledger's", cut)
			}
		})
	}
}
