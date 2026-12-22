//go:build measure

package usecase_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type measuredView struct {
	name string
	run  func(ctx context.Context) error
}

// needsStateViews are every view that lists a need, over cs.
func needsStateViews(t *testing.T, e *env, cs *countingStore, held string, answers bool) []measuredView {
	t.Helper()
	apps := func(context.Context) ([]usecase.AppSummary, error) {
		return []usecase.AppSummary{{App: "care", LatestRevision: 1, LatestVersion: "1.0.0"}}, nil
	}
	env := usecase.EnvViews{Apps: apps, Catalog: e.cat, Clock: e.clock, Coord: cs,
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }}
	app := usecase.AppViews{Env: env, Coord: cs}
	sess := usecase.SessionViews{Get: usecase.GetSession{Coord: cs}.Do, ReadLedger: usecase.ReadLedger{Coord: cs}.Do, Clock: e.clock}
	if answers {
		wireNeedAnswers(cs, e, &sess, &env, &app)
	}
	caller := func(ctx context.Context) domain.Caller {
		s, err := cs.CoordinationStore.GetSession(ctx, held)
		require.NoError(t, err)
		return domain.SessionCaller(employee, s)
	}
	return []measuredView{
		{"session view/overview", func(ctx context.Context) error { _, err := sess.Overview(ctx, caller(ctx)); return err }},
		{"session actor view", func(ctx context.Context) error { _, err := sess.Actor(ctx, caller(ctx), "one"); return err }},
		{"app view/sessions (50 rows)", func(ctx context.Context) error {
			_, err := app.Sessions(ctx, "care", usecase.AppSessionsQuery{})
			return err
		}},
		{"app view/overview", func(ctx context.Context) error { _, err := app.Overview(ctx, "care", usecase.DayQuery{}); return err }},
		{"env views/home", func(ctx context.Context) error { _, err := env.Home(ctx, usecase.DayQuery{}); return err }},
		{"env views/apps (one app, items)", func(ctx context.Context) error {
			_, err := env.AppsList(ctx, usecase.EnvAppsQuery{App: "care"})
			return err
		}},
		{"env views/apps (every app)", func(ctx context.Context) error { _, err := env.AppsList(ctx, usecase.EnvAppsQuery{}); return err }},
	}
}

// The store calls each view that lists a need makes, by method, at 10, 100
// and 1,000 sessions with one held call in one session of ten, and in
// every session; without the answers read wired (before) and with it
// (after). Prints the table; asserts nothing about the figures.
func TestMeasureTheNeedsStateReads(t *testing.T) {
	ctx := as(employee)
	var lines []string
	for _, shape := range []struct {
		name  string
		every int
	}{{"1 in 10", 10}, {"every session", 1}} {
		for _, n := range []int{10, 100, 1000} {
			e := newEnv(t)
			cs := &countingStore{CoordinationStore: e.coord, n: map[string]int{}}
			held := seedSessions(t, e, n, shape.every)
			before := needsStateViews(t, e, cs, held[0], false)
			after := needsStateViews(t, e, cs, held[0], true)
			for i := range before {
				var cols [2]map[string]int
				for j, v := range []measuredView{before[i], after[i]} {
					cs.reset()
					require.NoError(t, v.run(ctx), v.name)
					cols[j] = cs.snapshot()
				}
				lines = append(lines, fmt.Sprintf("%-14s %5d  %-34s before: %s | after: %s", shape.name, n, before[i].name, fmtCalls(cols[0]), fmtCalls(cols[1])))
			}
		}
	}
	t.Log("\n" + strings.Join(lines, "\n"))
}

func fmtCalls(m map[string]int) string {
	var ks []string
	total := 0
	for k, v := range m {
		ks = append(ks, fmt.Sprintf("%s=%d", k, v))
		total += v
	}
	sort.Strings(ks)
	return fmt.Sprintf("%d [%s]", total, strings.Join(ks, " "))
}
