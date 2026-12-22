package shipped_test

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/docs"
)

// The quality report (docs/quality-report.md) is cited by tests, fixes and
// the API documentation, and cites them back: these tests keep both
// directions honest. A file path or a Go test the report names exists; an
// assertion id used in docs/ or client/README.md is one the report defines
// as a heading; a link to the report's anchor reaches a heading; and every
// assertion carries its entries (in plain words, in the TypeScript API, its
// state, and what verifies it unless it is not kept).

const qualityReportPath = "docs/quality-report.md"

// repoRoot is the repository's root, from this package's directory.
var repoRoot = filepath.Join("..", "..")

// reportInputs is what the checks read: the report, the other documents
// by repository path, whether a repository path exists, and the Go tests
// defined anywhere.
type reportInputs struct {
	report string
	docs   map[string]string
	exists func(p string) bool
	tests  map[string]bool
}

func TestTheQualityReportsCitationsAssertionsAndLinksHold(t *testing.T) {
	in := shippedReportInputs(t)
	problems := reportProblems(in)
	assert.Empty(t, problems, "docs/quality-report.md and the documents that link to it:\n%s", strings.Join(problems, "\n"))
	// the checks see what they are meant to: guard against a parser that finds nothing
	as := reportAssertions(in.report)
	require.GreaterOrEqual(t, len(as), 19, "the report's assertions, as headings")
	assert.True(t, slices.Contains(inlineCode(in.report), "loop/interrupted_test.go"), "the report's inline code, read")
	assert.NotEmpty(t, reportLinks(in.docs), "documents link to the report's assertions")
}

// Each bad input breaks the shipped report or a document in one way, and
// the checks name it; each good one is a case that must not be reported.
func TestTheQualityReportChecksCatchEachBreak(t *testing.T) {
	base := shippedReportInputs(t)
	require.Empty(t, reportProblems(base))
	withReport := func(f func(string) string) reportInputs {
		in := base
		in.report = f(base.report)
		return in
	}
	withDoc := func(p, text string) reportInputs {
		in := base
		in.docs = map[string]string{}
		for k, v := range base.docs {
			in.docs[k] = v
		}
		in.docs[p] += "\n" + text + "\n"
		return in
	}
	replace := func(old, new string) func(string) string {
		return func(s string) string {
			require.Contains(t, s, old, "the case's anchor text is in the report")
			return strings.Replace(s, old, new, 1)
		}
	}
	bad := []struct {
		name string
		in   reportInputs
		want string
	}{
		{"a cited Go file that does not exist", withReport(replace("`loop/interrupted_test.go`", "`loop/interrupted_gone_test.go`")), "loop/interrupted_gone_test.go"},
		{"a cited document that does not exist", withReport(replace("`docs/held-calls.md`", "`docs/held-call.md`")), "docs/held-call.md"},
		{"a cited directory that does not exist", withReport(replace("`internal/boundaries`", "`internal/boundary`")), "internal/boundary"},
		{"a cited Go test that is defined nowhere", withReport(replace("`TestWakePathOrderings`", "`TestWakePathOrderingz`")), "TestWakePathOrderingz"},
		{"an assertion id a document uses and the report does not define", withDoc("docs/scripting.md", "See CALL-99."), "CALL-99"},
		{"an id in client/README.md the report does not define", withDoc("client/README.md", "As SHOWN-1 says."), "SHOWN-1"},
		{"a link to an anchor that is no heading", withDoc("docs/model.md", "[CALL-1](quality-report.md#call-1-settled-once)"), "call-1-settled-once"},
		{"a link from the client's README to a missing anchor", withDoc("client/README.md", "[READ-2](../docs/quality-report.md#read-2-a-tail)"), "read-2-a-tail"},
		{"a link inside the report to a missing anchor", withReport(replace("](#wake-1-a-due-message-is-taken)", "](#wake-1-a-message-is-taken)")), "wake-1-a-message-is-taken"},
		{"a heading renamed under a link", withReport(replace("#### CALL-6. A call in flight at a crash needs no person", "#### CALL-6. A call in flight needs no person")), "call-6-a-call-in-flight-at-a-crash-needs-no-person"},
		{"an assertion without its plain words", withReport(dropEntry("CALL-1", "In plain words")), "CALL-1 has no In plain words"},
		{"an assertion without its TypeScript", withReport(dropEntry("WAKE-2", "In the TypeScript API")), "WAKE-2 has no In the TypeScript API"},
		{"an assertion without its state", withReport(dropEntry("READ-3", "State")), "READ-3 has no State"},
		{"a tested assertion that says nothing verifies it", withReport(dropEntry("CALL-6", "Verified by")), "CALL-6 has no Verified by"},
		{"an id used twice as a heading", withReport(replace("#### READ-6. Contention is observable", "#### READ-5. Contention is observable")), "READ-5 is defined twice"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			problems := reportProblems(c.in)
			require.NotEmpty(t, problems)
			assert.Contains(t, strings.Join(problems, "\n"), c.want)
		})
	}

	good := []struct {
		name string
		in   reportInputs
	}{
		// no assertion of the report need be not kept at any one time, so
		// the case makes one: READ-2's state rewritten, its checks dropped
		{"an assertion not kept needs no verified by", withReport(func(s string) string {
			return dropEntry("READ-2", "Verified by")(stateOf("READ-2", "**Not kept** today.")(s))
		})},
		{"a path inside a code block is not a citation", withReport(replace("```ts\n", "```ts\n// see `runtime/nowhere.go`\n"))},
		{"a slashed name that is no path is not a citation", withReport(replace("Detail:", "`Sessions/NotAFile` Detail:"))},
		{"a link to the report with no anchor", withDoc("docs/model.md", "[the report](quality-report.md)")},
		{"a link to a section's heading", withDoc("docs/model.md", "[§4](quality-report.md#4-a-call-that-waits-for-an-answer)")},
	}
	for _, c := range good {
		t.Run(c.name, func(t *testing.T) {
			assert.Empty(t, reportProblems(c.in))
		})
	}
}

