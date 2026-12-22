package daemontest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/fault"
	"github.com/loaapp/workspace/engine/gitws"
	"github.com/loaapp/workspace/tool"
)

// What the stand-in models of POST /control/save, for real: the engine's own
// Save over the stand-in's workspace (daemon/control.go, saveRoute, at
// v0.12.0): a checkpoint of the tree with every protected path left out and
// named, and a push of the workspace's own branch to its remote with the
// credential the request carries (judged as a call's is), never forced. The
// result and the refusals are the route's: `saved`, `branch_saved`, `head`,
// `left_out`, `not_saved` (with the classes that never travel), and a refusal
// with the `result` the save had made before it.
//
// The result is Workspace v0.13.0's: `left_out` holds the protected paths, `left_out_hidden`
// counts those the owner hides from reading, which no answer names, and `left_out_total` both.
//
// Refusals the stand-in can give are the ones the engine over its fixture can:
// the remote's branch moved (conflict.git), no credential or one the remote
// refused (needs.credential), a credential that does not fit (req.invalid.params
// naming `credential`), an expired one, the remote not reached
// (unavailable.remote), and a commit that carries a protected path
// (auth.forbidden.write). FailNextSave answers the next save with any refusal.
// Where the daemon holds no way to a credential for the remote (a setup that
// named none, or forbade pushing) the save is unavailable.remote, as the
// daemon's is with no remote.

// maxSaveReason is the longest reason a save takes (the daemon's).
const maxSaveReason = 200

// saveResultWire is the route's result.
type saveResultWire struct {
	Saved         bool          `json:"saved"`
	BranchSaved   bool          `json:"branch_saved"`
	Branch        string        `json:"branch"`
	SaveBranch    string        `json:"save_branch,omitempty"`
	Head          string        `json:"head"`
	Checkpoint    bool          `json:"checkpoint"`
	Pushed        bool          `json:"pushed"`
	LeftOut       []saveLeftOut `json:"left_out"`
	LeftOutHidden int           `json:"left_out_hidden"`
	LeftOutTotal  int           `json:"left_out_total"`
	NotSaved      []string      `json:"not_saved"`
	ChangedDuring int           `json:"changed_during,omitempty"`
}

type saveLeftOut struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Why    string `json:"why"`
}

// FailNextSave makes the next save answer the refusal, with the status its
// code gives, and do nothing.
func (d *Daemon) FailNextSave(r Refusal) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saveFails = append(d.saveFails, r)
}

// Saves is how many saves the stand-in's engine made (a refused one counts).
func (d *Daemon) Saves() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.saves
}

