package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestWakeConfigCarriesTheNewMessagePolicy(t *testing.T) {
	a := domain.Agent{Modules: map[string]json.RawMessage{
		domain.ModuleWake: json.RawMessage(`{"mergeMidTurn":true,"onNewMessage":"redirect","maxRedirects":5}`),
	}}
	cfg, err := domain.WakeOf(a)
	require.NoError(t, err)
	assert.Equal(t, domain.OnNewMessageRedirect, cfg.NewMessage())
	assert.Equal(t, 5, cfg.RedirectCap())

	assert.Equal(t, domain.OnNewMessageSteer, domain.DefaultWake().NewMessage(), "steer is the default")
	assert.Equal(t, domain.DefaultMaxRedirects, domain.DefaultWake().RedirectCap())
	assert.Equal(t, domain.OnNewMessageSteer, domain.WakeConfig{OnNewMessage: "shout"}.NewMessage(), "an unknown policy is steer")
	assert.Equal(t, domain.OnNewMessageInterrupt, domain.WakeConfig{OnNewMessage: "interrupt"}.NewMessage())
}
