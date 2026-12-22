package quality_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/module/quality/match"
)

// liveSession is a closed session of shop on revision 3, through the web
// ingress: support (r) hands two customer messages to triage (c), whose
// first turn refunds the order and whose second only says sorry.
//
//	1 message user_msg → r   2 processed  3 step r#1  4 message task → c
//	5 processed  6 step c#1 call refund  7 (end)
//	8 step c#2 result, reply "refunded", final  9 outbox say
//	10 message user_msg → r  11 processed  12 step r#2  13 message task → c
//	14 processed  15 step c#3 reply "sorry", final  16 outbox say
func liveSession(id string) quality.Reading {
	at := func(pos int64) time.Time { return T0.Add(time.Duration(pos) * time.Minute) }
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	var entries []domain.LedgerEntry
	add := func(e domain.LedgerEntry, end bool) {
		e.At, e.ForkPoint = at(e.Pos), end
		entries = append(entries, e)
	}
	step := func(pos int64, agent string, n int, items string, final bool, cost int64, processed ...int64) domain.LedgerEntry {
		return domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, FromAgent: agent, Step: &domain.TurnStep{AgentID: agent, Epoch: 1, Step: n, Pos: pos,
			Entries: raw(items), Processed: processed, Final: final, Meter: domain.Meter{domain.CounterCostMicros: cost}, CommittedAt: at(pos)}}
	}
	add(domain.LedgerEntry{Pos: 1, Entry: "message", Kind: "user_msg", ToAgent: "r", Seq: 1, Payload: raw(`{"text":"refund A1"}`)}, true)
	add(domain.LedgerEntry{Pos: 2, Entry: "processed", Kind: "user_msg", ToAgent: "r", Seq: 1}, false)
	add(step(3, "r", 1, `[]`, true, 1, 1), false)
	add(domain.LedgerEntry{Pos: 4, Entry: "message", Kind: "task", FromAgent: "r", ToAgent: "c", Seq: 4, Payload: raw(`{"order":"A1"}`)}, true)
	add(domain.LedgerEntry{Pos: 5, Entry: "processed", Kind: "task", ToAgent: "c", Seq: 4}, false)
	add(step(6, "c", 1, `[{"type":"function_call","callId":"k1","name":"refund","arguments":"{\"order\":\"A1\"}"}]`, false, 30, 4), false)
	add(domain.LedgerEntry{Pos: 7, Entry: domain.EntryEvent, Kind: "status", FromAgent: "c", Payload: raw(`{}`)}, true)
	add(step(8, "c", 2, `[{"type":"function_call_result","callId":"k1","name":"refund","output":"ok"},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"refunded"}]}]`, true, 20), false)
	add(domain.LedgerEntry{Pos: 9, Entry: "outbox", Kind: "say", FromAgent: "c", Payload: raw(`{"text":"refunded"}`)}, true)
	add(domain.LedgerEntry{Pos: 10, Entry: "message", Kind: "user_msg", ToAgent: "r", Seq: 10, Payload: raw(`{"text":"and B2?"}`)}, true)
	add(domain.LedgerEntry{Pos: 11, Entry: "processed", Kind: "user_msg", ToAgent: "r", Seq: 10}, false)
	add(step(12, "r", 2, `[]`, true, 1, 10), false)
	add(domain.LedgerEntry{Pos: 13, Entry: "message", Kind: "task", FromAgent: "r", ToAgent: "c", Seq: 13, Payload: raw(`{"order":"B2"}`)}, true)
	add(domain.LedgerEntry{Pos: 14, Entry: "processed", Kind: "task", ToAgent: "c", Seq: 13}, false)
	add(step(15, "c", 3, `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"sorry"}]}]`, true, 10, 13), false)
	add(domain.LedgerEntry{Pos: 16, Entry: "outbox", Kind: "say", FromAgent: "c", Payload: raw(`{"text":"sorry"}`)}, true)
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "shop", Release: "1.0.0", Revision: 3}, Status: domain.SessionClosed,
		EntryAgent: "r", Labels: map[string]string{domain.LabelIngress: "web"}, CreatedAt: T0}
	agents := []domain.Agent{
		{ID: "r", SessionID: id, DefinitionURN: "shop:front:1", State: raw(`{}`)},
		{ID: "c", SessionID: id, ParentID: "r", DefinitionURN: "shop:triage:1", State: raw(`{}`)},
	}
	return quality.Reading{Snapshot: domain.SessionSnapshot{Session: ses, Agents: agents, Entries: entries, Head: 16}, AtRest: true}
}

