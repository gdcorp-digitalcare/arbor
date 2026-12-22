package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/usecase"
)

// Exit codes of arbor run beyond the error mapping in root.go.
const (
	exitOutcomeFailed    = 1
	exitOutcomeCancelled = 2
	exitTimeout          = 124
)

// newRunCmd is `arbor run <app>`: the single-node deployment in one command
// (model.md §16). It builds the app's TypeScript sources through the node's
// build use case (which stores the version in an in-process store), puts
// settings, creates a session,
// posts the task to the entry root, follows the ledger, prints what the
// agent says, and exits by the outcome. No Postgres, Redis, or node needed.
func newRunCmd(cfg *cliConfig) *cobra.Command {
	var settings, entry, task, taskFile, as, until string
	var inputs, labels []string
	var timeout time.Duration
	var asJSON, quiet, verbose bool
	c := &cobra.Command{
		Use:   "run <app-dir | app.ts>",
		Short: "Run an app to completion in this process: build it from sources, publish, create a session, post the task, print the reply, exit by outcome",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			hdrs, err := parseModelHeaders(cfg.modelHeaderPairs)
			if err != nil {
				return err
			}
			cfg.ModelHeaders = hdrs
			text, err := readTask(task, taskFile)
			if err != nil {
				return err
			}
			if until != "reply" && until != "closed" {
				return domain.Invalid("unknown --until", domain.FieldDetail("until", "enum", until+" (reply|closed)"))
			}
			identity, err := runIdentity(as)
			if err != nil {
				return err
			}
			if verbose {
				cfg.LogWriter = os.Stderr
			}
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			r := &runner{cfg: cfg, out: os.Stdout, errOut: os.Stderr, quiet: quiet || asJSON, verbose: verbose}
			res, err := r.run(ctx, runSpec{
				path: args[0], entry: entry, settings: settings, inputs: kv(inputs), labels: kv(labels),
				task: text, identity: identity, until: until, timeout: timeout,
			})
			if asJSON {
				if err := printJSON(res); err != nil {
					return err
				}
			}
			if err != nil {
				return err
			}
			if res.exit != 0 {
				os.Exit(res.exit)
			}
			return nil
		},
	}
	c.Flags().StringVar(&settings, "settings", "", "app settings file (YAML or JSON)")
	c.Flags().StringVar(&entry, "entry", "app.ts", "entry file when the app is a TypeScript directory")
	c.Flags().StringArrayVar(&inputs, "input", nil, "session input k=v (repeatable): the session's inputs, what the bundle declares as inputs")
	c.Flags().StringArrayVar(&labels, "label", nil, "session label k=v (repeatable)")
	c.Flags().StringVar(&task, "task", "", "the task, posted to the entry root as a user message; - reads stdin")
	c.Flags().StringVar(&taskFile, "task-file", "", "read the task from this file")
	c.Flags().StringVar(&as, "as", "anonymous", "the caller's audience: anonymous, or any well-formed audience (employee and service hold the operator scopes)")
	c.Flags().StringVar(&until, "until", "reply", "when the run is done: reply (the entry root's first reply to the task) | closed (the session closes; exit by its outcome)")
	c.Flags().DurationVar(&timeout, "timeout", 10*time.Minute, "give up after this long (exit 124)")
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON object at the end instead of the transcript")
	c.Flags().BoolVar(&quiet, "quiet", false, "print the final reply only")
	c.Flags().BoolVar(&verbose, "verbose", false, "node logs on stderr")
	addModelFlags(c, cfg)
	return c
}

func readTask(task, file string) (string, error) {
	switch {
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", domain.Invalid("cannot read task file", domain.FieldDetail("task-file", "io", err.Error()))
		}
		return strings.TrimSpace(string(b)), nil
	case task == "-":
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", domain.Invalid("cannot read task from stdin", domain.FieldDetail("task", "io", err.Error()))
		}
		return strings.TrimSpace(string(b)), nil
	}
	return task, nil
}

// runIdentity is who `arbor run --as` talks as: anonymous, or any
// well-formed audience holding what the default scope table gives it
// (auth.DefaultScopes: employee and service are operators).
func runIdentity(as string) (domain.Identity, error) {
	aud := domain.Audience(as)
	if aud == domain.AudienceAnonymous {
		return domain.Anonymous(), nil
	}
	if d := domain.AudienceDetail("as", aud); d != nil {
		return domain.Identity{}, domain.Invalid("malformed audience", *d)
	}
	id := domain.Identity{Subject: "arbor-run", Audience: aud}
	id.Scopes = auth.DefaultScopes().Scopes(id)
	return id, nil
}

