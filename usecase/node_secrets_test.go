package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A reference to a secret the node keeps for itself is refused wherever the
// configuration is written: the environment's document, a staged draft, a
// patch of the draft; req.invalid, a detail on the key it was written at.
func nodeOwned(details []domain.Detail) map[string]bool {
	out := map[string]bool{}
	for _, d := range details {
		if d.Code == "node_owned" {
			out[d.Field] = true
		}
	}
	return out
}

func TestPutAppSettings_RefusesTheNodesSecrets(t *testing.T) {
	e := newEnv(t)
	s := careSettings()
	s.Model = &domain.ModelConfig{Model: "m", APIKey: "secret:fleet-key.active", Headers: map[string]string{"X-Gw": "secret:env/coding-host-key"}}
	s.HTTP = map[string]domain.HTTPEndpointSettings{"crm": {URL: "https://crm.example", Credential: "secret:Fleet-Key.kid", Headers: map[string]string{"X-Key": "secret:ok"}}}
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, map[string]bool{"app.model.api_key": true, "app.model.headers.X-Gw": true, "http.crm.credential": true}, nodeOwned(domain.As(err).Details))

	// the same configuration with the app's own references is stored
	s.Model.APIKey, s.Model.Headers["X-Gw"] = "secret:gw", "secret:gw"
	s.HTTP["crm"] = domain.HTTPEndpointSettings{URL: "https://crm.example", Credential: "secret:crm"}
	_, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
}

func TestDraft_RefusesTheNodesSecrets(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)

	s := careSettings()
	s.Model = &domain.ModelConfig{Model: "m", APIKey: "secret:fleet-key.active"}
	_, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s})
	require.True(t, domain.HasCode(err, "req.invalid"), "stage: %v", err)
	assert.Equal(t, map[string]bool{"app.model.api_key": true}, nodeOwned(domain.As(err).Details))

	_, err = patcherOf(e).Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"http.crm.credential": "secret:coding-host-key", "http.crm.url": "https://crm.example"}`)})
	if err == nil {
		// a patch the draft keeps is a block of the review, and the publish refuses it
		r, rerr := d.review.Do(ctx, "care")
		require.NoError(t, rerr)
		assert.True(t, nodeOwned(r.Blocks)["http.crm.credential"], "blocks: %+v", r.Blocks)
		_, perr := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
		assert.Error(t, perr, "the publish refuses it")
		return
	}
	require.True(t, domain.HasCode(err, "req.invalid"), "patch: %v", err)
	assert.True(t, nodeOwned(domain.As(err).Details)["http.crm.credential"], "%+v", domain.As(err).Details)
}
