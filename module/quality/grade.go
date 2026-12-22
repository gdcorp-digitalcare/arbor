package quality

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/module/quality/match"
)

// Grading a ledger (docs/2026-11-08-design-eval-v2.md §4, §6): an eval's matcher
// finds the moments of a session's ledger; each moment's checks are read
// against its window; when the eval has a judge and no check failed, the
// judge grades the moment once, a session of the judge's app opened at its
// root and fed one message (the rubric, the score names, the context with
// the window marked), its answer the named scores of its score call; the
// grade rule folds them; the grades are written. The grade is the join:
// a live session, a replay and a probe are graded the same way.

// A judge's session is marked quality.role judge (RoleJudge), with the
// eval (quality.eval, quality.version) and the session it grades
// (quality.graded).
const (
	labelEval    = "quality.eval"
	labelGraded  = "quality.graded"
	labelVersion = "quality.version"
	// RoleJudge is the quality.role mark on a judge's session.
	RoleJudge = "judge"
)

// GradeSession grades session by app's eval (its latest version): the
// session read through the host (a live session, or an archived one from
// its archive file), graded (GradeLedger) and its grades written. A session
// of another app is not_found.session.
func (m *Module) GradeSession(ctx context.Context, app, eval, session string) ([]Grade, error) {
	if m.d.Host == nil {
		return nil, noHost()
	}
	e, err := m.d.Store.GetEval(ctx, app, eval, 0)
	if err != nil {
		return nil, err
	}
	rd, err := m.d.Host.Snapshot(ctx, session)
	if err != nil {
		return nil, err
	}
	if rd.Snapshot.Session.App != app {
		return nil, domain.NotFound("session", session)
	}
	return m.GradeLedger(ctx, e, rd)
}

// GradeLedger grades a session's reading by an eval's version and writes
// the grades, one per moment its matcher finds (a regrade of a moment
// replaces its grade). The reading holds the session's ledger and outside
// rows (Host.Snapshot's); whether the session has closed is its status.
func (m *Module) GradeLedger(ctx context.Context, e Eval, rd Reading) ([]Grade, error) {
	return m.grade(ctx, e, rd, gradeScope{source: GradeSource{Kind: SourceOnDemand}})
}

// gradeScope narrows what a grading takes: the moments whose window starts
// past a point (past holds of the row the window starts at; nil: every
// one), the moment whose window starts at a position (at; 0: every one),
// only the first of them (first), the run whose replay it grades (run, on
// every grade) and the component grading (source).
type gradeScope struct {
	past   func(domain.LedgerEntry) bool
	at     int64
	first  bool
	run    string
	source GradeSource
}

