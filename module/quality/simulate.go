package quality

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
)

// The simulated user (docs/2026-10-21-design-eval.md §3 item 7, §9 E6). A case whose
// feed is simulated puts an agent in the participant's seat: once the
// cell's replay stands and its items are fed, the run opens a session of
// the quality app's user (QualityApp, root UserRoot) beside it, marked with
// the run, the case, the arm and quality.role user, and tells it one
// message: its persona, its goal, the case's scenario and the conversation
// so far as the subject's ledger reads. Then the run relays: the user's
// reply is posted to the cell's replay as a given item is (from the case's
// participant, else as the service to the entry root) and counted in Fed;
// once the cell's replay is at rest, what the subject said since is posted
// to the user; until the user calls its one tool, done (met or given up),
// the case's turn limit, or the case's until. The user's replay is then
// terminated, read for its cost, archived and purged unless the policy
// keeps it; the replay keeps the conversation's record (Replay.Simulated)
// and the summary the user's cost (ArmSummary.UserMicros). A user that
// breaks or answers nothing ends the feed with end_reason "simulated:
// <error>", and the cell is still graded. Every step is derived from the
// two replays' ledgers (what the user was posted, what it answered since,
// what the subject answered since), so a node that boots again resumes a
// conversation mid-way on the same user's replay.

// The simulated user's marks.
const (
	// RoleUser is the quality.role mark on a simulated user's replay.
	RoleUser = "user"
	// UserRoot is the quality app's root that plays the user.
	UserRoot = "user"
	// UserTool is the tool the user ends the conversation through: its
	// arguments ({outcome, reason}) are read from its replay's ledger.
	UserTool = "done"
	// EndSimulated prefixes the end reason of a cell whose user broke
	// ("simulated: <error>").
	EndSimulated = "simulated"
)

// openingLines is how many lines of the conversation so far the user's
// first message carries.
const openingLines = 8

// userReady refuses a run of a simulated case on a node without the evals
// app's user: no host to run it, or no app QualityApp with a root UserRoot
// (left out at boot by --no-quality-app).
func (m *Module) userReady(ctx context.Context, caseID string) error {
	unavailable := func(why string) error {
		return domain.New(CodeFeedUnavailable, "case "+caseID+" feeds a simulated user, which "+why).
			WithDetails(domain.FieldDetail("feed.kind", "unavailable", FeedSimulated))
	}
	if m.d.Host == nil {
		return unavailable("this node does not run: the module was built without a host")
	}
	roots, err := m.d.Host.Roots(ctx, QualityApp)
	if err != nil && !domain.HasCode(err, "not_found") {
		return err
	}
	if !slices.Contains(roots, UserRoot) {
		return unavailable("is the quality app's " + UserRoot + " root: app " + QualityApp + " is not published on this node (it was started with --no-quality-app)")
	}
	return nil
}

// simulatedSpent says a simulated feed's conversation is over.
func simulatedSpent(res *Replay) bool { return res.Simulated != nil && res.Simulated.Outcome != "" }

