package script

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/loaapp/arbor/domain"
)

// The sandbox's cutpoints (model.md §2.12 "Intercepts"): a module method a
// handler, a hook or receive calls through ctx.use (module:<name>.<method>)
// and an arbor:http call to a host (http:<host>) are answered by the
// session's table where it names them: stub with a value per call, fault
// with the module's unavailable or the call's refusal or timeout; live (or
// no row) reaches the real thing. The decision is made on the VM's
// goroutine, when the call is made, so calls are numbered in the order the
// code made them; each call of a row that is not live is noted with the
// step (domain.LedgerEventIntercepted): the answered call's mark, and the
// count the next activation reads back from the actor's own ledger.

// sandboxIntercepts is the session's table as one activation answers it,
// and each row's calls so far.
type sandboxIntercepts struct {
	table  domain.Intercepts
	at     int64 // a fork's position: the origin's notes are not the replay's calls
	counts map[string]int
	loaded bool
}

// Intercepted is a row's decision for one call: the row, with Mode the
// mode that answers this call, and the call's number under the row.
type Intercepted struct {
	Row domain.Intercept
	N   int
}

// Value is a stub's value for the call.
func (i Intercepted) Value() json.RawMessage { return i.Row.Value(i.N) }

// Fault is a fault's failure for the call.
func (i Intercepted) Fault() domain.Fault { return i.Row.FaultOf() }

// intercept decides one call of a sandbox cutpoint (kind CutModule with
// name and method, or CutHTTP with the host as name): ok when a row
// answers it in the real call's place. Call it on the VM's goroutine.
func (a *activation) intercept(kind, name, method string) (Intercepted, bool) {
	if a.icpt == nil {
		f, _ := domain.ForkOf(a.tc.Session.Params)
		a.icpt = &sandboxIntercepts{table: domain.InterceptsOf(a.tc.Session.Params), at: f.At, counts: map[string]int{}}
	}
	st := a.icpt
	if len(st.table) == 0 {
		return Intercepted{}, false
	}
	var row domain.Intercept
	var ok bool
	target := name
	switch kind {
	case domain.CutModule:
		row, ok = st.table.Module(name, method)
		target = name + "." + method
	case domain.CutHTTP:
		row, ok = st.table.HTTP(name)
	}
	if !ok || row.Mode == domain.InterceptLive {
		return Intercepted{}, false
	}
	if !st.loaded {
		st.loaded = true
		a.countIntercepted(st)
	}
	st.counts[row.Cutpoint]++
	k := st.counts[row.Cutpoint]
	if row.Mode == domain.InterceptFault && !row.Faults(k) {
		row.Mode = domain.InterceptLive // a call the fault does not apply to reaches the real thing
	}
	payload, _ := json.Marshal(domain.InterceptedPayload{Cutpoint: row.Cutpoint, Mode: row.Mode, N: k, Target: target})
	ev := domain.LedgerEventInput{Kind: domain.LedgerEventIntercepted, Payload: payload}
	a.fx.publish(ev) // on the VM's goroutine, inside its entry: with the step
	return Intercepted{Row: row, N: k}, row.Mode != domain.InterceptLive
}

// countIntercepted reads the calls each row has seen from the actor's own
// ledger: its intercepted notes past a fork's position.
func (a *activation) countIntercepted(st *sandboxIntercepts) {
	reader, ctx := a.tc.Ledger, a.ctx
	if reader == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	it := reader.From(ctx, 1)
	for {
		e, ok, err := it.Next(ctx)
		if err != nil {
			a.log.WarnContext(ctx, "intercepts: the actor's ledger was not read; the rows count from this activation", slog.Any("error", err))
			return
		}
		if !ok {
			return
		}
		if e.Kind != domain.ActorRecorded || e.Recorded == nil || e.Pos <= st.at {
			continue
		}
		for _, n := range domain.NotesOf(*e.Recorded, domain.LoopNoteType(domain.LedgerEventIntercepted)) {
			var p domain.InterceptedPayload
			if json.Unmarshal(n.Body, &p) == nil && p.Cutpoint != "" {
				st.counts[p.Cutpoint]++
			}
		}
	}
}
