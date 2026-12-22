package artifacts

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Routes (docs/2026-10-04-design-resource.md §1 "Routes"), mounted under
// /v1/apps/{app}/m/artifacts. Each takes the scope the request
// names (?session=<id>, else ?partition=<p>, else the app) and checks
// artifacts.read or artifacts.write before it runs; the kind's own rules
// follow in the operation.
//
//	GET    /items                           list (?kind=, ?prefix=, ?mine=1)
//	GET    /items/{kind}/{name}             one version and its content (?version=, ?scope=)
//	GET    /items/{kind}/{name}/versions    the history: who wrote each version, and the patch
//	PUT    /items/{kind}/{name}             write whole: the body is the content (Content-Type)
//	PATCH  /items/{kind}/{name}             a JSON merge patch
//	DELETE /items/{kind}/{name}             delete (history kept)
//	GET    /search                          ?q=, ?kinds=a,b, ?limit=
//
// A write takes If-Match (the version last read; 0: the name must be new)
// and Idempotency-Key (the call id: a repeat stores nothing). A route's
// write publishes nothing into any ledger: the version row records it.
//
// The edge checks artifacts.read on every route, writes included, and
// each route's Admit for a caller that check refuses. The read routes
// open to any signed-in participant (OwnerAdmits: it is shown what it
// owns or is granted); the write routes to a participant granted some
// action of the module (GrantAdmits: artifacts.read, write or create, on
// any kind): a participant granted nothing writes nothing, its own
// instance included (the owner's decision, 2026-11-05). A write then needs
// artifacts.write on the kind, or artifacts.create on it to create an
// instance or to write one it owns, which only the operation can judge: it
// knows the instance.
func (m *Module) Routes() []module.Route {
	any := domain.ModuleNeedsAny
	return []module.Route{
		{Method: http.MethodGet, Path: "/items", Action: ActionRead, Needs: any, Admit: OwnerAdmits, Handler: m.routeList},
		{Method: http.MethodGet, Path: "/items/{kind}/{name}", Action: ActionRead, Needs: any, Admit: OwnerAdmits, Handler: m.routeGet},
		{Method: http.MethodGet, Path: "/items/{kind}/{name}/versions", Action: ActionRead, Needs: any, Admit: OwnerAdmits, Handler: m.routeVersions},
		{Method: http.MethodPut, Path: "/items/{kind}/{name}", Action: ActionRead, Needs: any, Admit: GrantAdmits, Handler: m.routeWrite},
		{Method: http.MethodPatch, Path: "/items/{kind}/{name}", Action: ActionRead, Needs: any, Admit: GrantAdmits, Handler: m.routeWrite},
		{Method: http.MethodDelete, Path: "/items/{kind}/{name}", Action: ActionRead, Needs: any, Admit: GrantAdmits, Handler: m.routeWrite},
		{Method: http.MethodGet, Path: "/search", Action: ActionRead, Needs: any, Admit: OwnerAdmits, Handler: m.routeSearch},
	}
}

// OwnerAdmits is the owner rule at the read routes (module.Route.Admit):
// a participant granted nothing of the module (a present participant of
// the session, or one standing in the partition, signed in) reaches them
// when the app declares a kind, since an owner reads its own instance
// whatever its role is granted and every kind's instances may have one;
// every read then shows it only what it owns (Caller.visible). No write
// route asks it.
func OwnerAdmits(req module.Request) bool {
	c := EdgeCaller(req.Caller)
	if req.Caller.Participant == nil || c.subject() == "" {
		return false
	}
	return len(DeclOf(req.Declared).Kinds) > 0
}

// GrantAdmits is the write routes' admission (module.Route.Admit): a
// participant whose role is granted some action of the module, on some
// kind (artifacts.write:handout and artifacts.create:sheet among them,
// which the routes' artifacts.read does not cover). The operation then
// judges the instance (Caller.writable).
func GrantAdmits(req module.Request) bool {
	if req.Caller.Participant == nil {
		return false
	}
	for _, a := range []string{ActionRead, ActionWrite, ActionCreate} {
		if req.Caller.May(domain.Action(a)) {
			return true
		}
	}
	return false
}

func routeAccess(req module.Request) Access {
	return Access{Scope: req.Scope, Caller: EdgeCaller(req.Caller), Decl: DeclOf(req.Declared)}
}

