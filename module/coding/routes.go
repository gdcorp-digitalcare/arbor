package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/workspace/engine"
)

// Routes, mounted under /v1/apps/{app}/m/coding:
//
//	GET /workspaces?session=   the session's workspaces (coding.read): each
//	                           one's name, actor, repository, branch, head
//	                           and state, never the node's paths. What
//	                           `arbor session workspace list` reads.
//	POST /workspaces/{actor}/ops?session=
//	                           an operator's operation on a workspace
//	                           (coding.write): {kind: status|log|diff|
//	                           checkout|push, ...its args}, posted to the
//	                           workspace actor as a user message (the coding
//	                           service posts it: a workspace its parent did
//	                           not expose takes no post of the operator's
//	                           own), answered 202 {message_id, seq}; the
//	                           workspace performs and records it like any
//	                           operation and answers with a coding.result
//	                           entry. What `arbor session workspace` posts.
func (m *Module) Routes() []module.Route {
	return []module.Route{
		{Method: http.MethodGet, Path: "/workspaces", Action: ActionRead, Needs: domain.ModuleNeedsSession, Handler: m.listRoute},
		{Method: http.MethodPost, Path: "/workspaces/{actor}/ops", Action: ActionWrite, Needs: domain.ModuleNeedsSession, Handler: m.opRoute},
	}
}

// RouteOps are the operations an operator posts through the module's route
// (process with list, output or kill only: a wait holds an agent's call).
func RouteOps() []string {
	return []string{engine.OpStatus, engine.OpLog, engine.OpDiff, engine.OpCheckout, engine.OpPush, engine.OpProcess}
}

// Poster posts a user message to an actor of a session as the coding
// service (the root's hook over the node's post): the answer is its inbox
// sequence and the message's id.
type Poster interface {
	Post(ctx context.Context, s module.SessionRef, actor string, payload json.RawMessage) (seq int64, id string, err error)
}

func (m *Module) opRoute(w http.ResponseWriter, r *http.Request, req module.Request) error {
	if m.d.Post == nil {
		return domain.New("unavailable.coding_post", "this node cannot post to a workspace")
	}
	actor := r.PathValue("actor")
	ws, err := m.rowOf(r.Context(), actor)
	if err != nil || ws.Session != req.Scope.Session {
		return domain.NotFound("workspace", actor)
	}
	var body map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		return domain.Invalid("the body is {kind, ...}", domain.FieldDetail("", "format.json", err.Error()))
	}
	var kind string
	_ = json.Unmarshal(body["kind"], &kind)
	if !slices.Contains(RouteOps(), kind) {
		return domain.Invalid(fmt.Sprintf("%q is not an operation an operator posts here", kind), domain.FieldDetail("kind", "enum", strings.Join(RouteOps(), "|")))
	}
	if kind == engine.OpProcess {
		var action string
		_ = json.Unmarshal(body["action"], &action)
		if action != engine.ActionList && action != engine.ActionOutput && action != engine.ActionKill {
			return domain.Invalid("an operator's process is list, output or kill", domain.FieldDetail("action", "enum", "list|output|kill"))
		}
	}
	raw, _ := json.Marshal(body)
	seq, id, err := m.d.Post.Post(r.Context(), module.SessionRef{ID: ws.Session, App: ws.App}, actor, raw)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, map[string]any{"message_id": id, "seq": seq})
}

// WorkspaceJSON is a workspace as the routes show it.
type WorkspaceJSON struct {
	Actor    string `json:"actor"`
	Name     string `json:"name"`
	Repo     string `json:"repo,omitempty"`
	Local    bool   `json:"local,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Base     string `json:"base,omitempty"`
	Head     string `json:"head,omitempty"`
	State    string `json:"state"`
	Origin   string `json:"origin,omitempty"`
	OpenedAt string `json:"opened_at,omitempty"`
	ClosedAt string `json:"closed_at,omitempty"`
	// Processes are its background processes.
	Processes []engine.ProcessView `json:"processes,omitempty"`
	// Host is where a workspace on a host is: absent for a local one.
	Host *HostJSON `json:"host,omitempty"`
}

// HostJSON is a workspace's host as the routes show it: the backend and its
// handle there (a container's name: what an operator finds a kept disk by),
// the host's state and generation, why it is lost or stopped, and when it
// was last used and last saved. Never its endpoint, its token or the hash of
// it.
type HostJSON struct {
	Backend    string `json:"backend"`
	ID         string `json:"id,omitempty"`
	State      string `json:"state"`
	Generation int    `json:"generation"`
	Reason     string `json:"reason,omitempty"`
	ActiveAt   string `json:"active_at,omitempty"`
	SavedAt    string `json:"saved_at,omitempty"`
}

// JSONOf is w as the routes show it.
func JSONOf(w Workspace) WorkspaceJSON {
	out := WorkspaceJSON{Actor: w.Actor, Name: w.Name, Repo: w.Alias, Local: w.Local != "", Branch: w.Branch, Base: w.Base, Head: w.Head,
		State: w.State, Origin: w.Origin}
	if !w.OpenedAt.IsZero() {
		out.OpenedAt = w.OpenedAt.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	if !w.ClosedAt.IsZero() {
		out.ClosedAt = w.ClosedAt.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	if h := w.Host; h.Remote() {
		hj := &HostJSON{Backend: h.Backend, ID: h.ID, State: string(h.State), Generation: h.Generation, Reason: h.Reason}
		if !h.ActiveAt.IsZero() {
			hj.ActiveAt = h.ActiveAt.UTC().Format("2006-01-02T15:04:05.000Z07:00")
		}
		if !h.SavedAt.IsZero() {
			hj.SavedAt = h.SavedAt.UTC().Format("2006-01-02T15:04:05.000Z07:00")
		}
		out.Host = hj
	}
	return out
}

func (m *Module) listRoute(w http.ResponseWriter, r *http.Request, req module.Request) error {
	ws, err := m.rowsOf(r.Context(), req.Scope.Session)
	if err != nil {
		return err
	}
	items := make([]WorkspaceJSON, 0, len(ws))
	for _, x := range ws {
		j := JSONOf(x)
		if vs := m.listedProcesses(r.Context(), x); len(vs) > 0 {
			j.Processes = vs
		}
		items = append(items, j)
	}
	return writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func writeJSON(w http.ResponseWriter, status int, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return domain.Internal("encode the response", err)
	}
	b = append(b, '\n')
	// its length, so a body cut in transit is a short read (docs/uplink-protocol.md §3.4)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, err = w.Write(b)
	return err
}
