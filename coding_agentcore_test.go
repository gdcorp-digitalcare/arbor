package arbor

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

const (
	acTestSmall = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/small-AbCdEf"
	acTestLarge = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/large-GhIjKl"
)

func TestTheAgentCoreFlagsDescribeARuntimePerSize(t *testing.T) {
	cfg := Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreScope: "team", CodingAgentCoreMaxLifetime: time.Hour, CodingAgentCoreIdleTimeout: 90 * time.Minute,
		CodingAgentCoreRuntimes: []string{
			"name=small,arn=" + acTestSmall + ",cpus=2,memory_mib=8192",
			"name=large,arn=" + acTestLarge + ",cpus=8,memory_mib=32768",
		}}
	got, err := agentCoreSettings(cfg)
	require.NoError(t, err)
	assert.Equal(t, "team", got.Scope)
	assert.Equal(t, time.Hour, got.MaxLifetime)
	assert.Equal(t, 90*time.Minute, got.IdleEndsBy)
	require.Len(t, got.Runtimes, 2)
	assert.Equal(t, "small", got.Runtimes[0].Name)
	assert.Equal(t, acTestSmall, got.Runtimes[0].ARN)
	assert.Equal(t, 2.0, got.Runtimes[0].CPUs)
	assert.EqualValues(t, int64(8192)<<20, got.Runtimes[0].MemoryBytes)
	assert.EqualValues(t, int64(32768)<<20, got.Runtimes[1].MemoryBytes)
}

// An incomplete configuration is refused at the boot, saying which flag and what it needs, and never
// reaches AWS.
func TestAnIncompleteAgentCoreConfigurationIsRefusedReadably(t *testing.T) {
	ok := "name=small,arn=" + acTestSmall + ",cpus=2,memory_mib=8192"
	cases := map[string]struct {
		cfg  Config
		want string
	}{
		"a scope and no runtime":         {Config{CodingAgentCoreScope: "x", CodingAgentCoreRegion: "us-east-1"}, "--coding-agentcore-runtime"},
		"a runtime and no region":        {Config{CodingAgentCoreRuntimes: []string{ok}}, "--coding-agentcore-region"},
		"a region that is not the ARN's": {Config{CodingAgentCoreRegion: "eu-west-1", CodingAgentCoreRuntimes: []string{ok}}, "region us-east-1"},
		"no arn":                         {Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{"name=small,cpus=2,memory_mib=8192"}}, "first four"},
		"no memory":                      {Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{"name=small,arn=" + acTestSmall + ",cpus=2"}}, "first four"},
		"a repeated key":                 {Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{ok + ",cpus=3"}}, "first four"},
		"an unknown key":                 {Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{ok + ",disk=1"}}, "first four"},
		"cpus that are not a number":     {Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{"name=small,arn=" + acTestSmall + ",cpus=many,memory_mib=1"}}, "first four"},
		"a negative lifetime":            {Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{ok}, CodingAgentCoreMaxLifetime: -time.Hour}, "positive"},
	}
	for name, c := range cases {
		_, err := agentCoreSettings(c.cfg)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
		assert.Contains(t, domain.As(err).Reason, c.want, name)
	}
}

func TestNoAgentCoreFlagMeansNoAgentCoreBackend(t *testing.T) {
	assert.False(t, agentCoreSet(Config{}))
	for _, c := range []Config{{CodingAgentCoreRegion: "r"}, {CodingAgentCoreRuntimes: []string{"x"}}, {CodingAgentCoreScope: "s"}, {CodingAgentCoreMaxLifetime: 1}, {CodingAgentCoreIdleTimeout: 1}} {
		assert.True(t, agentCoreSet(c), "%+v", c)
	}
	// the message names no secret and no account: an ARN is the operator's own and is said as given
	_, err := agentCoreSettings(Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{"name=x,arn=" + acTestSmall}})
	require.Error(t, err)
	assert.False(t, strings.Contains(domain.As(err).Reason, "AKIA"))
}

// The epoch is a number from 1 and defaults to 1; a bad one is refused readably.
func TestARuntimesEpochIsFromOneAndDefaultsToOne(t *testing.T) {
	base := "name=small,arn=" + acTestSmall + ",cpus=2,memory_mib=8192"
	one, err := agentCoreSettings(Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{base}})
	require.NoError(t, err)
	assert.Equal(t, 1, one.Runtimes[0].Epoch)
	three, err := agentCoreSettings(Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{base + ",epoch=3"}})
	require.NoError(t, err)
	assert.Equal(t, 3, three.Runtimes[0].Epoch)
	for _, bad := range []string{",epoch=0", ",epoch=-1", ",epoch=x", ",epoch=1,epoch=2"} {
		_, err := agentCoreSettings(Config{CodingAgentCoreRegion: "us-east-1", CodingAgentCoreRuntimes: []string{base + bad}})
		require.Error(t, err, bad)
		assert.True(t, domain.HasCode(err, "req.invalid"), bad)
	}
}
