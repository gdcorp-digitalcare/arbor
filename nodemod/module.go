package nodemod

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/usecase"
)

// The surface (docs/2026-10-11-design-node.md §2):
//
//	import { node, isNodeError } from 'arbor:node';
//	await node.stats({ app?, by?, window? });
//	await node.sessions.find({ app?, status?, label?, partition?, limit? });
//	await node.settings.put('assistant', { var: { TONE: 'dry' } });
//
// Where a call takes an app, undefined (or null) is the importing app.
// Each answer is the API's own body for the route, as plain JSON.

// Build is the module's script.HostModule: its exports for one VM.
func (m *Module) Build(h *script.ModuleHost) (map[string]any, error) {
	vm := h.VM
	b := &bound{m: m, h: h, slots: make(chan struct{}, MaxInFlightPerActivation)}
	if h.Session != nil {
		b.self = h.Session.App
		b.policy = domain.ParamsOf(*h.Session).Node
	}
	fn := func(f func(args []sobek.Value) (call, error)) func(sobek.FunctionCall) sobek.Value {
		return func(c sobek.FunctionCall) sobek.Value {
			cl, err := f(c.Arguments)
			if err != nil {
				return vm.ToValue(script.Rejected(vm, asNodeError(err)))
			}
			return vm.ToValue(b.call(cl))
		}
	}
	group := func(fns map[string]func(args []sobek.Value) (call, error)) *sobek.Object {
		o := vm.NewObject()
		for name, f := range fns {
			_ = o.Set(name, fn(f))
		}
		return o
	}
	n := vm.NewObject()
	_ = n.Set("stats", fn(b.stats))
	_ = n.Set("sheet", fn(func(a []sobek.Value) (call, error) { return b.appCall("sheet", a, 0, Node.Sheet) }))
	_ = n.Set("sessions", group(map[string]func([]sobek.Value) (call, error){
		"find":   b.findSessions,
		"get":    func(a []sobek.Value) (call, error) { return b.sessionCall("sessions.get", a, Node.GetSession) },
		"costs":  func(a []sobek.Value) (call, error) { return b.sessionCall("sessions.costs", a, Node.SessionCosts) },
		"ledger": b.ledger,
		"terminate": func(a []sobek.Value) (call, error) {
			return b.sessionCall("sessions.terminate", a, Node.TerminateSession)
		},
	}))
	_ = n.Set("settings", group(map[string]func([]sobek.Value) (call, error){
		"get": b.getSettings,
		"put": b.putSettings,
	}))
	_ = n.Set("prompts", group(map[string]func([]sobek.Value) (call, error){
		"list": func(a []sobek.Value) (call, error) { return b.appCall("prompts.list", a, 0, Node.ListPrompts) },
		"get":  b.getPrompt,
		"put":  b.putPrompt,
		"tag":  b.tagPrompt,
	}))
	_ = n.Set("revisions", group(map[string]func([]sobek.Value) (call, error){
		"publish": b.publishRevision,
		"list":    func(a []sobek.Value) (call, error) { return b.appCall("revisions.list", a, 0, Node.ListRevisions) },
	}))
	_ = n.Set("releases", group(map[string]func([]sobek.Value) (call, error){
		"list": func(a []sobek.Value) (call, error) { return b.appCall("releases.list", a, 0, Node.ListReleases) },
	}))
	_ = n.Set("labels", group(map[string]func([]sobek.Value) (call, error){
		"set":  b.setLabel,
		"list": func(a []sobek.Value) (call, error) { return b.appCall("labels.list", a, 0, Node.ListLabels) },
	}))
	_ = n.Set("drafts", group(map[string]func([]sobek.Value) (call, error){
		"get":     func(a []sobek.Value) (call, error) { return b.appCall("drafts.get", a, 0, Node.GetDraft) },
		"stage":   b.stageDraft,
		"review":  func(a []sobek.Value) (call, error) { return b.appCall("drafts.review", a, 0, Node.ReviewDraft) },
		"publish": b.publishDraft,
		"discard": func(a []sobek.Value) (call, error) { return b.appCall("drafts.discard", a, 0, Node.DiscardDraft) },
	}))
	_ = n.Set("apps", group(map[string]func([]sobek.Value) (call, error){"list": b.listApps}))
	_ = n.Set("nodes", group(map[string]func([]sobek.Value) (call, error){
		"list": func([]sobek.Value) (call, error) {
			return call{method: "nodes.list", args: map[string]any{}, run: func(ctx context.Context, n Node) (any, error) { return n.ListNodes(ctx) }}, nil
		},
	}))
	return map[string]any{
		"node": n,
		"isNodeError": func(c sobek.FunctionCall) sobek.Value {
			obj, ok := c.Argument(0).(*sobek.Object)
			if !ok {
				return vm.ToValue(false)
			}
			mark := obj.Get(nodeErrorMark)
			return vm.ToValue(mark != nil && mark.ToBoolean())
		},
	}, nil
}

