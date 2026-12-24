package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
)

// The recorded-host-call seam (docs/2026-10-10-design-http.md §6): what a host module
// that reaches outside (arbor:http) needs to make each of its calls a
// recorded call of its own, without a ctx.call wrapper and without knowing
// how the step commits.
//
//   - In a receive or a hook (no tool call in scope) a call is one step
//     entry of role "host" (roleHost), committed at once as a checkpoint
//     that always commits (CheckpointOpts{Call: true}), with the counters
//     it adds. A resumed turn finds the unfinished turn's host entries
//     (hostRecordsOf) and hands each back to the call that made it, matched
//     by module, key and the key's occurrence in the turn: leniently, so a
//     call with no record runs live, and a record nothing matched is
//     logged.
//   - In a tool handler the tool call is the record (as for a Go tool): the
//     entry is an event "<module>.exchange" on the call's handle and the
//     counters go on the handle (domain.StepCall.Count); both commit with
//     the tool's result. Nothing is replayed: a crash mid-handler leaves
//     the call to the loop's resume rule, which reads the tool's
//     annotations (ToolDef.annotations).
//
// Role "host" is not "call": resumeOf keeps building the strict ctx.call
// queue from "call" entries alone, so a host call made inside a ctx.call's
// fn never desynchronizes it.

const roleHost = "host"

// HostSite is where one host call was made: captured on the VM's goroutine
// when the call is made (HostCalls.Site), before anything runs off it.
type HostSite struct {
	Module string
	Key    string
	// N is the occurrence of Key in the turn (in the tool call, inside a
	// tool handler), from 1, counted when the call is made: two calls under
	// Promise.all get 1 and 2 whichever finishes first.
	N int
	// ToolCallID is the tool call the call was made in; "" in a receive or
	// a hook.
	ToolCallID string
	// Recorded is the unfinished turn's entry for this call, when the turn
	// resumes one that made it: the call returns what it recorded and
	// sends nothing. Nil otherwise (and always in a tool handler).
	Recorded json.RawMessage
	scope    *callScope
}

// InTool says the call was made in a tool handler.
func (s HostSite) InTool() bool { return s.scope != nil }

// HostCalls is the activation's side of the seam, on ModuleHost.Calls; nil
// while the bundle loads for a build (no session, no step).
type HostCalls struct{ a *activation }

// hostRecord is one host entry of an unfinished turn.
type hostRecord struct {
	n    int
	raw  json.RawMessage
	used bool
}

// hostEntryHead is what the seam reads of a host entry.
type hostEntryHead struct {
	Role   string `json:"role"`
	Module string `json:"module"`
	Key    string `json:"key"`
	N      int    `json:"n"`
}

// hostRecordsOf collects an unfinished turn's host entries by module and
// key, in the order committed.
func hostRecordsOf(steps []domain.TurnStep) map[string][]*hostRecord {
	var out map[string][]*hostRecord
	for _, s := range steps {
		var entries []json.RawMessage
		if json.Unmarshal(s.Entries, &entries) != nil {
			continue
		}
		for _, raw := range entries {
			var h hostEntryHead
			if json.Unmarshal(raw, &h) != nil || h.Role != roleHost || h.Module == "" {
				continue
			}
			if out == nil {
				out = map[string][]*hostRecord{}
			}
			k := hostRecordKey(h.Module, h.Key)
			out[k] = append(out[k], &hostRecord{n: h.N, raw: raw})
		}
	}
	return out
}

func hostRecordKey(module, key string) string { return module + "\x00" + key }

