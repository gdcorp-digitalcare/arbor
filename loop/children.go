package loop

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// maxChildLines bounds the children block: past it, the newest children are
// listed and the rest are counted.
const maxChildLines = 20

// childrenTail is the dynamic-tail block (§9) that lets a parent see its
// children without reading its own journal back: one line per child, oldest
// first, with its status, its turns, how long since it last turned, and
// where its report stands this turn. "" when the agent has no subagents
// module, no Agents reader, or no children. A failed read is logged and
// shows nothing: the block is context, never a reason to fail the turn.
func (r *run) childrenTail(ctx context.Context) string {
	if r.e.cfg.Agents == nil {
		return ""
	}
	if _, ok, err := domain.SubagentsOf(r.agent); err != nil || !ok {
		return ""
	}
	rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
	if err != nil {
		r.log.WarnContext(ctx, "children: list agents", slog.Any("error", err))
		return ""
	}
	// Bounded the useful way (the soak: a front that spawned dozens of
	// one-shot researchers never saw past the noise to reuse them): a
	// closed child earns nothing more than a count, so the list itself is
	// only children still working or that have reported but are not
	// closed yet (a lingering, reusable child; close it, or send it a
	// follow-up).
	var open []domain.Agent
	closed := 0
	for _, a := range rows {
		if a.ParentID != r.agent.ID {
			continue
		}
		if a.Status == domain.AgentClosed {
			closed++
			continue
		}
		open = append(open, a)
	}
	if len(open) == 0 && closed == 0 {
		return ""
	}
	sort.SliceStable(open, func(i, j int) bool {
		if !open[i].CreatedAt.Equal(open[j].CreatedAt) {
			return open[i].CreatedAt.Before(open[j].CreatedAt)
		}
		return open[i].ID < open[j].ID
	})
	var b strings.Builder
	b.WriteString("Your children:")
	if hidden := len(open) - maxChildLines; hidden > 0 {
		fmt.Fprintf(&b, "\n(%d earlier children not shown)", hidden)
		open = open[hidden:]
	}
	now := r.e.cfg.Clock.Now()
	var relays map[string]bool
	if m, err := domain.ParseManifest(r.req.Turn.Session.Manifest); err == nil {
		relays = m.RelayDefinitions()
	}
	for _, c := range open {
		b.WriteString("\n" + r.childLine(c, now, relays[c.Template()]))
	}
	if closed > 0 {
		fmt.Fprintf(&b, "\n(%d closed)", closed)
	}
	if nudge := r.childrenNudge(r.budgetMode(), rows); nudge != "" { // backstops.go
		b.WriteString("\n" + nudge)
	}
	return b.String()
}

// childLine is one child in the block (never a closed one; childrenTail
// counts those instead), model.md §7.3a:
//
//   - <name> · "<summary>" · <template>[ (relay)] — <status> <age><report>
//
// A relay child (model.md §3 "The relay") is marked so. The handle is the child's name (send, join and close take it), or its id
// for a child from before names; the summary is left out when it has none.
// The status is its task status with that status's age (set_status, or
// the platform's "reported"/"parked"), else its lifecycle status and when
// it last turned. Where its report stands comes from the durable set
// (childReportEpoch: state.children, this activation's own history, or
// this turn's own consumed batch), never only "this turn", so a child that
// reported in an earlier activation never shows "awaiting report" again
// (the soak: a join on one waited out its full deadline); a platform
// "reported" this agent has not received (in flight, or followed up since)
// is not shown as one; a child whose definition never reports (a
// workspace) says so instead. A still-running child that has reported stays
// visible and reusable: send it a follow-up, or close it once its report
// is no longer needed.
func (r *run) childLine(c domain.Agent, now time.Time, relay bool) string {
	handle := c.Name
	if handle == "" {
		handle = c.ID
	}
	template := c.Template()
	if template == "" {
		template = c.DefinitionURN
	}
	head := "- " + handle
	shown := domain.Shown(c) // what the child shows of itself: its projection
	if summary := shown.Summary; summary != "" {
		head += fmt.Sprintf(" · %q", summary)
	}
	head += " · " + template
	if relay {
		// a relay (model.md §3 "The relay"): people talk in it; closing it
		// brings its report
		head += " (relay)"
	}
	_, reported := r.childReportEpoch(c.ID)
	ts := shown.StatusShown()
	if ts.Text == domain.TaskStatusReported && ts.By == domain.TaskStatusByPlatform && !reported {
		ts = domain.TaskStatus{}
	}
	var status string
	switch {
	case !ts.IsZero():
		status = ts.Text + " " + shortAgo(now.Sub(ts.At))
	case c.LastTurnAt != nil:
		status = fmt.Sprintf("%s, last turn %s", c.Status, shortAgo(now.Sub(*c.LastTurnAt)))
	default:
		status = fmt.Sprintf("%s, no turn yet", c.Status)
	}
	switch {
	case !reported && r.reportsNever(c.DefinitionURN):
		// a workspace never reports (domain.AgentDef.Reports): never shown
		// as owed one, which a model would join on and wait out
		status += "; does not report, use its tools"
	case reported && ts.Text == domain.TaskStatusReported:
		status += "; send it a follow-up or close it"
	case reported:
		status += "; reported, send it a follow-up or close it"
	default:
		status += ", awaiting report"
	}
	// its inbox control, from its projection as its status is (model.md
	// §2.2 "The inbox control")
	if in := shown.Inbox; in != nil && len(in.Refuse) > 0 {
		status += "; refuses " + strings.Join(in.Refuse, ", ")
	}
	return head + " — " + status
}

// shortAgo is a short age: "45s ago", "2m ago", "1h5m ago", "3d ago".
func shortAgo(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
		if m == 0 {
			return fmt.Sprintf("%dh ago", h)
		}
		return fmt.Sprintf("%dh%dm ago", h, m)
	}
	return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
}

// windowChildren is the parent's view of its children (§7.3a): status, not
// transcripts (a window source).
func windowChildren(ctx context.Context, r *run, w *window) {
	if c := r.childrenTail(ctx); c != "" {
		w.items = append(w.items, domain.SystemText(c))
	}
}
