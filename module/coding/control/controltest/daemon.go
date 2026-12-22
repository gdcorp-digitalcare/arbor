// Package controltest is a stand-in for a Workspace daemon's control routes,
// behaving as the Workspace repository's docs/serve.md says ("Setup at first
// use", "Control routes"), for the tests of the control client and of whatever
// drives it. It imports nothing of ours and reads no clock: the daemon's
// state moves when the test says so (Advance, Fail), and a long poll waits
// on that, not on a timer.
//
// What it models: the bearer token kept as a hash (a bad token is 401 in
// plain text, as the daemon's is), the setup spec read strictly, a spec the
// confinement fields of which are refused, the same spec again answered 200
// and a different one 409 conflict.setup_differs, token rotation by
// token_sha256, the states unplaced, placing, proving, ready and failed, the
// status long poll, and a save that is refused until the workspace is ready.
// What it does not: the clone, the proof, or the MCP route (module/coding/
// daemontest serves the MCP route over this daemon's state, and is the one
// stand-in a test of a whole remote workspace uses).
package controltest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"time"
)

// Request is one request the daemon received, as the test reads it back.
type Request struct {
	Method string
	Path   string
	Query  string
	Body   []byte
	// Bearer is the token the request carried.
	Bearer string
}

// Daemon is the stand-in. Make one with New and serve it with Serve.
type Daemon struct {
	mu        sync.Mutex
	tokenHash string
	// startHash is the hash the daemon was started with: a machine made anew takes it again, having forgotten the
	// token a setup gave it (the pin of a runtime's sessions is on a disk that is gone)
	startHash string
	state     string
	spec      map[string]any
	fewer     int
	branch    string
	opened    string
	// restoredFrom and restoredAt are the status's restored: the ref the tree began from and its head
	restoredFrom, restoredAt string
	refusal                  map[string]any
	everReady                bool
	need                     string
	existing                 string
	changed                  chan struct{}
	waiting                  chan struct{}
	requests                 []Request

	// engineVersion is what status says the build is: "" says nothing, as a daemon before v0.13.0
	engineVersion string
	saveResult    map[string]any
	saveRefusal   map[string]any
	saveStatus    int
	// tokenHeader is the header the token is read from ("" : Authorization: Bearer).
	tokenHeader string
}

// New is a daemon that takes the token whose SHA-256 (hex) is tokenHash.
func New(tokenHash string) *Daemon {
	return &Daemon{
		tokenHash: tokenHash, startHash: tokenHash, state: "unplaced", changed: make(chan struct{}), waiting: make(chan struct{}, 64),
		saveResult: map[string]any{
			"saved": true, "branch_saved": true, "branch": "arbor/s_12/api", "head": "abc123", "checkpoint": true, "pushed": true,
			"left_out": []any{}, "left_out_hidden": 0, "left_out_total": 0,
			"not_saved": []any{"ignored files: build output", "the snapshots", "running processes and their output", "the record of answered call ids"},
		},
	}
}

// TakesTokenIn makes the daemon read the token, as the whole header value, from
// header instead of "Authorization: Bearer" (a daemon behind a platform that
// owns Authorization); a request that carries it the other way is refused.
func (d *Daemon) TakesTokenIn(header string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tokenHeader = header
}

// Serve starts the daemon on a loopback listener.
func (d *Daemon) Serve() *httptest.Server { return httptest.NewServer(d) }

// Advance moves placing to proving and proving to ready.
func (d *Daemon) Advance() {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch d.state {
	case "placing":
		d.state = "proving"
	case "proving":
		d.state = "ready"
		d.everReady = true
		d.opened = "ref"
	default:
		return
	}
	d.touch()
}

// Fail moves a placement to failed, with the refusal that says why.
func (d *Daemon) Fail(code, reason string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state = "failed"
	d.refusal = map[string]any{"code": code, "reason": reason, "now": "the workspace is not placed", "next": "send the setup again", "retry": "no"}
	d.touch()
}

// SaveRefusesWith makes the next saves answer a refusal with status, the
// refusal fields and the result the save had made before it.
func (d *Daemon) SaveRefusesWith(status int, refusal map[string]any, result map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	body := map[string]any{}
	for k, v := range refusal {
		body[k] = v
	}
	if result != nil {
		body["result"] = result
	}
	d.saveStatus, d.saveRefusal = status, body
}