// Site numbers a call and finds its record. Call it on the VM's goroutine
// (from the module's exported function), never from inside Async.
func (h *HostCalls) Site(module, key string) HostSite {
	a := h.a
	s := HostSite{Module: module, Key: key, scope: a.scope}
	k := hostRecordKey(module, key)
	if sc := a.scope; sc != nil {
		if sc.hostN == nil {
			sc.hostN = map[string]int{}
		}
		sc.hostN[k]++
		s.N, s.ToolCallID = sc.hostN[k], sc.call.ID()
		return s
	}
	if a.hostN == nil {
		a.hostN = map[string]int{}
	}
	a.hostN[k]++
	s.N = a.hostN[k]
	for _, r := range a.hostRecords[k] {
		if !r.used && r.n == s.N {
			r.used, s.Recorded = true, r.raw
			return s
		}
	}
	for rk, rs := range a.hostRecords {
		if !strings.HasPrefix(rk, module+"\x00") {
			continue
		}
		for _, r := range rs {
			if !r.used {
				// lenient (docs/2026-10-10-design-http.md §8 Q8): the call runs live; the
				// record the resumed turn made and nothing asks for is noted
				a.log.WarnContext(a.ctx, "a resumed turn's host call has no record; it runs live, and a record of the unfinished turn matched no call",
					slog.String("module", module), slog.String("key", key), slog.Int("n", s.N), slog.String("unmatched", strings.TrimPrefix(rk, module+"\x00")))
				return s
			}
		}
	}
	return s
}

// Intercept is the session's table's decision for one call of a sandbox
// cutpoint (model.md §2.12 "Intercepts"; kind domain.CutHTTP with the host
// as name, or domain.CutModule with the module and the method): ok when a
// row answers it in the real call's place (a stub's value, a fault's
// failure). The call is numbered and noted with the step. Call it on the
// VM's goroutine, after Site.
func (h *HostCalls) Intercept(kind, name, method string) (Intercepted, bool) {
	return h.a.intercept(kind, name, method)
}

// Allows says a call declaring counters may run (domain.MeterView.Allows):
// nil, or conflict.cap_refused.
func (h *HostCalls) Allows(counters ...string) error { return h.a.meter().Allows(counters...) }

// Headroom is how much of counter the tightest refuse or stop threshold
// still allows; ok is false when none applies.
func (h *HostCalls) Headroom(counter string) (int64, bool) { return h.a.meter().Headroom(counter) }

// Active tells the stall watchdog the turn is busy (a slow call is not a
// stalled one).
func (h *HostCalls) Active() { h.a.tc.MarkActive() }

// Agent is the actor the call is made for.
func (h *HostCalls) Agent() domain.Agent { return h.a.tc.Agent }

// Batch is the messages the activation consumes: the ones that woke this
// turn. A module that attributes an act to a message (arbor:relay's
// decision) accepts only one of them.
func (h *HostCalls) Batch() []domain.Message { return h.a.tc.Batch }

// Step is the step in flight.
func (h *HostCalls) Step() int { return h.a.step }

// CallID is a stable id for the call, the same when a crashed turn or a
// re-run tool handler makes it again: the tool call's id and the call's
// number in it, else the turn's (the agent and the first message of its
// batch) with the key and its occurrence, as ctx.use's ids are made
// (resources.go).
func (h *HostCalls) CallID(s HostSite) string {
	if s.scope != nil {
		return "tool:" + s.ToolCallID + "/" + s.Module + "/" + strconv.Itoa(s.N)
	}
	a, first := h.a, ""
	switch {
	case len(a.batch) > 0:
		first = a.batch[0].ID
	case len(a.tc.Batch) > 0:
		first = a.tc.Batch[0].ID
	}
	return "turn:" + a.tc.Agent.ID + ":" + first + "/" + s.Key + "/" + strconv.Itoa(s.N)
}

// ActedFor is the subject of the participant the activation's actor acts
// for (its principal), what a call it makes records as acted_for; "" for
// the app.
func (h *HostCalls) ActedFor() string { return h.a.actedFor() }

// Session is the activation's session (its participants among it).
func (h *HostCalls) Session() domain.Session { return h.a.tc.Session }

// Hold holds the tool call the host call at s was made in (a connection's
// authorization, domain.ConnectionNeeded; docs/2026-11-10-design-connections.md §6):
// whatever the handler then returns or throws, the call is held, and runs
// again once answered. It says false outside a tool handler: a receive or
// a hook has no call to hold, and the host call fails instead.
func (h *HostCalls) Hold(s HostSite, hold *domain.Hold) bool {
	if s.scope == nil || hold == nil {
		return false
	}
	h.a.withFX(func() { s.scope.hold = hold })
	return true
}

// actedFor is the subject of the participant the actor acts for; "" for
// the app.
func (a *activation) actedFor() string { return a.tc.Session.PrincipalSubject(a.tc.Agent.Principal) }

