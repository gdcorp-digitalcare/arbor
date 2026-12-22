// Package soak drives scripted conversations through a running node's API
// and reports what happened: per-turn latency, cost, tool and model calls,
// ledger events, the model request's prefix stability across calls (cache
// friendliness), and findings flagged automatically. It is `arbor soak`'s
// engine, kept out of the cobra layer so it is testable against a fake node.
package soak

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// API is the node as the soak calls it: a JSON request and a raw GET. Paths
// are API paths written /v1/…, as the route table writes them (the CLI's client
// adds the server URL). Error envelopes come back as domain errors.
type API interface {
	Do(ctx context.Context, method, path string, body, out any) error
	Get(ctx context.Context, path string) ([]byte, error)
}

//go:embed turns.txt
var defaultTurns string

// DefaultTurns is the built-in conversation: a customer-care session that
// mixes memory, multi-question research (spawns), labels, long pastes and
// recall questions late in the run.
func DefaultTurns() []string { return ParseTurns(defaultTurns) }

// ParseTurns reads a turns file: one user message per line; blank lines and
// lines starting with # are skipped.
func ParseTurns(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// Options is one soak run.
type Options struct {
	Server       string          // the node's base URL (the loopback check)
	App          string          // the app to open sessions on
	Root         string          // the root they talk to ("" the first the app exposes)
	Turns        []string        // the user messages, in order
	Sessions     int             // sessions driven at once (default 1)
	MaxTurns     int             // stop after this many turns per session (0 = all)
	StopMicros   int64           // stop a session once its spent_micros passes this (0 = never)
	BudgetMicros int64           // the session budget to ask for at create (0 = the app's)
	Params       json.RawMessage // session params (an object), or nil
	Live         bool            // real spend is allowed
	OutDir       string          // where snapshots and the report go
	TurnTimeout  time.Duration   // how long one turn may take to reply (default 2m)
	Poll         time.Duration   // ledger poll interval while waiting (default 500ms)
	Now          func() time.Time
	Sleep        func(ctx context.Context, d time.Duration) error
	Log          io.Writer // progress lines (nil = discard)
}

func (o *Options) defaults() {
	if o.Sessions <= 0 {
		o.Sessions = 1
	}
	if o.TurnTimeout <= 0 {
		o.TurnTimeout = 2 * time.Minute
	}
	if o.Poll <= 0 {
		o.Poll = 500 * time.Millisecond
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
}

// TurnRecord is what the driver saw of one turn.
type TurnRecord struct {
	N           int       `json:"n"`
	Text        string    `json:"text"`
	Seq         int64     `json:"seq"`
	SentAt      time.Time `json:"sent_at"`
	LatencyMS   int64     `json:"latency_ms"`
	Outcome     string    `json:"outcome"` // reply | timeout | parked
	Reply       string    `json:"reply,omitempty"`
	SpentMicros int64     `json:"spent_micros"` // the session's spend after the turn
}

// Outcomes of one turn.
const (
	OutcomeReply   = "reply"
	OutcomeTimeout = "timeout"
	OutcomeParked  = "parked"
)

// Result is one run: the report per session and where it was written.
type Result struct {
	Subject  string           `json:"subject"`
	App      string           `json:"app"`
	OutDir   string           `json:"out_dir"`
	Sessions []*SessionReport `json:"sessions"`
}

// Run drives the soak: preflight and guard, open the sessions, drive each
// one's turns (sessions in parallel), snapshot each, analyze, and write
// report.md and report.json under OutDir.
func Run(ctx context.Context, api API, opts Options) (*Result, error) {
	opts.defaults()
	if opts.App == "" {
		return nil, domain.Invalid("app is required", domain.FieldDetail("app", "required", "--app names the app to soak"))
	}
	if len(opts.Turns) == 0 {
		return nil, domain.Invalid("no turns to send", domain.FieldDetail("turns", "empty", "the turns file has no messages"))
	}
	if opts.MaxTurns > 0 && opts.MaxTurns < len(opts.Turns) {
		opts.Turns = opts.Turns[:opts.MaxTurns]
	}
	if !opts.Live && !IsLoopback(opts.Server) {
		return nil, liveRequired(fmt.Sprintf("%s is not on loopback, so its model cannot be assumed free", opts.Server))
	}

	var me struct {
		Subject string   `json:"subject"`
		Scopes  []string `json:"scopes"`
	}
	if err := api.Do(ctx, "GET", "/v1/me", nil, &me); err != nil {
		return nil, fmt.Errorf("who am I: %w", err)
	}
	app := url.PathEscape(opts.App)
	if !opts.Live {
		raw, err := api.Get(ctx, "/v1/admin/apps/"+app+"/settings")
		if err != nil && !domain.HasCode(err, "not_found") {
			return nil, fmt.Errorf("read the app's settings: %w", err)
		}
		if eps := realEndpoints(raw, true); len(eps) > 0 {
			return nil, liveRequired(fmt.Sprintf("app %s's settings pin a real model (%s)", opts.App, strings.Join(eps, ", ")))
		}
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return nil, domain.Invalid("cannot create the output directory", domain.FieldDetail("out", "io", err.Error()))
	}

	res := &Result{Subject: me.Subject, App: opts.App, OutDir: opts.OutDir}
	drivers := make([]*driver, 0, opts.Sessions)
	for i := 0; i < opts.Sessions; i++ {
		d, err := openSession(ctx, api, &opts)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(opts.Log, "session %s opened (entry agent %s)\n", d.sid, d.entry)
		drivers = append(drivers, d)
	}

	logMu := &sync.Mutex{}
	var wg sync.WaitGroup
	for _, d := range drivers {
		d.logMu = logMu
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.drive(ctx)
		}()
	}
	wg.Wait()

	// Snapshots run even when the run was interrupted: what happened so far
	// is the point of a soak.
	sctx := context.WithoutCancel(ctx)
	for _, d := range drivers {
		rep, err := d.snapshot(sctx)
		if err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", d.sid, err)
		}
		res.Sessions = append(res.Sessions, rep)
	}
	if err := writeReport(res, opts); err != nil {
		return res, err
	}
	return res, ctx.Err()
}

