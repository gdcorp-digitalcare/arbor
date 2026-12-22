package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The output audit (docs/2026-10-25-design-agent-cli.md §6): what makes a command
// usable by a coding agent, checked on every leaf of the tree NewRoot
// builds. Each list below is the rule's whole set of exceptions or
// members; change a list and the command together, never one alone.

// surfaceExcluded are the leaves the walk skips: the node's own commands,
// which run or drive a node rather than talk to one. completion and help
// (cobra's) are skipped by name.
var surfaceExcluded = map[string]string{
	"arbor serve":         "runs a node",
	"arbor node":          "runs a node",
	"arbor run":           "runs a node in process for one task",
	"arbor dev watch":     "runs the project's dev node and rebuilds on change",
	"arbor soak":          "drives a node under load",
	"arbor seed":          "writes fixture sessions into a node",
	"arbor admin migrate": "applies the schema to a database",
}

// pagedCommands read a route that pages (a position and a limit, the
// position to continue from in its answer): each takes --limit and
// --after, its JSON carries next, and its human form says when more is
// left.
var pagedCommands = map[string]string{
	"arbor session outbox":          "GET /v1/apps/{app}/sessions/{id}/outbox?after=&limit=",
	"arbor session activity":        "GET /v1/apps/{app}/sessions/{id}/view/activity?before_activity=&limit= (newest last; --after takes next.before_activity)",
	"arbor session list":            "GET /v1/sessions?after=&limit= (newest first, a keyset cursor)",
	"arbor quality eval grades":     "GET /v1/apps/{app}/m/quality/grades?eval=&after=&limit= (newest first, a keyset cursor)",
	"arbor quality case list":       "GET /v1/apps/{app}/m/quality/cases?after=&limit= (oldest first, after an id)",
	"arbor quality benchmark list":  "GET /v1/apps/{app}/m/quality/benchmarks?after=&limit= (by name, after a name)",
	"arbor quality benchmark runs":  "GET /v1/apps/{app}/m/quality/benchmarks/{name}/runs?after=&limit= (newest first, after an id)",
	"arbor quality experiment list": "GET /v1/apps/{app}/m/quality/view/experiments?after=&limit= (newest first, after an id)",
	"arbor quality experiment runs": "GET /v1/apps/{app}/m/quality/experiments/{id}/runs?after=&limit= (newest first, after an id)",
	"arbor quality probe list":      "GET /v1/apps/{app}/m/quality/probes?after=&limit= (newest first, after an id)",
	"arbor quality eval matches":    "POST /v1/apps/{app}/m/quality/evals/{eval}/matches {after, limit} (newest session first, after a hit's key)",
	"arbor quality monitor list":    "GET /v1/apps/{app}/m/quality/monitors?after=&limit= (by id, after an id)",
	"arbor quality monitor due":     "GET /v1/apps/{app}/m/quality/monitors/{id}/due?after=&limit= (soonest due first, after a match's key)",
	"arbor quality monitor graded":  "GET /v1/apps/{app}/m/quality/monitors/{id}/graded?after=&limit= (newest first, after a match's key)",
	"arbor admin check run":         "GET /v1/admin/check?after=&limit= (a resumable sweep, after the cursor next gave)",
}

// limitOnly take --limit without --after: the route has a limit and no
// position to continue from.
var limitOnly = map[string]string{
	"arbor docs search":         "a ranking's best N sections, not a page",
	"arbor admin check residue": "the rows a page reads: the command follows the node's cursor to the end itself",
}

// afterOnly take --after without --limit.
var afterOnly = map[string]string{
	"arbor session follow": "a stream's start position, not a page: it runs until --for or Ctrl-C",
}

