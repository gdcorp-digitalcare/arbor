package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newWatchCmd tails a session live: ledger rows, journal steps, lease and
// status changes, and streamed tokens, interleaved as they happen. It follows
// GET /v1/apps/{app}/sessions/{id}/ledger?follow=true on the node, so it needs the admin
// read scope and nothing else: no store is opened here.
func newWatchCmd(cfg *cliConfig) *cobra.Command {
	var session, app string
	var interval, forDur time.Duration
	var untilClosed, asJSON bool
	c := &cobra.Command{
		Use:   "watch --session <id> [--for 30s] [--until-closed] [--json]",
		Short: "Live feed of a session: messages, steps, leases, streamed tokens",
		Long: `Follows GET /v1/apps/{app}/sessions/{id}/ledger?follow=true: the agents as they are,
then every ledger row, committed step, lease and status change and streamed
token as it happens, a line each, until --for elapses, the session closes
(--until-closed) or Ctrl-C. Colour only on a terminal without NO_COLOR.
--json prints each frame of the feed as one JSON object per line, as it
arrives: {"event": "session"|"agent"|"ledger"|"delta"|…, "id", "data"}.

  arbor admin session watch --session s-1 --until-closed
  arbor admin session watch --session s-1 --for 30s --json | jq -c 'select(.event == "ledger") | .data'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			if forDur > 0 {
				ctx, cancel = context.WithTimeout(ctx, forDur)
				defer cancel()
			}
			ref, cl, err := resolveSessionCmd(cmd, cfg.operatorClient(cmd), app, session)
			if err != nil {
				return err
			}
			w := &watcher{out: os.Stdout, color: colorOn(os.Stdout, os.LookupEnv), json: asJSON, session: session, names: map[string]string{}, agents: map[string]agentView{}, stop: cancel, untilClosed: untilClosed}
			path := ref.path("/ledger?follow=true&poll=" + url.QueryEscape(interval.String()))
			err = cl.stream(ctx, path, w.frame)
			w.endStream()
			if ctx.Err() != nil {
				return nil
			}
			return err
		},
	}
	c.Flags().StringVar(&session, "session", "", "session id (required)")
	addAppFlag(c, &app)
	c.Flags().DurationVar(&interval, "interval", 250*time.Millisecond, "how often the node polls its stores for the feed (50ms..5s)")
	c.Flags().DurationVar(&forDur, "for", 0, "stop after this duration (0 = until interrupted)")
	c.Flags().BoolVar(&untilClosed, "until-closed", false, "stop once the session is closed")
	addJSONFlag(c, &asJSON, "print each frame as one JSON object per line as it arrives (event, id, data)")
	_ = c.MarkFlagRequired("session")
	return c
}

const (
	cReset  = "\033[0m"
	cDim    = "\033[2m"
	cBold   = "\033[1m"
	cCyan   = "\033[36m"
	cGreen  = "\033[32m"
	cYellow = "\033[33m"
	cMag    = "\033[35m"
	cBlue   = "\033[34m"
	cRed    = "\033[31m"
)

// agentView is the agent frame as the feed reads it.
type agentView struct {
	ID            string   `json:"id"`
	ParentID      string   `json:"parent_id"`
	DefinitionURN string   `json:"definition_urn"`
	Modules       []string `json:"modules"`
	Status        string   `json:"status"`
	Phase         string   `json:"phase"`
	Epoch         int64    `json:"epoch"`
	LeaseHolder   string   `json:"lease_holder"`
}

type watcher struct {
	out         io.Writer
	now         func() time.Time // the lines' stamp: the wall clock when nil; a test fixes it
	color       bool             // colorOn(out): escape codes only on a terminal without NO_COLOR
	json        bool             // --json: each frame as a JSON line
	session     string
	stop        context.CancelFunc
	untilClosed bool

	started      bool
	status       string            // the session's status as the last session frame gave it
	snapshotDone bool              // the first ledger row or step ends the agent snapshot
	names        map[string]string // agent id -> short name
	agents       map[string]agentView
	streaming    string // agent currently printing deltas (for line breaks)
}

// c is the escape code when the watcher colours its lines, "" otherwise.
func (w *watcher) c(code string) string {
	if !w.color {
		return ""
	}
	return code
}

// frame handles one SSE frame of the ledger feed.
func (w *watcher) frame(event, id string, data string) {
	if w.json {
		raw, _ := json.Marshal(map[string]any{"event": event, "id": id, "data": json.RawMessage(orNull(data))})
		fmt.Fprintln(w.out, string(raw))
		if event == "session" && w.untilClosed {
			var s struct {
				Status string `json:"status"`
			}
			if json.Unmarshal([]byte(data), &s) == nil && s.Status == string(domain.SessionClosed) {
				w.stop()
			}
		}
		return
	}
	switch event {
	case "session":
		var s struct {
			ID      string `json:"id"`
			App     string `json:"app"`
			Release string `json:"release"`
			Status  string `json:"status"`
		}
		if json.Unmarshal([]byte(data), &s) != nil {
			return
		}
		// the feed sends the session again when it is opened again after a
		// cut: a status that did not move is no line
		switch {
		case !w.started:
			w.started = true
			fmt.Fprintf(w.out, "%s%swatching session %s  app=%s %s  status=%s%s\n", w.c(cBold), w.c(cCyan), s.ID, s.App, s.Release, s.Status, w.c(cReset))
		case s.Status != w.status:
			w.line(cYellow, "◆", "session", "status → "+s.Status)
		}
		w.status = s.Status
		if w.untilClosed && s.Status == string(domain.SessionClosed) {
			w.endStream()
			w.line(cGreen, "■", "session", "closed")
			w.stop()
		}
	case "agent":
		var a agentView
		if json.Unmarshal([]byte(data), &a) != nil {
			return
		}
		w.agent(a)
	case "ledger":
		var e struct {
			Entry     string          `json:"entry"`
			Kind      string          `json:"kind"`
			FromAgent string          `json:"from_agent"`
			ToAgent   string          `json:"to_agent"`
			Seq       int64           `json:"seq"`
			Payload   json.RawMessage `json:"payload"`
			Epoch     int64           `json:"epoch"`
			// Step is set on a "step" row: the committed step, which the
			// feed sends nowhere else (a follow sends rows alone).
			Step *struct {
				AgentID string          `json:"agent_id"`
				Epoch   int64           `json:"epoch"`
				Step    int             `json:"step"`
				Entries json.RawMessage `json:"entries"`
				Meter   domain.Meter    `json:"meter"`
				Final   bool            `json:"final"`
			} `json:"step"`
		}
		if json.Unmarshal([]byte(data), &e) != nil {
			return
		}
		if e.Entry == domain.EntryStep {
			if st := e.Step; st != nil {
				w.printStep(domain.TurnStep{AgentID: st.AgentID, Epoch: st.Epoch, Step: st.Step, Entries: st.Entries, Meter: st.Meter, Final: st.Final})
			}
			return
		}
		w.printLedger(domain.LedgerEntry{Entry: e.Entry, Kind: e.Kind, FromAgent: e.FromAgent, ToAgent: e.ToAgent, Seq: e.Seq, Payload: e.Payload, Epoch: e.Epoch})
	case "delta":
		var d struct {
			AgentID string `json:"agent_id"`
			Text    string `json:"text"`
		}
		if json.Unmarshal([]byte(data), &d) != nil {
			return
		}
		if w.streaming != d.AgentID {
			w.endStream()
			fmt.Fprintf(w.out, "%s%s  %s▷ %s%s ", w.c(cDim), w.stamp(), w.c(cReset+cMag), w.names[d.AgentID], w.c(cReset))
			w.streaming = d.AgentID
		}
		fmt.Fprint(w.out, d.Text)
	}
}

// agent prints what changed about an agent since its last frame.
func (w *watcher) agent(a agentView) {
	w.names[a.ID] = shortName(a.DefinitionURN, a.ID)
	prev, seen := w.agents[a.ID]
	w.agents[a.ID] = a
	switch {
	case !seen && !w.everStarted():
		w.line(cDim, "·", w.names[a.ID], fmt.Sprintf("%s  %s  epoch=%d%s", a.DefinitionURN, a.Status, a.Epoch, parentNote(a.ParentID, w.names)))
	case !seen:
		w.line(cMag, "✚", w.names[a.ID], fmt.Sprintf("spawned  %s%s", a.DefinitionURN, parentNote(a.ParentID, w.names)))
	default:
		if a.Epoch > prev.Epoch && a.LeaseHolder != "" {
			w.endStream()
			w.line(cCyan, "▶", w.names[a.ID], fmt.Sprintf("turn start  epoch %d  on %s", a.Epoch, a.LeaseHolder))
		}
		if prev.LeaseHolder != "" && a.LeaseHolder == "" && a.Status != string(domain.AgentClosed) {
			w.line(cDim, "○", w.names[a.ID], "hibernated (lease released)")
		}
		if a.Status != prev.Status {
			w.line(cYellow, "◆", w.names[a.ID], fmt.Sprintf("status %s → %s", prev.Status, a.Status))
		}
		if a.Phase != prev.Phase {
			w.line(cYellow, "◇", w.names[a.ID], fmt.Sprintf("phase → %s", a.Phase))
		}
	}
}

// everStarted says whether the initial snapshot is over: the first frames
// after the session frame are the agents as they are; later agent frames
// are changes. The feed sends the snapshot before any ledger row.
func (w *watcher) everStarted() bool { return w.snapshotDone }

func (w *watcher) printLedger(e domain.LedgerEntry) {
	w.snapshotDone = true
	text := summarizePayload(e.Payload)
	from := "client"
	if e.FromAgent != "" {
		from = w.names[e.FromAgent]
	}
	switch e.Entry {
	case "message":
		to := w.names[e.ToAgent]
		if e.Kind == string(domain.KindBoot) {
			w.line(cDim, "→", to, "boot message queued")
			return
		}
		if e.Kind == string(domain.KindWake) {
			w.line(cBlue, "⏰", to, fmt.Sprintf("wake scheduled (#%d) %s", e.Seq, text))
			return
		}
		w.line(cGreen, "→", to, fmt.Sprintf("%s from %s (#%d): %s", e.Kind, from, e.Seq, text))
	case "processed":
		w.line(cDim, "↳", w.names[e.ToAgent], fmt.Sprintf("consumed #%d (%s) in epoch %d", e.Seq, e.Kind, e.Epoch))
	case domain.EntryWithdrawn:
		w.line(cDim, "↶", w.names[e.ToAgent], fmt.Sprintf("withdrew #%d (%s) in epoch %d", e.Seq, e.Kind, e.Epoch))
	case "outbox":
		w.endStream()
		w.line(cBold+cGreen, "◀", from, fmt.Sprintf("%s to client (epoch %d): %s", e.Kind, e.Epoch, text))
	case domain.EntryEvent:
		w.line(cYellow, "•", from, fmt.Sprintf("%s (epoch %d): %s", e.Kind, e.Epoch, text))
	}
}

// printStep summarizes a committed step: the items it journaled (the
// Agents SDK shapes, or the retired adapter's rows), its exit, its cost.
func (w *watcher) printStep(st domain.TurnStep) {
	w.snapshotDone = true
	name := w.names[st.AgentID]
	kind := "checkpoint"
	if st.Final {
		kind = "final"
	}
	var parts []string
	var items []domain.Item
	if json.Unmarshal(st.Entries, &items) == nil {
		for _, it := range items {
			switch it.Kind() {
			case domain.ItemMessage:
				if it.Role == domain.RoleAssistant && it.Text() != "" {
					parts = append(parts, "said: "+trim(it.Text(), 80))
				}
			case domain.ItemFunctionCall:
				parts = append(parts, fmt.Sprintf("requested %s(%s) id=%s", it.Name, trim(it.Arguments, 60), tail(it.CallID)))
			case domain.ItemFunctionCallResult:
				parts = append(parts, fmt.Sprintf("result %s → %s id=%s%s", it.Name, trim(it.OutputText(), 60), tail(it.CallID), attemptsNote(it)))
			}
		}
	}
	if len(parts) == 0 {
		parts = append(parts, echoStepParts(st.Entries)...)
	}
	if micros := st.Meter.Get(domain.CounterCostMicros); micros > 0 {
		parts = append(parts, fmt.Sprintf("cost=$%.4f", float64(micros)/1e6))
	}
	if len(parts) == 0 {
		var n []json.RawMessage
		_ = json.Unmarshal(st.Entries, &n)
		parts = append(parts, fmt.Sprintf("%d entries", len(n)))
	}
	w.line(cYellow, "✎", name, fmt.Sprintf("step %d.%d %s: %s", st.Epoch, st.Step, kind, strings.Join(parts, "; ")))
}

// attemptsNote is a tool result's attempts when its retry made more than
// one (domain.ItemMeta.Attempts): each with its number, its error code (ok
// for the one that succeeded) and how long it ran; "" otherwise.
func attemptsNote(it domain.Item) string {
	if it.Arbor == nil || len(it.Arbor.Attempts) < 2 {
		return ""
	}
	each := make([]string, 0, len(it.Arbor.Attempts))
	for _, a := range it.Arbor.Attempts {
		code := a.Code
		if code == "" {
			code = "ok"
		}
		each = append(each, fmt.Sprintf("%d %s %dms", a.N, code, a.DurationMS))
	}
	return fmt.Sprintf(" after %d attempts [%s]", len(each), strings.Join(each, ", "))
}

// echoStepParts reads the echo behavior's {role, text} rows
// (behavior/echo).
func echoStepParts(raw json.RawMessage) []string {
	var entries []map[string]any
	_ = json.Unmarshal(raw, &entries)
	var parts []string
	for _, en := range entries {
		role, _ := en["role"].(string)
		switch role {
		case "assistant":
			if t, ok := en["text"].(string); ok && t != "" {
				parts = append(parts, "said: "+trim(t, 80))
			}
		case "observer":
			parts = append(parts, fmt.Sprintf("observed %s %s", en["direction"], en["kind"]))
		}
	}
	return parts
}

func (w *watcher) endStream() {
	if w.streaming != "" {
		fmt.Fprintln(w.out)
		w.streaming = ""
	}
}

func (w *watcher) line(color, icon, who, msg string) {
	w.endStream()
	fmt.Fprintf(w.out, "%s%s%s  %s%s %-9s%s %s\n", w.c(cDim), w.stamp(), w.c(cReset), w.c(color), icon, who, w.c(cReset), msg)
}

func shortName(urn, id string) string {
	parts := strings.Split(urn, ":")
	if len(parts) == 3 {
		return parts[1]
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func parentNote(parentID string, names map[string]string) string {
	if parentID == "" {
		return ""
	}
	return "  child of " + names[parentID]
}

func summarizePayload(p json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(p, &m) == nil {
		if t, ok := m["text"].(string); ok {
			return fmt.Sprintf("%q", trim(t, 90))
		}
		if k, ok := m["kind"].(string); ok && len(m) == 1 {
			return k
		}
	}
	return trim(string(p), 90)
}

func trim(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > n {
		return s[:n-1] + "…"
	}
	return s
}

func tail(id string) string {
	if i := strings.Index(id, ":"); i >= 0 {
		return id[i+1:]
	}
	return id
}

// stamp is a printed line's time: the watcher's clock, the wall clock when it has none.
func (w *watcher) stamp() string {
	now := time.Now
	if w.now != nil {
		now = w.now
	}
	return now().Format("15:04:05.000")
}