// driver drives one session.
type driver struct {
	api        API
	opts       *Options
	sid, entry string
	turns      []TurnRecord
	stopped    string // why the driver stopped early, if it did
	logMu      *sync.Mutex
}

func (d *driver) logf(format string, args ...any) {
	d.logMu.Lock()
	defer d.logMu.Unlock()
	fmt.Fprintf(d.opts.Log, "[%s] "+format+"\n", append([]any{short(d.sid)}, args...)...)
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// openSession creates one session and, without --live, checks its pinned
// model configs; a real one terminates the session and refuses.
func openSession(ctx context.Context, api API, opts *Options) (*driver, error) {
	body := map[string]any{}
	if len(opts.Params) > 0 {
		body["params"] = opts.Params
	}
	if opts.BudgetMicros > 0 {
		body["budget_micros"] = opts.BudgetMicros
	}
	var created struct {
		SessionID string `json:"session_id"`
	}
	if opts.Root != "" {
		body["root"] = opts.Root
	}
	if err := api.Do(ctx, "POST", "/v1/apps/"+url.PathEscape(opts.App)+"/ingress/latest/sessions", body, &created); err != nil {
		return nil, fmt.Errorf("create a session: %w", err)
	}
	var got struct {
		Session struct {
			EntryAgent string          `json:"entry_agent"`
			Params     json.RawMessage `json:"params"`
		} `json:"session"`
	}
	if err := api.Do(ctx, "GET", sessionPath(opts.App, created.SessionID, ""), nil, &got); err != nil {
		return nil, fmt.Errorf("read session %s: %w", created.SessionID, err)
	}
	if !opts.Live {
		if eps := realEndpoints(got.Session.Params, false); len(eps) > 0 {
			_ = api.Do(ctx, "DELETE", sessionPath(opts.App, created.SessionID, ""), nil, nil)
			return nil, liveRequired(fmt.Sprintf("the node runs app %s on a real model (%s); session %s was terminated before any message", opts.App, strings.Join(eps, ", "), created.SessionID))
		}
	}
	if got.Session.EntryAgent == "" {
		return nil, domain.Invalid(fmt.Sprintf("session %s has no entry agent to talk to", created.SessionID))
	}
	return &driver{api: api, opts: opts, sid: created.SessionID, entry: got.Session.EntryAgent}, nil
}

// drive sends each turn, waits for the reply, and checks the spend.
func (d *driver) drive(ctx context.Context) {
	timeouts := 0
	for i, text := range d.opts.Turns {
		if ctx.Err() != nil {
			d.stopped = "interrupted"
			return
		}
		rec, err := d.turn(ctx, i+1, text)
		if err != nil {
			d.stopped = "error: " + err.Error()
			d.logf("turn %d: %v", i+1, err)
			return
		}
		d.turns = append(d.turns, rec)
		d.logf("turn %d: %s in %.1fs, spent %d micros", rec.N, rec.Outcome, float64(rec.LatencyMS)/1000, rec.SpentMicros)
		if rec.Outcome == OutcomeParked {
			d.stopped = fmt.Sprintf("the entry agent parked at turn %d", rec.N)
			return
		}
		if rec.Outcome == OutcomeTimeout {
			timeouts++
			if timeouts >= 2 {
				d.stopped = fmt.Sprintf("two turns in a row went unanswered (turn %d)", rec.N)
				return
			}
		} else {
			timeouts = 0
		}
		if d.opts.StopMicros > 0 && rec.SpentMicros > d.opts.StopMicros {
			d.stopped = fmt.Sprintf("cost ceiling: spent %d micros > %d after turn %d", rec.SpentMicros, d.opts.StopMicros, rec.N)
			return
		}
	}
}

// turn posts one message and polls the ledger after it until the entry
// agent replies (an outbox reply row from it), parks, or the timeout
// passes.
func (d *driver) turn(ctx context.Context, n int, text string) (TurnRecord, error) {
	rec := TurnRecord{N: n, Text: text, SentAt: d.opts.Now()}
	var posted struct {
		Seq int64 `json:"seq"`
	}
	path := sessionPath(d.opts.App, d.sid, "/agents/"+url.PathEscape(d.entry)+"/messages")
	if err := d.api.Do(ctx, "POST", path, map[string]any{"payload": map[string]string{"text": text}}, &posted); err != nil {
		return rec, fmt.Errorf("post: %w", err)
	}
	rec.Seq = posted.Seq
	deadline := rec.SentAt.Add(d.opts.TurnTimeout)
	cursor := posted.Seq
	rec.Outcome = ""
	for rec.Outcome == "" {
		_, rows, err := readLedgerPage(ctx, d.api, d.opts.App, d.sid, cursor, 200)
		if err != nil {
			return rec, fmt.Errorf("poll the ledger: %w", err)
		}
		for _, e := range rows {
			cursor = max(cursor, e.Pos)
			switch {
			case e.Entry == "outbox" && e.Kind == "reply" && e.FromAgent == d.entry:
				var p struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(e.Payload, &p)
				rec.Outcome, rec.Reply = OutcomeReply, p.Text
			case e.Entry == "event" && e.Kind == "park" && eventAgent(e) == d.entry:
				rec.Outcome = OutcomeParked
			}
			if rec.Outcome != "" {
				break
			}
		}
		if rec.Outcome != "" {
			break
		}
		if !d.opts.Now().Before(deadline) {
			rec.Outcome = OutcomeTimeout
			break
		}
		if err := d.opts.Sleep(ctx, d.opts.Poll); err != nil {
			return rec, err
		}
	}
	rec.LatencyMS = d.opts.Now().Sub(rec.SentAt).Milliseconds()
	var costs struct {
		SpentMicros int64 `json:"spent_micros"`
	}
	if err := d.api.Do(ctx, "GET", sessionPath(d.opts.App, d.sid, "/costs"), nil, &costs); err != nil {
		return rec, fmt.Errorf("read costs: %w", err)
	}
	rec.SpentMicros = costs.SpentMicros
	return rec, nil
}

// eventAgent is the agent an event row is about: its payload's agent_id,
// else the row's from/to agent.
func eventAgent(e Entry) string {
	var p struct {
		AgentID string `json:"agent_id"`
	}
	_ = json.Unmarshal(e.Payload, &p)
	switch {
	case p.AgentID != "":
		return p.AgentID
	case e.FromAgent != "":
		return e.FromAgent
	}
	return e.ToAgent
}

// snapshot writes the session's ledger, costs, memory, session row, the
// driver's turn records, and the entry agent's exchanges under
// OutDir/<sid>/, then analyzes them.
func (d *driver) snapshot(ctx context.Context) (*SessionReport, error) {
	dir := filepath.Join(d.opts.OutDir, d.sid)
	if err := os.MkdirAll(filepath.Join(dir, "exchanges"), 0o755); err != nil {
		return nil, err
	}
	sid := url.PathEscape(d.sid)
	for _, f := range []struct{ name, path string }{
		{"costs.json", sessionPath(d.opts.App, d.sid, "/costs")},
		{"memory.json", "/v1/apps/" + url.PathEscape(d.opts.App) + "/m/memory/notes?session=" + sid},
		{"session.json", sessionPath(d.opts.App, d.sid, "")},
	} {
		raw, err := d.api.Get(ctx, f.path)
		if f.name == "memory.json" && domain.HasCode(err, "not_found.module") {
			// the app does not use the memory module: it keeps no notes
			raw, err = []byte(`{"items":[]}`), nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		if err := writeJSON(filepath.Join(dir, f.name), redact(raw)); err != nil {
			return nil, err
		}
	}
	led, err := fetchLedger(ctx, d.api, d.opts.App, d.sid)
	if err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	led.Session = redact(led.Session)
	if err := writeJSON(filepath.Join(dir, "ledger.json"), led); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(dir, "turns.json"), d.turns); err != nil {
		return nil, err
	}

	var exchanges []*Exchange
	for _, ref := range exchangeRefs(led.Rows, d.entry) {
		raw, err := d.api.Get(ctx, sessionPath(d.opts.App, d.sid, "/exchanges/"+url.PathEscape(ref)))
		if err != nil {
			d.logf("exchange %s: %v", ref, err)
			continue
		}
		var x Exchange
		if err := json.Unmarshal(raw, &x); err != nil {
			d.logf("exchange %s: %v", ref, err)
			continue
		}
		var whole struct {
			Request json.RawMessage `json:"request"`
		}
		_ = json.Unmarshal(raw, &whole)
		x.Ref, x.Bytes = ref, len(whole.Request)
		exchanges = append(exchanges, &x)
		if err := writeJSON(filepath.Join(dir, "exchanges", ref+".json"), redact(raw)); err != nil {
			return nil, err
		}
	}

	var costs struct {
		SpentMicros  int64 `json:"spent_micros"`
		BudgetMicros int64 `json:"budget_micros"`
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "costs.json")); err == nil {
		_ = json.Unmarshal(raw, &costs)
	}
	rep := Analyze(Input{SessionID: d.sid, EntryAgent: d.entry, Rows: led.Rows, Turns: d.turns, Exchanges: exchanges,
		SpentMicros: costs.SpentMicros, BudgetMicros: costs.BudgetMicros, Stopped: d.stopped})
	return rep, nil
}

// exchangeRefs lists the entry agent's model calls' exchange refs in
// ledger order.
func exchangeRefs(rows []Entry, agent string) []string {
	var out []string
	for _, e := range rows {
		if e.Step == nil || e.Step.AgentID != agent || e.Step.Cost == nil {
			continue
		}
		for _, c := range e.Step.Cost.Calls {
			if c.Kind == "llm" && c.Exchange != "" {
				out = append(out, c.Exchange)
			}
		}
	}
	return out
}

func writeJSON(path string, v any) error {
	var raw []byte
	switch t := v.(type) {
	case json.RawMessage:
		var buf any
		if err := json.Unmarshal(t, &buf); err == nil {
			raw, _ = json.MarshalIndent(buf, "", "  ")
		} else {
			raw = t
		}
	default:
		var err error
		if raw, err = json.MarshalIndent(v, "", "  "); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}
