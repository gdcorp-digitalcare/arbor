package loop_test

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/store/memory"
)

// ---- a gateway whose calls can be held in flight ----------------------------------

// holding wraps the scripted gateway: a held call streams its deltas, says
// so on held, and blocks until released (then the scripted gateway answers
// it) or until its ctx is cancelled (then it fails with the ctx's error,
// as the real gateway does). A cancelled call never reaches the script.
type holding struct {
	inner   loop.Generator
	mu      sync.Mutex
	n       int
	hold    map[int][]string // call number (1-based) -> deltas streamed before it blocks
	held    chan int
	release chan struct{}
}

func newHolding() *holding {
	return &holding{hold: map[int][]string{}, held: make(chan int, 8), release: make(chan struct{})}
}

func (b *holding) Generate(ctx context.Context, policy domain.ModelPolicy, req model.Request) iter.Seq2[model.Event, error] {
	b.mu.Lock()
	b.n++
	n := b.n
	deltas, hold := b.hold[n]
	b.mu.Unlock()
	if !hold {
		return b.inner.Generate(ctx, policy, req)
	}
	return func(yield func(model.Event, error) bool) {
		if !yield(model.Event{Type: model.EventStarted}, nil) {
			return
		}
		for _, d := range deltas {
			if !yield(model.Event{Type: model.EventTextDelta, Delta: d}, nil) {
				return
			}
		}
		b.held <- n
		select {
		case <-b.release:
		case <-ctx.Done():
			yield(model.Event{}, ctx.Err())
			return
		}
		for ev, err := range b.inner.Generate(ctx, policy, req) {
			if !yield(ev, err) {
				return
			}
		}
	}
}

// escalating is a harness whose agent's wake module says policy, whose
// generator holds calls, and whose turn listens on sig and drains queue.
type escalating struct {
	*harness
	gen    *holding
	sig    chan domain.Interrupt
	mu     sync.Mutex
	queue  []domain.Message // what the next Drain returns
	drains int
}

func newEscalating(t *testing.T, wake string, sigBuffer int, mod ...func(*loop.Config)) *escalating {
	t.Helper()
	gen := newHolding()
	mods := append([]func(*loop.Config){func(c *loop.Config) {
		gen.inner = c.Generator
		c.Generator = gen
	}}, mod...)
	h := newHarness(t, mods...)
	h.agent.Modules[domain.ModuleWake] = json.RawMessage(wake)
	return &escalating{harness: h, gen: gen, sig: make(chan domain.Interrupt, sigBuffer)}
}

// arrive queues m for the next drain: it became due.
func (e *escalating) arrive(m domain.Message) {
	e.mu.Lock()
	e.queue = append(e.queue, m)
	e.mu.Unlock()
}

func (e *escalating) drained() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.drains
}

func (e *escalating) tc(due ...domain.Message) domain.Activation {
	return e.turn(due, func(tc *domain.Activation) {
		tc.Interrupts = e.sig
		tc.Drain = func(context.Context) []domain.Message {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.drains++
			out := e.queue
			e.queue = nil
			return out
		}
	})
}

// start runs the turn on its own goroutine.
func (e *escalating) start(req domain.LoopRequest) <-chan domain.LoopResult {
	done := make(chan domain.LoopResult, 1)
	go func() {
		res, err := e.engine.Run(context.Background(), req)
		assert.NoError(e.t, err)
		done <- res
	}()
	return done
}

func committedEvents(cs []checkpoint, kind string) []json.RawMessage {
	var out []json.RawMessage
	for _, c := range cs {
		for _, ev := range append(append([]domain.LedgerEventInput(nil), c.events...), notedFacts(c.notes)...) {
			if ev.Kind == kind {
				out = append(out, ev.Payload)
			}
		}
	}
	return out
}

func auditHas(res domain.LoopResult, event string) bool {
	for _, raw := range res.Audit {
		var head struct {
			Event string `json:"event"`
		}
		if json.Unmarshal(raw, &head) == nil && head.Event == event {
			return true
		}
	}
	return false
}

