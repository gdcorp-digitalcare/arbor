package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/sandbox"
)

// The browser (docs/2026-11-09-design-coding-tools.md §5): a workspace whose
// environment turns coding.browser on gets one playwright-mcp server,
// started by the module on its first browser operation, the server and
// its browser under the workspace's sandbox, their network the workspace's
// proxy endpoint (loopback through it too: the browser reaches the
// workspace's own dev server at the ports its processes bound), a profile
// under the workspace's temp. Its operations are the server's under the
// module's policy: navigate, snapshot (the accessibility tree as text),
// click, type, press, select, wait, console, screenshot; a screenshot is
// stored under Home(app) and answered as an image part.

// OpBrowser is the browser operation: {tool, ...its arguments}.
const (
	OpBrowser   = "browser"
	FactBrowser = "coding.browser"
	// CodeBrowserUnavailable is a browser operation the node or the
	// environment cannot serve.
	CodeBrowserUnavailable = "unavailable.browser"
	// CodeBrowsersMissing is a browser runtime whose browsers are not
	// installed, found before the server starts (Browser.Connect: the
	// runtime's browsers directory missing or holding no Chromium).
	CodeBrowsersMissing = "unavailable.browser_missing"
	// BrowserToolPrefix is the agent's browser tools' prefix.
	BrowserToolPrefix = ToolPrefix + "browser_"
)

// Browser is the node's browser runtime (--coding-browser; the root's over
// tools/mcp): the server's argv, what the sandbox must let it read (the
// runtime's install, the browsers), and the connection to a server the
// module started.
type Browser interface {
	Argv() []string
	Readable() []string
	// Writable are the paths beside the workspace's temp the browser
	// writes (Chromium's directories under macOS's per-user temp).
	Writable() []string
	// Env are variables the server needs beside the module's (where the
	// browsers are installed).
	Env() map[string]string
	// Connect starts cmd and speaks to it; a runtime that knows before the
	// start that its browsers are not installed answers CodeBrowsersMissing.
	Connect(ctx context.Context, cmd *exec.Cmd) (BrowserSession, error)
}

// BrowserSession is one workspace's server.
type BrowserSession interface {
	Call(ctx context.Context, tool string, args json.RawMessage) (BrowserResult, error)
	Close() error
}

// BrowserResult is a server tool's answer.
type BrowserResult struct {
	Text    string
	Images  []BrowserImage
	IsError bool
}

// BrowserImage is an image a tool answered.
type BrowserImage struct {
	MIME string
	Data []byte
}

// browserTool is one of the agent's browser tools: the server's tool it
// calls, the arguments it passes on (nothing else reaches the server: no
// file names, so nothing is written where the model names), the fixed ones.
type browserTool struct {
	name, server, description string
	params                    map[string]any
	required                  []string
	fixed                     map[string]any
	readOnly                  bool
}

func browserTools() []browserTool {
	target := prop("string", "the element's ref from the latest snapshot (ref=e12), or a unique selector")
	element := prop("string", "what the element is, in words (for the record)")
	return []browserTool{
		{name: "navigate", server: "browser_navigate", description: "Open a URL in the workspace's browser: the app a process of the workspace serves (http://localhost:<port>, the port ws_process wait until listening answered) or a host the environment allows. Answers the page's snapshot.",
			params: map[string]any{"url": prop("string", "the URL")}, required: []string{"url"}},
		{name: "snapshot", server: "browser_snapshot", readOnly: true, description: "The page's accessibility tree as text: what is on the page, each element with its ref (e12) for click and type. Cheap and exact: read it rather than a screenshot.",
			params: map[string]any{"target": prop("string", "only this element's subtree (a ref from an earlier snapshot)")}},
		{name: "click", server: "browser_click", description: "Click an element of the page, by its ref from the snapshot.",
			params: map[string]any{"target": target, "element": element, "doubleClick": prop("boolean", "a double click")}, required: []string{"target"}},
		{name: "type", server: "browser_type", description: "Type text into an element of the page (a field), by its ref; submit presses Enter after.",
			params: map[string]any{"target": target, "element": element, "text": prop("string", "the text"), "submit": prop("boolean", "press Enter after")}, required: []string{"target", "text"}},
		{name: "press", server: "browser_press_key", description: "Press a key in the page (Enter, Escape, ArrowDown, a character).",
			params: map[string]any{"key": prop("string", "the key")}, required: []string{"key"}},
		{name: "select", server: "browser_select_option", description: "Choose options of a select element, by its ref.",
			params:   map[string]any{"target": target, "element": element, "values": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "the values"}},
			required: []string{"target", "values"}},
		{name: "wait", server: "browser_wait_for", readOnly: true, description: "Wait for a text to appear or to go from the page, or a number of seconds (at most 30).",
			params: map[string]any{"text": prop("string", "the text to wait for"), "textGone": prop("string", "the text to wait to disappear"), "time": prop("number", "seconds")}},
		{name: "console", server: "browser_console_messages", readOnly: true, description: "The page's console messages (errors, warnings, logs): what the app said while it ran.",
			params: map[string]any{"level": map[string]any{"type": "string", "enum": []string{"error", "warning", "info", "debug"}, "description": "the least severe level to show (default info)"}},
			fixed:  map[string]any{"level": "info"}},
		{name: "screenshot", server: "browser_take_screenshot", readOnly: true, description: "A screenshot of the page: shown to you when your model sees images, and kept for the person to see. Prefer snapshot to read the page.",
			params: map[string]any{"fullPage": prop("boolean", "the whole scrollable page, not only the viewport")}, fixed: map[string]any{"scale": "css"}},
	}
}