// ---- the calls --------------------------------------------------------------

// arg is the i-th argument, undefined when absent.
func arg(a []sobek.Value, i int) sobek.Value {
	if i < len(a) {
		return a[i]
	}
	return sobek.Undefined()
}

func absent(v sobek.Value) bool { return v == nil || sobek.IsUndefined(v) || sobek.IsNull(v) }

// str reads a string argument; absent is "".
func str(a []sobek.Value, i int, field string) (string, error) {
	v := arg(a, i)
	if absent(v) {
		return "", nil
	}
	s, ok := v.Export().(string)
	if !ok {
		return "", invalid(field, field+" is a string")
	}
	return s, nil
}

// required reads a string argument that must be given.
func required(a []sobek.Value, i int, field string) (string, error) {
	s, err := str(a, i, field)
	if err == nil && s == "" {
		err = invalid(field, field+" is required")
	}
	return s, err
}

// appArg is the app argument: absent is the importing app.
func (b *bound) appArg(a []sobek.Value, i int) (string, error) {
	app, err := str(a, i, "app")
	if err != nil || app != "" {
		return app, err
	}
	return b.self, nil
}

// object reads an argument as JSON (JSON.stringify): absent is nil.
func (b *bound) object(a []sobek.Value, i int, field string) (json.RawMessage, error) {
	v := arg(a, i)
	if absent(v) {
		return nil, nil
	}
	vm := b.h.VM
	jsonObj := vm.Get("JSON").ToObject(vm)
	stringify, _ := sobek.AssertFunction(jsonObj.Get("stringify"))
	s, err := stringify(jsonObj, v)
	if err != nil {
		return nil, invalid(field, field+" does not serialize: "+err.Error())
	}
	if sobek.IsUndefined(s) {
		return nil, invalid(field, field+" is not JSON")
	}
	return json.RawMessage(s.String()), nil
}

// options decodes an options argument into out (unknown keys refused).
func (b *bound) options(a []sobek.Value, i int, field string, out any) error {
	raw, err := b.object(a, i, field)
	if err != nil || raw == nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return invalid(field, fmt.Sprintf("%s are not what this call takes: %v", field, err))
	}
	return nil
}

// byName is a use case taking one name (an app, a session id), as a method
// expression of Node (Node.Sheet), bound to the Node when the call runs.
type byName = func(n Node, ctx context.Context, name string) (any, error)

// appCall is a call that takes the app at argument i and nothing else.
func (b *bound) appCall(method string, a []sobek.Value, i int, f byName) (call, error) {
	app, err := b.appArg(a, i)
	if err != nil {
		return call{}, err
	}
	return call{method: method, app: app, args: map[string]any{"app": app},
		run: func(ctx context.Context, n Node) (any, error) { return f(n, ctx, app) }}, nil
}