const (
	redirectWake  = `{"mergeMidTurn":true,"maxSteps":25,"onNewMessage":"redirect"}`
	interruptWake = `{"mergeMidTurn":true,"maxSteps":25,"onNewMessage":"interrupt"}`
)

// ---- steer --------------------------------------------------------------------------

// Steer is today's behaviour: with no Interrupts a turn never cancels
// anything, and a mid-turn message merges at the next boundary
// (TestDrainedMessagesReachTheNextCall covers the merge itself).
func TestSteerNeverCancelsTheCall(t *testing.T) {
	e := newEscalating(t, `{"mergeMidTurn":true,"onNewMessage":"steer"}`, 1)
	e.gen.hold[1] = []string{"Hel"}
	e.gw.plan = []reply{{text: "Hello."}}
	tc := e.tc(e.msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	tc.Interrupts = nil // the runtime gives a steer turn none
	done := e.start(e.request(tc))
	<-e.gen.held
	e.arrive(e.msg(2, domain.KindUserMsg, `{"text":"also"}`))
	e.gen.release <- struct{}{}
	res := <-done
	assert.Equal(t, "Hello.", res.Reply)
	assert.Empty(t, committedEvents(e.checkpoints, domain.LedgerEventRedirect))
	assert.Equal(t, 0, e.drained(), "a final answer ends the turn; the message waits for the next")
}

// ---- redirect -----------------------------------------------------------------------

// A message that arrives while the model call is in flight cancels only that
// call: nothing of it is journaled, what streamed is retracted (reason
// redirected), the message is drained and the call is made again with it.
// The redirect is a ledger event {seq, call} committed with the call made
// again, and the cancelled attempt is its own cost record, unpriced.
func TestARedirectCancelsTheCallAndMakesItAgainWithTheMessage(t *testing.T) {
	e := newEscalating(t, redirectWake, 0)
	e.gen.hold[1] = []string{"The capital of Fra"}
	e.gw.plan = []reply{{text: "Lyon is not the capital; Paris is."}}
	done := e.start(e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"capital of France?"}`))))

	require.Equal(t, 1, <-e.gen.held)
	e.arrive(e.msg(2, domain.KindUserMsg, `{"text":"wait, is it Lyon?"}`))
	e.sig <- domain.Interrupt{Seq: 2, Kind: domain.KindUserMsg}
	res := <-done

	assert.Equal(t, "Lyon is not the capital; Paris is.", res.Reply)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Equal(t, 1, res.Calls, "the cancelled call answered nothing")
	reqs := e.gw.requests()
	require.Len(t, reqs, 1, "the script saw only the call made again")
	assert.Equal(t, []string{"capital of France?", "wait, is it Lyon?"}, texts(reqs[0].Items[:2]), "with the new message appended")

	items := e.journaled()
	assert.Equal(t, []string{"user", "user", "assistant"}, kinds(items), "nothing of the cancelled call")
	require.Len(t, e.checkpoints, 1)
	redirects := committedEvents(e.checkpoints, domain.LedgerEventRedirect)
	require.Len(t, redirects, 1)
	assert.JSONEq(t, `{"seq":2,"call":1}`, string(redirects[0]))
	assert.EqualValues(t, 2, e.checkpoints[0].meter.Get(domain.CounterModelCalls), "the cut call counts beside the one made again")
	assert.EqualValues(t, 2, e.checkpoints[0].meter.Get(domain.CounterUnpricedCalls), "the cut call billed but never itemized: unpriced, not zero (the call made again too: this gateway prices nothing)")
	// both calls are named on the step's calls: the one that answered by
	// its item, the cut one by its cost record (a note), unpriced
	calls := e.checkpoints[0].calls()
	require.Len(t, calls, 2, "the call that answered and the cut one")
	assert.Equal(t, "base-model", calls[0].Name)
	assert.Equal(t, domain.CostCall{Kind: domain.CostKindLLM, Name: "base-model (redirected)", Cost: domain.Unpriced()}, calls[1])

	require.Len(t, domain.SentOutbox(res.Send), 1)
	assert.Equal(t, "retract", domain.SentOutbox(res.Send)[0].Kind)
	assert.JSONEq(t, `{"text":"The capital of Fra","chars":18,"reason":"redirected","epoch":3}`, string(domain.SentOutbox(res.Send)[0].Payload))
	assert.True(t, auditHas(res, "model.redirected"))
	assert.True(t, auditHas(res, "reply.retracted"))
}

// Nothing streamed, nothing to retract.
func TestARedirectBeforeAnyDeltaRetractsNothing(t *testing.T) {
	e := newEscalating(t, redirectWake, 0)
	e.gen.hold[1] = nil
	e.gw.plan = []reply{{text: "ok"}}
	done := e.start(e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"a"}`))))
	<-e.gen.held
	e.arrive(e.msg(2, domain.KindUserMsg, `{"text":"b"}`))
	e.sig <- domain.Interrupt{Seq: 2, Kind: domain.KindUserMsg}
	res := <-done
	assert.Empty(t, domain.SentOutbox(res.Send))
	assert.Len(t, committedEvents(e.checkpoints, domain.LedgerEventRedirect), 1)
}