// VersionJSON is one version on the wire. The owner's and the writer's
// subjects are shown to operators only; anyone else learns whether the
// instance is theirs (yours) and whether they wrote the version (by_you).
// by_role, session_id and patch are everyone's who sees the version.
type VersionJSON struct {
	Kind      string          `json:"kind"`
	Name      string          `json:"name"`
	Scope     string          `json:"scope"`
	Partition string          `json:"partition,omitempty"`
	Version   int             `json:"version"`
	Ref       string          `json:"ref,omitempty"`
	Bytes     int64           `json:"bytes"`
	Mime      string          `json:"mime,omitempty"`
	Owner     string          `json:"owner,omitempty"`
	Yours     bool            `json:"yours,omitempty"`
	CreatedBy string          `json:"created_by"`
	PostedBy  string          `json:"posted_by,omitempty"`
	BySubject string          `json:"by_subject,omitempty"`
	ByYou     bool            `json:"by_you,omitempty"`
	ByRole    string          `json:"by_role,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Patch     json.RawMessage `json:"patch,omitempty"`
	CreatedAt string          `json:"created_at"`
	Deleted   bool            `json:"deleted,omitempty"`
}

// Wire is v as c sees it on the wire.
func Wire(v Version, c domain.Caller) VersionJSON {
	out := VersionJSON{Kind: v.Kind, Name: v.Name, Scope: v.Scope, Partition: ScopePartition(v.Scope), Version: v.Version, Ref: v.Ref,
		Bytes: v.Bytes, Mime: v.Mime, CreatedBy: v.CreatedBy, PostedBy: v.PostedBy, ByRole: v.ByRole, SessionID: v.SessionID, Patch: v.Patch,
		CreatedAt: v.CreatedAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"), Deleted: v.Deleted}
	if c.Privileged() {
		out.Owner, out.BySubject = v.Owner, v.BySubject
	}
	id := c.Identity
	mine := !id.IsAnonymous() && id.Subject != ""
	out.Yours = mine && v.Owner != "" && v.Owner == id.Subject
	out.ByYou = mine && v.BySubject != "" && v.BySubject == id.Subject
	return out
}

func wireList(vs []Version, c domain.Caller) []VersionJSON {
	out := make([]VersionJSON, 0, len(vs))
	for _, v := range vs {
		out = append(out, Wire(v, c))
	}
	return out
}

// writeJSON marshals v before the header goes out and answers it with its
// Content-Length, so a body cut in transit is a short read the caller sees
// (docs/uplink-protocol.md §3.4); a value that cannot be marshalled is the
// route's internal error, answered as the envelope.
func writeJSON(w http.ResponseWriter, status int, v any) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		return domain.Internal("encode the response", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

func (m *Module) routeList(w http.ResponseWriter, r *http.Request, req module.Request) error {
	q := r.URL.Query()
	kind := q.Get("kind")
	if kind != "" && !ValidKind(kind) {
		return domain.Invalid("kind is malformed", domain.FieldDetail("kind", "format.kind", "an artifact kind"))
	}
	mine := q.Get("mine") == "1" || q.Get("mine") == "true"
	list, err := m.List(r.Context(), routeAccess(req), ListQuery{Kind: kind, Prefix: q.Get("prefix"), Mine: mine})
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, map[string]any{"items": wireList(list, req.Caller)})
}

func pathOf(r *http.Request) (Path, error) {
	p := Path{Kind: r.PathValue("kind"), Name: r.PathValue("name")}
	if !ValidKind(p.Kind) || !ValidName(p.Name) {
		return Path{}, domain.Invalid("kind/name is malformed", domain.FieldDetail("name", "format.name", "kind/name"))
	}
	if raw := r.URL.Query().Get("version"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			return Path{}, domain.Invalid("version is a positive number", domain.FieldDetail("version", "format.integer", "a version number"))
		}
		p.Version = v
	}
	return p, nil
}

func (m *Module) routeGet(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pathOf(r)
	if err != nil {
		return err
	}
	v, data, err := m.Get(r.Context(), routeAccess(req), p, r.URL.Query().Get("scope"), true)
	if err != nil {
		return err
	}
	out := map[string]any{"artifact": Wire(v, req.Caller)}
	if !v.Deleted {
		out["content"] = contentValue(v, data)
	}
	w.Header().Set("ETag", `"`+strconv.Itoa(v.Version)+`"`)
	return writeJSON(w, http.StatusOK, out)
}

func (m *Module) routeVersions(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pathOf(r)
	if err != nil {
		return err
	}
	all, err := m.Versions(r.Context(), routeAccess(req), p.Kind, p.Name, r.URL.Query().Get("scope"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, map[string]any{"versions": wireList(all, req.Caller)})
}

// MaxBody bounds a write's body.
const MaxBody = 4 << 20

// ifMatch reads If-Match as a version ("3" or "\"3\""); nil when absent.
func ifMatch(r *http.Request) (*int, error) {
	raw := strings.TrimPrefix(strings.TrimSpace(r.Header.Get("If-Match")), "W/")
	raw = strings.Trim(raw, `"`)
	if raw == "" {
		return nil, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return nil, domain.Invalid("If-Match is the version you last read", domain.FieldDetail("if_match", "format.integer", "a version number"))
	}
	return &v, nil
}