type runSpec struct {
	path, entry, settings string
	inputs, labels        map[string]string
	task                  string
	identity              domain.Identity
	until                 string
	timeout               time.Duration
}

// runResult is what arbor run reports (and prints with --json).
type runResult struct {
	SessionID string `json:"session_id"`
	App       string `json:"app"`
	Entry     string `json:"entry_agent"`
	Reply     string `json:"reply,omitempty"`
	Status    string `json:"status,omitempty"`     // the outcome's, when the session closed
	EndReason string `json:"end_reason,omitempty"` // the outcome's
	TimedOut  bool   `json:"timed_out,omitempty"`
	exit      int
}

type runner struct {
	cfg     *cliConfig
	out     io.Writer
	errOut  io.Writer
	quiet   bool
	verbose bool
	// nodeBuilt is told of the run's node once it is built (nil: nobody):
	// the tests' look at where its coding home's runtime root is
	nodeBuilt func(*arbor.App)
}

// runSettings is what a run puts as the app's settings: the --settings
// file, and for an app that uses the coding module coding.workspace.local
// set to the project's own directory when the settings name no local clone
// (a run with no settings anywhere puts the app's roles admitting the run's
// identity, so the record it writes still admits the run).
func (r *runner) runSettings(ctx context.Context, a *arbor.App, m domain.Manifest, spec runSpec, dir string, coding bool) (domain.AppSettings, error) {
	var s domain.AppSettings
	switch {
	case spec.settings != "":
		var err error
		if s, err = arbor.ReadSettingsFile(spec.settings); err != nil {
			return s, err
		}
	default:
		cur, err := a.Stores.Catalog.GetAppSettings(ctx, m.App)
		switch {
		case err == nil:
			s = cur
		case domain.HasCode(err, "not_found"):
			aud := spec.identity.Audience
			if aud == "" {
				aud = domain.AudienceAnonymous
			}
			s = domain.AppSettings{App: m.App, Roles: map[string][]domain.Admit{}}
			for role := range m.ParticipantRoles() {
				s.Roles[role] = []domain.Admit{domain.AdmitAudience(aud)}
			}
		default:
			return s, err
		}
	}
	if coding {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return s, domain.Internal("arbor run: the project's directory", err)
		}
		var c codingmod.Config
		if s, c, err = codingmod.WithLocal(s, abs); err != nil {
			return s, err
		}
		sandbox := "this node runs no coding module"
		if a.Coding != nil && a.Coding.Sandboxes() != nil {
			if s, err := a.Coding.Sandboxes().Choose(c.Sandbox); err != nil {
				sandbox = "none can run, so every command is refused: " + domain.As(err).Reason
			} else {
				sandbox = s.Name()
				if s.Name() == codingmod.SandboxNone {
					sandbox += " (no isolation: coding.sandbox is none on a node that lists none in --coding-sandbox)"
				}
			}
		}
		fmt.Fprintf(r.errOut, "%s: coding: a local workspace works beside %s, on a branch of its own; sandbox: %s\n", m.App, c.LocalPath(), sandbox)
	}
	return s, nil
}