// A redirect while a tool runs degrades to steer: the tool is never killed
// to deliver guidance; the message merges at the next boundary.
func TestARedirectDuringAToolIsSteer(t *testing.T) {
	e := newEscalating(t, redirectWake, 1)
	started := make(chan string, 1)
	g := gate{name: "lookup", started: started, release: make(chan struct{})}
	e.gw.plan = []reply{{calls: []domain.Item{call("c1", "lookup", `{}`)}}, {text: "done"}}
	req := e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"look it up"}`)))
	req.Tools = append(req.Tools, g.tool())
	done := e.start(req)

	<-started
	e.arrive(e.msg(2, domain.KindUserMsg, `{"text":"and hurry"}`))
	e.sig <- domain.Interrupt{Seq: 2, Kind: domain.KindUserMsg}
	close(g.release)
	res := <-done

	assert.Equal(t, "done", res.Reply)
	items := e.journaled()
	assert.Equal(t, []string{"user", "function_call", "function_call_result", "user", "assistant"}, kinds(items))
	assert.Equal(t, "lookup", items[2].OutputText(), "the tool ran to completion")
	assert.Equal(t, "and hurry", items[3].Text(), "merged at the boundary")
	assert.Empty(t, committedEvents(e.checkpoints, domain.LedgerEventRedirect))
}

// Redirects are capped per turn (wake.maxRedirects): past the cap a signal
// cancels nothing and the message steers.
func TestRedirectsAreCappedPerTurn(t *testing.T) {
	e := newEscalating(t, `{"mergeMidTurn":true,"onNewMessage":"redirect","maxRedirects":1}`, 0)
	e.gen.hold[1], e.gen.hold[2] = nil, nil
	e.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "done"}}
	done := e.start(e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"a"}`))))

	require.Equal(t, 1, <-e.gen.held)
	e.arrive(e.msg(2, domain.KindUserMsg, `{"text":"b"}`))
	e.sig <- domain.Interrupt{Seq: 2, Kind: domain.KindUserMsg}
	require.Equal(t, 2, <-e.gen.held, "the call made again")
	e.arrive(e.msg(3, domain.KindUserMsg, `{"text":"c"}`))
	e.sig <- domain.Interrupt{Seq: 3, Kind: domain.KindUserMsg} // past the cap
	e.gen.release <- struct{}{}
	res := <-done

	assert.Equal(t, "done", res.Reply)
	redirects := committedEvents(e.checkpoints, domain.LedgerEventRedirect)
	require.Len(t, redirects, 1)
	assert.True(t, auditHas(res, "redirect.capped"))
	reqs := e.gw.requests()
	require.Len(t, reqs, 2)
	last := reqs[1].Items
	assert.Contains(t, texts(last), "c", "the capped message merged at the next boundary")
}