func (d *Daemon) takeSaveFailure() (Refusal, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saves++
	if len(d.saveFails) == 0 {
		return Refusal{}, false
	}
	r := d.saveFails[0]
	d.saveFails = d.saveFails[1:]
	return r, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func statusOfCode(code string) int {
	switch {
	case strings.HasPrefix(code, "req."):
		return http.StatusBadRequest
	case code == "unavailable.credential" || strings.HasPrefix(code, "needs."):
		return http.StatusPreconditionFailed
	case strings.HasPrefix(code, "unavailable."):
		return http.StatusServiceUnavailable
	case strings.HasPrefix(code, "conflict."):
		return http.StatusConflict
	case strings.HasPrefix(code, "auth."):
		return http.StatusUnprocessableEntity
	}
	return http.StatusInternalServerError
}

func refusalBody(code, reason, now, next, retry string, details map[string]any, result *saveResultWire) map[string]any {
	b := map[string]any{"code": code, "reason": reason, "now": now, "next": next, "retry": retry}
	if details != nil {
		b["details"] = details
	}
	if result != nil {
		b["result"] = result
	}
	return b
}

// saveRoute is POST /control/save.
func (d *Daemon) saveRoute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason     *string         `json:"reason"`
		Credential json.RawMessage `json:"credential"`
	}
	bad := func(field, reason string) {
		writeJSON(w, http.StatusBadRequest, refusalBody("req.invalid.params", reason, "nothing was done", "send the save again with a body that fits", "no", map[string]any{"field": field}, nil))
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "the request is larger than the workspace takes", http.StatusRequestEntityTooLarge)
		return
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		bad("body", "the body is not a JSON object with only `reason` and `credential` in it")
		return
	}
	reason := "a save"
	if req.Reason != nil {
		reason = *req.Reason
		if reason == "" || len(reason) > maxSaveReason || strings.IndexFunc(reason, unicode.IsControl) >= 0 {
			bad("reason", fmt.Sprintf("the reason is a line of text of at most %d bytes, with no line break", maxSaveReason))
			return
		}
	}
	if f, ok := d.takeSaveFailure(); ok {
		writeJSON(w, statusOfCode(f.Code), refusalBody(f.Code, f.Reason, f.Now, f.Next, f.Retry, f.Details, nil))
		return
	}
	ctx := r.Context()
	token := ""
	if c := bytes.TrimSpace(req.Credential); len(c) > 0 && string(c) != "null" {
		if d.cfg.NoCallerCredential {
			writeJSON(w, http.StatusBadRequest, refusalBody("req.invalid.params",
				"this workspace uses the credential its own configuration names, and takes none in a save's body", "nothing was done",
				"send the save again with no `credential`", "no", map[string]any{"field": "credential", "kind": "not_taken"}, nil))
			return
		}
		var raw any
		if json.Unmarshal(c, &raw) != nil {
			bad("credential", "the credential is not JSON")
			return
		}
		call, ref := tool.NewCall("save", map[string]any{tool.MetaCredential: raw})
		if ref != nil {
			writeJSON(w, http.StatusBadRequest, refusalBody("req.invalid.params", ref.Reason, "nothing was done", "send the save again with a credential that fits, or without one", "no", map[string]any{"field": "credential"}, nil))
			return
		}
		if cred, ok := call.CallerCredential(); ok {
			token = cred.Token
		}
		ctx = tool.WithCall(ctx, call)
	}
	sp, _, err := d.workspace()
	if err != nil {
		http.Error(w, "the stand-in could not make its workspace: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if h := d.takeHold("save"); h != nil {
		if h.wait(r.Context()) != nil {
			return
		}
	}
	res, serr := sp.Engine.Save(ctx, reason)
	out := saveResultOf(res)
	if d.cfg.EngineVersion == OlderDaemon {
		d.asOlder(out)
	}
	if serr == nil {
		d.writeScrubbed(w, http.StatusOK, out, token)
		return
	}
	code, reasonText, now, next, retry, details := saveRefusalOf(serr, res)
	d.writeScrubbed(w, statusOfCode(code), refusalBody(code, reasonText, now, next, retry, details, out), token)
}

