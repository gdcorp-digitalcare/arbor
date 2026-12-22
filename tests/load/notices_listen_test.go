//go:build load

package load_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
)

// The harness's listener counts every notification of the channel, exactly,
// and by the node hint the payload carries.
func TestTheListenerCountsEveryNotification(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, cancel := context.WithTimeout(context.Background(), settleGuard)
	defer cancel()
	ln, err := listenWork(ctx, pool.Config().ConnConfig, workChannel)
	require.NoError(t, err)
	defer ln.stop()

	const total = 600 // more than the store's 256-slot channel holds
	for i := 0; i < total; i++ {
		hint := []string{"node-one", "node-two", ""}[i%3]
		payload := fmt.Sprintf(`{"agent_id":"a%d","session_id":"s","node_hint":%q,"seq":%d}`, i, hint, i)
		_, err := pool.Exec(ctx, `SELECT pg_notify($1, $2)`, workChannel, payload)
		require.NoError(t, err)
	}
	var sent int64
	var hints map[string]int64
	for ctx.Err() == nil {
		sent, hints = ln.sent()
		if sent == total {
			break
		}
	}
	require.EqualValues(t, total, sent)
	assert.EqualValues(t, 200, hints["node-one"])
	assert.EqualValues(t, 200, hints["node-two"])
	assert.EqualValues(t, 200, hints[""])
}