func browserToolByName(name string) (browserTool, bool) {
	for _, t := range browserTools() {
		if t.name == name {
			return t, true
		}
	}
	return browserTool{}, false
}

// browserArgs are the arguments passed on to the server: the tool's own
// parameters only, its fixed ones beneath them.
func (t browserTool) args(in map[string]json.RawMessage) json.RawMessage {
	out := map[string]any{}
	for k, v := range t.fixed {
		out[k] = v
	}
	for k := range t.params {
		if raw, ok := in[k]; ok {
			out[k] = raw
		}
	}
	return mustJSON(out)
}

func browserUnavailable(reason string) error {
	return domain.New(CodeBrowserUnavailable, reason).WithRetryable(false)
}

// browserSession is the workspace's server, started on its first use.
func (m *Module) browserSession(ctx context.Context, w Workspace, e *engine.Engine) (BrowserSession, error) {
	l := m.sideOf(w.Actor)
	l.mu.Lock()
	if l.browser != nil {
		s := l.browser
		l.mu.Unlock()
		return s, nil
	}
	l.mu.Unlock()
	pr, err := m.prepareBrowser(ctx, e)
	if err != nil {
		return nil, err
	}
	defer pr.Close()
	profile, outDir := filepath.Join(pr.Temp(), "browser", "profile"), filepath.Join(pr.Temp(), "browser", "out")
	for _, d := range []string{profile, outDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, domain.Unavailable("coding: the browser's directories", err)
		}
	}
	argv := append([]string{}, m.d.Browser.Argv()...)
	argv = append(argv, "--headless", "--user-data-dir", profile, "--output-dir", outDir,
		"--browser", "chromium", "--image-responses", "allow", "--no-sandbox")
	if addr := pr.ProxyAddr(); addr != "" {
		// loopback through the proxy too, which admits the workspace's own ports
		argv = append(argv, "--proxy-server", "http://"+addr, "--proxy-bypass", "<-loopback>")
	}
	cmd := pr.Command(argv, pr.Temp())
	cmd.Env = browserEnv(cmd.Env, m.d.Browser.Env())
	// the server's own words are kept nowhere: its stderr is the null
	// device, which never fills (a page may print anything, and nothing a
	// session produced travels through a log line)
	cmd.Stderr = nil
	s, err := m.d.Browser.Connect(ctx, cmd)
	if err != nil {
		// the reason (recorded in the ledger) and the log line carry fixed
		// words, the failure's kind and the error's code only
		kind, code := browserStartFailure(err, cmd), domain.CodeOf(err)
		m.d.Logger.WarnContext(ctx, "coding: the workspace's browser did not start", slog.String("workspace", w.Actor), slog.String("failure", kind),
			slog.String("code", code))
		reason := "the workspace's browser did not start: " + kind
		if code != "" {
			reason = "the workspace's browser did not start (" + code + "): " + kind
		}
		return nil, browserUnavailable(reason)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.browser != nil {
		_ = s.Close()
		return l.browser, nil
	}
	l.browser = s
	return s, nil
}

func errReason(err error) string {
	if de := domain.As(err); de != nil {
		if de.Cause != nil {
			return de.Reason + ": " + de.Cause.Error()
		}
		return de.Reason
	}
	return err.Error()
}