// putEval writes app shop's eval of name as raw (an EvalBody's JSON).
func putEval(t *testing.T, f *runFixture, name, raw string) quality.Eval {
	t.Helper()
	var b quality.EvalBody
	require.NoError(t, json.Unmarshal([]byte(raw), &b))
	e, err := f.m.PutEval(context.Background(), "shop", "ops", name, b)
	require.NoError(t, err)
	return e
}

func statuses(vs []check.Verdict) []check.Status {
	var out []check.Status
	for _, v := range vs {
		out = append(out, v.Status)
	}
	return out
}

// Grading a ledger (docs/2026-11-08-design-eval-v2.md §4, §6): the eval's matcher
// finds the moments, each is checked against its window, and with no
// judge the default rule folds them: a failed check is 0, else 1. The
// grades carry the eval's version, the slice, the verdicts, when the
// moment ended, and the session's ingress and revision; they are written,
// and a regrade replaces them.
func TestGradingALedgerChecksEachMoment(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.ledgers["s1"] = liveSession("s1")
	f := newRunFixture(t, h, nil)
	e := putEval(t, f, "refunds", `{"matcher":{"when":{"actor_ran":{"definition":"triage"}}},"checks":[{"slot":"recorded","call":"refund"}]}`)

	gs, err := f.m.GradeSession(ctx, "shop", "refunds", "s1")
	require.NoError(t, err)
	require.Len(t, gs, 2, "triage ran twice")
	first, second := gs[0], gs[1]
	assert.Equal(t, match.Slice{From: 5, To: 9, Fork: 4, Actors: []string{"c"}}, first.Slice)
	assert.Equal(t, match.Slice{From: 14, To: 16, Fork: 13, Actors: []string{"c"}}, second.Slice)
	assert.Equal(t, []check.Status{check.Pass}, statuses(first.Checks))
	assert.Equal(t, []check.Status{check.Fail}, statuses(second.Checks), "the second turn refunded nothing")
	require.NotNil(t, first.Value)
	require.NotNil(t, second.Value)
	assert.Equal(t, 1.0, *first.Value, "no judge: 1")
	assert.Equal(t, 0.0, *second.Value, "a failed check: 0")
	for _, g := range gs {
		assert.Equal(t, "shop", g.App)
		assert.Equal(t, "refunds", g.Eval)
		assert.Equal(t, e.Version, g.Version)
		assert.Equal(t, "s1", g.Session)
		assert.Equal(t, "web", g.Ingress)
		assert.Equal(t, 3, g.Revision)
		assert.Empty(t, g.Arm, "a live session has no arm")
		assert.Nil(t, g.Judge)
		assert.Zero(t, g.CostMicros, "checks cost nothing")
	}
	assert.Equal(t, T0.Add(9*time.Minute), first.MatchedAt, "when the moment's last row was written")

	listed, err := f.m.ListGrades(ctx, "shop", "refunds", quality.GradeFilter{})
	require.NoError(t, err)
	assert.Len(t, listed, 2, "written")
	_, err = f.m.GradeSession(ctx, "shop", "refunds", "s1")
	require.NoError(t, err)
	listed, err = f.m.ListGrades(ctx, "shop", "refunds", quality.GradeFilter{})
	require.NoError(t, err)
	assert.Len(t, listed, 2, "a regrade replaces them")

	// once: the first moment only
	putEval(t, f, "first-refund", `{"matcher":{"when":{"actor_ran":{"definition":"triage"}},"once":true}}`)
	gs, err = f.m.GradeSession(ctx, "shop", "first-refund", "s1")
	require.NoError(t, err)
	require.Len(t, gs, 1)
	assert.Equal(t, int64(5), gs[0].Slice.From)

	// a replay's arm is the run's arm
	rd := liveSession("t1")
	rd.Snapshot.Session.Kind, rd.Snapshot.Session.Labels = domain.SessionReplay, map[string]string{"quality.arm": "v-brief"}
	h.ledgers["t1"] = rd
	gs, err = f.m.GradeSession(ctx, "shop", "refunds", "t1")
	require.NoError(t, err)
	assert.Equal(t, "v-brief", gs[0].Arm)

	// another app's session is not found; so is an eval the app lacks
	other := liveSession("s9")
	other.Snapshot.Session.App = "desk"
	h.ledgers["s9"] = other
	_, err = f.m.GradeSession(ctx, "shop", "refunds", "s9")
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	_, err = f.m.GradeSession(ctx, "shop", "nope", "s1")
	assert.True(t, domain.HasCode(err, quality.CodeEvalNotFound), "%v", err)
}

