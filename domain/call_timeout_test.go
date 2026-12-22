package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// model.strategy.call_timeout bounds one model call as a whole and
// model.strategy.idle_timeout an attempt that streams: keys of the
// configuration with the strategy's policy, resolved per actor.
func TestTheStrategyTimeoutsAreKeysOfTheConfiguration(t *testing.T) {
	env, actor := domain.LevelEnv, domain.LevelActor
	for _, name := range []string{"call_timeout", "idle_timeout"} {
		for _, key := range []string{"app.model.strategy." + name, "actor.front.model.strategy." + name} {
			got, ok := domain.KernelSettings().KeyPolicy(key)
			require.True(t, ok, key)
			assert.Equal(t, domain.Policy{Scopes: scopes(env, actor)}, got, key)
		}
		got, ok := domain.KernelSettings().KeyPolicy("model.fast.strategy." + name)
		require.True(t, ok)
		assert.Equal(t, domain.Policy{Scopes: scopes(env)}, got)
	}
	for _, key := range []string{"app.model.strategy.timeout", "app.model.call_timeout"} {
		_, ok := domain.KernelSettings().KeyPolicy(key)
		assert.False(t, ok, "%s is no key: no alias is kept", key)
	}

	cfg := &domain.AppSettings{
		AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{Strategy: &domain.ModelStrategy{CallTimeout: domain.Duration(5 * time.Minute)}}},
		Actors:          map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Strategy: &domain.ModelStrategy{CallTimeout: domain.Duration(time.Minute)}}}},
	}
	v, from := domain.KernelSettings().Resolve(cfg, "front", nil, "app.model.strategy.call_timeout")
	assert.Equal(t, domain.LevelActor, from)
	assert.JSONEq(t, `"1m0s"`, string(v))
	v, from = domain.KernelSettings().Resolve(cfg, "back", nil, "app.model.strategy.call_timeout")
	assert.Equal(t, domain.LevelApp, from)
	assert.JSONEq(t, `"5m0s"`, string(v))
}

func TestTheStrategyTimeoutsDefaultMergeAndValidate(t *testing.T) {
	assert.Equal(t, 10*time.Minute, domain.DefaultModelStrategy().CallTimeout)
	assert.Equal(t, 3*time.Minute, domain.DefaultModelStrategy().IdleTimeout)
	assert.Equal(t, 10*time.Minute, domain.ModelConfig{Model: "m"}.Policy().Strategy.CallTimeout)

	base := domain.ModelConfig{Model: "m", Strategy: &domain.ModelStrategy{CallTimeout: domain.Duration(5 * time.Minute), IdleTimeout: domain.Duration(time.Minute)}}
	p := base.Policy()
	assert.Equal(t, 5*time.Minute, p.Strategy.CallTimeout)
	assert.Equal(t, time.Minute, p.Strategy.IdleTimeout)
	kept := base.Merge(domain.ModelConfig{Strategy: &domain.ModelStrategy{Retries: ptr(1)}}).Strategy
	assert.Equal(t, domain.Duration(5*time.Minute), kept.CallTimeout, "a layer that sets none keeps it")
	over := base.Merge(domain.ModelConfig{Strategy: &domain.ModelStrategy{CallTimeout: domain.Duration(time.Minute)}}).Strategy
	assert.Equal(t, domain.Duration(time.Minute), over.CallTimeout)
	assert.Equal(t, domain.Duration(time.Minute), over.IdleTimeout)

	for _, name := range []string{"call_timeout", "idle_timeout"} {
		var neg domain.ModelConfig
		require.NoError(t, json.Unmarshal([]byte(`{"model":"a","strategy":{"`+name+`":"-1s"}}`), &neg))
		err := neg.Validate("model")
		require.Error(t, err, name)
		got := map[string]string{}
		for _, d := range domain.As(err).Details {
			got[d.Field] = d.Code
		}
		assert.Equal(t, "range", got["model.strategy."+name], "%v", got)
	}
}

// The strategy is a setting, never bundle content, and the old name is gone.
func TestManifestRejectsAStrategyInDefaults(t *testing.T) {
	_, err := domain.ParseManifest(json.RawMessage(`{
		"app":"care","roots":["front"], "session": {"exposed": ["front"]},
		"agents":{"front":{"instructions":"x","defaults":{"reasoning":"low","strategy":{"call_timeout":"1m"}}}}
	}`))
	require.Error(t, err)
	got := map[string]string{}
	for _, d := range domain.As(err).Details {
		got[d.Field] = d.Code
	}
	assert.Equal(t, "not_allowed", got["agents.front.defaults.strategy"], "%v", got)
}

func TestCallTimeoutCodeIsUnavailableAndRetryable(t *testing.T) {
	err := domain.New(domain.CodeModelTimeout, "x").WithRetryable(true)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
	assert.Equal(t, "unavailable", domain.Category(err))
}