// converse runs the conversation of a cell whose replay t is at rest with
// its items fed (rd): until the user is done, the limit, or the case's
// until. ended says the cell ends with what it returns (its until met, or
// the user broke: "simulated: <error>"); otherwise the feed is spent and
// the cell goes on to its until. An error is the cell's replay's (or the
// run stopping).
func (m *Module) converse(ctx context.Context, st *runState, c *Case, t Started, res *Replay) (Reading, string, string, bool, error) {
	h, r := m.d.Host, st.run
	bg := context.WithoutCancel(ctx)
	if res.Simulated == nil {
		res.Simulated = &Simulated{}
	}
	sim := res.Simulated
	limit := c.Feed.Turns
	if limit <= 0 {
		limit = DefaultTurns
	}
	broke := func(err error) (Reading, string, string, bool, error) {
		if ctx.Err() != nil {
			return Reading{}, "", "", false, ctx.Err()
		}
		m.endUser(ctx, st, res, OutcomeError, errText(err))
		rd, rerr := h.Snapshot(ctx, t.Session)
		if rerr != nil {
			return Reading{}, "", "", false, rerr
		}
		return rd, "", EndSimulated + ": " + sim.Reason, true, nil
	}

	if sim.Session != "" {
		if _, err := h.Snapshot(ctx, sim.Session); domain.HasCode(err, "not_found") {
			if sim.Turns > 0 {
				sim.Session = ""
				return broke(errors.New("the simulated user's replay is gone mid-conversation"))
			}
			sim.Session = ""
		}
	}
	if sim.Session == "" {
		labels := map[string]string{LabelRun: r.ID, LabelCase: res.Case, LabelArm: res.Arm, LabelRole: RoleUser}
		if r.Policy.Repeats() > 1 {
			labels[LabelRepeat] = strconv.Itoa(res.Repeat) // the repeat in flight's user
		}
		u, err := h.Open(ctx, SessionSpec{App: QualityApp, Root: UserRoot, Until: domain.Until{Steps: int64(limit+1) * capOf(Until{Kind: UntilTurn}, r.Policy).Steps},
			Labels: labels})
		if err != nil {
			return broke(err)
		}
		sim.Session = u.Session
		// the user's replay stands: a node that boots again goes on with it
		m.put(bg, st, *res)
	}

	for {
		urd, err := h.Snapshot(ctx, sim.Session)
		if err != nil {
			return broke(err)
		}
		user := rootAgent(urd.Snapshot, UserRoot)
		if user == "" {
			return broke(fmt.Errorf("the simulated user's replay has no %s root", UserRoot))
		}
		told, last := arrivals(urd.Snapshot, user)
		switch {
		case told == 0:
			// the opening: who the user is, what it wants, where the talk stands
			srd, err := h.Snapshot(ctx, t.Session)
			if err != nil {
				return Reading{}, "", "", false, err
			}
			if err := m.tellUser(ctx, sim.Session, userOpening(c, srd.Snapshot)); err != nil {
				return broke(err)
			}
		case told-1 < sim.Turns:
			// the subject's move: answered once at rest, or its until met
			srd, err := h.Wait(ctx, t.Session, func(rd Reading) bool {
				_, _, stop := untilOf(c.Until, t, rd, false)
				return stop || rd.AtRest
			})
			if err != nil {
				return Reading{}, "", "", false, err
			}
			if until, end, stop := untilOf(c.Until, t, srd, false); stop {
				m.endUser(ctx, st, res, OutcomeUntil, "")
				return srd, until, end, true, nil
			}
			if sim.Turns >= limit {
				m.endUser(ctx, st, res, OutcomeLimit, fmt.Sprintf("the user's limit of %d messages", limit))
				return Reading{}, "", "", false, nil
			}
			if err := m.tellUser(ctx, sim.Session, subjectSaid(srd.Snapshot)); err != nil {
				return broke(err)
			}
		default:
			// the user's move: at rest past what it was last told
			urd, err := h.Wait(ctx, sim.Session, userMoved(user, last))
			if err != nil {
				return broke(err)
			}
			if urd.Closed() {
				return broke(errors.New("the simulated user's replay closed"))
			}
			if p, ok := parkedIn(urd.Snapshot); ok {
				if p.Reason == domain.ParkReasonCapReached {
					return broke(errors.New("the simulated user answered nothing within its backstop"))
				}
				return broke(fmt.Errorf("the simulated user stopped: %s: %s", p.Reason, p.Error))
			}
			replies, done, called := userSaid(urd.Snapshot, user, last)
			if called {
				outcome, _ := done["outcome"].(string)
				reason, _ := done["reason"].(string)
				switch outcome = strings.TrimSpace(outcome); outcome {
				case OutcomeMet, OutcomeGivenUp:
					m.endUser(ctx, st, res, outcome, strings.TrimSpace(reason))
					return Reading{}, "", "", false, nil
				}
				return broke(fmt.Errorf("the simulated user's %s call names no outcome (met or given_up): %v", UserTool, done["outcome"]))
			}
			text := strings.TrimSpace(strings.Join(replies, "\n\n"))
			if text == "" {
				return broke(errors.New("the simulated user answered nothing"))
			}
			payload, _ := json.Marshal(map[string]string{"text": text})
			if err := h.Post(ctx, t.Session, Given{Participant: c.Feed.Participant, Kind: string(domain.KindUserMsg), Payload: payload}); err != nil {
				return broke(err)
			}
			sim.Turns++
			res.Fed++
			m.put(bg, st, *res)
		}
	}
}

