package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
)

// --redis-readers is the readers' pool of the node's Redis client: a root
// flag with an ARBOR_REDIS_READERS default, 0 (the node's default) when
// neither is given, and its help says why the default is what it is.
func TestRedisReadersFlag(t *testing.T) {
	t.Setenv("ARBOR_REDIS_READERS", "")
	f := newRoot().PersistentFlags().Lookup("redis-readers")
	require.NotNil(t, f)
	assert.Equal(t, "0", f.Value.String())
	assert.Contains(t, f.Usage, "maxclients", "the help reads the pool against the server's client limit")
	assert.Contains(t, f.Usage, "never a command")

	t.Setenv("ARBOR_REDIS_READERS", "33")
	f = newRoot().PersistentFlags().Lookup("redis-readers")
	assert.Equal(t, "33", f.Value.String(), "the environment's default")

	root := newRoot()
	require.NoError(t, root.PersistentFlags().Parse([]string{"--redis-readers", "7"}))
	assert.Equal(t, "7", root.PersistentFlags().Lookup("redis-readers").Value.String())
	assert.Equal(t, 256, arbor.DefaultRedisReaders)
}