// SaveLeavesOut makes the saves answer branch_saved with a path left out.
func (d *Daemon) SaveLeavesOut(path string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saveResult["saved"] = false
	d.saveResult["left_out"] = []any{map[string]any{"path": path, "change": "added", "why": "protected path"}}
	d.saveResult["left_out_total"] = 1
}

// SetEngineVersion makes status say the daemon's build is v ("" leaves the field out, as a
// daemon of Workspace v0.12.0 or before does).
func (d *Daemon) SetEngineVersion(v string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.engineVersion = v
}

// HoldFewerOf makes the status count n entries fewer of each policy list than the spec sent
// (a daemon that took less than it was told), the least zero.
func (d *Daemon) HoldFewerOf(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fewer = n
}

// State is the daemon's state.
func (d *Daemon) State() string { d.mu.Lock(); defer d.mu.Unlock(); return d.state }

// Authorized says token is the one the daemon takes now: the hash of what
// the setup's token_sha256 last gave, or the one it was made with.
func (d *Daemon) Authorized(token string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:]) == d.tokenHash
}

// Ready puts the daemon in the state a placed workspace is in, with no setup
// sent: for a test of what is served once ready, which has no use for the
// placement.
func (d *Daemon) Ready() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state, d.refusal, d.need, d.everReady, d.opened = "ready", nil, "", true, "ref"
	d.touch()
}

// Restart is the process starting again, as the daemon's adopt takes it
// (daemon/setup.go): what the setup record held survives, the token the
// accepted setup chose among it and whether the workspace was ever ready, so
// a different spec is still refused. A placed workspace whose tree is intact
// is served again (this stand-in has no proof to wait for: it is ready when
// Restart returns); a placement that was not finished, or a tree that is
// gone, is placing and needs the spec sent again with a credential made now
// (status need: credential); nothing placed is unplaced.
func (d *Daemon) Restart(treeIntact bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.spec == nil && !d.everReady:
		d.state = "unplaced"
	case d.state == "ready" && treeIntact:
	default:
		d.state, d.need, d.refusal = "placing", "credential", nil
	}
	d.touch()
}

// Fresh is a machine made anew: no record of any setup, nothing placed, so unplaced, and the token it was started with
// (not one a setup rotated it to), as the daemon of a session that its backend ended and a request made again.
func (d *Daemon) Fresh() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.spec, d.everReady, d.state, d.need, d.refusal, d.tokenHash = nil, false, "unplaced", "", nil, d.startHash
	d.touch()
}

// Need is what a placing daemon waits for: "credential" after a restart.
func (d *Daemon) Need() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.need
}

// Spec is the setup's spec as the daemon holds it (what identifies the
// placement: the credential, the token's hash and existing_branch are no
// part of it), nil before a setup.
func (d *Daemon) Spec() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.spec == nil {
		return nil
	}
	out := make(map[string]any, len(d.spec))
	for k, v := range d.spec {
		out[k] = v
	}
	return out
}

// Branch is the branch the setup named, "" before one did.
func (d *Daemon) Branch() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.branch
}

// SaveBranch is the ref the setup said a save goes to, "" where it named none.
func (d *Daemon) SaveBranch() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, _ := d.spec["save_branch"].(string)
	return s
}

// SetOpened is what a placement began from, which the status says (opened_from) and, where
// a tree was restored, the ref used and its head (restored: {from, at}). The embedder of this
// stand-in calls it when it makes the workspace, as the daemon's placement does.
func (d *Daemon) SetOpened(from, restoredFrom, restoredAt string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.opened, d.restoredFrom, d.restoredAt = from, restoredFrom, restoredAt
}

// Existing is the existing_branch instruction the last setup sent ("" if none).
func (d *Daemon) Existing() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.existing
}

// Requests is every request received, in order.
func (d *Daemon) Requests() []Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Request(nil), d.requests...)
}

// PollWaiting receives once for each status request that is waiting for a
// change, so a test advances the daemon only after the poll is in.
func (d *Daemon) PollWaiting() <-chan struct{} { return d.waiting }

func (d *Daemon) touch() {
	close(d.changed)
	d.changed = make(chan struct{})
}

func refusal(code, reason, now, next, retry string, details map[string]any) map[string]any {
	r := map[string]any{"code": code, "reason": reason, "now": now, "next": next, "retry": retry}
	if details != nil {
		r["details"] = details
	}
	return r
}

