package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// ReadConfig is the fleet's settings page: every registered knob, the
// fleet's value and each node's effective one.
type ReadConfig interface {
	Do(ctx context.Context) (usecase.ConfigView, error)
}

// SetConfig sets one knob for the fleet.
type SetConfig interface {
	Do(ctx context.Context, key, value string) (usecase.ConfigKey, error)
}

// UnsetConfig hands one knob back to each node's boot configuration.
type UnsetConfig interface {
	Do(ctx context.Context, key string) (usecase.ConfigKey, error)
}

// configKeyJSON is one knob on the wire.
type configKeyJSON struct {
	Key         string            `json:"key"`
	Type        string            `json:"type"`
	Default     string            `json:"default"`
	Description string            `json:"description"`
	Live        bool              `json:"live"`
	Enum        []string          `json:"enum,omitempty"`
	Value       string            `json:"value"`
	Set         bool              `json:"set"`
	UpdatedAt   *time.Time        `json:"updated_at,omitempty"`
	By          string            `json:"by,omitempty"`
	Nodes       map[string]string `json:"nodes"`
	Drift       bool              `json:"drift"`
}

func toConfigKeyJSON(k usecase.ConfigKey) configKeyJSON {
	out := configKeyJSON{
		Key: k.Key, Type: k.Type, Default: k.Default, Description: k.Description, Live: k.Live, Enum: k.Enum,
		Value: k.Value, Set: k.Set, By: k.By, Nodes: k.Nodes, Drift: k.Drift,
	}
	if !k.UpdatedAt.IsZero() {
		at := k.UpdatedAt
		out.UpdatedAt = &at
	}
	if out.Nodes == nil {
		out.Nodes = map[string]string{}
	}
	return out
}

// readConfig answers GET /v1/admin/config.
func (s *Server) readConfig(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReadConfig == nil {
		return domain.New("unavailable.config", "this node has no fleet settings")
	}
	v, err := s.deps.ReadConfig.Do(r.Context())
	if err != nil {
		return err
	}
	keys := make([]configKeyJSON, 0, len(v.Keys))
	for _, k := range v.Keys {
		keys = append(keys, toConfigKeyJSON(k))
	}
	writeJSON(w, http.StatusOK, struct {
		Writable bool            `json:"writable"`
		Keys     []configKeyJSON `json:"keys"`
	}{v.Writable, keys})
	return nil
}

// putConfig answers PUT /v1/admin/config/{key} with body {"value": "3m"}:
// the key's row as it now stands.
func (s *Server) putConfig(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.SetConfig == nil {
		return domain.New("unavailable.config", "this node has no fleet settings")
	}
	var body struct {
		Value *string `json:"value"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	if body.Value == nil {
		return domain.Invalid("value is required", domain.FieldDetail("value", "required", "the knob's new value"))
	}
	k, err := s.deps.SetConfig.Do(r.Context(), r.PathValue("key"), *body.Value)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toConfigKeyJSON(k))
	return nil
}

// deleteConfig answers DELETE /v1/admin/config/{key}: the key's row, unset.
func (s *Server) deleteConfig(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.UnsetConfig == nil {
		return domain.New("unavailable.config", "this node has no fleet settings")
	}
	k, err := s.deps.UnsetConfig.Do(r.Context(), r.PathValue("key"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toConfigKeyJSON(k))
	return nil
}
