//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The candidates of the pump's page (store/plantest/backlogcand.go;
// measured on copies, nothing built) against the store as built. They
// change what a commit writes, so they run only with
// ARBOR_PLAN_SURVEY=full: a change to a procedure they edit fails them,
// which is right for a measure and wrong for every push.
func candidateSurvey(t *testing.T) {
	t.Helper()
	if os.Getenv("ARBOR_PLAN_SURVEY") != "full" {
		t.Skip("a candidate of the pump's page, measured on a copy: ARBOR_PLAN_SURVEY=full")
	}
}

// TestBacklogReadComputesPrevOncePerPage on each candidate: the same
// database (120 other sessions of 30 delivered replies, then mine's 30 and
// a burst of 120 rows and 24 whispers not yet delivered), the same read and
// the same assertions, with the candidate made before the seed.
func TestTheCandidatesComputePrevOncePerPage(t *testing.T) {
	candidateSurvey(t)
	for _, c := range []plantest.Candidate{{Backlog: true, DropPartials: true}, {Backlog: true}} {
		t.Run(c.String(), func(t *testing.T) {
			ctx := context.Background()
			pool := newPlanPool(t)
			plantest.InstallCandidate(t, pool, c)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			for i := range 120 {
				chattySession(t, s, fmt.Sprintf("other-%d", i), 30, 0)
			}
			rows := chattySession(t, s, "mine", 30, 120)
			_, err = pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			analyzedByTheTest(t, pool)

			got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "mine", Limit: 500})
			require.NoError(t, err)
			require.Len(t, got, rows)
			for i := 1; i < len(got); i++ {
				require.Equal(t, got[i-1].Pos, got[i].Prev, "each row's prev is the one before it")
			}
			require.NotZero(t, got[0].Prev, "the burst's first names the last reply delivered before it")

			calls := plantest.FunctionCalls(t, pool, func(tx pgx.Tx) {
				_, err := tx.Exec(ctx, `SELECT * FROM stream_backlog('mine', '', 0, false, NULL, 500)`)
				require.NoError(t, err)
			})
			assert.Equal(t, int64(1), calls["_stream_prev"], "one search for the row before the page, not one a row")
			assert.LessOrEqual(t, calls["_stream_binding_of"], int64(64), "the binding test on the search's few rows")
			b, r := plantest.CheckCandidateInvariants(t, pool, c)
			t.Logf("%s: invariants over %d backlog rows and %d outbox rows", c, b, r)
		})
	}
}

// seedCandidate, when set, is the candidate the comparison databases
// (comparisonDB, chunkDB) are seeded on, made before their first row
// (seedOn), so the statements' comparisons run on a copy as the store
// runs them; nil, the store as built. Set only by
// TestTheCandidatesStatementsReturnWhatTheGeneralOneDoes, which runs the
// comparison tests one after another (no test of the package runs in
// parallel).
var seedCandidate *plantest.Candidate

func seedOn(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if seedCandidate != nil {
		c := *seedCandidate
		plantest.InstallCandidate(t, pool, c)
		t.Cleanup(func() {
			b, r := plantest.CheckCandidateInvariants(t, pool, c)
			t.Logf("seeded on %s: its invariants over %d backlog rows and %d outbox rows", c, b, r)
		})
	}
}

// The comparison tests of stream_backlog's statements (each held to the
// general one, every column, prev included, with streams, an age bound,
// an after and limits that cut pages) on the candidates, their databases
// seeded through the candidate's commits and marks, and the candidate's
// invariants on them after.
func TestTheCandidatesStatementsReturnWhatTheGeneralOneDoes(t *testing.T) {
	candidateSurvey(t)
	for _, c := range []plantest.Candidate{{Backlog: true, DropPartials: true}} {
		t.Run(c.String(), func(t *testing.T) {
			seedCandidate = &c
			defer func() { seedCandidate = nil }()
			t.Run("pump", TestThePumpsStatementReturnsWhatTheGeneralOneDoes)
			t.Run("heal", TestTheHealsStatementReturnsWhatTheGeneralOneDoes)
			t.Run("sweeper", TestTheSweepersStatementReturnsWhatTheGeneralOneDoes)
			t.Run("sweeper across chunks", TestTheSweepersStatementReturnsWhatTheGeneralOneDoesAcrossChunks)
		})
	}
}