// stateOf rewrites the State entry of the assertion id to state, one line.
func stateOf(id, state string) func(string) string {
	return func(s string) string {
		kept := dropEntry(id, "State")(s)
		lines := strings.Split(kept, "\n")
		var out []string
		in, words, done := false, false, false
		for _, l := range lines {
			if h, ok := headingOf(l); ok {
				in = strings.HasPrefix(h.text, id+". ")
			}
			// after the assertion's plain words, at the entry's end
			if words && !done && !strings.HasPrefix(l, "  ") {
				out = append(out, "- *State*: "+state)
				done = true
			}
			words = in && (strings.HasPrefix(l, "- *In plain words*") || (words && strings.HasPrefix(l, "  ")))
			out = append(out, l)
		}
		return strings.Join(out, "\n")
	}
}

// dropEntry removes the entry named of the assertion id from the report:
// its bullet and the lines indented under it.
func dropEntry(id, entry string) func(string) string {
	return func(s string) string {
		lines := strings.Split(s, "\n")
		var out []string
		in, dropping := false, false
		for _, l := range lines {
			if h, ok := headingOf(l); ok {
				in = strings.HasPrefix(h.text, id+". ")
			}
			if in && strings.HasPrefix(l, "- *"+entry+"*") {
				dropping = true
				continue
			}
			if dropping && (l == "" || strings.HasPrefix(l, "  ")) {
				continue // the entry's own lines: indented, or a blank inside it
			}
			dropping = false
			out = append(out, l)
		}
		return strings.Join(out, "\n")
	}
}

