package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A replay's session view says its kind and what it ran: the fork's
// overlay and until under params.fork, a fresh replay's under params.
func TestSessionViewShowsTheKindTheOverlayAndTheUntil(t *testing.T) {
	e := newEnv(t)
	params := map[string]json.RawMessage{
		"f1": json.RawMessage(`{"fork":{"from":"s1","at":42,"replay":true,"overlay":{"prompts":{"style":"Be terse."}},"until":{"steps":3}}}`),
		"t1": json.RawMessage(`{"overlay":{"tools":{"lookup":{"description":"d"}}},"until":{"steps":2}}`),
	}
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: domain.Session{ID: id, Definition: domain.Definition{App: "care", Params: params[id]},
			Status: domain.SessionRunning, Kind: domain.SessionReplay, CreatedAt: t0}}, nil
	})
	tok := e.token(t, "olga", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll)
	for id, want := range map[string]struct{ overlay, until string }{
		"f1": {`{"prompts":{"style":"Be terse."}}`, `{"steps":3}`},
		"t1": {`{"tools":{"lookup":{"description":"d"}}}`, `{"steps":2}`},
	} {
		rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/"+id, nil, bearer(tok))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Session struct {
				Kind   string `json:"kind"`
				Params struct {
					Fork    map[string]json.RawMessage `json:"fork"`
					Overlay json.RawMessage            `json:"overlay"`
					Until   json.RawMessage            `json:"until"`
				} `json:"params"`
			} `json:"session"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
		assert.Equal(t, "replay", out.Session.Kind, id)
		overlay, until := out.Session.Params.Overlay, out.Session.Params.Until
		if id == "f1" {
			overlay, until = out.Session.Params.Fork["overlay"], out.Session.Params.Fork["until"]
		}
		require.NotEmpty(t, overlay, "%s: %s", id, rec.Body.String())
		assert.JSONEq(t, want.overlay, string(overlay), id)
		require.NotEmpty(t, until, "%s: %s", id, rec.Body.String())
		assert.JSONEq(t, want.until, string(until), id)
	}
}