func (m *Module) routeWrite(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pathOf(r)
	if err != nil {
		return err
	}
	ifv, err := ifMatch(r)
	if err != nil {
		return err
	}
	key, err := domain.CheckIdempotencyKey(r.Header.Values(domain.IdempotencyKeyHeader))
	if err != nil {
		return err
	}
	wr := Write{Kind: p.Kind, Name: p.Name, IfVersion: ifv, CallID: key, Scope: r.URL.Query().Get("scope")}
	if r.Method != http.MethodDelete {
		body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
		if err != nil {
			return domain.Invalid("the body could not be read", domain.FieldDetail("body", "format", err.Error()))
		}
		if len(body) > MaxBody {
			return domain.Invalid("the body is too large", domain.FieldDetail("body", "range.size", "at most 4 MiB"))
		}
		if r.Method == http.MethodPatch {
			if !json.Valid(body) {
				return domain.Invalid("a patch is a JSON merge patch", domain.FieldDetail("patch", "format.json", "not JSON"))
			}
			wr.Patch = body
		} else {
			wr.Content = body
			if ct := r.Header.Get("Content-Type"); ct != "" {
				if mt, _, err := mime.ParseMediaType(ct); err == nil && mt != "application/json" {
					wr.Mime = mt
				} else if k, ok := DeclOf(req.Declared).Kinds[p.Kind]; err == nil && ok && !k.Structured() {
					// a JSON body for a text kind is a JSON string: its text
					if wr.Content, err = contentFor(DeclOf(req.Declared), p.Kind, body); err != nil {
						return err
					}
				}
			}
		}
	} else {
		wr.Delete = true
	}
	acc := routeAccess(req)
	res, err := m.Write(r.Context(), acc, wr)
	if err != nil {
		return err
	}
	out := map[string]any{"artifact": Wire(res.Version, req.Caller)}
	if res.Unchanged {
		out["unchanged"] = true
	}
	if res.Replayed {
		out["replayed"] = true
	}
	if len(res.Changed) > 0 {
		out["changed"] = res.Changed
		if res.MoreChanged > 0 {
			out["more_changed"] = res.MoreChanged
		}
	}
	w.Header().Set("ETag", `"`+strconv.Itoa(res.Version.Version)+`"`)
	status := http.StatusOK
	if res.Stored() && res.Version.Version == 1 {
		status = http.StatusCreated
	}
	return writeJSON(w, status, out)
}

func (m *Module) routeSearch(w http.ResponseWriter, r *http.Request, req module.Request) error {
	q := r.URL.Query()
	var kinds []string
	for _, k := range strings.Split(q.Get("kinds"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			kinds = append(kinds, k)
		}
	}
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return domain.Invalid("limit is a positive number", domain.FieldDetail("limit", "format.integer", "a positive number"))
		}
		limit = n
	}
	hits, err := m.Search(r.Context(), routeAccess(req), q.Get("q"), kinds, limit)
	if err != nil {
		return err
	}
	if hits == nil {
		hits = []Hit{}
	}
	return writeJSON(w, http.StatusOK, map[string]any{"query": q.Get("q"), "results": hits})
}