// writeScrubbed writes v with the credential's token gone from it, in the forms
// git's output may have taken: the route's own last net.
func (d *Daemon) writeScrubbed(w http.ResponseWriter, status int, v any, token string) {
	raw, _ := json.Marshal(v)
	if token != "" {
		raw = bytes.ReplaceAll(raw, []byte(token), []byte("[credential]"))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func saveResultOf(res engine.SaveResult) *saveResultWire {
	out := &saveResultWire{Saved: res.Saved, BranchSaved: res.BranchSaved, Branch: res.Branch, SaveBranch: res.SaveBranch, Head: res.Head, Checkpoint: res.Checkpoint, Pushed: res.Pushed,
		LeftOut: []saveLeftOut{}, LeftOutHidden: res.LeftOutHidden, LeftOutTotal: res.LeftOutTotal, NotSaved: []string{}}
	for _, c := range res.LeftOut {
		out.LeftOut = append(out.LeftOut, saveLeftOut{Path: c.Path, Change: c.Change, Why: c.Why})
		out.NotSaved = append(out.NotSaved, fmt.Sprintf("%s (%s): %s", c.Path, c.Change, c.Why))
	}
	if res.LeftOutHidden > 0 {
		out.NotSaved = append(out.NotSaved, fmt.Sprintf("%d path(s) the owner hides from reading were left out: no answer names such a path", res.LeftOutHidden))
	}
	if more := res.LeftOutTotal - res.LeftOutHidden - len(res.LeftOut); more > 0 {
		out.NotSaved = append(out.NotSaved, fmt.Sprintf("and %d more protected paths left out, which this answer does not name", more))
	}
	if res.ChangedDuring > 0 {
		out.ChangedDuring = res.ChangedDuring
		out.NotSaved = append(out.NotSaved, fmt.Sprintf("%d path(s) changed in the tree while the save was being made, and are not on the remote", res.ChangedDuring))
	}
	out.NotSaved = append(out.NotSaved, engine.SaveNeverTravels()...)
	return out
}

// saveRefusalOf is the refusal a save's error is, in the daemon's codes.
func saveRefusalOf(err error, res engine.SaveResult) (code, reason, now, next, retry string, details map[string]any) {
	e := fault.As(err)
	if e == nil {
		return "internal", "the save failed", "nothing is known of what was done", "send the save again", "no", nil
	}
	kept := "nothing was committed or sent"
	if res.Head != "" {
		kept = "the workspace's commits are kept, at " + res.Head + ", and nothing more was sent"
		if res.Pushed {
			kept = "the workspace's commits up to " + res.Head + " were sent, and the rest is kept in the workspace"
		}
	}
	switch e.Code {
	case engine.CodeNoRemote:
		return "unavailable.remote", "this workspace has no remote to save to", "nothing was committed or sent", "ask the workspace's owner to name a remote", "no", nil
	case engine.CodeCredential, gitws.CodeCredentialRefused, gitws.CodeCallerCredentialMissing:
		return "needs.credential", "the remote asked for a credential and the request carried none that it accepts", kept,
			"send the save again with a credential made for this workspace's remote", "no", nil
	case gitws.CodeCallerCredentialInvalid:
		return "req.invalid.params", e.Reason, "nothing was done", "send the save again with a credential that fits", "no", map[string]any{"field": "credential"}
	case gitws.CodeCallerCredentialExpired:
		return "unavailable.credential", e.Reason, "nothing was done", "send the save again with a credential made now", "yes", nil
	case gitws.CodePush, gitws.CodeFetch:
		return "unavailable.remote", "the remote could not be reached", kept, "send the save again shortly", "yes", nil
	case gitws.CodePushRejected:
		return "conflict.git", "the remote's branch has commits this workspace lacks, and a save never forces", kept + "; nothing was merged, rebased or forced",
			"ask the workspace's owner to bring the two together", "no", map[string]any{"local_head": res.Head}
	case gitws.CodeProtected:
		return "auth.forbidden.write", "the commits to be sent carry paths the engine never sends", kept, "ask the workspace's owner to push this branch", "no", nil
	}
	return "conflict.git", e.Reason, kept, "read the reason", "no", nil
}

// asOlder makes a result as Workspace v0.12.0's route gave it: the paths the owner hides from
// reading are in left_out beside the protected ones, with the words the engine then gave, and
// there is no left_out_hidden. (The stand-in knows a hidden path by the literal names of its
// DenyRead globs that exist in the tree.)
func (d *Daemon) asOlder(out *saveResultWire) {
	hidden := out.LeftOutHidden
	for _, g := range d.cfg.DenyRead {
		if strings.ContainsAny(g, "*?[") || hidden == 0 {
			continue
		}
		if _, err := os.Stat(filepath.Join(d.Root(), g)); err == nil {
			out.LeftOut = append(out.LeftOut, saveLeftOut{Path: g, Change: "added",
				Why: fmt.Sprintf("the workspace's owner hides it from reading (deny_read %q), so the workspace never commits or pushes it", g)})
			out.NotSaved = append(out.NotSaved, g+" (added): the workspace's owner hides it from reading")
		}
	}
	out.LeftOutHidden = 0
}
