package nodemod

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/grafana/sobek"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/telemetry"
)

// bound is the module bound to one VM.
type bound struct {
	m      *Module
	h      *script.ModuleHost
	self   string             // the importing app (the session's)
	policy *domain.NodePolicy // the session's pin; nil: no policy, every call refused
	slots  chan struct{}      // this activation's calls in flight
}

// call is one call made ready on the VM's goroutine: the arguments read
// and checked, nothing run.
type call struct {
	method string
	// app is the app the call acts on (NodeAnyApp for one across every
	// app); "" for a session's call until the session's app is read, and
	// for a call on no app (nodes.list, apps.list: filtered by the
	// policy).
	app     string
	session string
	// args are the call's arguments as recorded: what the key hashes, and
	// what the entry shows (a settings patch's literal credentials
	// redacted).
	args map[string]any
	// check runs before the call and is not recorded (a read the policy
	// needs); nil for none.
	check func(ctx context.Context, n Node) error
	run   func(ctx context.Context, n Node) (any, error)
}

// entry is a call's record (script.HostCalls.Record stamps role, module,
// key and n): what it was asked and what it answered, inline or as an
// artifact, or why it failed.
type entry struct {
	Method    string                `json:"method"`
	App       string                `json:"app,omitempty"`
	Session   string                `json:"session,omitempty"`
	Args      map[string]any        `json:"args"`
	MS        int64                 `json:"ms"`
	Result    json.RawMessage       `json:"result,omitempty"`
	ResultRef string                `json:"resultRef,omitempty"`
	Error     *domain.ExchangeError `json:"error,omitempty"`
}

// Key is a call's identity for replay: the method and the SHA-256 of its
// arguments in canonical JSON (keys sorted, at every depth), so the same
// call made again in a resumed turn finds its record whatever order the
// script wrote its options in.
func Key(method string, args map[string]any) (string, error) {
	canon, err := canonical(args)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return method + " " + hex.EncodeToString(sum[:]), nil
}

// canonical is v as JSON with every object's keys sorted (encoding/json
// sorts a map's), numbers kept as written.
func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, err
	}
	return json.Marshal(tree)
}

// refusal is the policy's answer to a call before anything runs: nil, or
// why not. app is the app it acts on ("" for none).
func (b *bound) refusal(method, app string) error {
	if b.policy == nil {
		return refused("this session has no arbor:node policy: the environment states one (capability.arbor:node with scopes and apps)")
	}
	m, ok := Methods()[method]
	if !ok {
		return nodeError{domain.Internal("arbor:node", fmt.Errorf("no method %s", method))}
	}
	id := domain.NodeIdentity(b.self, *b.policy)
	if !id.Holds(m.Scope) {
		return forbidden(fmt.Sprintf("%s needs scope %q; this app's arbor:node policy gives %s", method, m.Scope, scopeList(b.policy.Scopes)))
	}
	if app == "" {
		return nil
	}
	if app == domain.NodeAnyApp {
		if !contains(b.policy.Apps, domain.NodeAnyApp) {
			return refused(fmt.Sprintf("%s across every app needs apps [\"*\"]; this app's arbor:node policy names %s", method, appList(b.policy.Apps)))
		}
		return nil
	}
	if !b.policy.Reaches(b.self, app) {
		return refused(fmt.Sprintf("arbor:node may not act on app %s: this app's policy names %s", app, appList(b.policy.Apps)))
	}
	if m.Structural && app == b.self {
		return refused(fmt.Sprintf("%s changes an app's structure, which only another app may do: an app may tune itself (settings, prompts), not its own code or labels", method))
	}
	return nil
}