// shippedReportInputs reads the report and the documents from the shipped
// tree (the docs package), client/README.md and the Go tests from disk.
func shippedReportInputs(t *testing.T) reportInputs {
	t.Helper()
	report, err := fs.ReadFile(docs.FS(), qualityReportPath)
	require.NoError(t, err)
	in := reportInputs{report: string(report), docs: map[string]string{}, tests: map[string]bool{}}
	require.NoError(t, fs.WalkDir(docs.FS(), docs.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == qualityReportPath || !strings.HasSuffix(p, ".md") {
			return err
		}
		raw, err := fs.ReadFile(docs.FS(), p)
		in.docs[p] = string(raw)
		return err
	}))
	readme, err := os.ReadFile(filepath.Join(repoRoot, "client", "README.md"))
	require.NoError(t, err)
	in.docs["client/README.md"] = string(readme)
	in.exists = func(p string) bool {
		_, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(p)))
		return err == nil
	}
	testFunc := regexp.MustCompile(`(?m)^func (Test\w+)\(`)
	skip := map[string]bool{".git": true, ".claude": true, "node_modules": true, "web": true, "testdata": true}
	require.NoError(t, filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range testFunc.FindAllStringSubmatch(string(raw), -1) {
			in.tests[m[1]] = true
		}
		return nil
	}))
	require.NotEmpty(t, in.tests)
	return in
}

// reportProblems is every way the report or a document breaks the rules,
// one line each, sorted.
func reportProblems(in reportInputs) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	// the citations: paths and Go tests named in inline code
	for _, code := range inlineCode(in.report) {
		if goTestName.MatchString(code) {
			if !in.tests[code] {
				add("the report cites %s, which no _test.go file defines", code)
			}
			continue
		}
		if p, ok := citedPath(code, in.exists); ok && !in.exists(p) {
			add("the report cites %s, which does not exist", p)
		}
	}

	// the assertions: each id once, each with its entries
	defined := map[string]bool{}
	for _, a := range reportAssertions(in.report) {
		if defined[a.id] {
			add("%s is defined twice", a.id)
		}
		defined[a.id] = true
		for _, e := range []string{"In plain words", "In the TypeScript API", "State"} {
			if _, ok := a.entries[e]; !ok {
				add("%s has no %s", a.id, e)
			}
		}
		state, hasState := a.entries["State"]
		if _, ok := a.entries["Verified by"]; !ok && hasState && !strings.HasPrefix(state, "**Not kept**") {
			add("%s has no Verified by, and its state is not Not kept", a.id)
		}
	}

	// the ids other documents use
	for p, text := range in.docs {
		for _, id := range assertionID.FindAllString(stripFences(text), -1) {
			if !defined[id] {
				add("%s uses %s, which the report does not define as a heading", p, id)
			}
		}
	}
	for _, id := range assertionID.FindAllString(stripFences(in.report), -1) {
		if !defined[id] {
			add("the report uses %s, which it does not define as a heading", id)
		}
	}

	// the links to the report's anchors, from other documents and from itself
	slugs := map[string]bool{}
	for _, h := range markdownHeadings(in.report) {
		slugs[h.slug] = true
	}
	for _, l := range reportLinks(in.docs) {
		if l.anchor != "" && !slugs[l.anchor] {
			add("%s links to %s#%s, which is no heading of the report", l.from, qualityReportPath, l.anchor)
		}
	}
	for _, m := range mdLink.FindAllStringSubmatch(stripFences(in.report), -1) {
		if a, ok := strings.CutPrefix(m[1], "#"); ok && !slugs[a] {
			add("the report links to #%s, which is none of its headings", a)
		}
	}
	sort.Strings(out)
	return out
}

var (
	goTestName   = regexp.MustCompile(`^Test[A-Za-z0-9_]+$`)
	assertionID  = regexp.MustCompile(`\b(?:WAKE|CALL|READ|SHOWN)-\d+\b`)
	assertionHdr = regexp.MustCompile(`^((?:WAKE|CALL|READ|SHOWN)-\d+)\. `)
	mdLink       = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	inlineSpan   = regexp.MustCompile("`([^`\n]+)`")
	entryLine    = regexp.MustCompile(`^- \*([^*]+)\*(?:[^:]*):\s*(.*)$`)
)