func (r *runner) run(ctx context.Context, spec runSpec) (runResult, error) {
	res := runResult{}
	dir, appEntry, err := appSources(spec.path, spec.entry)
	if err != nil {
		return res, err
	}
	src, err := usecase.CollectBundleSources(dir, appEntry)
	if err != nil {
		return res, err
	}

	// The local profile: every store in this process. Nothing survives the
	// run unless a store or data dir was named (then SQLite keeps the record).
	nodeCfg := r.cfg.Config
	if nodeCfg.Store == "" && nodeCfg.DataDir == "" {
		nodeCfg.InMemory = true
	} else if nodeCfg.Store == "" {
		nodeCfg.Store = "sqlite"
	}
	if nodeCfg.Ephemeral == "" {
		nodeCfg.Ephemeral = "memory"
	}
	if nodeCfg.Auth == "" {
		nodeCfg.Auth = "local,jwt"
	}
	// A coding app works beside the project's own clone
	// (docs/2026-11-09-design-coding-tools.md §6): the project's directory is a root
	// a local workspace may name, and a run with no data dir keeps its
	// clones in a temporary home, removed with the run.
	if abs, err := filepath.Abs(dir); err == nil {
		nodeCfg.CodingRoots = append(append([]string{}, nodeCfg.CodingRoots...), abs)
	}
	tempHome := false
	if nodeCfg.CodingHome == "" && nodeCfg.DataDir == "" {
		home, err := os.MkdirTemp("", "arbor-run-coding-")
		if err != nil {
			return res, domain.Internal("arbor run: a home for the workspaces", err)
		}
		defer os.RemoveAll(home)
		nodeCfg.CodingHome, tempHome = home, true
	}
	a, err := r.cfg.newNode(ctx, nodeCfg)
	if err != nil {
		return res, err
	}
	shutdown := func() {
		closing, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = a.Stores.Close(closing)
		_ = a.Telemetry.Shutdown(closing)
	}
	// the node owns its coding home while it runs (App.Run does the same)
	release, err := a.HoldCodingHome(ctx)
	if err != nil {
		shutdown()
		return res, err
	}
	if r.nodeBuilt != nil {
		r.nodeBuilt(a)
	}
	nodeCtx, stopNode := context.WithCancel(ctx)
	nodeDone := make(chan error, 1)
	go func() { nodeDone <- a.Node.Run(nodeCtx) }()
	<-a.Node.Ready()
	defer func() {
		stopNode()
		<-nodeDone
		// a temporary coding home goes with the run (the defer above), and
		// so does its runtime root under /tmp: no later node has that home,
		// so none would sweep it
		if tempHome && a.Coding != nil {
			if err := a.Coding.RemoveRuntimeRoot(); err != nil {
				fmt.Fprintf(r.errOut, "arbor run: the workspaces' runtime directory was left: %v\n", err)
			}
		}
		release()
		shutdown()
	}()

	// The app is built the one way any version is: from its sources,
	// through the node's build use case, which stores what it built.
	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("arbor-run"))
	// A dev build (0.1.0-dev.N) unless the sources carry a package.json
	// version, which is then released as is.
	built, err := a.Build.Do(svc, usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Label: "latest",
		Dev: usecase.DevUnlessVersioned(src.Files), Defaults: src.Defaults, Scope: src.Scope})
	if err != nil {
		return res, err
	}
	var failures []domain.Detail
	for _, d := range built.Diagnostics {
		line := fmt.Sprintf("%s:%d:%d: %s: %s", d.File, d.Line, d.Col, d.Severity, d.Message)
		fmt.Fprintln(r.errOut, line)
		if d.Severity == "error" {
			failures = append(failures, domain.FieldDetail("app", "build", line))
		}
	}
	if !built.OK {
		return res, domain.Invalid("the app failed to build", failures...)
	}
	m, err := domain.ParseManifest(built.Manifest)
	if err != nil {
		return res, err
	}
	res.App = m.App
	_, coding := m.Uses[domain.CodingModule]
	if spec.settings != "" || coding {
		s, err := r.runSettings(ctx, a, m, spec, dir, coding)
		if err != nil {
			return res, err
		}
		// the node's own values: the environment document, over the
		// defaults the app's arbor.yaml carried, put only when it says
		// something new; a session runs a revision's settings, never the
		// live row (model.md §6), so the release just built is published
		// with them, reusing latest's revision when it already runs them (a
		// second run over one data dir mints nothing)
		warnings, err := a.PutSettingsWarned(ctx, s)
		if err != nil {
			return res, err
		}
		for _, w := range warnings {
			fmt.Fprintf(r.errOut, "%s: settings warning: %s: %s\n", m.App, w.Field, w.Message)
		}
	}

	var params json.RawMessage
	if len(spec.inputs) > 0 {
		params, _ = json.Marshal(spec.inputs) // the params object is the inputs (usecase.CreateSession)
	}
	// through latest, at the first exposed root
	created, err := a.CreateSession.Do(domain.WithIdentity(ctx, spec.identity), usecase.CreateSessionCmd{App: m.App, Params: params, Labels: spec.labels})
	if err != nil {
		return res, err
	}
	res.SessionID = created.Session.ID
	entry := created.Session.EntryAgent
	if entry == "" {
		if exposed := m.ExposedRoots(); len(exposed) > 0 && created.Roots[exposed[0]] != "" {
			entry = created.Roots[exposed[0]] // the first exposed root
		} else {
			for _, name := range m.Roots {
				if entry = created.Roots[name]; entry != "" {
					break // the first root with a row (an instanced root has none yet)
				}
			}
		}
	}
	res.Entry = entry
	if entry == "" {
		return res, domain.Invalid("the app has no root to talk to", domain.FieldDetail("manifest.roots", "required", "at least one root"))
	}
	r.note("session %s  app=%s  entry=%s", created.Session.ID, m.App, entry)

	// The process running the app is its operator: it posts the task, reads
	// the session and ends it as the service, through the same use cases
	// the edge runs (the caller resolved once, as the edge resolves it),
	// whoever the session was created as.
	op, err := a.Callers.Session(svc, created.Session.ID)
	if err != nil {
		return res, err
	}
	// The task goes to the entry root as a user message.
	var taskPos int64
	var taskMessage string
	if spec.task != "" {
		payload, _ := json.Marshal(map[string]string{"text": spec.task})
		posted, err := a.PostMessage.Do(svc, op, usecase.PostMessageCmd{AgentID: entry, Kind: domain.KindUserMsg, Payload: payload})
		if err != nil {
			return res, err
		}
		taskPos, taskMessage = posted.Seq, posted.MessageID
	}
	entryAgent, err := a.Tail.ByID(svc, op, entry)
	if err != nil {
		return res, err
	}

	deadline := time.NewTimer(spec.timeout)
	defer deadline.Stop()
	f := &follower{a: a, svc: svc, op: op, entryAgent: entryAgent, entry: entry, out: r.out, quiet: r.quiet, taskPos: taskPos, taskMessage: taskMessage}
	for {
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-deadline.C:
			res.TimedOut = true
			res.exit = exitTimeout
			f.finish()
			r.endSession(ctx, a, op)
			return res, nil
		case <-time.After(100 * time.Millisecond):
		}
		closed, err := f.poll(ctx)
		if err != nil {
			return res, err
		}
		res.Reply = f.reply
		if f.outcome != nil {
			res.Status, res.EndReason = f.outcome.Status, f.outcome.EndReason
		}
		switch {
		case spec.until == "reply" && f.replied:
			// The task was answered: the session is done with, whatever its
			// own outcome would say.
			f.finish()
			r.endSession(ctx, a, op)
			return res, nil
		case closed:
			f.finish()
			if f.outcome == nil {
				res.exit = exitOutcomeFailed
				return res, nil
			}
			switch f.outcome.Status {
			case domain.OutcomeSucceeded, domain.OutcomeClosed: // a quiet close is not a failure
			case domain.OutcomeCancelled:
				res.exit = exitOutcomeCancelled
			default:
				res.exit = exitOutcomeFailed
			}
			return res, nil
		}
	}
}

