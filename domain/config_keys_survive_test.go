package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// K-41's class (docs/configuration-model.md §2, §5): one key given at a
// higher level leaves the keys it does not give. The survey is in
// docs/tasks.md, K-41's detail row.

// The overlay is a patch of flat keys put over the document (RFC 7386 at
// the keys): one key under a component's section, under an actor's model or
// lifetime, leaves its siblings, and a draft patch and a promote use the
// same function.
func TestKeysSurvive_AnOverlayKeyKeepsItsSiblingsInTheDocument(t *testing.T) {
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{
	  "coding": {"check": {"go": "go vet", "ts": "tsc"}, "sandbox": "auto", "repo": {"app": {"url": "https://example.com/r.git"}}},
	  "actor": {"coder": {"model": {"model": "m", "max_tokens": 9}, "lifetime": {"maxRetries": 4, "idle": "1h"}, "coding": {"check": {"go": "go build"}}}}
	}`), &s))

	o := domain.Overlay{}
	require.NoError(t, json.Unmarshal([]byte(`{
	  "actor.coder.coding.check.ts": "tsc --noEmit", "actor.coder.model.temperature": 0.2, "actor.coder.lifetime.retry_wakes": 2}`), &o))
	got, err := o.Effective(s)
	require.NoError(t, err)

	var doc map[string]any
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &doc))
	coder := doc["actor"].(map[string]any)["coder"].(map[string]any)
	assert.Equal(t, map[string]any{"go": "go build", "ts": "tsc --noEmit"}, coder["coding"].(map[string]any)["check"], "the actor's section: the other check survives")
	assert.Equal(t, map[string]any{"model": "m", "max_tokens": float64(9), "temperature": 0.2}, coder["model"])
	assert.Equal(t, map[string]any{"max": "0s", "maxRetries": float64(4), "idle": "1h0m0s", "retry_wakes": float64(2)}, coder["lifetime"])
	assert.Equal(t, map[string]any{"go": "go vet", "ts": "tsc"}, doc["coding"].(map[string]any)["check"], "the app's section untouched")
	assert.Equal(t, "auto", doc["coding"].(map[string]any)["sandbox"])
}

// A declared HTTP endpoint is pinned key by key: settings giving only a
// URL keep the declaration's timeout, hosts and methods; settings giving
// only a timeout keep its URL.
func TestKeysSurvive_AnHTTPEndpointKeyFromSettingsKeepsTheDeclarations(t *testing.T) {
	to := domain.Duration(5 * time.Second)
	decls := map[string]domain.HTTPEndpointDecl{"crm": {URL: "https://crm.example.com", Hosts: []string{"crm.example.com"}, Methods: []string{"GET"}, Idempotency: "key", Timeout: &to}}

	got := domain.PinHTTP(decls, map[string]domain.HTTPEndpointSettings{"crm": {URL: "https://crm2.example.com"}})["crm"]
	assert.Equal(t, "https://crm2.example.com", got.URL)
	assert.Equal(t, domain.HTTPFromSettings, got.URLSource)
	assert.Equal(t, &to, got.Timeout, "the declaration's timeout")
	assert.Equal(t, []string{"crm.example.com"}, got.Hosts)
	assert.Equal(t, []string{"GET"}, got.Methods)
	assert.Equal(t, "key", got.Idempotency)

	slow := domain.Duration(time.Minute)
	got = domain.PinHTTP(decls, map[string]domain.HTTPEndpointSettings{"crm": {Timeout: &slow}})["crm"]
	assert.Equal(t, "https://crm.example.com", got.URL, "the declaration's URL")
	assert.Equal(t, domain.HTTPFromBundle, got.URLSource)
	assert.Equal(t, &slow, got.Timeout)
	assert.Equal(t, []string{"crm.example.com"}, got.Hosts)
}

// A child spawned from a template takes the pinned lifetime keys over its
// template's bundle module key by key, as a root's does (K-41): the spawn
// stamps SessionParams.Lifetimes through the same merge.
func TestKeysSurvive_ASpawnedChildsPinnedLifetimeKeepsTheTemplatesOtherKeys(t *testing.T) {
	p := domain.SessionParams{Lifetimes: map[string]domain.LifetimeConfig{"helper": {RetryWakes: 2}}}
	modules := map[string]json.RawMessage{domain.ModuleLifetime: json.RawMessage(`{"max":"10m","maxRetries":4}`)}
	require.NoError(t, p.StampLifetime("helper", modules))
	life, ok, err := domain.ModuleConfig[domain.LifetimeConfig](modules, domain.ModuleLifetime)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, domain.Duration(10*time.Minute), life.Max)
	assert.Equal(t, 4, life.MaxRetries)
	assert.Equal(t, 2, life.RetryWakes)
}