// listCommands print a list: their help carries a `| jq` line.
var listCommands = []string{
	"arbor admin session get",
	"arbor admin check run",
	"arbor admin identity list",
	"arbor admin fleet-key list",
	"arbor ingress list",
	"arbor ingress log",
	"arbor label list",
	"arbor admin provider list",
	"arbor release list",
	"arbor session list",
	"arbor admin tunable list",
	"arbor docs list",
	"arbor docs search",
	"arbor env list",
	"arbor quality benchmark case list",
	"arbor quality benchmark heatmap",
	"arbor quality benchmark history",
	"arbor quality benchmark list",
	"arbor quality benchmark runs",
	"arbor quality case list",
	"arbor quality eval grade",
	"arbor quality eval grades",
	"arbor quality eval list",
	"arbor quality experiment candidate list",
	"arbor quality experiment case list",
	"arbor quality experiment list",
	"arbor quality experiment runs",
	"arbor quality probe list",
	"arbor quality monitor list",
	"arbor quality eval matches",
	"arbor quality experiment gather run",
	"arbor quality monitor due",
	"arbor quality monitor graded",
	"arbor schedule list",
	"arbor session call list",
	"arbor session outbox",
	"arbor session activity",
	"arbor stats",
	"arbor metrics list",
	"arbor metrics series",
	"arbor trace agent",
	"arbor trace id",
	"arbor trace session",
}

// stdinReaders are the functions in cli/ that read stdin, each with the
// commands it reads it for. A command here says so in its help (the word
// stdin in its long help or a flag's usage); no other function may read
// stdin.
var stdinReaders = map[string][]string{
	"newChatCmd":              {"arbor session chat"},                                                                                // the REPL without --text
	"newEnvLoginCmd":          {"arbor env login"},                                                                                   // --token-stdin
	"overlayFlags.body":       {"arbor quality experiment candidate add", "arbor quality experiment add", "arbor quality probe add"}, // --overlay -
	"readTask":                {"arbor run"},                                                                                         // --task-file -
	"newSecretCmd":            {"arbor admin secret set", "arbor admin secret rotate"},                                               // a secret's value, never an argument
	"forkFlags.body":          {"arbor session fork", "arbor session replay"},                                                        // --table -
	"newSessionForkCmd":       {"arbor session fork"},                                                                                // --overlay -
	"newSessionImportCmd":     {"arbor session import"},                                                                              // the file -, --table -, --overlay -
	"newAdminCheckResidueCmd": {"arbor admin check residue"},                                                                         // --from - (an erase's or a purge's answer)
	"confirm":                 destructiveLeaves(),                                                                                   // a destructive command's question, on a terminal without --yes
}

// destructiveVerbs are the last words of a command that destroys what
// another command cannot bring back: each such leaf takes --yes (confirm.go).
var destructiveVerbs = []string{"rm", "purge", "erase", "discard", "terminate", "revoke", "kill", "reset"}

// destructiveExempt are leaves whose last word is a destructive verb that
// destroy nothing, each with its reason. Empty: every such leaf destroys.
var destructiveExempt = map[string]string{}

// destructiveArgs is every destructive leaf with arguments enough to pass
// its own argument and required-flag checks, so a run reaches the question.
// Beside the verbs' leaves, those whose effect is as final under another
// verb: dev clone replaces the local node's data, identity reissue revokes
// every token the identity holds.
var destructiveArgs = map[string][]string{
	"arbor admin fleet-key rm":        {"Xq1"},
	"arbor admin identity reissue":    {"u_x"},
	"arbor admin identity revoke":     {"u_x"},
	"arbor admin partition erase":     {"care", "acme"},
	"arbor admin provider rm":         {"cf"},
	"arbor admin recipe rm":           {"github"},
	"arbor admin secret rm":           {"app/support/jira_token"},
	"arbor admin session purge":       {"--session", "s-1"},
	"arbor admin session terminate":   {"--session", "s-1"},
	"arbor connection revoke":         {"care", "github"},
	"arbor dev clone":                 {"--from", "play"},
	"arbor dev reset":                 {},
	"arbor draft discard":             {"--app", "care"},
	"arbor ingress rm":                {"canary", "--app", "care"},
	"arbor label rm":                  {"stable", "--revision", "3", "--app", "care"},
	"arbor quality benchmark case rm": {"refunds", "c-1"},
	"arbor quality benchmark rm":      {"refunds"},
	"arbor quality case rm":           {"c-1"},
	"arbor quality eval rm":           {"says-when"},
	"arbor quality experiment rm":     {"x-1"},
	"arbor quality monitor rm":        {"web-refunds"},
	"arbor quality probe rm":          {"p-1"},
	"arbor session terminate":         {"--session", "s-1"},
	"arbor session workspace kill":    {"s-1", "repo", "p1"},
}

