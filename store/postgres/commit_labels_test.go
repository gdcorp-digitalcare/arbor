//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// A commit with no labels writes the session's row once, for its meter, not
// a second time for labels it does not have (K-60 item 6): commit_step's
// labels update runs only for a commit that carries a label. A trigger the
// test installs counts the row updates of session each commit makes.
func TestACommitWithNoLabelsWritesTheSessionRowOnce(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	c := plantest.NewChat("lbl", false)
	require.NoError(t, plantest.OpenChat(ctx, s, c))
	_, err = pool.Exec(ctx, `
		CREATE TABLE session_updates (session_id text, labels jsonb);
		CREATE FUNCTION count_session_update() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN INSERT INTO session_updates VALUES (NEW.id, NEW.labels); RETURN NEW; END $$;
		CREATE TRIGGER count_session_update AFTER UPDATE ON session FOR EACH ROW EXECUTE FUNCTION count_session_update();`)
	require.NoError(t, err)
	updates := func() int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM session_updates`).Scan(&n))
		_, err := pool.Exec(ctx, `TRUNCATE session_updates`)
		require.NoError(t, err)
		return n
	}
	commit := func(labels map[string]string) {
		at := plantest.SeedTime()
		cl, ok, err := s.ClaimAgent(ctx, c.Root, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: c.Root, Epoch: cl.Agent.Epoch, Step: 1, Node: "n",
			Out: domain.Step{Recorded: []byte(`[]`), State: []byte(`{"n":1}`), Labels: labels, Done: true}}, at))
	}

	commit(nil)
	assert.Equal(t, 1, updates(), "a commit with no labels: the meter's update alone")
	commit(map[string]string{})
	assert.Equal(t, 1, updates(), "an empty map is no labels")
	commit(map[string]string{"topic": "billing"})
	assert.Equal(t, 2, updates(), "a commit with a label: the meter's update and the labels'")
	ses, err := s.GetSession(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, "billing", ses.Labels["topic"])

}