// citedPath says whether inline code is a repository path the report
// cites: no spaces, a slash, not a route or a package name; a file ending
// in .go, .ts or .md, or a path whose first segment is a directory of the
// repository (so `Claims/ALostWatchClosesAndANewOneHears`, a contract
// case, is not one). A line reference (file.go:12) is cut off.
func citedPath(code string, exists func(string) bool) (string, bool) {
	if strings.ContainsAny(code, " \t{}<>*|'\"") || !strings.Contains(code, "/") {
		return "", false
	}
	if strings.HasPrefix(code, "/") || strings.HasPrefix(code, "@") || strings.Contains(code, "://") || strings.HasPrefix(code, ".") {
		return "", false
	}
	p, _, _ := strings.Cut(code, ":")
	p = strings.TrimSuffix(p, "/")
	switch path.Ext(p) {
	case ".go", ".ts", ".md":
		return p, true
	}
	if path.Ext(p) != "" {
		return "", false
	}
	first, _, _ := strings.Cut(p, "/")
	if exists(first) {
		return p, true
	}
	return "", false
}

// stripFences is text without its fenced code blocks.
func stripFences(text string) string {
	var b strings.Builder
	fenced := false
	for _, l := range strings.Split(text, "\n") {
		if t := strings.TrimLeft(l, " "); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if !fenced {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// inlineCode is every inline code span of text outside its fenced blocks.
func inlineCode(text string) []string {
	var out []string
	for _, m := range inlineSpan.FindAllStringSubmatch(stripFences(text), -1) {
		out = append(out, m[1])
	}
	return out
}

type heading struct {
	level int
	text  string
	slug  string
}

// headingOf reads an ATX heading line.
func headingOf(line string) (heading, bool) {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n >= len(line) || line[n] != ' ' {
		return heading{}, false
	}
	return heading{level: n, text: strings.TrimSpace(line[n+1:])}, true
}

// markdownHeadings are text's headings outside its fenced blocks, each
// with the anchor GitHub gives it: lower case, every character but a
// letter, a digit, a space, a hyphen or an underscore dropped, spaces
// made hyphens, and a repeated anchor suffixed -1, -2, ...
func markdownHeadings(text string) []heading {
	var out []heading
	seen := map[string]int{}
	for _, l := range strings.Split(stripFences(text), "\n") {
		h, ok := headingOf(l)
		if !ok {
			continue
		}
		var b strings.Builder
		for _, r := range strings.ToLower(h.text) {
			switch {
			case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
				b.WriteRune(r)
			case r == ' ':
				b.WriteByte('-')
			}
		}
		slug := b.String()
		if n := seen[slug]; n > 0 {
			seen[slug] = n + 1
			slug = slug + "-" + strconv.Itoa(n)
		} else {
			seen[slug] = 1
		}
		h.slug = slug
		out = append(out, h)
	}
	return out
}

type assertion struct {
	id      string
	entries map[string]string // entry name -> its text's first line
}

// reportAssertions are the report's assertions: each heading that starts
// with an id, and the entries of its body up to the next heading at its
// level or above.
func reportAssertions(report string) []assertion {
	var out []assertion
	var cur *assertion
	level := 0
	for _, l := range strings.Split(stripFences(report), "\n") {
		if h, ok := headingOf(l); ok {
			if m := assertionHdr.FindStringSubmatch(h.text); m != nil {
				out = append(out, assertion{id: m[1], entries: map[string]string{}})
				cur, level = &out[len(out)-1], h.level
				continue
			}
			if cur != nil && h.level <= level {
				cur = nil
			}
			continue
		}
		if cur == nil {
			continue
		}
		if m := entryLine.FindStringSubmatch(l); m != nil {
			name := m[1]
			// "What you may rely on, and what to do" is the entry "What you may rely on"
			name, _, _ = strings.Cut(name, ",")
			cur.entries[name] = m[2]
		}
	}
	return out
}

type reportLink struct {
	from, anchor string
}

// reportLinks are the Markdown links of the documents that reach the
// report, with the anchor each names ("" for none).
func reportLinks(texts map[string]string) []reportLink {
	var out []reportLink
	for p, text := range texts {
		for _, m := range mdLink.FindAllStringSubmatch(stripFences(text), -1) {
			target, anchor, _ := strings.Cut(m[1], "#")
			if target == "" || strings.Contains(target, "://") {
				continue
			}
			if path.Clean(path.Join(path.Dir(p), target)) != qualityReportPath {
				continue
			}
			out = append(out, reportLink{from: p, anchor: anchor})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].from != out[j].from {
			return out[i].from < out[j].from
		}
		return out[i].anchor < out[j].anchor
	})
	return out
}