// ---- interrupt ----------------------------------------------------------------------

// An interrupt cancels the call and ends the turn: exit interrupted, no
// reply, an interrupt ledger event {seq}; the message is never drained (it
// starts the next turn); what the turn consumed is journaled, so its seqs
// commit with a row that shows them.
func TestAnInterruptEndsTheTurnDuringTheCall(t *testing.T) {
	e := newEscalating(t, interruptWake, 0)
	e.gen.hold[1] = []string{"Let me"}
	done := e.start(e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"tell me a story"}`))))
	<-e.gen.held
	e.arrive(e.msg(2, domain.KindUserMsg, `{"text":"stop, different question"}`))
	e.sig <- domain.Interrupt{Seq: 2, Kind: domain.KindUserMsg}
	res := <-done

	assert.Equal(t, domain.ExitInterrupted, res.Exit)
	assert.Empty(t, res.Reply)
	assert.Equal(t, 0, e.drained(), "the new message is the next turn's")
	assert.Empty(t, e.gw.requests())
	assert.Equal(t, []string{"user"}, kinds(e.journaled()))
	assert.Equal(t, domain.ModelMeter(domain.Usage{}, domain.Unpriced()), e.checkpoints[0].meter, "the cancelled call: counted, unpriced")
	assert.Equal(t, []domain.CostCall{{Kind: domain.CostKindLLM, Name: "base-model (interrupted)", Cost: domain.Unpriced()}}, e.checkpoints[0].calls(),
		"and named on the step's calls")
	ev := committedEvents(e.checkpoints, domain.LedgerEventInterrupt)
	require.Len(t, ev, 1)
	assert.JSONEq(t, `{"seq":2}`, string(ev[0]))
	require.Len(t, domain.SentOutbox(res.Send), 1)
	assert.JSONEq(t, `{"text":"Let me","chars":6,"reason":"interrupted","epoch":3}`, string(domain.SentOutbox(res.Send)[0].Payload))
}

// An interrupt cancels running tools too: each cancelled call is answered
// {"error":"interrupted by a new message"} so the journal stays paired, and
// the model is not asked again.
func TestAnInterruptCancelsRunningTools(t *testing.T) {
	e := newEscalating(t, interruptWake, 0)
	started := make(chan string, 1)
	g := gate{name: "slow", started: started, release: make(chan struct{})}
	e.gw.plan = []reply{{calls: []domain.Item{call("c1", "slow", `{}`)}}}
	req := e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"go"}`)))
	req.Tools = append(req.Tools, g.tool())
	done := e.start(req)
	<-started
	e.sig <- domain.Interrupt{Seq: 2, Kind: domain.KindUserMsg}
	res := <-done

	assert.Equal(t, domain.ExitInterrupted, res.Exit)
	items := e.journaled()
	assert.Equal(t, []string{"user", "function_call", "function_call_result"}, kinds(items))
	assert.JSONEq(t, `{"error":"interrupted by a new message"}`, items[2].OutputText())
	assert.Len(t, e.gw.requests(), 1, "the model is not asked again")
	assert.Equal(t, 1, len(committedEvents(e.checkpoints, domain.LedgerEventInterrupt))+eventsLen(notedFacts(res.Notes), domain.LedgerEventInterrupt))
}