// NotReadyRefusal is the refusal of a route that needs the workspace while it
// is not ready, as the daemon words it (daemon/setup.go notReadyRefusal): the
// state it is in and what to do about it. The daemon's MCP route answers it
// with the state beside it; the save route answers it as it is.
func NotReadyRefusal(state, need string) map[string]any {
	retry, next := "yes", "wait: GET /control/status?wait=25s answers when the state changes, and the workspace is ready when it says ready"
	switch state {
	case "unplaced":
		next = "send the spec: PUT /control/setup, then wait for GET /control/status to say ready"
	case "placing":
		if need == "credential" {
			next = "send the spec again with a credential made now: PUT /control/setup"
		}
	case "failed":
		retry, next = "no", "read why in GET /control/status, and send the same spec again to try again"
	}
	return refusal("unavailable.workspace_not_ready", "this workspace is not ready: it is "+state, "the workspace is "+state+", and lists no tools", next, retry, nil)
}

func write(w http.ResponseWriter, status int, v any) {
	raw, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// ServeHTTP implements http.Handler.
func (d *Daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	d.mu.Lock()
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if d.tokenHeader != "" {
		bearer = r.Header.Get(d.tokenHeader)
	}
	d.requests = append(d.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body, Bearer: bearer})
	sum := sha256.Sum256([]byte(bearer))
	if hex.EncodeToString(sum[:]) != d.tokenHash {
		d.mu.Unlock()
		http.Error(w, "unauthorized: this workspace takes calls that carry its token", http.StatusUnauthorized)
		return
	}
	d.mu.Unlock()
	switch {
	case r.URL.Path == "/control/setup" && r.Method == http.MethodPut:
		d.setup(w, body)
	case r.URL.Path == "/control/status" && r.Method == http.MethodGet:
		d.status(w, r)
	case r.URL.Path == "/control/save" && r.Method == http.MethodPost:
		d.save(w, body)
	case strings.HasPrefix(r.URL.Path, "/control/"):
		write(w, http.StatusNotFound, refusal("not_found.route", "this workspace has no such control route", "nothing was done", "use a route that docs/serve.md lists", "no", nil))
	default:
		http.NotFound(w, r)
	}
}

var specFields = map[string]bool{"version": true, "remote": true, "ref": true, "branch": true, "author": true, "allow": true, "deny_read": true, "protect": true, "limits": true, "push": true, "existing_branch": true, "save_branch": true, "token_sha256": true, "credential": true}
var confinement = []string{"sandbox", "listen", "data", "root", "hide", "held_commands", "secrets", "platform"}

func bad(w http.ResponseWriter, field, reason string) {
	write(w, http.StatusBadRequest, refusal("req.invalid.params", reason, "nothing was done", "send the spec as one JSON object", "no", map[string]any{"field": field}))
}