func scopeList(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

func appList(a []string) string {
	if len(a) == 0 {
		return "no app"
	}
	return strings.Join(a, ", ")
}

// call makes one call: refused, numbered and keyed on the VM's goroutine,
// replayed from the record or run off it.
func (b *bound) call(c call) *sobek.Promise {
	vm, calls := b.h.VM, b.h.Calls
	if calls == nil || b.h.Session == nil || b.m.cfg.Node == nil {
		return script.Rejected(vm, nodeError{domain.Unavailable("arbor:node calls run inside a hook or a tool handler of a session, not while the bundle loads", nil)})
	}
	if err := b.refusal(c.method, c.app); err != nil {
		return script.Rejected(vm, err)
	}
	key, err := Key(c.method, c.args)
	if err != nil {
		return script.Rejected(vm, asNodeError(err))
	}
	site := calls.Site(Name, key)
	return b.h.Async(func(ctx context.Context) (any, error) {
		if site.Recorded != nil {
			return b.replay(ctx, c, site)
		}
		return b.live(ctx, c, site)
	})
}

// live runs a call and records it.
func (b *bound) live(ctx context.Context, c call, site script.HostSite) (any, error) {
	calls, n := b.h.Calls, b.m.cfg.Node
	ctx, span := b.m.cfg.Tracer.Start(ctx, telemetry.SpanNodeCall, trace.WithSpanKind(trace.SpanKindInternal), trace.WithAttributes(b.attrs(c, site)...))
	defer span.End()
	fail := func(err error) (any, error) {
		err = asNodeError(err)
		span.SetStatus(codes.Error, domain.CodeOf(err))
		span.SetAttributes(telemetry.KeyErrorType.String(domain.CodeOf(err)))
		return nil, err
	}
	// a cap reached on a counter the call declares refuses it before it
	// runs (docs/2026-10-04-design-kernel.md §7)
	if err := calls.Allows(domain.NodeCounters(c.method)...); err != nil {
		return fail(err)
	}
	ctx = domain.WithIdentity(ctx, domain.NodeIdentity(b.self, *b.policy))
	if c.session != "" {
		app, err := n.SessionApp(ctx, c.session)
		if err != nil {
			return fail(err)
		}
		if err := b.refusal(c.method, app); err != nil {
			return fail(err)
		}
		c.app = app
		span.SetAttributes(telemetry.KeyNodeApp.String(app))
	}
	if c.check != nil {
		if err := c.check(ctx, n); err != nil {
			return fail(err)
		}
	}
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	case <-ctx.Done():
		return fail(domain.Unavailable("the call waited for a free slot past its deadline", ctx.Err()).WithRetryable(true))
	}
	calls.Active()
	began := b.h.Clock.Now()
	out, err := c.run(ctx, n)
	calls.Active()
	took := b.h.Clock.Now().Sub(began)
	if err != nil && ctx.Err() != nil {
		return fail(err) // the turn was cut: nothing to record
	}
	ent := entry{Method: c.method, App: c.app, Session: c.session, Args: c.args, MS: took.Milliseconds()}
	var result json.RawMessage
	if err != nil {
		ent.Error = recordedError(err)
	} else {
		if result, err = json.Marshal(out); err != nil {
			return fail(err)
		}
		if ent.Result, ent.ResultRef, err = b.store(ctx, result); err != nil {
			return fail(err)
		}
	}
	raw, merr := json.Marshal(ent)
	if merr != nil {
		return fail(merr)
	}
	if rerr := calls.Record(ctx, site, raw, domain.NodeMeter(c.method)); rerr != nil {
		span.RecordError(rerr)
		return nil, rerr // conflict.turn_final among them: the bridge cuts the handler
	}
	if ent.Error != nil {
		return fail(err)
	}
	return script.JSONResult(result), nil
}

// store is how the record keeps an answer: inline up to InlineBytes, else
// an artifact of the session (when the node keeps artifacts).
func (b *bound) store(ctx context.Context, result json.RawMessage) (json.RawMessage, string, error) {
	if len(result) <= InlineBytes || b.m.cfg.Artifacts == nil {
		return result, "", nil
	}
	art, err := b.m.cfg.Artifacts.Put(ctx, b.h.Session.ID, ResultMIME, result, "arbor:node", b.h.Clock.Now())
	if err != nil {
		return nil, "", fmt.Errorf("store the answer: %w", err)
	}
	return nil, art.Ref, nil
}

// replay answers a call from the unfinished turn's record: nothing runs,
// is counted or is committed.
func (b *bound) replay(ctx context.Context, c call, site script.HostSite) (any, error) {
	ctx, span := b.m.cfg.Tracer.Start(ctx, telemetry.SpanNodeCall, trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(append(b.attrs(c, site), telemetry.KeyNodeReplayed.String("resume"))...))
	defer span.End()
	var ent entry
	if err := json.Unmarshal(site.Recorded, &ent); err != nil {
		return nil, asNodeError(fmt.Errorf("the record of %s does not decode: %w", c.method, err))
	}
	if ent.Error != nil {
		span.SetStatus(codes.Error, ent.Error.Code)
		return nil, fromRecord(ent.Error)
	}
	if ent.ResultRef != "" {
		if b.m.cfg.Artifacts == nil {
			return nil, asNodeError(errors.New("the record of " + c.method + " is an artifact and this node keeps none"))
		}
		_, data, err := b.m.cfg.Artifacts.Get(ctx, b.h.Session.ID, ent.ResultRef)
		if err != nil {
			return nil, asNodeError(fmt.Errorf("read the recorded answer %s: %w", ent.ResultRef, err))
		}
		return script.JSONResult(data), nil
	}
	return script.JSONResult(ent.Result), nil
}

// attrs are the span's attributes: the facets, the method, the app.
func (b *bound) attrs(c call, site script.HostSite) []attribute.KeyValue {
	agent := b.h.Calls.Agent()
	f := telemetry.Facets{SessionID: b.h.Session.ID, AgentID: agent.ID, AgentParentID: agent.ParentID, DefinitionURN: agent.DefinitionURN,
		Epoch: agent.Epoch, Step: b.h.Calls.Step(), BundleApp: b.self}
	out := append(f.Attributes(), telemetry.KeyNodeMethod.String(c.method))
	if c.app != "" {
		out = append(out, telemetry.KeyNodeApp.String(c.app))
	}
	if site.ToolCallID != "" {
		out = append(out, telemetry.KeyToolCallID.String(site.ToolCallID))
	}
	return out
}