func eventsLen(evs []domain.LedgerEventInput, kind string) int {
	n := 0
	for _, ev := range evs {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

// While the agent has live children an interrupt degrades to steer: ending
// the turn would orphan their reports. The call runs on and the message
// merges at the next boundary.
func TestAnInterruptWithLiveChildrenIsSteer(t *testing.T) {
	rows := agentList{
		{ID: "a1", SessionID: "s1", Status: domain.AgentRunning},
		{ID: "k1", SessionID: "s1", ParentID: "a1", Status: domain.AgentRunning},
	}
	e := newEscalating(t, interruptWake, 0, func(c *loop.Config) { c.Agents = rows })
	e.gen.hold[1] = nil
	e.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "done"}}
	done := e.start(e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"a"}`))))
	<-e.gen.held
	e.arrive(e.msg(2, domain.KindUserMsg, `{"text":"b"}`))
	e.sig <- domain.Interrupt{Seq: 2, Kind: domain.KindUserMsg}
	e.gen.release <- struct{}{}
	res := <-done

	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Equal(t, "done", res.Reply)
	assert.True(t, auditHas(res, "interrupt.degraded"))
	assert.Empty(t, committedEvents(e.checkpoints, domain.LedgerEventInterrupt))
	reqs := e.gw.requests()
	require.Len(t, reqs, 2)
	assert.Contains(t, texts(reqs[1].Items), "b", "merged at the next boundary")

	// a closed child is not live: the same signal interrupts
	rows[1].Status = domain.AgentClosed
	e = newEscalating(t, interruptWake, 0, func(c *loop.Config) { c.Agents = rows })
	e.gen.hold[1] = nil
	done = e.start(e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"a"}`))))
	<-e.gen.held
	e.sig <- domain.Interrupt{Seq: 2, Kind: domain.KindUserMsg}
	assert.Equal(t, domain.ExitInterrupted, (<-done).Exit)
}

// A signal for a message the loop already merged is stale and cancels
// nothing.
func TestAStaleSignalCancelsNothing(t *testing.T) {
	e := newEscalating(t, interruptWake, 0)
	e.gen.hold[1] = nil
	e.gw.plan = []reply{{text: "ok"}}
	done := e.start(e.request(e.tc(e.msg(1, domain.KindUserMsg, `{"text":"a"}`))))
	<-e.gen.held
	e.sig <- domain.Interrupt{Seq: 1, Kind: domain.KindUserMsg} // the batch's own
	e.gen.release <- struct{}{}
	res := <-done
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Equal(t, "ok", res.Reply)
}

// ---- admission at consume -------------------------------------------------------------

// A child report is admitted through the context strategy when it is
// consumed, not only when a request is built: a turn that journals what it
// consumed without asking the model (here an approved call replays and a
// later call of the response ends the turn) journals a long report as a
// placeholder, never whole.
func TestALongReportOnATurnWithoutAModelCallIsJournaledAsAPlaceholder(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = memory.NewArtifactStore() })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"child_report_max_chars":20}`)
	r := &ran{}
	reqFor := func(tc domain.Activation) domain.LoopRequest {
		req := h.request(tc)
		req.Tools = []domain.LoopTool{
			r.tool("wipe", domain.ToolAnnotations{NeedsApproval: true}),
			r.tool("hold", domain.ToolAnnotations{EndsTurn: true}),
		}
		return req
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "wipe", `{}`), call("c2", "hold", `{}`)}}}
	h.settle(h.run(reqFor(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"wipe it"}`)}))))

	long := strings.Repeat("a finding worth reading ", 20)
	report := domain.Message{ID: "r", SessionID: "s1", ToAgent: "a1", FromAgent: "k1", Kind: domain.KindChildReport, Seq: 2,
		Payload: mustJSONT(t, map[string]any{"text": long, "exit_reason": "completed"}), DeliverAt: t0, CreatedAt: t0}
	h.run(reqFor(h.turn([]domain.Message{report, answer(h, 3, "c1", true, "")})))
	assert.Len(t, h.gw.requests(), 1, "the second turn never asked the model")
	assert.ElementsMatch(t, []string{"wipe", "hold"}, r.list())

	var found bool
	for _, it := range h.journaled() {
		if it.Arbor == nil || domain.MessageKind(it.Arbor.Kind) != domain.KindChildReport {
			continue
		}
		found = true
		assert.NotContains(t, it.Text(), long, "never whole")
		var ph loop.Placeholder
		require.NoError(t, json.Unmarshal([]byte(it.Text()), &ph), it.Text())
		assert.Equal(t, "report:k1:2", ph.Key)
		assert.NotEmpty(t, ph.Ref)
	}
	assert.True(t, found, "the report was journaled")
}