func (d *Daemon) setup(w http.ResponseWriter, body []byte) {
	var raw map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&raw); err != nil || dec.More() {
		bad(w, "body", "the body is not one JSON object holding the spec")
		return
	}
	for _, c := range confinement {
		if _, ok := raw[c]; ok {
			bad(w, c, "a spec cannot set the confinement")
			return
		}
	}
	for k := range raw {
		if !specFields[k] {
			bad(w, k, "the spec has no such part")
			return
		}
	}
	if v, _ := raw["version"].(float64); v != 1 {
		bad(w, "version", "this workspace takes version 1 of the spec")
		return
	}
	for _, f := range []string{"remote", "branch", "author"} {
		if raw[f] == nil {
			bad(w, f, "the spec needs this part")
			return
		}
	}
	if h, ok := raw["token_sha256"].(string); ok && len(h) != 64 {
		bad(w, "token_sha256", "a SHA-256 in 64 hexadecimal characters")
		return
	}
	for _, f := range []string{"deny_read", "protect"} {
		if v, ok := raw[f]; ok {
			list, _ := v.([]any)
			if len(list) > 128 {
				bad(w, f, f+" takes at most 128 entries")
				return
			}
			for _, e := range list {
				x, ok := e.(string)
				if !ok || strings.TrimSpace(x) == "" || len(x) > 256 || strings.ContainsAny(x, "\"\x00\n\r\t") {
					bad(w, f, "an entry of "+f+" is a plain string")
					return
				}
			}
		}
	}
	// the credential and the instructions are no part of the spec's identity
	identity := map[string]any{}
	for k, v := range raw {
		if k != "credential" && k != "token_sha256" && k != "existing_branch" {
			identity[k] = v
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.spec != nil && !reflect.DeepEqual(identity, d.spec) {
		inFlight := d.state == "placing" || d.state == "proving"
		if inFlight || d.everReady {
			write(w, http.StatusConflict, refusal("conflict.setup_differs", "this workspace takes one setup", "the setup differs in: remote, branch", "send the spec this workspace was placed with", "no", nil))
			return
		}
	}
	if h, ok := raw["token_sha256"].(string); ok {
		d.tokenHash = h // from the answer on, the old token no longer opens the daemon
	}
	// existing_branch is an instruction for a placement, read at each one: the
	// spec sent again with one for the placement that begins is the one that holds
	if v, ok := raw["existing_branch"].(string); ok {
		d.existing = v
	}
	if d.spec != nil && reflect.DeepEqual(identity, d.spec) && d.state == "placing" && d.need != "" {
		d.need = ""
		d.touch()
		write(w, http.StatusAccepted, d.view())
		return
	}
	if d.spec != nil && reflect.DeepEqual(identity, d.spec) && d.state != "failed" {
		write(w, http.StatusOK, d.view())
		return
	}
	d.spec = identity
	d.branch, _ = raw["branch"].(string)
	d.state, d.refusal, d.need = "placing", nil, ""
	d.existing, _ = raw["existing_branch"].(string)
	d.touch()
	write(w, http.StatusAccepted, d.view())
}

func (d *Daemon) view() map[string]any {
	v := map[string]any{"state": d.state}
	if d.engineVersion != "" {
		v["engine_version"] = d.engineVersion
	}
	if d.spec != nil {
		v["branch"] = d.branch
		// counts, never a pattern or a name, as the daemon's are
		count := func(f string) map[string]any {
			list, _ := d.spec[f].([]any)
			return map[string]any{"configured": 0, "spec": max(0, len(list)-d.fewer)}
		}
		v["policy"] = map[string]any{"deny_read": count("deny_read"), "protect": count("protect")}
	}
	if d.opened != "" && d.state == "ready" {
		v["opened_from"] = d.opened
		if d.restoredFrom != "" {
			v["restored"] = map[string]any{"from": d.restoredFrom, "at": d.restoredAt}
		}
	}
	// while a placement is in flight, the instruction it began with
	if d.existing != "" && (d.state == "proving" || (d.state == "placing" && d.need == "")) {
		v["existing_branch"] = d.existing
	}
	if d.need != "" && d.state == "placing" {
		v["need"] = d.need
	}
	if d.refusal != nil {
		v["refusal"] = d.refusal
	}
	return v
}

func (d *Daemon) status(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for k := range q {
		if k != "wait" {
			write(w, http.StatusBadRequest, refusal("req.invalid.params", "this control route takes only the query wait", "nothing was done", "send the request again with no other query", "no", map[string]any{"field": "query"}))
			return
		}
	}
	var wait time.Duration
	if s := q.Get("wait"); s != "" {
		var err error
		if wait, err = time.ParseDuration(s); err != nil || wait < 0 || wait > 25*time.Second {
			write(w, http.StatusBadRequest, refusal("req.invalid.params", "wait is a duration of at most 25s", "nothing was done", "send wait again", "no", map[string]any{"field": "wait"}))
			return
		}
	}
	d.mu.Lock()
	settled := d.state == "ready" || d.state == "failed" || d.state == "unplaced"
	if wait == 0 || settled {
		v := d.view()
		d.mu.Unlock()
		write(w, http.StatusOK, v)
		return
	}
	changed := d.changed
	d.mu.Unlock()
	select {
	case d.waiting <- struct{}{}:
	default:
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	select {
	case <-changed:
	case <-ctx.Done():
	}
	d.mu.Lock()
	v := d.view()
	d.mu.Unlock()
	write(w, http.StatusOK, v)
}

func (d *Daemon) save(w http.ResponseWriter, body []byte) {
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		bad(w, "body", "the body is not a JSON object")
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state != "ready" {
		write(w, http.StatusServiceUnavailable, NotReadyRefusal(d.state, d.need))
		return
	}
	if d.saveRefusal != nil {
		write(w, d.saveStatus, d.saveRefusal)
		return
	}
	write(w, http.StatusOK, d.saveResult)
}
