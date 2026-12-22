package quality_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/match"
)

// evalBody is an eval as written: triage's turns, a refund recorded, the
// shipped grader scoring "asked" and measuring the tone.
func evalBody() quality.EvalBody {
	return quality.EvalBody{Note: "triage asks before it refunds",
		Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"triage"}}}`),
		Checks:  []json.RawMessage{json.RawMessage(`{"slot":"recorded","call":"refund"}`)},
		Judge:   &quality.EvalJudge{Rubric: "asks before it refunds", Score: "asked"}}
}

// An eval is the app's, by name, and versioned (docs/2026-11-08-design-eval-v2.md §3):
// the first put is version 1, an edit a new version, a put of what the
// latest says already writes nothing; the latest is read by default, any
// version by number; a delete takes every version.
func TestAnEvalIsVersioned(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	e, err := f.m.PutEval(ctx, "shop", "ops", "asks-first", evalBody())
	require.NoError(t, err)
	assert.Equal(t, 1, e.Version)
	assert.Equal(t, quality.RuleDefault, e.Rule, "the default rule, the only one")
	assert.Equal(t, match.MustParse(`{"when":{"actor_ran":{"definition":"triage"}}}`), e.Matcher)
	assert.Equal(t, "ops", e.CreatedBy)
	assert.False(t, e.CreatedAt.Before(T0), "the clock's")

	same, err := f.m.PutEval(ctx, "shop", "ops", "asks-first", evalBody())
	require.NoError(t, err)
	assert.Equal(t, 1, same.Version, "nothing changed: no new version")

	edit := evalBody()
	edit.Judge = nil
	e2, err := f.m.PutEval(ctx, "shop", "ops", "asks-first", edit)
	require.NoError(t, err)
	assert.Equal(t, 2, e2.Version, "an edit is a new version")

	latest, err := f.m.GetEval(ctx, "shop", "asks-first", 0)
	require.NoError(t, err)
	assert.Equal(t, 2, latest.Version)
	first, err := f.m.GetEval(ctx, "shop", "asks-first", 1)
	require.NoError(t, err)
	assert.NotNil(t, first.Judge, "a version stays as it was")
	list, err := f.m.ListEvals(ctx, "shop")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, 2, list[0].Version)

	require.NoError(t, f.m.DeleteEval(ctx, "shop", "asks-first"))
	_, err = f.m.GetEval(ctx, "shop", "asks-first", 0)
	assert.True(t, domain.HasCode(err, quality.CodeEvalNotFound), "%v", err)
	again, err := f.m.PutEval(ctx, "shop", "ops", "asks-first", evalBody())
	require.NoError(t, err)
	assert.Equal(t, 1, again.Version, "a new eval of the name starts again")
}

// What an eval says is checked when it is written: its name, its matcher
// (each detail under matcher.), its checks, its judge (shipped, or a root
// of the app; a score name; a rubric's size) and its rule.
func TestAnEvalIsCheckedWhenItIsWritten(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	own := evalBody()
	own.Judge = &quality.EvalJudge{Agent: "grader", Rubric: "asks first"}
	_, err := f.m.PutEval(ctx, "shop", "ops", "own-judge", own)
	require.NoError(t, err, "a root of the app's own")

	for name, c := range map[string]struct {
		name  string
		edit  func(*quality.EvalBody)
		code  string
		field string
	}{
		"a bad name":         {"no spaces", func(*quality.EvalBody) {}, "req.invalid", "name"},
		"no matcher":         {"e", func(b *quality.EvalBody) { b.Matcher = nil }, "req.invalid", "matcher"},
		"a bad matcher":      {"e", func(b *quality.EvalBody) { b.Matcher = json.RawMessage(`{"when":{"tool_called":{}}}`) }, match.CodeInvalid, "matcher.when.tool_called.name"},
		"a bad check":        {"e", func(b *quality.EvalBody) { b.Checks = []json.RawMessage{json.RawMessage(`{"slot":"vibes"}`)} }, "req.invalid.check", "checks[0].slot"},
		"an unknown agent":   {"e", func(b *quality.EvalBody) { b.Judge.Agent = "nobody" }, "req.invalid", "judge.agent"},
		"a bad score name":   {"e", func(b *quality.EvalBody) { b.Judge.Score = "Not A Name" }, "req.invalid", "judge.score"},
		"a rubric too large": {"e", func(b *quality.EvalBody) { b.Judge.Rubric = strings.Repeat("x", quality.MaxRubricBytes+1) }, "req.invalid", "judge.rubric"},
		"no rubric":          {"e", func(b *quality.EvalBody) { b.Judge.Rubric = "" }, "req.invalid", "judge.rubric"},
		"an unknown rule":    {"e", func(b *quality.EvalBody) { b.Rule = "majority" }, "req.invalid", "rule"},
		"a note too large":   {"e", func(b *quality.EvalBody) { b.Note = strings.Repeat("x", quality.MaxRubricBytes+1) }, "req.invalid", "note"},
	} {
		b := evalBody()
		c.edit(&b)
		_, err := f.m.PutEval(ctx, "shop", "ops", c.name, b)
		if assert.True(t, domain.HasCode(err, c.code), "%s: %v", name, err) {
			assert.Contains(t, detailFields(err), c.field, name)
		}
	}
	list, err := f.m.ListEvals(ctx, "shop")
	require.NoError(t, err)
	assert.Len(t, list, 1, "nothing refused was written")
}