// sessionCall is a call on the session named by argument 0.
func (b *bound) sessionCall(method string, a []sobek.Value, f byName) (call, error) {
	id, err := required(a, 0, "id")
	if err != nil {
		return call{}, err
	}
	return call{method: method, session: id, args: map[string]any{"id": id},
		run: func(ctx context.Context, n Node) (any, error) { return f(n, ctx, id) }}, nil
}

func (b *bound) stats(a []sobek.Value) (call, error) {
	var o struct {
		App    string `json:"app"`
		By     string `json:"by"`
		Window string `json:"window"`
	}
	if err := b.options(a, 0, "options", &o); err != nil {
		return call{}, err
	}
	q := usecase.StatsQuery{App: o.App, By: o.By, Window: o.Window}
	target := q.App
	switch {
	case q.By == usecase.StatsByApp:
		// the rollup by app spans every app
		q.App, target = "", domain.NodeAnyApp
	case q.By == "":
		q.By = usecase.StatsByRevision
		fallthrough
	default:
		if q.App == "" {
			q.App = b.self
		}
		target = q.App
	}
	return call{method: "stats", app: target, args: map[string]any{"app": q.App, "by": q.By, "window": q.Window},
		run: func(ctx context.Context, n Node) (any, error) { return n.Stats(ctx, q) }}, nil
}

func (b *bound) findSessions(a []sobek.Value) (call, error) {
	var o struct {
		App       string            `json:"app"`
		Status    string            `json:"status"`
		Label     map[string]string `json:"label"`
		Partition string            `json:"partition"`
		Limit     int               `json:"limit"`
	}
	if err := b.options(a, 0, "options", &o); err != nil {
		return call{}, err
	}
	target := o.App
	if target == "" {
		target = b.self
	}
	f := domain.SessionFilter{App: target, Status: domain.SessionStatus(o.Status), Labels: o.Label, Partition: o.Partition, Limit: o.Limit}
	if target == domain.NodeAnyApp {
		f.App = ""
	}
	return call{method: "sessions.find", app: target, args: map[string]any{"app": target, "status": o.Status, "label": o.Label, "partition": o.Partition, "limit": o.Limit},
		run: func(ctx context.Context, n Node) (any, error) { return n.FindSessions(ctx, f) }}, nil
}

func (b *bound) ledger(a []sobek.Value) (call, error) {
	c, err := b.sessionCall("sessions.ledger", a, Node.GetSession) // run replaced below
	if err != nil {
		return call{}, err
	}
	var o struct {
		After int64 `json:"after"`
		Limit int   `json:"limit"`
	}
	if err := b.options(a, 1, "options", &o); err != nil {
		return call{}, err
	}
	id, q := c.session, usecase.ReadLedgerQuery{AfterPos: o.After, Limit: o.Limit}
	c.args["after"], c.args["limit"] = o.After, o.Limit
	c.run = func(ctx context.Context, n Node) (any, error) { return n.SessionLedger(ctx, id, q) }
	return c, nil
}

// settingsKinds are the documents a call may read ("effective" is the three
// merged) and the ones it may write: never the defaults, which a deploy
// writes.
var (
	readKinds  = []string{"effective", string(catalog.SettingsDefaults), string(catalog.SettingsEnvironment), string(catalog.SettingsOverrides)}
	writeKinds = []string{string(catalog.SettingsOverrides), string(catalog.SettingsEnvironment)}
)

func (b *bound) getSettings(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	kind, err := str(a, 1, "kind")
	if err != nil {
		return call{}, err
	}
	if kind == "" {
		kind = "effective"
	}
	if !contains(readKinds, kind) {
		return call{}, invalid("kind", fmt.Sprintf("%q is not a settings kind (%s)", kind, strings.Join(readKinds, ", ")))
	}
	return call{method: "settings.get", app: app, args: map[string]any{"app": app, "kind": kind},
		run: func(ctx context.Context, n Node) (any, error) { return n.GetSettings(ctx, app, kind) }}, nil
}

