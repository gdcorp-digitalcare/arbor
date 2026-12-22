package arbor

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// openRedis asks the server it dialled whether it is a cluster (INFO
// cluster). A server that answers with an error reply (miniredis does: the
// section is not supported; an ACL user denied INFO would too) is refused at
// boot, and the refusal says so with the server's own reply; a server that
// cannot be reached is refused as it was, a ping that failed.
func TestOpenRedis_AServerThatRefusesInfoClusterIsNamed(t *testing.T) {
	mr := miniredis.RunT(t)
	_, _, err := openRedis(context.Background(), mr.Addr())
	require.Error(t, err)
	t.Logf("refusal: %v", err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "class stays unavailable: %v", err)
	assert.Contains(t, err.Error(), "refused INFO cluster")
	assert.Contains(t, err.Error(), "not supported", "carries the server's reply")
}

func TestOpenRedis_AServerThatCannotBeReachedIsAFailedPing(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()
	mr.Close()
	_, _, err := openRedis(context.Background(), addr)
	require.Error(t, err)
	t.Logf("unreachable: %v", err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.Contains(t, err.Error(), "redis ping")
	assert.NotContains(t, err.Error(), "refused INFO cluster")
}
