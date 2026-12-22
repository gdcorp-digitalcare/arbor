package memory

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Routes, mounted under /v1/apps/{app}/m/memory. Three sets, one per
// scope the edge resolves first:
//
//	/notes[/{key}]            the app: operators (and the service
//	                          audience); ?session= and ?partition= name the
//	                          places to read or write, ?scope= and ?owner=
//	                          the note (the console's Memory tab)
//	/session/notes[/{key}]    ?session=: a present participant there, or an
//	                          operator: the session's notes, its partition's
//	                          and the app's
//	/partition/notes[/{key}]  ?partition=: a participant by their standing in it,
//	                          or an operator: the partition's and the app's
//
// GET lists (memory.read; {items}) or reads one; PUT writes ({text,
// description?, scope?, owner?}; memory.write), DELETE deletes (?scope=,
// and an operator's ?owner=; without a scope, the one note of the key the
// caller may write, req.invalid when there are several, 404
// not_found.note when nothing was removed: Module.Delete). A participant
// sees the notes among all and writes only the declared ones among all; an
// operator sees and deletes every note and writes what the declaration
// allows, as every writer (Within: a declared key at its declared scope,
// an undeclared key in working memory or at a listed scope; req.invalid
// otherwise). A write's call id is its
// Idempotency-Key header.
func (m *Module) Routes() []module.Route {
	var out []module.Route
	for _, set := range []struct {
		prefix, needs string
	}{{"/notes", domain.ModuleNeedsApp}, {"/session/notes", domain.ModuleNeedsSession}, {"/partition/notes", domain.ModuleNeedsPartition}} {
		out = append(out,
			module.Route{Method: http.MethodGet, Path: set.prefix, Action: ActionRead, Needs: set.needs, Handler: m.listRoute},
			module.Route{Method: http.MethodGet, Path: set.prefix + "/{key}", Action: ActionRead, Needs: set.needs, Handler: m.readRoute},
			module.Route{Method: http.MethodPut, Path: set.prefix + "/{key}", Action: ActionWrite, Needs: set.needs, Handler: m.writeRoute},
			module.Route{Method: http.MethodDelete, Path: set.prefix + "/{key}", Action: ActionWrite, Needs: set.needs, Handler: m.deleteRoute},
		)
	}
	return out
}

// PersonViewer is a person at a route's resolved scope: an operator sees
// everything there and writes what the declaration allows, a participant
// what is among all.
//
// An operator here is one the edge resolved as an operator (it reads any
// session) or a service (domain.Caller.Privileged): notes are the
// journal's, which an admin scope alone does not open. Anyone else at a
// session or partition is a participant.
func PersonViewer(req module.Request) Viewer {
	op := req.Caller.Privileged()
	v := Viewer{App: req.Scope.App, Partition: req.Scope.Partition, Session: req.Scope.Session, Operator: op}
	if v.Operator {
		v.By = "operator:" + req.Caller.Identity.Subject
	} else {
		v.By = "participant:" + req.Caller.Identity.Subject
	}
	return v
}

// viewerOf is the route's viewer; at the app scope an operator names the
// places with ?session= and ?partition=.
func viewerOf(r *http.Request, req module.Request) Viewer {
	v := PersonViewer(req)
	if v.Operator && req.Scope.Session == "" && req.Scope.Partition == "" {
		v.Session, v.Partition = r.URL.Query().Get("session"), r.URL.Query().Get("partition")
	}
	return v
}

func (m *Module) listRoute(w http.ResponseWriter, r *http.Request, req module.Request) error {
	d := decode(req.Declared)
	q := r.URL.Query()
	ns, err := m.List(r.Context(), viewerOf(r, req), d, q.Get("scope"), q.Get("key"))
	if err != nil {
		return err
	}
	items := make([]NoteJSON, 0, len(ns))
	for _, n := range ns {
		items = append(items, JSONOf(n, d, true))
	}
	return writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) readRoute(w http.ResponseWriter, r *http.Request, req module.Request) error {
	d := decode(req.Declared)
	v := viewerOf(r, req)
	key := r.PathValue("key")
	q := r.URL.Query()
	var n Note
	var ok bool
	var err error
	if owner := q.Get("owner"); owner != "" && v.Operator {
		ns, lerr := m.List(r.Context(), v, d, q.Get("scope"), key)
		for _, x := range ns {
			if x.Owner == owner {
				n, ok = x, true
			}
		}
		err = lerr
	} else {
		n, ok, err = m.Read(r.Context(), v, d, key, q.Get("scope"))
	}
	if err != nil {
		return err
	}
	if !ok {
		return domain.NotFound("note", key)
	}
	return writeJSON(w, http.StatusOK, JSONOf(n, d, true))
}

func (m *Module) writeRoute(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var op Op
	if r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, MaxTextBytes+4096))
		if err != nil {
			return domain.Invalid("unreadable body", domain.FieldDetail("", "format", err.Error()))
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &op); err != nil {
				return domain.Invalid("the body is {text, description?, scope?, owner?}", domain.FieldDetail("", "format", err.Error()))
			}
		}
	}
	op.Key = r.PathValue("key")
	if s := r.URL.Query().Get("scope"); s != "" && op.Scope == "" {
		op.Scope = s
	}
	v := viewerOf(r, req)
	if !v.Operator {
		op.Owner = ""
	}
	key, err := domain.CheckIdempotencyKey(r.Header.Values(domain.IdempotencyKeyHeader))
	if err != nil {
		return err
	}
	op.Route = true
	res, err := m.Write(r.Context(), v, decode(req.Declared), key, op)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, res)
}

func (m *Module) deleteRoute(w http.ResponseWriter, r *http.Request, req module.Request) error {
	q := r.URL.Query()
	op := Op{Key: r.PathValue("key"), Scope: q.Get("scope")}
	v := viewerOf(r, req)
	if v.Operator {
		op.Owner = q.Get("owner")
	}
	key, err := domain.CheckIdempotencyKey(r.Header.Values(domain.IdempotencyKeyHeader))
	if err != nil {
		return err
	}
	op.Route = true
	res, err := m.Delete(r.Context(), v, decode(req.Declared), key, op)
	if err != nil {
		return err
	}
	if !res.Deleted {
		return NoteNotFound(res) // a delete that removed nothing is not a success
	}
	return writeJSON(w, http.StatusOK, res)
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