func (b *bound) putSettings(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	patch, err := b.object(a, 1, "patch")
	if err != nil {
		return call{}, err
	}
	var fields map[string]json.RawMessage
	if patch == nil || json.Unmarshal(patch, &fields) != nil || fields == nil {
		return call{}, invalid("patch", "the patch is an object (RFC 7386: null removes a key)")
	}
	if _, ok := fields["capability"]; ok {
		return call{}, refused("an app's capabilities are its operator's: arbor:node does not write them")
	}
	var o struct {
		Kind    string `json:"kind"`
		Publish *bool  `json:"publish"`
		Note    string `json:"note"`
	}
	if err := b.options(a, 2, "options", &o); err != nil {
		return call{}, err
	}
	if o.Kind == "" {
		o.Kind = string(catalog.SettingsOverrides)
	}
	if !contains(writeKinds, o.Kind) {
		return call{}, invalid("kind", fmt.Sprintf("%q is not a document arbor:node writes (%s)", o.Kind, strings.Join(writeKinds, ", ")))
	}
	cmd := SettingsPut{App: app, Kind: catalog.SettingsKind(o.Kind), Patch: patch, Publish: o.Publish == nil || *o.Publish, Note: o.Note}
	// the record keeps the patch as the API shows a document: a literal
	// credential redacted, a reference as a reference
	return call{method: "settings.put", app: app,
		args: map[string]any{"app": app, "kind": o.Kind, "patch": catalog.RedactSettingsDoc(patch), "publish": cmd.Publish, "note": o.Note},
		run:  func(ctx context.Context, n Node) (any, error) { return n.PutSettings(ctx, cmd) }}, nil
}

func (b *bound) getPrompt(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	id, err := required(a, 1, "id")
	if err != nil {
		return call{}, err
	}
	return call{method: "prompts.get", app: app, args: map[string]any{"app": app, "id": id},
		run: func(ctx context.Context, n Node) (any, error) { return n.GetPrompt(ctx, app, id) }}, nil
}

func (b *bound) putPrompt(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	id, err := required(a, 1, "id")
	if err != nil {
		return call{}, err
	}
	text, err := str(a, 2, "text")
	if err != nil {
		return call{}, err
	}
	cmd := usecase.PutPromptCmd{App: app, ID: id, Text: text}
	return call{method: "prompts.put", app: app, args: map[string]any{"app": app, "id": id, "text": text},
		run: func(ctx context.Context, n Node) (any, error) { return n.PutPrompt(ctx, cmd) }}, nil
}

func (b *bound) tagPrompt(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	id, err := required(a, 1, "id")
	if err != nil {
		return call{}, err
	}
	tag, err := required(a, 2, "tag")
	if err != nil {
		return call{}, err
	}
	version, ok := arg(a, 3).Export().(int64)
	if !ok || version <= 0 {
		return call{}, invalid("version", "version is the prompt version the tag points at (a positive integer)")
	}
	cmd := usecase.TagPromptCmd{App: app, ID: id, Tag: tag, Version: int(version)}
	return call{method: "prompts.tag", app: app, args: map[string]any{"app": app, "id": id, "tag": tag, "version": version},
		run: func(ctx context.Context, n Node) (any, error) { return n.TagPrompt(ctx, cmd) }}, nil
}

func (b *bound) publishRevision(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	var o struct {
		Note    string `json:"note"`
		Release string `json:"release"`
	}
	if err := b.options(a, 1, "options", &o); err != nil {
		return call{}, err
	}
	// strict, as the operator's publish: a release whose requirements the
	// settings do not meet is refused, not recorded as a gap
	cmd := usecase.PublishRevisionCmd{App: app, Release: o.Release, Strict: true, Note: o.Note}
	return call{method: "revisions.publish", app: app, args: map[string]any{"app": app, "note": o.Note, "release": o.Release},
		run: func(ctx context.Context, n Node) (any, error) { return n.PublishRevision(ctx, cmd) }}, nil
}