// endSession terminates the session gracefully (the use case the edge's
// DELETE runs) and gives its agents a moment for their final turns, so the
// store's record is complete.
func (r *runner) endSession(ctx context.Context, a *arbor.App, op domain.Caller) {
	svc := domain.WithIdentity(context.WithoutCancel(ctx), domain.ServiceIdentity("arbor-run"))
	sessionID := op.Scope.Session
	now := func() (domain.Caller, error) { return a.Callers.Session(svc, sessionID) } // the session as it is now
	c, err := now()
	if err != nil {
		return
	}
	if _, err := a.TerminateSession.Do(svc, c); err != nil {
		return
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case <-deadline:
			return
		case <-time.After(50 * time.Millisecond):
		}
		if c, err := now(); err == nil {
			if got, err := a.GetSession.Do(svc, c); err == nil && got.Session.Status == domain.SessionClosed {
				return
			}
		}
	}
}

func (r *runner) note(format string, args ...any) {
	if r.verbose {
		fmt.Fprintf(r.errOut, format+"\n", args...)
	}
}

// follower reads the session's ledger and the entry root's streamed text as
// they happen, printing the conversation from the entry root's side.
type follower struct {
	a          *arbor.App
	svc        context.Context // the service identity's
	op         domain.Caller   // the service, resolved against the session
	entryAgent domain.Agent
	entry      string
	out        io.Writer
	quiet      bool

	afterPos int64
	tail     usecase.TailCursor
	streamed map[int64]string // per epoch, the text streamed and not yet closed by its reply row
	open     int64            // the epoch whose text is at the cursor with no newline yet; 0 = none
	replied  bool             // a reply to the task (after taskPos) arrived
	reply    string
	taskPos  int64 // the task's ledger position
	// taskMessage is the task's message id; its consumed position is read
	// under the one rule (replyRule)
	taskMessage string
	// rule: only the first final reply past the position at which a turn
	// consumed the task answers it. A reply merely after the task's own
	// position may be a turn's that was running when the task landed (the
	// one a participant's joining woke).
	rule    replyRule
	outcome *domain.Outcome
}

