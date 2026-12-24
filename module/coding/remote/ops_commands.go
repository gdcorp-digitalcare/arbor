package remote

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
)

// ---- shell ------------------------------------------------------------------------------------

type shellResult struct {
	Process        string `json:"process"`
	State          string `json:"state"`
	Exit           *int   `json:"exit"`
	Reason         string `json:"reason"`
	Changed        any    `json:"changed"`
	OutputBytes    int64  `json:"output_bytes"`
	ElapsedSeconds int64  `json:"elapsed_seconds"`
	Cut            bool   `json:"cut"`
	NextOffset     int64  `json:"next_offset"`
	Next           string `json:"next"`
	Output         string `json:"output"`
	RefusedHosts   []struct {
		Host string `json:"host"`
		Port int64  `json:"port"`
		Why  string `json:"why"`
	} `json:"refused_hosts"`
	Detached *struct {
		Running int64    `json:"running"`
		Ended   int64    `json:"ended"`
		Names   []string `json:"names"`
	} `json:"detached"`
}

func (r *run) shell() (engine.Reply, error) {
	var a struct {
		Command    string  `json:"command"`
		Cwd        string  `json:"cwd"`
		Timeout    float64 `json:"timeout"`
		Background bool    `json:"background"`
		Watch      []struct {
			Name    string `json:"name"`
			Pattern string `json:"pattern"`
		} `json:"watch"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	if strings.TrimSpace(a.Command) == "" {
		return engine.Reply{}, domain.Invalid("shell runs a command: give command", domain.FieldDetail("command", "required", "the command line"))
	}
	args := map[string]any{"command": a.Command}
	if a.Cwd != "" {
		args["cwd"] = a.Cwd
	}
	if a.Timeout > 0 {
		// the daemon takes whole seconds: a part of one is a whole one
		args["timeout"] = int64(math.Ceil(a.Timeout))
	}
	if a.Background {
		args["background"] = true
	}
	if len(a.Watch) > 0 {
		ws := make([]map[string]any, len(a.Watch))
		for i, w := range a.Watch {
			ws[i] = map[string]any{"name": w.Name, "pattern": w.Pattern}
		}
		args["watch"] = ws
	}
	res, err := r.invoke("shell", args, true, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d shellResult
	if err := into("shell", res, shellForm, &d); err != nil {
		return engine.Reply{}, err
	}
	cwd := a.Cwd
	if cwd == "" {
		cwd = "."
	}
	ended := d.State != "running"
	switch {
	case a.Background:
		return r.startedProcess(a.Command, d, ended), nil
	case !ended:
		// still running at the call bound: it goes on as a process
		text := fmt.Sprintf("%s\n[still running after %ds: it is now background process %s; wait for it with the process operation, {action: \"wait\", id: %q, until: \"exit\"}, or kill it]\n",
			strings.TrimRight(d.Output, "\n"), d.ElapsedSeconds, d.Process, d.Process)
		rep := r.startedProcess(a.Command, d, false)
		var result map[string]any
		_ = jsonInto(rep.Result, &result)
		result["text"], result["timed_out"] = text, true
		rep.Result = mustJSON(result)
		return rep, nil
	}
	return r.finishedShell(a.Command, cwd, d), nil
}

// startedProcess is the reply to a command that is a background process: its
// id and what it printed first. The workspace's whole process table (the
// state's Processes) is the polling slice's, not read here.
func (r *run) startedProcess(command string, d shellResult, ended bool) engine.Reply {
	var text strings.Builder
	fmt.Fprintf(&text, "started process %s (%s)", d.Process, command)
	if ended {
		exit := 0
		if d.Exit != nil {
			exit = *d.Exit
		}
		fmt.Fprintf(&text, "; it ended already: %s, exit code %d", d.State, exit)
	} else {
		fmt.Fprintf(&text, "; it runs on: ask whether it is ready with the process operation, {action: \"wait\", id: %q, until: \"listening\" | \"exit\" | \"output\"}", d.Process)
	}
	if d.Output != "" {
		text.WriteString("\nits first output:\n" + d.Output)
	}
	view := engine.ProcessView{ID: d.Process, Command: command, State: d.State, Exit: d.Exit, Reason: d.Reason}
	return engine.Reply{
		Result: mustJSON(map[string]any{"text": text.String(), "process": d.Process, "output": d.Output}),
		Fact:   &engine.Fact{Kind: engine.FactProcess, Body: mustJSON(map[string]any{"processes": []engine.ProcessView{view}})},
	}
}

// finishedShell is the reply to a command that ended while the call waited:
// its exit, its output as a head and a tail, the whole kept as the process's
// output (output_ref is the process, read as artifact:<process>).
func (r *run) finishedShell(command, cwd string, d shellResult) engine.Reply {
	exit := 0
	if d.Exit != nil {
		exit = *d.Exit
	}
	timedOut := d.State == "killed" && strings.HasPrefix(d.Reason, engine.KilledAtTimeout)
	var text strings.Builder
	text.WriteString(d.Output)
	if d.Output != "" && !strings.HasSuffix(d.Output, "\n") {
		text.WriteByte('\n')
	}
	switch {
	case timedOut:
		text.WriteString("[timed out: the process group was killed; the output so far is above]\n")
	case d.State == "killed":
		fmt.Fprintf(&text, "[killed (%s), exit code %d]\n", d.Reason, exit)
	default:
		fmt.Fprintf(&text, "[exit code %d]\n", exit)
	}
	ref := ""
	if d.Cut {
		ref = d.Process
		fmt.Fprintf(&text, "[the whole output (%d characters) is kept as %s]\n", d.OutputBytes, ref)
	}
	var names []string
	if d.Detached != nil && (d.Detached.Running > 0 || d.Detached.Ended > 0) {
		names = d.Detached.Names
		fmt.Fprintf(&text, "[%d %s it started detached ended with it]\n", d.Detached.Ended+d.Detached.Running, plural(int(d.Detached.Ended+d.Detached.Running), "program", "programs"))
	}
	var refused []string
	for _, h := range d.RefusedHosts {
		x := fmt.Sprintf("%s:%d", h.Host, h.Port)
		if h.Why != "" {
			x += " (" + h.Why + ")"
		}
		refused = append(refused, x)
		fmt.Fprintf(&text, "[the proxy refused: %s]\n", x)
	}
	// chars: the daemon counts bytes, the engine characters; the count of what
	// the command printed is the daemon's output_bytes
	result := map[string]any{"text": text.String(), "output": d.Output, "exit": exit, "chars": d.OutputBytes, "cwd": cwd}
	body := map[string]any{"command": command, "cwd": cwd, "exit": exit, "chars": d.OutputBytes, "tail": tailOf(d.Output, 2<<10)}
	if timedOut {
		result["timed_out"], body["timed_out"] = true, true
	}
	if ref != "" {
		result["output_ref"], body["output_ref"] = ref, ref
	}
	if len(refused) > 0 {
		result["network_refused"], body["network_refused"] = refused, refused
	}
	if len(names) > 0 || (d.Detached != nil && d.Detached.Ended+d.Detached.Running > 0) {
		result["detached"], body["detached"] = names, len(names)
	}
	return engine.Reply{Result: mustJSON(result), Fact: &engine.Fact{Kind: engine.FactExec, Body: mustJSON(body)}}
}

func tailOf(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return engine.ValidUTF8(([]byte)(s[len(s)-n:]), true)
}

// ---- process ----------------------------------------------------------------------------------

type processArgs struct {
	Action  string `json:"action"`
	ID      string `json:"id"`
	Until   string `json:"until"`
	Pattern string `json:"pattern"`
	Name    string `json:"name"`
	Offset  int64  `json:"offset"`
	Limit   int64  `json:"limit"`
}

func (r *run) process() (engine.Reply, error) {
	var a processArgs
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	action := a.Action
	if action == "" {
		action = engine.ActionList
	}
	e, ok := processTable[action]
	if !ok {
		return engine.Reply{}, domain.Invalid(fmt.Sprintf("process does list, output, kill, wait or watch, not %q", a.Action), domain.FieldDetail("action", "enum", "list|output|kill|wait|watch"))
	}
	if e.refused != "" {
		return engine.Reply{}, refused(e.refused, e.why)
	}
	rep, err := e.run(r, a)
	if err != nil {
		return rep, err
	}
	switch action {
	case engine.ActionKill:
		r.stand(&rep, true)
	case engine.ActionWait:
		// a process that ended may have changed the tree
		var m struct {
			Waiting bool   `json:"waiting"`
			State   string `json:"state"`
		}
		if json.Unmarshal(rep.Result, &m) == nil && !m.Waiting && m.State != "running" {
			r.stand(&rep, true)
		}
	}
	return rep, nil
}

func needID(a processArgs) error {
	if a.ID == "" {
		return domain.Invalid("name the process: id (the process operation, action list, gives them)", domain.FieldDetail("id", "required", "a process id, p1"))
	}
	return nil
}

type processEntry struct {
	Process string `json:"process"`
	Command string `json:"command"`
	State   string `json:"state"`
	Exit    *int   `json:"exit"`
	Reason  string `json:"reason"`
	Ports   []int  `json:"ports"`
	Started string `json:"started"`
}

// processPages is how many pages of the daemon's process list one read takes;
// a table longer than that is cut, and says so.
const processPages = 20

// listProcesses is the workspace's whole process table, ended ones too: cut
// says it was longer than processPages pages and the rest was not read.
func (r *run) listProcesses() (views []engine.ProcessView, cut bool, err error) {
	cursor := ""
	for page := 0; page < processPages; page++ {
		args := map[string]any{"ended": true}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res, err := r.invoke("process_list", args, false, false)
		if err != nil {
			return nil, false, err
		}
		var d struct {
			Processes  []processEntry `json:"processes"`
			Cut        bool           `json:"cut"`
			NextCursor string         `json:"next_cursor"`
		}
		if err := into("process_list", res, nil, &d); err != nil {
			return nil, false, err
		}
		for _, p := range d.Processes {
			views = append(views, engine.ProcessView{ID: p.Process, Command: p.Command, State: p.State, Exit: p.Exit, Ports: p.Ports, StartedAt: p.Started, Reason: p.Reason})
		}
		if !d.Cut || d.NextCursor == "" {
			return views, false, nil
		}
		cursor = d.NextCursor
	}
	return views, true, nil
}

func (r *run) processList(a processArgs) (engine.Reply, error) {
	views, cut, err := r.listProcesses()
	if err != nil {
		return engine.Reply{}, err
	}
	var b strings.Builder
	if len(views) == 0 {
		b.WriteString("no background processes")
	}
	for i, v := range views {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s %s: %s", v.ID, v.State, v.Command)
		if len(v.Ports) > 0 {
			ps := make([]string, len(v.Ports))
			for j, p := range v.Ports {
				ps[j] = fmt.Sprint(p)
			}
			fmt.Fprintf(&b, " (listening on %s)", strings.Join(ps, ", "))
		}
		if v.Exit != nil {
			fmt.Fprintf(&b, " (exit code %d)", *v.Exit)
		}
		if v.StartedAt != "" {
			fmt.Fprintf(&b, " started %s", v.StartedAt)
		}
	}
	if views == nil {
		views = []engine.ProcessView{}
	}
	res := map[string]any{"text": b.String(), "processes": views}
	if cut {
		res["truncated"] = true
		res["text"] = b.String() + fmt.Sprintf("\n[the list stops at the first %d pages the host gave: processes after them are not shown]", processPages)
	}
	return engine.Reply{
		Result: mustJSON(res),
		State:  engine.StateDelta{Processes: views},
	}, nil
}

type processOutputResult struct {
	Process      string `json:"process"`
	State        string `json:"state"`
	Exit         *int   `json:"exit"`
	Reason       string `json:"reason"`
	Offset       int64  `json:"offset"`
	Output       string `json:"output"`
	NextOffset   int64  `json:"next_offset"`
	TotalBytes   int64  `json:"total_bytes"`
	DroppedBytes int64  `json:"dropped_bytes"`
	Cut          bool   `json:"cut"`
}

// processOutput reads a process's kept output as the actor's tool asks for
// it: lines, from line offset (1-based) for limit lines; with no offset, the
// last limit lines (default 100). The daemon pages by byte; the lines are cut
// here, from at most ScanBytes of the output.
func (r *run) processOutput(a processArgs) (engine.Reply, error) {
	if err := needID(a); err != nil {
		return engine.Reply{}, err
	}
	limit := int(a.Limit)
	if limit <= 0 {
		limit = DefaultOutputLines
	}
	var kept keptOutput
	var err error
	stop := 0
	if a.Offset == 0 {
		// the tail: the host's own tail, never the whole output
		kept, err = r.tailKept(a.ID, limit)
	} else {
		stop = int(a.Offset) - 1 + limit // lines past the range are not needed
		kept, err = r.readKept(a.ID, stop)
	}
	if err != nil {
		return engine.Reply{}, err
	}
	ls := kept.lines
	if len(ls) == 0 {
		if kept.total > 0 {
			return engine.Reply{Result: mustJSON(map[string]any{"text": fmt.Sprintf("process %s (%s) has printed %d bytes and no whole line yet", a.ID, kept.state, kept.total)})}, nil
		}
		return engine.Reply{Result: mustJSON(map[string]any{"text": fmt.Sprintf("process %s (%s) has printed nothing", a.ID, kept.state)})}, nil
	}
	result := map[string]any{"state": kept.state}
	var text string
	switch {
	case a.Offset == 0 && !kept.complete:
		// the end of an output that goes on before it: its lines have no
		// numbers to give
		var b strings.Builder
		fmt.Fprintf(&b, "process %s (%s), the last %d %s:\n", a.ID, kept.state, len(ls), plural(len(ls), "line", "lines"))
		for _, l := range ls {
			b.WriteString(cutLine(l) + "\n")
		}
		text = b.String()
	default:
		from := int(a.Offset)
		if a.Offset == 0 {
			from = max(1, len(ls)-limit+1)
		} else if !kept.complete && len(ls) < stop {
			return engine.Reply{}, scanRefusal(fmt.Sprintf("the range from line %d", from))
		}
		if from > len(ls) {
			return engine.Reply{}, domain.Invalid(fmt.Sprintf("offset %d is past the end: %s has %d lines; read from an offset of 1 to %d", from, a.ID, len(ls), len(ls)),
				domain.FieldDetail("offset", "max", fmt.Sprint(len(ls))))
		}
		body, first, to := numbered(ls, from, limit)
		result["from"], result["to"] = first, to
		var head string
		if kept.complete {
			result["lines"] = len(ls)
			head = fmt.Sprintf("process %s (%s), lines %d-%d of %d:\n", a.ID, kept.state, first, to, len(ls))
		} else {
			head = fmt.Sprintf("process %s (%s), lines %d-%d:\n", a.ID, kept.state, first, to)
		}
		text = head + body
		if to < len(ls) || !kept.complete {
			text += fmt.Sprintf("[showing lines %d-%d; continue with offset=%d]\n", first, to, to+1)
		}
	}
	if kept.dropped > 0 {
		text += fmt.Sprintf("[the first %d bytes of the output are no longer kept]\n", kept.dropped)
	}
	result["text"] = text
	return engine.Reply{Result: mustJSON(result)}, nil
}

func (r *run) processKill(a processArgs) (engine.Reply, error) {
	if err := needID(a); err != nil {
		return engine.Reply{}, err
	}
	if _, err := wireCallID(r.req.Call.ID); err != nil {
		return engine.Reply{}, err
	}
	res, err := r.invoke("process_kill", map[string]any{"process": a.ID}, true, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Process string `json:"process"`
		State   string `json:"state"`
		Exit    *int   `json:"exit"`
		Reason  string `json:"reason"`
	}
	if err := into("process_kill", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	text := fmt.Sprintf("killed process %s", d.Process)
	if d.State != "killed" {
		text = fmt.Sprintf("process %s is %s already", d.Process, d.State)
	}
	view := engine.ProcessView{ID: d.Process, State: d.State, Exit: d.Exit, Reason: d.Reason}
	return engine.Reply{
		Result: mustJSON(map[string]any{"text": text}),
		Fact:   &engine.Fact{Kind: engine.FactProcess, Body: mustJSON(map[string]any{"processes": []engine.ProcessView{view}})},
	}, nil
}

// processWatch is a declaration the translation keeps no state of: the
// daemon installs a watch only when a command starts (shell's watch), so a
// watch on a running process is polled by the module, which calls CheckOutput
// from its byte cursor. The answer says so and changes nothing.
func (r *run) processWatch(a processArgs) (engine.Reply, error) {
	if err := needID(a); err != nil {
		return engine.Reply{}, err
	}
	if a.Pattern == "" {
		return engine.Reply{}, domain.Invalid("a watch needs the pattern a line must match (a remote workspace cannot look a watch up by its name)", domain.FieldDetail("pattern", "required", "a regular expression (RE2)"))
	}
	if _, err := regexp.Compile(a.Pattern); err != nil {
		return engine.Reply{}, domain.Invalid("the pattern does not compile (RE2 syntax): "+err.Error(), domain.FieldDetail("pattern", "format.regexp", err.Error()))
	}
	return engine.Reply{Result: mustJSON(map[string]any{"id": a.ID, "polled": true,
		"text": fmt.Sprintf("process %s: the output is checked for %q when it is asked about (a remote workspace polls)", a.ID, a.Pattern)})}, nil
}

// lookup is a process as the daemon lists it: one listing, at once.
func (r *run) lookup(id string) (processEntry, error) {
	cursor := ""
	for page := 0; page < 20; page++ {
		args := map[string]any{"ended": true}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res, err := r.invoke("process_list", args, false, false)
		if err != nil {
			return processEntry{}, err
		}
		var d struct {
			Processes  []processEntry `json:"processes"`
			Cut        bool           `json:"cut"`
			NextCursor string         `json:"next_cursor"`
		}
		if err := into("process_list", res, nil, &d); err != nil {
			return processEntry{}, err
		}
		for _, p := range d.Processes {
			if p.Process == id {
				return p, nil
			}
		}
		if !d.Cut || d.NextCursor == "" {
			break
		}
		cursor = d.NextCursor
	}
	return processEntry{}, domain.New("not_found.process", fmt.Sprintf("this workspace has no process %s (process list gives them)", id)).WithRetryable(false)
}

// processWait says whether a condition holds on a process now, and never
// waits: the daemon's own wait blocks inside the call up to its bound, which
// would hold the workspace's step. When the condition holds, or can no longer
// hold because the process ended, it answers that; otherwise it answers
// waiting, and the module asks again (a pattern is checked with CheckOutput
// from the module's cursor).
func (r *run) processWait(a processArgs) (engine.Reply, error) {
	if err := needID(a); err != nil {
		return engine.Reply{}, err
	}
	switch a.Until {
	case engine.UntilExit, engine.UntilListen:
	case engine.UntilOutput:
		if a.Pattern == "" {
			return engine.Reply{}, domain.Invalid("wait until output needs the pattern a line must match (a remote workspace cannot look a watch up by its name)", domain.FieldDetail("pattern", "required", "a regular expression (RE2)"))
		}
	default:
		return engine.Reply{}, domain.Invalid(fmt.Sprintf("wait until exit, listening or output, not %q", a.Until), domain.FieldDetail("until", "enum", "exit|listening|output"))
	}
	what := map[string]string{engine.UntilExit: "ended", engine.UntilListen: "listening", engine.UntilOutput: "printing a match"}[a.Until]
	base := map[string]any{"id": a.ID}
	var state, reason string
	var exit *int
	if a.Until == engine.UntilOutput {
		chk, err := r.c.CheckOutput(r.ctx, a.ID, a.Pattern, a.Offset)
		if err != nil {
			return engine.Reply{}, err
		}
		state, reason, exit = chk.State, chk.Reason, chk.Exit
		base["state"] = state
		if chk.Matched {
			base["line"], base["offset"] = chk.Line, chk.LineOffset
			base["text"] = fmt.Sprintf("process %s printed: %s", a.ID, chk.Line)
			return engine.Reply{Result: mustJSON(base)}, nil
		}
	} else {
		p, err := r.lookup(a.ID)
		if err != nil {
			return engine.Reply{}, err
		}
		state, reason, exit = p.State, p.Reason, p.Exit
		base["state"] = state
		if a.Until == engine.UntilListen && len(p.Ports) > 0 {
			base["port"], base["ports"] = p.Ports[0], p.Ports
			base["text"] = fmt.Sprintf("process %s is listening on port %d (http://localhost:%d)", a.ID, p.Ports[0], p.Ports[0])
			return engine.Reply{Result: mustJSON(base)}, nil
		}
	}
	if state == "running" {
		base["waiting"] = true
		base["text"] = fmt.Sprintf("process %s is running and is not yet %s", a.ID, what)
		return engine.Reply{Result: mustJSON(base)}, nil
	}
	text := fmt.Sprintf("process %s %s with exit code %v", a.ID, state, exitOf(exit))
	if state == "lost" {
		base["reason"] = reason
		text = fmt.Sprintf("process %s was lost (%s)", a.ID, reason)
	} else {
		base["exit"] = exitOf(exit)
		if reason != "" {
			base["reason"] = reason
		}
	}
	if a.Until != engine.UntilExit {
		text += ", before it was " + what
	}
	// what the process printed is kept: say how much, as the engine does
	if res, err := r.invoke("process_output", map[string]any{"process": a.ID, "limit": 1}, false, false); err == nil {
		var d processOutputResult
		if into("process_output", res, nil, &d) == nil && d.TotalBytes > 0 {
			base["output_bytes"] = d.TotalBytes
			text += fmt.Sprintf("; its output is kept (%d bytes)", d.TotalBytes)
		}
	}
	base["text"] = text
	return engine.Reply{Result: mustJSON(base)}, nil
}

func exitOf(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}
