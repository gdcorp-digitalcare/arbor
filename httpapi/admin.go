package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// ---- wire shapes of the operator listings (snake_case) ---------------------

type appJSON struct {
	App             string           `json:"app"`
	LatestVersion   string           `json:"latest_version"`  // the release latest runs
	LatestRevision  int              `json:"latest_revision"` // the revision latest points at; 0 = none
	Versions        []appVersionJSON `json:"versions"`
	SettingsVersion int              `json:"settings_version,omitempty"`
	// Roles is the role map the app runs: who holds which participant role.
	Roles           map[string][]domain.Admit `json:"roles"`
	Roots           []string                  `json:"roots"`
	Agents          []appAgentJSON            `json:"agents"`
	Inputs          map[string]specJSON       `json:"inputs"`
	Labels          map[string]specJSON       `json:"labels"`
	Vars            []string                  `json:"vars"`
	Exposed         []domain.ExposedRoot      `json:"exposed"` // the roots the outside reaches, in order (docs/2026-11-06-design-exposure.md D3)
	SessionsRunning int                       `json:"sessions_running"`
	Partition       string                    `json:"partition,omitempty"`      // the input that is a session's partition (model.md §2)
	PartitionMode   domain.PartitionMode      `json:"partition_mode,omitempty"` // its mode (model.md §2.1)
	// Modules is the resource modules the latest release uses
	// (docs/2026-10-04-design-resource.md §2): the console's tab per module.
	Modules []appModuleJSON `json:"modules"`
}

// appModuleJSON is one module an app uses: its declaration as the release
// carries it, and what the node shows of it (none when the node does not
// offer it: known false).
type appModuleJSON struct {
	Name     string                    `json:"name"`
	Declared json.RawMessage           `json:"declared"`
	Known    bool                      `json:"known"`
	Actions  []domain.ModuleActionInfo `json:"actions"`
	Views    []domain.ModuleView       `json:"views"`
}

type appVersionJSON struct {
	Version   string    `json:"version"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
	Labels    []string  `json:"labels"`
}

type appAgentJSON struct {
	Name         string   `json:"name"`
	Instructions string   `json:"instructions"`
	Modules      []string `json:"modules"`
	Templates    []string `json:"templates"`
}

// specJSON is a label, var, or input declaration as the UI renders a form
// field from it: the type, whether it is required (inputs) or mutable
// (labels), and the closed set of values when there is one.
type specJSON struct {
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	Mutable  bool     `json:"mutable,omitempty"`
	Enum     []string `json:"enum,omitempty"`
}

type nodeJSON struct {
	domain.NodeReflection
	Stale   bool                  `json:"stale"`
	Storage []usecase.NodeStorage `json:"storage"` // the node's storage gauge by kind (telemetry.MetricNodeStorage)
}

func toAppJSON(a usecase.AppSummary) appJSON {
	out := appJSON{
		App: a.App, LatestVersion: a.LatestVersion, LatestRevision: a.LatestRevision, SettingsVersion: a.SettingsVersion,
		Versions: make([]appVersionJSON, 0, len(a.Versions)),
		Roles:    a.Roles, Roots: orEmpty(a.Roots), Vars: orEmpty(a.Vars),
		Agents: make([]appAgentJSON, 0, len(a.Agents)),
		Inputs: specsJSON(a.Inputs), Labels: specsJSON(a.Labels),
		Exposed: orEmpty(a.Exposed), SessionsRunning: a.SessionsRunning,
		Partition:     a.Partition,
		PartitionMode: a.PartitionMode,
	}
	for _, v := range a.Versions {
		out.Versions = append(out.Versions, appVersionJSON{Version: v.Version, Hash: v.Hash, CreatedAt: v.CreatedAt, Labels: orEmpty(v.Labels)})
	}
	for _, ag := range a.Agents {
		out.Agents = append(out.Agents, appAgentJSON{Name: ag.Name, Instructions: ag.Instructions, Modules: orEmpty(ag.Modules), Templates: orEmpty(ag.Templates)})
	}
	out.Modules = make([]appModuleJSON, 0, len(a.Modules))
	for _, m := range a.Modules {
		out.Modules = append(out.Modules, appModuleJSON{Name: m.Name, Declared: m.Declared, Known: m.Known, Actions: orEmpty(m.Actions), Views: orEmpty(m.Views)})
	}
	return out
}

func specsJSON(m map[string]domain.LabelSpec) map[string]specJSON {
	out := make(map[string]specJSON, len(m))
	for k, s := range m {
		out[k] = specJSON{Type: s.Type, Required: s.Required, Mutable: s.Mutable, Enum: s.Enum}
	}
	return out
}

// orEmpty renders a nil slice as an empty list on the wire.
func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// ---- handlers ----------------------------------------------------------------

// listApps answers GET /v1/admin/apps: the registry as the operator UI
// reads it.
func (s *Server) listApps(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListApps == nil {
		return domain.New("unavailable.apps", "this node has no registry listing")
	}
	apps, err := s.deps.ListApps.Do(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, AppsView(apps))
	return nil
}

// listNodes answers GET /v1/admin/nodes: every node's reflection with the
// reader's staleness verdict.
func (s *Server) listNodes(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListNodes == nil {
		return domain.New("unavailable.nodes", "this node has no fleet view")
	}
	nodes, err := s.deps.ListNodes.Do(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, NodesView(nodes))
	return nil
}