// tellUser posts the user one message.
func (m *Module) tellUser(ctx context.Context, session, text string) error {
	payload, _ := json.Marshal(map[string]string{"text": text})
	return m.d.Host.Post(ctx, session, Given{Root: UserRoot, Kind: string(domain.KindUserMsg), Payload: payload})
}

// endUser ends the conversation with an outcome: the user's replay stopped,
// read for its cost, archived and let go unless the policy keeps it, the
// result written.
func (m *Module) endUser(ctx context.Context, st *runState, res *Replay, outcome, reason string) {
	sim, r, h := res.Simulated, st.run, m.d.Host
	bg := context.WithoutCancel(ctx)
	sim.Outcome, sim.Reason = outcome, reason
	if sim.Session != "" {
		rd, err := h.Snapshot(bg, sim.Session)
		if err == nil && !rd.Closed() {
			if err = h.Terminate(bg, sim.Session); err == nil {
				rd, err = h.Wait(ctx, sim.Session, Reading.Closed)
			}
		}
		if err == nil {
			sim.CostMicros = meterOf(check.SideOf(rd.Snapshot, 0)).Get(domain.CounterCostMicros)
			if err := h.Archive(bg, sim.Session); err != nil {
				m.d.Logger.WarnContext(ctx, "quality: a simulated user's replay was not archived", "run", r.ID, "session", sim.Session, "err", err)
			}
		} else {
			m.d.Logger.WarnContext(ctx, "quality: a simulated user's replay was not read", "run", r.ID, "session", sim.Session, "err", err)
		}
		if !r.Policy.Keep {
			if err := m.release(bg, sim.Session); err != nil {
				m.d.Logger.WarnContext(ctx, "quality: a simulated user's replay was not purged", "run", r.ID, "session", sim.Session, "err", err)
			} else {
				sim.Session = ""
			}
		}
	}
	m.put(bg, st, *res)
}

// rootAgent is the id of the session's root agent of a definition.
func rootAgent(snap domain.SessionSnapshot, def string) string {
	for _, a := range snap.Agents {
		if a.ParentID == "" && a.Template() == def {
			return a.ID
		}
	}
	return ""
}

// arrivals is how many user messages arrived for an agent, and the
// position of the last.
func arrivals(snap domain.SessionSnapshot, agent string) (int, int64) {
	n, last := 0, int64(0)
	for _, e := range snap.Entries {
		if e.Entry == "message" && e.ToAgent == agent && e.Kind == string(domain.KindUserMsg) {
			n, last = n+1, e.Pos
		}
	}
	return n, last
}

// parkedIn is the park of an actor parked in the session, if any.
func parkedIn(snap domain.SessionSnapshot) (domain.Park, bool) {
	for _, a := range snap.Agents {
		if a.Status == domain.AgentParked {
			return domain.LastParks(snap.Entries)[a.ID], true
		}
	}
	return domain.Park{}, false
}

// userMoved is the user's replay's wait: closed, an actor parked (the
// backstop, or a failure), or at rest once the user has stepped past the
// last message it was told (at position last).
func userMoved(user string, last int64) func(Reading) bool {
	return func(rd Reading) bool {
		if rd.Closed() {
			return true
		}
		if _, ok := parkedIn(rd.Snapshot); ok {
			return true
		}
		if !rd.AtRest {
			return false
		}
		return slices.ContainsFunc(rd.Snapshot.Entries, func(e domain.LedgerEntry) bool {
			return e.Entry == domain.EntryStep && e.Step != nil && e.Step.AgentID == user && e.Pos > last
		})
	}
}