// Record commits one call: fields (a JSON object, the module's own) become
// the entry, stamped with role, module, key and n, and m is what it adds
// to the meter. In a receive or a hook the entry is a step of its own (a
// checkpoint that always commits); without the runtime's checkpoints it
// rides with the step. In a tool handler it is an event
// "<module name>.exchange" on the call's handle and m goes on the handle.
// A call that was replayed records nothing: do not call Record for it.
func (h *HostCalls) Record(ctx context.Context, s HostSite, fields json.RawMessage, m domain.Meter) error {
	a := h.a
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(fields, &obj); err != nil || obj == nil {
		return errors.New("host record: the entry must be a JSON object")
	}
	for k, v := range map[string]any{"role": roleHost, "module": s.Module, "key": s.Key, "n": s.N} {
		raw, _ := json.Marshal(v)
		obj[k] = raw
	}
	if raw, ok := obj["acted_for"]; ok {
		// the module's own word: a credentialed call acted for whom its
		// credential's holder is (docs/2026-11-10-design-connections.md §7), no one
		// for the app's
		if string(raw) == `""` || string(raw) == "null" {
			delete(obj, "acted_for")
		}
	} else if sub := a.actedFor(); sub != "" {
		// a call made for a participant says so (docs/2026-11-10-design-connections.md §1)
		obj["acted_for"], _ = json.Marshal(sub)
	}
	entry, err := json.Marshal(obj)
	if err != nil {
		return fmt.Errorf("host record: %w", err)
	}
	if sc := s.scope; sc != nil {
		kind := strings.TrimPrefix(s.Module, ModulePrefix) + ".exchange"
		if err := sc.call.RecordEvent(kind, entry); err != nil {
			return fmt.Errorf("host record: %w", err)
		}
		if counter, ok := sc.call.(interface{ Count(domain.Meter) }); ok && len(m) > 0 {
			counter.Count(m)
		}
		return nil
	}
	if a.tc.Checkpoint == nil {
		a.withFX(func() { a.fx.entries = append(a.fx.entries, entry) })
		a.fx.addMeter(m)
		return nil
	}
	recorded, _ := json.Marshal([]json.RawMessage{entry})
	if err := a.gatedCheckpoint(ctx, ctx, a.tc.Checkpoint, domain.Step{Recorded: recorded, Meter: m.Clone()}, domain.CheckpointOpts{Call: true}); err != nil {
		return fmt.Errorf("record %s: %w", s.Module, err)
	}
	return nil
}

// ---- values across the boundary --------------------------------------------------

// JSONResult is what an Async op may return to settle its promise with a
// plain JS value: the JSON is parsed on the VM (JSON.parse), so the script
// gets ordinary objects and arrays, not wrapped Go maps.
type JSONResult json.RawMessage

// ScriptError is an error that carries properties the script reads off
// the rejection or exception (a host module's error code, say).
type ScriptError interface {
	error
	ScriptProps() map[string]any
}

// ErrorValue is err as the script sees it: a GoError (the Go error behind
// it, as every host failure crosses), with err's ScriptProps set on it
// when it has any.
func ErrorValue(vm *sobek.Runtime, err error) *sobek.Object {
	obj := vm.NewGoError(err)
	var se ScriptError
	if errors.As(err, &se) {
		for k, v := range se.ScriptProps() {
			_ = obj.Set(k, v)
		}
	}
	return obj
}

// Rejected is a promise already rejected with err (ErrorValue): what a
// host module's async function returns when it refuses a call before
// anything runs.
func Rejected(vm *sobek.Runtime, err error) *sobek.Promise {
	p, _, reject := vm.NewPromise()
	_ = reject(ErrorValue(vm, err))
	return p
}

// settleValue is out as the VM's value: a JSONResult parsed, anything else
// as vm.ToValue gives it.
func settleValue(vm *sobek.Runtime, out any) (sobek.Value, error) {
	j, ok := out.(JSONResult)
	if !ok {
		return vm.ToValue(out), nil
	}
	jsonObj := vm.Get("JSON").ToObject(vm)
	parse, ok := sobek.AssertFunction(jsonObj.Get("parse"))
	if !ok {
		return nil, errors.New("JSON.parse unavailable")
	}
	if len(j) == 0 {
		return sobek.Undefined(), nil
	}
	return parse(jsonObj, vm.ToValue(string(j)))
}