// A judge grades each moment whose checks passed (checks gate): a session
// of the judge's app opened at its root and fed one message, the rubric
// and the context with the window marked; its answer is the named scores
// of its one score call, the eval's named one the grade, the others its
// measures; what it cost is the grade's. A moment whose check failed is 0
// and asks no judge. The judge's session is let go once read.
func TestAJudgeGradesEachMomentWithNamedScores(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.ledgers["s1"] = liveSession("s1")
	h.judge = func(root, text string) string {
		if strings.Contains(text, "refunded") {
			return `{"scores":{"asked":0.8,"tone":0.4},"reason":"asked, then refunded"}`
		}
		return `{"scores":{"asked":0.2},"reason":"no"}`
	}
	f := newRunFixture(t, h, nil)
	putEval(t, f, "asks-first", `{"matcher":{"when":{"actor_ran":{"definition":"triage"}}},"checks":[{"slot":"recorded","call":"refund"}],
		"judge":{"rubric":"Asks before it refunds.","score":"asked"}}`)

	gs, err := f.m.GradeSession(ctx, "shop", "asks-first", "s1")
	require.NoError(t, err)
	require.Len(t, gs, 2)
	g := gs[0]
	require.NotNil(t, g.Value)
	assert.Equal(t, 0.8, *g.Value, "the named grade score")
	assert.Equal(t, map[string]float64{"tone": 0.4}, g.Measures, "the other scores are measures")
	require.NotNil(t, g.Judge)
	assert.Equal(t, quality.Grader, g.Judge.Agent)
	assert.Equal(t, quality.QualityApp, g.Judge.App)
	assert.Equal(t, map[string]float64{"asked": 0.8, "tone": 0.4}, g.Judge.Scores)
	assert.Equal(t, "asked, then refunded", g.Judge.Reason)
	assert.Equal(t, int64(30), g.Judge.CostMicros, "the judge's session's cost")
	assert.Equal(t, int64(30), g.CostMicros)
	assert.Empty(t, g.Judge.Session, "let go once read")

	skipped := gs[1]
	require.NotNil(t, skipped.Value)
	assert.Equal(t, 0.0, *skipped.Value, "a failed check gates")
	require.NotNil(t, skipped.Judge)
	assert.True(t, skipped.Judge.Skipped, "the judge was not asked")
	assert.Zero(t, skipped.CostMicros)

	msgs := h.judgedMessages()
	require.Len(t, msgs, 1, "one judge call for the one moment its checks passed")
	for _, m := range msgs {
		assert.Equal(t, quality.Grader, m.root)
		assert.Contains(t, m.text, "Asks before it refunds.", "the rubric")
		assert.Contains(t, m.text, `"asked"`, "the score it must name")
		assert.Contains(t, m.text, match.WindowBegins, "the window marked")
		assert.Contains(t, m.text, "refund A1", "the context before the window: the customer's message")
	}
	assert.NotEmpty(t, h.purged, "the judge's session was purged")
}

// A judge that answers no score of the eval's name, or a score outside 0
// to 1, takes no grade: the grade is written with no value and says why,
// and an aggregate counts it apart.
func TestAJudgeThatCannotAnswerTakesNoGrade(t *testing.T) {
	ctx := context.Background()
	for name, answer := range map[string]string{
		"another name":  `{"scores":{"tone":0.5},"reason":"r"}`,
		"out of range":  `{"scores":{"asked":4},"reason":"r"}`,
		"no score call": ``,
	} {
		h := newFakeHost()
		h.ledgers["s1"] = liveSession("s1")
		h.judge = func(string, string) string { return answer }
		f := newRunFixture(t, h, nil)
		putEval(t, f, "asks-first", `{"matcher":{"when":{"actor_ran":{"definition":"triage"}},"once":true},"judge":{"rubric":"Asks first.","score":"asked"}}`)
		gs, err := f.m.GradeSession(ctx, "shop", "asks-first", "s1")
		require.NoError(t, err, name)
		require.Len(t, gs, 1, name)
		assert.Nil(t, gs[0].Value, name)
		assert.NotEmpty(t, gs[0].Error, name)
		require.NotNil(t, gs[0].Judge, name)
		assert.NotEmpty(t, gs[0].Judge.Error, name)
		agg := quality.Aggregate(gs, quality.ByRevision, 0)
		assert.Equal(t, 0, agg[0].Count, name)
		assert.Equal(t, 1, agg[0].Ungraded, name)
	}
}