// dropBrowser forgets a workspace's server (after a failure: the next use
// starts another).
func (m *Module) dropBrowser(actor string) {
	l := m.sideOf(actor)
	l.mu.Lock()
	s := l.browser
	l.browser = nil
	l.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

// browser is the browser operation.
func (m *Module) browser(ctx context.Context, _ engine.Call, w Workspace, e *engine.Engine, args json.RawMessage) (engine.Reply, error) {
	var in map[string]json.RawMessage
	if err := engine.DecodeArgs(args, &in); err != nil {
		return engine.Reply{}, err
	}
	var name string
	_ = json.Unmarshal(in["tool"], &name)
	t, ok := browserToolByName(name)
	if !ok {
		names := []string{}
		for _, x := range browserTools() {
			names = append(names, x.name)
		}
		return engine.Reply{}, domain.Invalid(fmt.Sprintf("the browser has no %q (it has: %s)", name, strings.Join(names, ", ")), domain.FieldDetail("tool", "enum", strings.Join(names, "|")))
	}
	if PolicyOf(w).Browser != "on" {
		return engine.Reply{}, browserUnavailable("coding.browser is off in this environment: a person turns it on for a workspace to run a browser")
	}
	if m.d.Browser == nil {
		return engine.Reply{}, browserUnavailable("this node has no browser runtime: its operator names one with --coding-browser (the Node.js runtime and playwright-mcp)")
	}
	s, err := m.browserSession(ctx, w, e)
	if err != nil {
		return engine.Reply{}, err
	}
	res, err := s.Call(ctx, t.server, t.args(in))
	if err != nil {
		m.dropBrowser(w.Actor)
		return engine.Reply{}, browserUnavailable("the workspace's browser failed (it starts again on the next call): " + errReason(err))
	}
	text := capText(redactAll(res.Text, m, ctx, w), e.OutputChars())
	if res.IsError {
		return engine.Reply{Error: &engine.ReplyError{Code: "req.invalid.browser", Reason: text}}, nil
	}
	body := map[string]any{"tool": t.name}
	if raw, ok := in["url"]; ok {
		body["url"] = raw
	}
	result := map[string]any{"text": text}
	if len(res.Images) > 0 && m.d.Blobs != nil {
		img := res.Images[0]
		art, err := m.d.Blobs.Put(ctx, Home(w.App), img.MIME, img.Data, Name, m.d.Clock.Now())
		if err != nil {
			return engine.Reply{}, err
		}
		body["screenshot"], body["mime"] = art.Ref, img.MIME
		note := fmt.Sprintf("%s\n[the screenshot is kept as %s for the person to see]", text, art.Ref)
		result = map[string]any{"parts": []map[string]any{
			{"type": domain.PartInputText, "text": note},
			{"type": domain.PartInputImage, "image": map[string]any{"artifact": art.Ref, "scope": Home(w.App), "mime": img.MIME}},
		}}
	}
	return engine.Reply{Result: mustJSON(result), Fact: &engine.Fact{Kind: FactBrowser, Body: mustJSON(body)}}, nil
}

// redactAll is text with the workspace's coding.env references' values
// redacted (a page that echoes one).
func redactAll(text string, m *Module, ctx context.Context, w Workspace) string {
	p := PolicyOf(w)
	if len(p.Env) == 0 || m.d.Secrets == nil {
		return text
	}
	secrets := map[string]string{}
	names := make([]string, 0, len(p.Env))
	for n := range p.Env {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		v := p.Env[n]
		if strings.HasPrefix(v, domain.SecretRefPrefix) || domain.IsSecretRef(v) {
			if got, err := m.d.Secrets(ctx, domain.SecretContext{App: w.App, Partition: w.Partition}, v); err == nil {
				secrets[n] = got
			}
		}
	}
	return engine.RedactAs(text, secrets, secretLabel)
}

// capText is text cut to chars, with a notice.
func capText(text string, chars int) string {
	if chars <= 0 || len(text) <= chars {
		return text
	}
	return engine.ValidUTF8([]byte(text[:chars]), false) + fmt.Sprintf("\n[… %d more characters cut: narrow it (a snapshot of one element with its target)]", len(text)-chars)
}

// browserEnv is the browser's whole environment, an allow-list: of the
// prepared command's, only the variables the engine itself sets and a
// policy's coding.env may not (engine.EnvReserved: PATH, HOME, TMPDIR and
// the proxy's), then the locale and the browser runtime's own (where its
// browsers are). Never a coding.env variable, literal or secret: those
// are the agent's commands', and the browser runs pages.
func browserEnv(prepared []string, runtime map[string]string) []string {
	lang := "C.UTF-8"
	if goruntime.GOOS == "darwin" {
		lang = "en_US.UTF-8"
	}
	env := map[string]string{"LANG": lang, "TERM": "dumb", "NO_COLOR": "1"}
	for _, kv := range prepared {
		if k, v, ok := strings.Cut(kv, "="); ok && engine.EnvReserved(k) {
			env[k] = v
		}
	}
	for k, v := range runtime {
		if !engine.EnvReserved(k) {
			env[k] = v
		}
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// browserStartFailure is the kind of a start that failed, in fixed words:
// how the process ended, or why it could not run.
func browserStartFailure(err error, cmd *exec.Cmd) string {
	var exit *exec.ExitError
	switch {
	case domain.HasCode(err, CodeBrowsersMissing):
		return "the browsers are not installed on this node: its operator installs Playwright's Chromium where PLAYWRIGHT_BROWSERS_PATH names (npx playwright install chromium)"
	case errors.As(err, &exit):
		return exit.ProcessState.String()
	case cmd.ProcessState != nil:
		return cmd.ProcessState.String()
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return "its program was not found"
	case errors.Is(err, fs.ErrPermission):
		return "its program may not be run"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "the call ended before it started"
	}
	return "it did not complete the MCP handshake"
}

// prepareBrowser readies the browser's command: the workspace's policy as
// a browser's (sandbox.Policy.Browser), the runtime's install readable.
func (m *Module) prepareBrowser(ctx context.Context, e *engine.Engine) (*engine.Prepared, error) {
	return e.Prepare(ctx, func(p *sandbox.Policy) {
		p.Readable = append(p.Readable, m.d.Browser.Readable()...)
		p.Browser, p.Writable = true, m.d.Browser.Writable()
	})
}