// grade grades rd by e within scope and writes the grades.
func (m *Module) grade(ctx context.Context, e Eval, rd Reading, scope gradeScope) ([]Grade, error) {
	snap := rd.Snapshot
	checks, err := check.ParseList(mustJSON(e.Checks))
	if len(e.Checks) == 0 {
		checks, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	slices := e.Matcher.Match(match.ActorsOf(snap.Agents), snap.Entries, rd.Closed())
	at := map[int64]domain.LedgerEntry{}
	for _, x := range snap.Entries {
		at[x.Pos] = x
	}
	out := make([]Grade, 0, len(slices))
	for _, s := range slices {
		if scope.past != nil && !scope.past(at[s.From]) || scope.at > 0 && s.From != scope.at {
			continue
		}
		if scope.first && len(out) > 0 {
			break
		}
		g := Grade{App: e.App, Eval: e.Name, Version: e.Version, Session: snap.Session.ID, Slice: s, Run: scope.run, Source: scope.source,
			Ingress: snap.Session.Labels[domain.LabelIngress], Revision: snap.Session.Revision, Arm: snap.Session.Labels[LabelArm],
			MatchedAt: at[s.To].At.UTC()}
		if scope.run == "" {
			// a live session's: found by its partition when that is erased
			g.Partition = snap.Session.Partition
		}
		subject := ""
		if len(s.Actors) > 0 {
			subject = s.Actors[0]
		}
		if len(checks) > 0 {
			g.Checks = check.Evaluate(checks, check.WindowSide(snap, s.From, s.To, subject), nil)
		}
		failed := !check.Summarize(g.Checks).OK()
		if j := e.Judge; j != nil {
			app, root := m.judgeOf(e)
			g.Judge = &JudgeGrade{Agent: root, App: app}
			if failed {
				g.Judge.Skipped = true
			} else {
				m.judgeMoment(ctx, e, snap, s, g.Judge)
				g.CostMicros = g.Judge.CostMicros
			}
		}
		fold(&g, e)
		g.At = m.d.Clock.Now().UTC()
		if err := m.d.Store.PutGrade(ctx, g); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

// fold is the default grade rule: any failed check is 0; otherwise the
// judge's named grade score, its other scores the measures; no judge, 1.
// A judge that could not answer leaves no value, and the grade says why.
func fold(g *Grade, e Eval) {
	v := 1.0
	switch {
	case !check.Summarize(g.Checks).OK():
		v = 0
	case e.Judge != nil && g.Judge != nil && g.Judge.Error != "":
		g.Error = "the judge could not grade: " + g.Judge.Error
		return
	case e.Judge != nil && g.Judge != nil:
		name := e.Judge.ScoreName()
		score, ok := g.Judge.Scores[name]
		if !ok {
			g.Judge.Error = fmt.Sprintf("the judge answered no score named %q", name)
			g.Error = "the judge could not grade: " + g.Judge.Error
			return
		}
		v = score
		for k, x := range g.Judge.Scores {
			if k == name {
				continue
			}
			if g.Measures == nil {
				g.Measures = map[string]float64{}
			}
			g.Measures[k] = x
		}
	}
	g.Value = &v
}

// judgeOf is the app and the root an eval's judge runs at: the shipped
// grader's, or a root of the eval's own app.
func (m *Module) judgeOf(e Eval) (string, string) {
	if e.Judge.Shipped() {
		return QualityApp, Grader
	}
	return e.App, e.Judge.Agent
}

// judgeMoment runs the judge once over the moment s of snap: its session
// opened, fed, waited on under the backstop, stopped, read, and let go;
// its answer, its cost, or why it could not answer, into jg.
func (m *Module) judgeMoment(ctx context.Context, e Eval, snap domain.SessionSnapshot, s match.Slice, jg *JudgeGrade) {
	h := m.d.Host
	bg := context.WithoutCancel(ctx)
	labels := map[string]string{labelEval: e.Name, labelGraded: snap.Session.ID, LabelRole: RoleJudge, labelVersion: strconv.Itoa(e.Version)}
	t, err := h.Open(ctx, SessionSpec{App: jg.App, Root: jg.Agent, Until: capOf(Until{Kind: UntilTurn}, Policy{}), Labels: labels})
	if err != nil {
		jg.Error = errText(err)
		return
	}
	jg.Session = t.Session
	defer func() {
		if err := m.release(bg, t.Session); err != nil {
			m.d.Logger.WarnContext(ctx, "quality: a judge's session was not purged", "eval", e.Name, "session", t.Session, "err", err)
			return
		}
		jg.Session = ""
	}()
	payload := mustJSON(map[string]string{"text": judgeText(e, snap, s)})
	if err := h.Post(ctx, t.Session, Given{Root: jg.Agent, Kind: string(domain.KindUserMsg), Payload: payload}); err != nil {
		jg.Error = errText(err)
		return
	}
	rd, err := h.Wait(ctx, t.Session, judged(jg.Agent))
	if err == nil && !rd.Closed() {
		if err = h.Terminate(ctx, t.Session); err == nil {
			rd, err = h.Wait(ctx, t.Session, Reading.Closed)
		}
	}
	if err != nil {
		jg.Error = errText(err)
		return
	}
	side := check.SideOf(rd.Snapshot, 0)
	jg.CostMicros = meterOf(side).Get(domain.CounterCostMicros)
	scores, reason, err := namedScores(side, jg.Agent)
	if err != nil {
		jg.Error = err.Error()
		return
	}
	jg.Scores, jg.Reason = scores, reason
}

// judgeText is the one message a judge is fed: the rubric, the scores to
// answer, and the context with the window marked.
func judgeText(e Eval, snap domain.SessionSnapshot, s match.Slice) string {
	var b strings.Builder
	if e.Judge.Rubric != "" {
		fmt.Fprintf(&b, "Rubric:\n%s\n\n", e.Judge.Rubric)
	}
	fmt.Fprintf(&b, "Answer through your %s call with named scores from 0 (fails the rubric) to 1 (meets it fully): one named %q, and any other the rubric asks for.\n\n",
		JudgeTool, e.Judge.ScoreName())
	ctxs := match.Context{}
	if e.Matcher.Context != nil {
		ctxs = *e.Matcher.Context
	}
	b.WriteString(match.Transcript(snap.Agents, snap.Entries, snap.Outside, s, ctxs))
	return b.String()
}

// namedScores reads the judge's answer from its session: the first score
// call its root made, its scores (each a number from 0 to 1, by name) and
// its reason.
func namedScores(side check.Side, root string) (map[string]float64, string, error) {
	mine := map[string]bool{}
	for _, a := range side.Actors {
		if a.Definition == root {
			mine[a.ID] = true
		}
	}
	for _, st := range side.Steps {
		if !mine[st.AgentID] {
			continue
		}
		for _, it := range st.Recorded {
			if it.Kind != domain.RecordedCall || it.Name != JudgeTool {
				continue
			}
			args, _ := it.Value.(map[string]any)
			raw, _ := args["scores"].(map[string]any)
			if len(raw) == 0 {
				return nil, "", fmt.Errorf("the judge's %s call names no scores: %v", JudgeTool, args["scores"])
			}
			names := make([]string, 0, len(raw))
			for k := range raw {
				names = append(names, k)
			}
			sort.Strings(names)
			out := make(map[string]float64, len(raw))
			for _, k := range names {
				v, ok := raw[k].(float64)
				if !ok || v < 0 || v > 1 {
					return nil, "", fmt.Errorf("the judge's score %q is not a number from 0 to 1: %v", k, raw[k])
				}
				out[k] = v
			}
			reason, _ := args["reason"].(string)
			return out, strings.TrimSpace(reason), nil
		}
	}
	return nil, "", fmt.Errorf("the judge answered no %s call", JudgeTool)
}

// ListGrades is app's eval's grades, newest first, filtered.
func (m *Module) ListGrades(ctx context.Context, app, eval string, f GradeFilter) ([]Grade, error) {
	if _, err := m.d.Store.GetEval(ctx, app, eval, 0); err != nil {
		return nil, err
	}
	return m.d.Store.ListGrades(ctx, app, eval, f)
}

// judged is the judge's session's wait: closed, an actor parked (the
// backstop, or a failure), or at rest once the judge has stepped.
func judged(root string) func(Reading) bool {
	return func(rd Reading) bool {
		if rd.Closed() {
			return true
		}
		for _, a := range rd.Snapshot.Agents {
			if a.Status == domain.AgentParked {
				return true
			}
		}
		if !rd.AtRest {
			return false
		}
		for _, a := range rd.Snapshot.Agents {
			if a.Template() != root {
				continue
			}
			for _, s := range rd.Snapshot.Steps {
				if s.AgentID == a.ID {
					return true
				}
			}
		}
		return false
	}
}
