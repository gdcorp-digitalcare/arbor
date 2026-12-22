package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

type listPartitionsFn func(context.Context, string) ([]domain.PartitionSummary, error)

func (f listPartitionsFn) Do(ctx context.Context, app string) ([]domain.PartitionSummary, error) {
	return f(ctx, app)
}

// Mode is the app's partition mode as the latest release declares it: one, here.
func (f listPartitionsFn) Mode(context.Context, string) (domain.PartitionMode, error) {
	return domain.PartitionOne, nil
}

// An app's partitions (model.md §2): admin:read lists them with their
// counts and last activity.
func TestListPartitionsRoute(t *testing.T) {
	e := newEnv(t)
	at := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	e.deps.ListPartitions = listPartitionsFn(func(_ context.Context, app string) ([]domain.PartitionSummary, error) {
		require.Equal(t, "rpg", app)
		return []domain.PartitionSummary{{Partition: "ashfall", Sessions: 2, Running: 1, RunningSession: "s9", LastActivity: at, Notes: 3}}, nil
	})
	read := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/rpg/partitions", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"mode":"one","partitions":[{"partition":"ashfall","sessions":2,"running":1,"running_session":"s9","last_activity":"2026-10-03T12:00:00Z","notes":3}]}`, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/rpg/partitions", nil, bearer(e.token(t, "alice", domain.AudienceEmployee)))
	require.Equal(t, http.StatusForbidden, rec.Code, "admin:read is required")
	e.deps.ListPartitions = listPartitionsFn(func(context.Context, string) ([]domain.PartitionSummary, error) { return nil, nil })
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/rpg/partitions", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"mode":"one","partitions":[]}`, rec.Body.String())
}