func (f *follower) poll(ctx context.Context) (closed bool, err error) {
	// streamed text first: it precedes the reply row that closes it (the
	// entry root's tail, read as the edge's SSE tail reads it)
	if !f.quiet {
		frames, err := f.a.Tail.Read(f.svc, &f.op, f.entryAgent, &f.tail, false)
		if err == nil {
			for _, fr := range frames {
				if !fr.Live || fr.Event != "delta" {
					continue // an outbox entry (the ledger's below) or a tool's progress: not text of the reply
				}
				epoch, _ := strconv.ParseInt(fr.Epoch, 10, 64)
				// a new turn's text starts a new line
				if f.open != 0 && f.open != epoch {
					fmt.Fprintln(f.out)
				}
				f.open = epoch
				fmt.Fprint(f.out, fr.Text)
				if f.streamed == nil {
					f.streamed = map[int64]string{}
				}
				f.streamed[epoch] += fr.Text
			}
		}
	}
	res, err := f.a.ReadLedger.Do(f.svc, f.op, usecase.ReadLedgerQuery{AfterPos: f.afterPos})
	if err != nil {
		return false, err
	}
	if f.taskMessage != "" && !f.rule.Known() {
		if m, err := f.a.GetMessage.Do(f.svc, f.op, usecase.GetMessageQuery{ID: f.taskMessage, AgentID: f.entry}); err == nil {
			f.rule.Consumed(m.ConsumedPos)
		}
	}
	for _, e := range res.Entries {
		if e.Pos > f.afterPos {
			f.afterPos = e.Pos
		}
		if e.Entry != "outbox" || e.FromAgent != f.entry {
			continue
		}
		switch e.Kind {
		case "reply":
			var p struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Payload, &p)
			if f.taskPos == 0 {
				f.reply, f.replied = p.Text, true
			} else {
				f.rule.Reply(e.Pos, p.Text)
			}
			if !f.quiet {
				// the reply row closes what its turn streamed; a reply that
				// did not stream is printed whole
				if seg := f.streamed[e.Epoch]; strings.HasPrefix(seg, p.Text) {
					f.streamed[e.Epoch] = seg[len(p.Text):]
					if f.open == e.Epoch {
						fmt.Fprintln(f.out)
						f.open = 0
					}
				} else {
					f.newline()
					if p.Text != "" {
						fmt.Fprintln(f.out, p.Text)
					}
				}
			}
		case "retract":
			if !f.quiet {
				f.newline()
				delete(f.streamed, e.Epoch)
				fmt.Fprintln(f.out, "[retracted]")
			}
		case domain.KindOutcome:
			var o domain.Outcome
			if json.Unmarshal(e.Payload, &o) == nil {
				f.outcome = &o
			}
		}
	}
	if ans, ok := f.rule.Answer(); ok && !f.replied {
		f.reply, f.replied = ans.text, true
	}
	return res.Session.Status == domain.SessionClosed, nil
}

// newline ends a line of streamed text, if one is open.
func (f *follower) newline() {
	if f.open != 0 {
		fmt.Fprintln(f.out)
		f.open = 0
	}
}

// finish prints what --quiet held back: the final reply alone.
func (f *follower) finish() {
	f.newline()
	if f.quiet && f.reply != "" {
		fmt.Fprintln(f.out, f.reply)
	}
}

// appSources turns the argument into the directory and entry to build: a
// .ts file is its directory's entry; a directory is the app with --entry.
// Arbor builds every version itself from sources, so a manifest or a build
// directory is not something run takes.
func appSources(path, entry string) (dir, ent string, err error) {
	st, statErr := os.Stat(path)
	if statErr != nil {
		return "", "", domain.Invalid("cannot read app", domain.FieldDetail("app", "io", statErr.Error()))
	}
	if !st.IsDir() {
		if !strings.HasSuffix(path, ".ts") {
			return "", "", domain.Invalid("arbor run takes TypeScript sources", domain.FieldDetail("app", "sources_only", path+": give an app directory or its .ts entry; Arbor builds every version itself and takes no prebuilt bundle or manifest"))
		}
		return filepath.Dir(path), filepath.Base(path), nil
	}
	return path, entry, nil
}