// destructiveLeaves is destructiveArgs's commands.
func destructiveLeaves() []string {
	out := make([]string, 0, len(destructiveArgs))
	for path := range destructiveArgs {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// Every destructive leaf takes --yes, and no other does; each, run without
// it on a stdin that is no terminal (a y waiting on it), refuses with exit
// 2 and req.invalid.params before it sends anything (the server fails the
// test if it is called), and under --json the refusal is the envelope.
func TestEveryDestructiveCommandTakesYes(t *testing.T) {
	all := leaves(NewRoot())
	for path := range destructiveExempt {
		require.Contains(t, all, path, "an exempt command that no longer exists leaves the list")
	}
	for path := range destructiveArgs {
		require.Contains(t, all, path, "a destructive command that no longer exists leaves the list")
	}
	for path, c := range all {
		words := strings.Fields(path)
		_, exempt := destructiveExempt[path]
		_, listed := destructiveArgs[path]
		if slices.Contains(destructiveVerbs, words[len(words)-1]) && !exempt {
			assert.True(t, listed, "%s destroys: list it in destructiveArgs", path)
		}
		assert.Equal(t, listed, hasFlag(c, "yes"), "%s: --yes on exactly the destructive commands", path)
		assert.Nil(t, c.Flags().ShorthandLookup("y"), "%s: --yes has no short form", path)
		if listed {
			assert.Contains(t, c.Long+"\n"+c.Example, "--yes", "%s: its examples pass --yes", path)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request before the confirmation: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	for _, path := range destructiveLeaves() {
		for _, asJSON := range []bool{false, true} {
			args := append(append(strings.Fields(path)[1:], destructiveArgs[path]...), "--server", srv.URL, "--token", "tok")
			if asJSON {
				args = append(args, "--json")
			}
			root := NewRoot()
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetIn(strings.NewReader("y\n"))
			code := execute(context.Background(), root, args, &stderr)
			assert.Equal(t, 2, code, "%s (json %v): exit 2: %s", path, asJSON, stderr.String())
			assert.Empty(t, stdout.String(), "%s: nothing on stdout", path)
			if !asJSON {
				assert.Contains(t, stderr.String(), "req.invalid.params", path)
				assert.Contains(t, stderr.String(), "pass --yes", path)
				assert.NotContains(t, stderr.String(), "[y/N]", "%s: never asks off a terminal", path)
				continue
			}
			var env struct {
				Code    string `json:"code"`
				Reason  string `json:"reason"`
				Details []struct {
					Field string `json:"field"`
				} `json:"details"`
			}
			if assert.NoError(t, json.Unmarshal(bytes.TrimSpace(stderr.Bytes()), &env), "%s --json: the envelope alone on stderr: %s", path, stderr.String()) {
				assert.Equal(t, "req.invalid.params", env.Code, path)
				assert.Contains(t, env.Reason, "pass --yes", path)
				if assert.Len(t, env.Details, 1, path) {
					assert.Equal(t, "yes", env.Details[0].Field, path)
				}
			}
		}
	}
}

// pagingSpellings are flag names that mean a position or a page by another
// name: the position is --after, the page's size --limit.
var pagingSpellings = []string{"cursor", "page", "page-size", "offset", "next", "start", "since-pos"}

// leaves is every runnable leaf command of the tree, by path.
func leaves(c *cobra.Command) map[string]*cobra.Command {
	out := map[string]*cobra.Command{}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Name() == "help" || c.Name() == "completion" {
			return
		}
		if c.HasSubCommands() {
			for _, s := range c.Commands() {
				walk(s)
			}
			return
		}
		out[c.CommandPath()] = c
	}
	walk(c)
	return out
}

func hasFlag(c *cobra.Command, name string) bool {
	return c.Flags().Lookup(name) != nil || c.InheritedFlags().Lookup(name) != nil
}

// helpText is what the command's help says: its usage line, long help,
// example and every flag's usage.
func helpText(c *cobra.Command) string {
	var b strings.Builder
	b.WriteString(c.Use + "\n" + c.Long + "\n" + c.Example + "\n")
	c.Flags().VisitAll(func(f *pflag.Flag) { b.WriteString(f.Usage + "\n") })
	return b.String()
}

var exampleLine = regexp.MustCompile(`(?m)^\s*(Example: |\$ )?arbor \S`)

func TestEveryCommandIsAnAgentsSurface(t *testing.T) {
	all := leaves(NewRoot())
	for path := range surfaceExcluded {
		require.Contains(t, all, path, "an excluded command that no longer exists leaves the list")
	}
	for _, list := range []map[string]string{pagedCommands, limitOnly, afterOnly} {
		for path := range list {
			require.Contains(t, all, path, "a listed command that no longer exists leaves the list")
		}
	}
	for _, path := range listCommands {
		require.Contains(t, all, path, "a listed command that no longer exists leaves the list")
	}

	paths := make([]string, 0, len(all))
	for p := range all {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, path := range paths {
		c := all[path]
		if _, ok := surfaceExcluded[path]; ok {
			continue
		}
		help := helpText(c)
		assert.True(t, hasFlag(c, "json"), "%s: no --json", path)
		assert.Regexp(t, exampleLine, c.Long+"\n"+c.Example, "%s: the long help has no example (a line starting `arbor `)", path)
		if slices.Contains(listCommands, path) {
			assert.Contains(t, c.Long+"\n"+c.Example, "| jq", "%s: a list command's help ends with a jq line", path)
		}

		limit, after := hasFlag(c, "limit"), hasFlag(c, "after")
		_, paged := pagedCommands[path]
		_, lOnly := limitOnly[path]
		_, aOnly := afterOnly[path]
		switch {
		case paged:
			assert.True(t, limit && after, "%s: a paged command takes --limit and --after", path)
		case lOnly:
			assert.True(t, limit && !after, "%s: --limit only", path)
		case aOnly:
			assert.True(t, after && !limit, "%s: --after only", path)
		default:
			assert.False(t, limit || after, "%s: --limit or --after on a command none of the lists names", path)
			for _, flag := range []string{"--limit", "--after"} {
				assert.NotContains(t, help, flag, "%s: its help names %s, so its route pages: list it", path, flag)
			}
		}
		for _, name := range pagingSpellings {
			assert.Nil(t, c.Flags().Lookup(name), "%s: --%s: a position is --after, a page's size --limit", path, name)
		}
	}
}

// arbor --help names the page a coding agent reads first.
func TestRootHelpNamesTheAgentPage(t *testing.T) {
	assert.Contains(t, NewRoot().Long, "arbor docs get docs/agent.md")
}

// No function in cli/ reads stdin but the ones stdinReaders lists, and
// each command they read it for says so in its help.
func TestOnlyTheListedCommandsReadStdin(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	found := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				recv := fn.Recv.List[0].Type
				if star, ok := recv.(*ast.StarExpr); ok {
					recv = star.X
				}
				if id, ok := recv.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); (ok && x.Name == "os" && sel.Sel.Name == "Stdin") || sel.Sel.Name == "InOrStdin" {
					found[name] = true
					assert.Contains(t, stdinReaders, name, "%s (%s) reads stdin: only the listed commands may, and their help says so", name, fset.Position(sel.Pos()))
				}
				return true
			})
		}
	}
	all := leaves(NewRoot())
	for name, cmds := range stdinReaders {
		assert.True(t, found[name], "%s no longer reads stdin: it leaves the list", name)
		for _, path := range cmds {
			c, ok := all[path]
			if assert.True(t, ok, "%s: no such command", path) {
				assert.Contains(t, helpText(c), "stdin", "%s reads stdin: its help says so", path)
			}
		}
	}
}