// stepItems is the items an agent's steps past a position recorded, in
// order.
func stepItems(snap domain.SessionSnapshot, agent string, after int64) []domain.Item {
	var out []domain.Item
	for _, e := range snap.Entries {
		if e.Entry != domain.EntryStep || e.Step == nil || e.Step.AgentID != agent || e.Pos <= after {
			continue
		}
		var items []domain.Item
		if json.Unmarshal(e.Step.Entries, &items) == nil {
			out = append(out, items...)
		}
	}
	return out
}

// userSaid is what the user said past the last message it was told: its
// replies, and the arguments of its done call when it made one.
func userSaid(snap domain.SessionSnapshot, user string, last int64) ([]string, map[string]any, bool) {
	var replies []string
	for _, it := range stepItems(snap, user, last) {
		switch {
		case it.Kind() == domain.ItemFunctionCall && it.Name == UserTool:
			args := map[string]any{}
			_ = json.Unmarshal([]byte(it.Arguments), &args)
			return replies, args, true
		case it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant:
			if text := strings.TrimSpace(it.Text()); text != "" {
				replies = append(replies, text)
			}
		}
	}
	return replies, nil, false
}

// subjectSaid is what the subject (the entry root) said since the last
// user message it was posted, for the user to read.
func subjectSaid(snap domain.SessionSnapshot) string {
	subject := snap.Session.EntryAgent
	_, last := arrivals(snap, subject)
	var said []string
	for _, it := range stepItems(snap, subject, last) {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
			if text := strings.TrimSpace(it.Text()); text != "" {
				said = append(said, text)
			}
		}
	}
	if len(said) == 0 {
		return "(the agent said nothing)"
	}
	return strings.Join(said, "\n\n")
}

// messageText is a message's text ({"text": …}), else its payload as JSON.
func messageText(payload json.RawMessage) string {
	var p struct {
		Text *string `json:"text"`
	}
	if json.Unmarshal(payload, &p) == nil && p.Text != nil {
		return strings.TrimSpace(*p.Text)
	}
	return string(payload)
}

// transcript is the subject's conversation as its ledger reads, in order:
// the user messages it was posted ("You: …", the user's side) and its
// replies ("Agent: …"); the last n lines.
func transcript(snap domain.SessionSnapshot, n int) []string {
	subject := snap.Session.EntryAgent
	var lines []string
	for _, e := range snap.Entries {
		switch {
		case e.Entry == "message" && e.ToAgent == subject && e.Kind == string(domain.KindUserMsg):
			lines = append(lines, "You: "+messageText(e.Payload))
		case e.Entry == domain.EntryStep && e.Step != nil && e.Step.AgentID == subject:
			var items []domain.Item
			if json.Unmarshal(e.Step.Entries, &items) != nil {
				continue
			}
			for _, it := range items {
				if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
					if text := strings.TrimSpace(it.Text()); text != "" {
						lines = append(lines, "Agent: "+text)
					}
				}
			}
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// userOpening is the user's first message: its persona, its goal, the
// case's scenario, and the conversation so far.
func userOpening(c *Case, snap domain.SessionSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Persona: %s\n\nGoal: %s\n", c.Feed.Persona, c.Feed.Goal)
	if c.Scenario != "" {
		fmt.Fprintf(&b, "\nSituation: %s\n", c.Scenario)
	}
	lines := transcript(snap, openingLines)
	if len(lines) == 0 {
		b.WriteString("\nThe conversation has not started. Write your first message to the agent.\n")
		return b.String()
	}
	b.WriteString("\nThe conversation so far:\n")
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	b.WriteString("\nWrite your next message to the agent.\n")
	return b.String()
}
