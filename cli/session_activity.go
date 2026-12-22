package cli

import (
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// `arbor session activity`: the session told as activities and acts
// (GET /v1/apps/{app}/sessions/{id}/view/activity, docs/2026-11-10-design-activity.md), so a
// coding agent working on an app reads what its session did in a few dozen
// lines. The plain form prints the parts the route serves, in the layout of
// docs/activity/*.txt: an activity's head, its cause, its acts indented, a
// served call's output under its act, a child's activity nested under the
// act that started it.
func newSessionActivityCmd(cfg *cliConfig) *cobra.Command {
	var session, app, actor, after string
	var limit int
	var mechanics, asJSON bool
	c := &cobra.Command{
		Use:   "activity --session <id> [--actor <name>] [--mechanics] [--limit <n>] [--after <activity>] [--json]",
		Short: "Read what a session did: its activities (an actor's busy periods) and their acts, in plain sentences",
		Long: `Reads the session as activities (GET /v1/apps/{app}/sessions/{id}/view/activity): each actor's
busy period, from the message that woke it to idle again, told as the acts it did
(read a message, asked the model, ran a tool, asked its workspace, started a child,
waited, replied), with what each cost and how it ended. A workspace's work is told
under the act that asked it; a child's activity under the act that started it. A
ledger reader's read (an operator, or a role granted ledger.read).

Every page is read, oldest activity first; --limit reads one page of the newest
that many, and "more activities (--after <id>)" on stderr says how to read the
page before it (--after takes the cursor, next.before_activity under --json).
--actor keeps one actor's activities (its name or id); --mechanics shows the
bookkeeping acts and clauses too. --json prints the route's body, every page's
activities in it.

  arbor session activity --session s-1
  arbor session activity --session s-1 --actor fixer --mechanics
  arbor session activity --session s-1 --json | jq '.activities[] | {name, outcome, acts: [.acts[].kind]}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			if limit < 0 {
				return domain.Invalid("--limit is a positive number", domain.FieldDetail("limit", "range", strconv.Itoa(limit)))
			}
			base := ref.path("/view/activity")
			var read usecase.SessionActivityView
			before := after
			for {
				q := url.Values{}
				if limit > 0 {
					q.Set("limit", strconv.Itoa(limit))
				} else {
					q.Set("limit", strconv.Itoa(usecase.MaxActivityViewLimit))
				}
				if before != "" {
					q.Set("before_activity", before)
				}
				if actor != "" {
					q.Set("actor", actor)
				}
				var page usecase.SessionActivityView
				if err := cl.do(cmd.Context(), "GET", base+"?"+q.Encode(), nil, &page); err != nil {
					return err
				}
				acts := read.Activities
				read = page
				read.Activities = append(page.Activities, acts...)
				if page.Next == nil || limit > 0 {
					break
				}
				before = page.Next.BeforeActivity
			}
			if read.Activities == nil {
				read.Activities = []usecase.Activity{}
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), read)
			}
			writeActivity(cmd.OutOrStdout(), read, mechanics)
			if read.Next != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "more activities (--after %s)\n", read.Next.BeforeActivity)
			}
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&actor, "actor", "", "only this actor's activities (its name or id)")
	c.Flags().BoolVar(&mechanics, "mechanics", false, "show the bookkeeping acts and clauses too")
	c.Flags().IntVar(&limit, "limit", 0, "one page of the newest this many activities (0: every page)")
	c.Flags().StringVar(&after, "after", "", "continue past this cursor: the page before the activity it names (next.before_activity)")
	addJSONFlag(c, &asJSON, "print the route's body, every page's activities in it, oldest first")
	_ = c.MarkFlagRequired("session")
	return c
}

// activityRule is the line between two activities.
var activityRule = strings.Repeat("─", 96)

// writeActivity prints the view in the layout of docs/activity/*.txt.
func writeActivity(w io.Writer, v usecase.SessionActivityView, mechanics bool) {
	fmt.Fprintf(w, "SESSION %s   app %s   %s\n", v.Head.ID, v.Head.App, v.Head.State)
	names := map[string]string{}
	for _, a := range v.Actors {
		names[a.ID] = a.Name
	}
	var roster []string
	for _, a := range v.Actors {
		s := a.Name + " (" + a.Kind
		if p := names[a.ParentID]; p != "" {
			s += " of " + p
		}
		roster = append(roster, s+")")
	}
	fmt.Fprintf(w, "actors: %s\n", strings.Join(roster, ", "))
	// a child's activity is printed under the act that started it, when
	// the page holds both
	byID := map[string]usecase.Activity{}
	for _, a := range v.Activities {
		byID[a.ID] = a
	}
	nested := map[string]bool{}
	for _, a := range v.Activities {
		for _, act := range a.Acts {
			if act.Activity != "" && byID[act.Activity].ID != "" {
				nested[act.Activity] = true
			}
		}
	}
	p := &activityPrinter{w: w, mechanics: mechanics, byID: byID}
	for _, a := range v.Activities {
		if nested[a.ID] {
			continue
		}
		if a.Mechanical && !mechanics {
			p.hidden++
			continue
		}
		fmt.Fprintln(w)
		fmt.Fprintln(w, activityRule)
		p.activity(a, "")
	}
	fmt.Fprintln(w)
	if p.hidden > 0 {
		// hidden is a rendering: the route serves them all
		what := plural(p.hidden, "bookkeeping activity")
		if p.hidden > 1 {
			what = strconv.Itoa(p.hidden) + " bookkeeping activities"
		}
		fmt.Fprintf(w, "%s hidden; --mechanics shows them\n", what)
	}
}

type activityPrinter struct {
	w         io.Writer
	mechanics bool
	byID      map[string]usecase.Activity
	hidden    int // the bookkeeping activities left out (no --mechanics)
}

// activity prints one activity at the indent: its head, its causes, its
// acts, its quiet runs, what it needs, how it failed.
func (p *activityPrinter) activity(a usecase.Activity, indent string) {
	w := p.w
	head := []string{a.Name, "activity " + strconv.Itoa(a.N), clock(a.StartedAt)}
	if a.EndedAt != nil {
		head = append(head, usecase.Elapsed(a.EndedAt.Sub(a.StartedAt).Milliseconds()))
	}
	head = append(head, fmt.Sprintf("%s in %s", plural(a.Steps, "step"), plural(len(a.Turns), "turn")))
	if a.ModelCalls > 0 || a.ToolCalls > 0 {
		head = append(head, fmt.Sprintf("%s, %s, %d tokens in, %d out", plural(a.ModelCalls, "model call"), plural(a.ToolCalls, "tool call"), a.TokensIn, a.TokensOut))
	}
	head = append(head, money(a.CostMicros), a.Outcome)
	fmt.Fprintf(w, "%s%s\n", indent, strings.Join(head, " · "))
	if f := a.Follows; f != nil {
		// the activity that set the timer that woke it: by its number when
		// the page holds it, else by its id
		which := f.Activity
		if prev, ok := p.byID[f.Activity]; ok {
			which = strconv.Itoa(prev.N)
		}
		fmt.Fprintf(w, "%s  continues activity %s\n", indent, which)
	}
	for _, act := range a.Acts {
		if act.Cause && (p.mechanics || !act.Mechanical) {
			fmt.Fprintf(w, "%s  ▸ %s\n", indent, plainClause(act.Lead))
			// what the step that read it did beside (a timer it set, its close)
			for _, c := range act.Rest {
				if c.Mechanical && !p.mechanics {
					continue
				}
				fmt.Fprintf(w, "%s      %s\n", indent, plainClause(c))
			}
		}
	}
	fmt.Fprintln(w)
	for _, act := range a.Acts {
		if act.Cause {
			continue
		}
		if act.Mechanical && !p.mechanics {
			continue
		}
		p.act(act, indent+"    ")
	}
	for _, q := range a.Quiet {
		fmt.Fprintf(w, "%s    (%s)\n", indent, plainClause(q.Lead))
	}
	if len(a.Expecting) > 0 {
		var who []string
		for _, e := range a.Expecting {
			who = append(who, e.Name)
		}
		fmt.Fprintf(w, "%s  still expecting %s\n", indent, strings.Join(who, ", "))
	}
	if n := a.Needs; n != nil {
		line := fmt.Sprintf("%s  ⏸ needs a person: %s for %s", indent, n.Kind, n.Tool)
		if n.Prompt != "" {
			line += ": “" + flatLine(n.Prompt) + "”"
		}
		if who := addresseeWords(n.To); who != "" {
			line += " · " + who + " may answer"
		}
		fmt.Fprintln(w, line)
	}
	if f := a.Failure; f != nil {
		fmt.Fprintf(w, "%s  ✗ %s\n", indent, flatLine(f.Reason))
	}
}

// act prints one act: its lead (a duration after it), a served call's
// output lines, its rest clauses, and a child's activity it started.
func (p *activityPrinter) act(act usecase.Act, indent string) {
	w := p.w
	line := plainClause(act.Lead)
	switch act.Kind {
	case usecase.ActReplied:
		line = "◂ " + clock(act.At) + " " + line
	case usecase.ActAskedPerson:
		line = "⏸ " + line
	case usecase.ActCrashed, usecase.ActParked:
		line = "✗ " + line
	}
	if act.DurationMS != nil && (act.Kind == usecase.ActCalled || act.Kind == usecase.ActAsked || act.Kind == usecase.ActSaid) {
		line += " · " + usecase.Elapsed(*act.DurationMS)
	}
	fmt.Fprintf(w, "%s%s\n", indent, line)
	for _, l := range act.Output {
		fmt.Fprintf(w, "%s      %s\n", indent, l)
	}
	if act.OutputMore > 0 {
		fmt.Fprintf(w, "%s      … %s\n", indent, plural(act.OutputMore, "more line"))
	}
	for _, c := range act.Rest {
		if c.Mechanical && !p.mechanics {
			continue
		}
		fmt.Fprintf(w, "%s  %s\n", indent, plainClause(c))
	}
	if child, ok := p.byID[act.Activity]; ok && act.Activity != "" {
		if child.Mechanical && !p.mechanics {
			p.hidden++
			return
		}
		p.activity(child, indent+"  ")
	}
}

// plainClause is a clause's verb and parts plainly: quoted content in
// curly quotes, a value in backticks, the rest as it is.
func plainClause(c usecase.Clause) string {
	var b strings.Builder
	for _, part := range c.Parts {
		switch part.K {
		case "quote":
			b.WriteString("“" + part.V + "”")
		case "code":
			b.WriteString("`" + part.V + "`")
		default:
			b.WriteString(part.V)
		}
	}
	parts := b.String()
	switch {
	case c.Verb == "":
		return parts
	case parts == "" || strings.HasPrefix(parts, ":") || strings.HasPrefix(parts, ","):
		return c.Verb + parts
	}
	return c.Verb + " " + parts
}

// addresseeWords is who may answer a need, as the line says it.
func addresseeWords(to *usecase.NeedAddressee) string {
	switch {
	case to == nil:
		return ""
	case to.Operators:
		return "an operator"
	case to.Parent:
		return "its parent"
	case to.Participant != "":
		return "participant " + to.Participant
	case to.Role != "":
		return usecase.Article(to.Role) + " " + to.Role
	}
	return "anyone who may post to it"
}

func clock(t time.Time) string { return t.UTC().Format("15:04:05") }

func money(micros int64) string {
	if micros == 0 {
		return "$0"
	}
	return fmt.Sprintf("$%.4f", float64(micros)/1e6)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

func flatLine(s string) string { return strings.Join(strings.Fields(s), " ") }