// No command prompts but through confirm (confirm.go), the one question a
// destructive command asks on a terminal: nothing else in cli/ asks a yes
// or no, or reads a password from the terminal.
func TestNoCommandPrompts(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || file == "confirm.go" {
			continue
		}
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, ask := range []string{"[y/N]", "[Y/n]", "(y/n)", "ReadPassword", "Are you sure"} {
			assert.NotContains(t, string(raw), ask, "%s prompts", file)
		}
	}
}

// groups is every command of the tree that has subcommands (the root
// among them), by path.
func groups(c *cobra.Command) map[string]*cobra.Command {
	out := map[string]*cobra.Command{}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Name() == "help" || c.Name() == "completion" || !c.HasSubCommands() {
			return
		}
		out[c.CommandPath()] = c
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(c)
	return out
}

// runnableGroups are groups that also run bare, each with its reason: given
// no word one does its work rather than print its help, so the test below
// holds it to the refusal of an unknown word only.
var runnableGroups = map[string]string{
	"arbor uplink-edge": "serves the Uplink's reference edge bare, for a person to try a client against; conformance is its one command",
}

// A group refuses a word that is not one of its commands
// (req.invalid.command, exit 2), the envelope on stderr under --json and
// prose with the group's usage otherwise; a group alone prints its help
// and exits 0, the way an agent reads help.
func TestAGroupRefusesAnUnknownSubcommand(t *testing.T) {
	all := groups(NewRoot())
	for path := range runnableGroups {
		require.Contains(t, all, path, "a listed group that no longer exists leaves the list")
	}
	require.Contains(t, all, "arbor")
	require.Contains(t, all, "arbor admin price")
	for path := range all {
		words := strings.Fields(path)[1:]
		run := func(args ...string) (int, string, string) {
			root := NewRoot()
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			code := execute(context.Background(), root, append(append([]string{}, words...), args...), &stderr)
			return code, stdout.String(), stderr.String()
		}

		if _, ok := runnableGroups[path]; !ok {
			code, stdout, _ := run()
			assert.Equal(t, 0, code, "%s alone prints its help", path)
			assert.Contains(t, stdout, "Usage:", "%s alone prints its help on stdout", path)
		}

		code, _, stderr := run("nosuch")
		assert.Equal(t, 2, code, "%s nosuch: exit 2", path)
		assert.Contains(t, stderr, "req.invalid.command", "%s nosuch", path)
		assert.Contains(t, stderr, "`nosuch` is not a command of `"+path+"`", "%s nosuch", path)
		assert.Contains(t, stderr, "Usage:", "%s nosuch: the group's usage beside the error", path)

		code, _, stderr = run("nosuch", "--json")
		assert.Equal(t, 2, code, "%s nosuch --json: exit 2", path)
		var env map[string]any
		if assert.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stderr)), &env), "%s nosuch --json: the envelope alone on stderr: %s", path, stderr) {
			assert.Equal(t, "req.invalid.command", env["code"], path)
		}
	}
}

// The refusal names the group's commands.
func TestAnUnknownSubcommandNamesTheGroupsCommands(t *testing.T) {
	var stderr bytes.Buffer
	root := NewRoot()
	root.SetOut(&bytes.Buffer{})
	code := execute(context.Background(), root, []string{"admin", "price", "list", "--json"}, &stderr)
	assert.Equal(t, 2, code)
	var env struct{ Code, Reason string }
	require.NoError(t, json.Unmarshal(stderr.Bytes(), &env), stderr.String())
	assert.Equal(t, "req.invalid.command", env.Code)
	assert.Equal(t, "`list` is not a command of `arbor admin price`; its commands: get, set", env.Reason)
}