func (b *bound) setLabel(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	label, err := required(a, 1, "label")
	if err != nil {
		return call{}, err
	}
	rev, ok := arg(a, 2).Export().(int64)
	if !ok || rev <= 0 {
		return call{}, invalid("revision", "revision is a revision's number (a positive integer)")
	}
	cmd := usecase.PutLabelCmd{App: app, Label: label, Revision: int(rev)}
	return call{method: "labels.set", app: app, args: map[string]any{"app": app, "label": label, "revision": rev},
		run: func(ctx context.Context, n Node) (any, error) { return n.PutLabel(ctx, cmd) }}, nil
}

func (b *bound) stageDraft(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	draft, err := b.object(a, 1, "draft")
	if err != nil {
		return call{}, err
	}
	var fields map[string]json.RawMessage
	if draft == nil || json.Unmarshal(draft, &fields) != nil || fields == nil {
		return call{}, invalid("draft", "the draft is an object: {settings, release?, labels?, ingresses?, note?, base_settings, base_revision}")
	}
	recorded := draft
	if s, ok := fields["settings"]; ok {
		fields["settings"] = catalog.RedactSettingsDoc(s)
		recorded, _ = json.Marshal(fields)
	}
	return call{method: "drafts.stage", app: app, args: map[string]any{"app": app, "draft": recorded},
		check: func(ctx context.Context, n Node) error { return sameCapabilities(ctx, n, app, draft) },
		run:   func(ctx context.Context, n Node) (any, error) { return n.StageDraft(ctx, app, draft) }}, nil
}

// sameCapabilities refuses a draft whose settings change the app's
// capabilities: an app's policy is its operator's, never another app's.
func sameCapabilities(ctx context.Context, n Node, app string, draft json.RawMessage) error {
	var d struct {
		Settings struct {
			Capabilities map[string]domain.CapabilityPolicy `json:"capability"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(draft, &d); err != nil {
		return invalid("draft", "the draft does not decode: "+err.Error())
	}
	live, err := n.Capabilities(ctx, app)
	if err != nil {
		return err
	}
	want, _ := json.Marshal(orNone(live))
	got, _ := json.Marshal(orNone(d.Settings.Capabilities))
	if string(want) != string(got) {
		return refused("an app's capabilities are its operator's: a draft staged through arbor:node keeps them as they are (" + string(want) + ")")
	}
	return nil
}

func orNone(m map[string]domain.CapabilityPolicy) map[string]domain.CapabilityPolicy {
	if m == nil {
		return map[string]domain.CapabilityPolicy{}
	}
	return m
}

func (b *bound) publishDraft(a []sobek.Value) (call, error) {
	app, err := b.appArg(a, 0)
	if err != nil {
		return call{}, err
	}
	var o struct {
		Note string `json:"note"`
	}
	if err := b.options(a, 1, "options", &o); err != nil {
		return call{}, err
	}
	cmd := usecase.PublishDraftCmd{App: app, Note: o.Note}
	return call{method: "drafts.publish", app: app, args: map[string]any{"app": app, "note": o.Note},
		run: func(ctx context.Context, n Node) (any, error) { return n.PublishDraft(ctx, cmd) }}, nil
}

// listApps lists the apps the policy reaches: every app with *, else the
// listing filtered to the apps it names.
func (b *bound) listApps([]sobek.Value) (call, error) {
	policy := b.policy
	self := b.self
	return call{method: "apps.list", args: map[string]any{}, run: func(ctx context.Context, n Node) (any, error) {
		out, err := n.ListApps(ctx)
		if err != nil || policy == nil || contains(policy.Apps, domain.NodeAnyApp) {
			return out, err
		}
		raw, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		var list struct {
			Apps []json.RawMessage `json:"apps"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		kept := []json.RawMessage{}
		for _, a := range list.Apps {
			var head struct {
				App string `json:"app"`
			}
			if json.Unmarshal(a, &head) == nil && policy.Reaches(self, head.App) {
				kept = append(kept, a)
			}
		}
		return struct {
			Apps []json.RawMessage `json:"apps"`
		}{kept}, nil
	}}, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
