package arbor

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The console module's source tools (docs/2026-10-07-design-drafter.md §7.3), wired
// to the node: an app's sources go to builds through the editor's own use
// case (usecase.Build without Release or Publish, as POST /v1/admin/build
// with neither flag), a release through the same use case with Release (as
// that route with release: true), and the examples and the scripting guide
// are read from the binary. Access is the edge's for the same work: admin:read
// for the reads and for a build (the editor's Save is admin:read), and
// bundles:publish for a release.

// scriptingGuide is the path of the scripting guide in the shipped
// documentation (Deps.Docs, the docs package): what read_guide serves an
// agent on the module. The root package embeds no document, so a change to
// one leaves it and its importers' tests cached (CLAUDE.md "Test inputs").
const scriptingGuide = "docs/scripting.md"

// exampleApps is the example apps, in the binary: every examples/seed/<NN-name>
// and examples/care-ts, what read_example serves.
//
//go:embed examples/seed examples/care-ts
var exampleApps embed.FS

// consoleSources is the console's Sources over the App's use cases.
type consoleSources struct{ c *consoleNode }

// sourceDiagnostic is a build diagnostic as a model reads it: the message
// without its code's prefix (the code is a field of its own).
type sourceDiagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
	Fix      string `json:"fix,omitempty"`
}

type buildAnswer struct {
	Digest      string             `json:"digest"`
	OK          bool               `json:"ok"`
	Diagnostics []sourceDiagnostic `json:"diagnostics"`
}

func sourceDiagnostics(ds []usecase.BuildDiagnostic) []sourceDiagnostic {
	out := make([]sourceDiagnostic, 0, len(ds))
	for _, d := range ds {
		msg := d.Message
		if d.Code != "" {
			msg = strings.TrimPrefix(msg, d.Code+": ")
		}
		out = append(out, sourceDiagnostic{File: d.File, Line: d.Line, Col: d.Col, Code: d.Code, Message: msg, Severity: d.Severity, Fix: d.Fix})
	}
	return out
}

// build runs the editor's build use case on files and answers what a model
// reads: a request the use case refuses (no entry among the files, a path
// that escapes) is a failed build with a diagnostic per detail, not an
// error, so the model fixes it like any other.
func (s consoleSources) build(ctx context.Context, a *App, cmd usecase.BuildCmd) (usecase.BuildResult, buildAnswer, error) {
	res, err := a.Build.Do(ctx, cmd)
	if domain.HasCode(err, "req.invalid") {
		ans := buildAnswer{Diagnostics: []sourceDiagnostic{}}
		de := domain.As(err)
		for _, d := range de.Details {
			ans.Diagnostics = append(ans.Diagnostics, sourceDiagnostic{File: cmd.Entry, Code: "build/" + d.Field, Message: d.Message, Severity: "error"})
		}
		if len(ans.Diagnostics) == 0 {
			ans.Diagnostics = append(ans.Diagnostics, sourceDiagnostic{File: cmd.Entry, Code: "build", Message: de.Reason, Severity: "error"})
		}
		return res, ans, nil
	}
	if err != nil {
		return res, buildAnswer{}, err
	}
	ans := buildAnswer{OK: res.OK, Diagnostics: sourceDiagnostics(res.Diagnostics)}
	if res.Build != nil {
		ans.Digest = res.Build.Digest
	} else if res.OK {
		ans.Digest = res.Hash
	}
	return res, ans, nil
}

// newest is the app's newest build, with its sources.
func newestBuild(ctx context.Context, a *App, app string) (catalog.Build, error) {
	if a.Build.Coord == nil {
		return catalog.Build{}, domain.New("unavailable.builds", "this node stores no builds")
	}
	rows, err := a.ListBuilds.Do(ctx, app)
	if err != nil {
		return catalog.Build{}, err
	}
	if len(rows) == 0 {
		return catalog.Build{}, domain.New("not_found.build", fmt.Sprintf("app %q has no build yet: write its sources with write_sources", app))
	}
	b, err := a.Build.Coord.GetBuild(ctx, app, rows[0].Digest)
	if err != nil {
		return catalog.Build{}, err
	}
	if b.Source == nil {
		return catalog.Build{}, domain.New("not_found.source", fmt.Sprintf("app %q's newest build was stored without its sources", app))
	}
	return b, nil
}

func (s consoleSources) Apps(ctx context.Context) (json.RawMessage, error) {
	ctx, a, err := s.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	apps, err := a.ListApps.Do(ctx)
	if err != nil {
		return nil, err
	}
	type row struct {
		App            string `json:"app"`
		LatestRelease  string `json:"latest_release"`
		LatestRevision int    `json:"latest_revision"`
		SavedOnly      bool   `json:"saved_only"`
	}
	out := struct {
		Apps []row `json:"apps"`
	}{Apps: []row{}}
	for _, x := range apps {
		out.Apps = append(out.Apps, row{App: x.App, LatestRelease: x.LatestVersion, LatestRevision: x.LatestRevision, SavedOnly: len(x.Versions) == 0})
	}
	return wire(out)
}

func (s consoleSources) Read(ctx context.Context, app string) (json.RawMessage, error) {
	ctx, a, err := s.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	b, err := newestBuild(ctx, a, app)
	if err != nil {
		return nil, err
	}
	files := b.Source.Files
	if files == nil {
		files = map[string]string{}
	}
	return wire(struct {
		Entry     string            `json:"entry"`
		Files     map[string]string `json:"files"`
		Digest    string            `json:"digest"`
		CreatedAt time.Time         `json:"created_at"`
	}{b.Source.Entry, files, b.Digest, b.CreatedAt.UTC()})
}

func (s consoleSources) Write(ctx context.Context, app, entry string, files map[string]string) (json.RawMessage, error) {
	// a build alone is the editor's Save: admin:read, as POST /v1/admin/build
	ctx, a, err := s.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	_, ans, err := s.build(ctx, a, usecase.BuildCmd{App: app, Entry: entry, Files: files})
	if err != nil {
		return nil, err
	}
	return wire(ans)
}

func (s consoleSources) Check(ctx context.Context, app string) (json.RawMessage, error) {
	ctx, a, err := s.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	b, err := newestBuild(ctx, a, app)
	if err != nil {
		return nil, err
	}
	_, ans, err := s.build(ctx, a, usecase.BuildCmd{App: app, Entry: b.Source.Entry, Files: b.Source.Files})
	if err != nil {
		return nil, err
	}
	return wire(ans)
}

func (s consoleSources) Release(ctx context.Context, app, version, note string) (json.RawMessage, error) {
	// releasing is bundles:publish, as POST /v1/admin/build with release: true
	ctx, a, err := s.c.allow(ctx, domain.ScopeBundlesPublish)
	if err != nil {
		return nil, err
	}
	b, err := newestBuild(ctx, a, app)
	if err != nil {
		return nil, err
	}
	res, ans, err := s.build(ctx, a, usecase.BuildCmd{App: app, Entry: b.Source.Entry, Files: b.Source.Files, Release: true, Note: note,
		Version: version, Dev: version == "" && usecase.DevUnlessVersioned(b.Source.Files)})
	if err != nil {
		return nil, err
	}
	if !ans.OK || res.Release == nil {
		var lines []string
		var details []domain.Detail
		for _, d := range ans.Diagnostics {
			if d.Severity != "error" {
				continue
			}
			lines = append(lines, fmt.Sprintf("%s (%s): %s", location(d), d.Code, d.Message))
			details = append(details, domain.FieldDetail(d.File, d.Code, d.Message))
		}
		return nil, domain.Invalid(fmt.Sprintf("app %q's newest build does not build clean, so it is not released; fix it with write_sources first: %s",
			app, strings.Join(lines, "; ")), details...)
	}
	return wire(struct {
		Release string `json:"release"`
		Digest  string `json:"digest"`
	}{res.Release.Version, ans.Digest})
}

func location(d sourceDiagnostic) string {
	if d.Line == 0 {
		return d.File
	}
	return fmt.Sprintf("%s:%d:%d", d.File, d.Line, d.Col)
}

// ---- the examples ---------------------------------------------------------------------

// exampleDirs is every example's name → its directory in exampleApps.
func exampleDirs() map[string]string {
	out := map[string]string{"care-ts": "examples/care-ts"}
	entries, _ := fs.ReadDir(exampleApps, "examples/seed")
	for _, e := range entries {
		if e.IsDir() {
			out[e.Name()] = "examples/seed/" + e.Name()
		}
	}
	return out
}

// exampleSummary is an example's first sentence: its README's first
// paragraph after the title, else its entry's leading comment.
func exampleSummary(readme, entry string) string {
	var para []string
	sc := bufio.NewScanner(strings.NewReader(readme))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#") {
			if len(para) > 0 {
				break
			}
			continue
		}
		if line == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		para = append(para, line)
	}
	if len(para) == 0 {
		sc = bufio.NewScanner(strings.NewReader(entry))
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(line, "//") {
				break
			}
			para = append(para, strings.TrimSpace(strings.TrimPrefix(line, "//")))
		}
	}
	text := strings.Join(para, " ")
	if i := strings.Index(text, ". "); i >= 0 {
		text = text[:i+1]
	}
	return text
}

func (s consoleSources) Example(ctx context.Context, name string) (json.RawMessage, error) {
	if _, _, err := s.c.allow(ctx, domain.ScopeAdminRead); err != nil {
		return nil, err
	}
	dirs := exampleDirs()
	names := make([]string, 0, len(dirs))
	for n := range dirs {
		names = append(names, n)
	}
	sort.Strings(names)
	if name == "" {
		type row struct {
			Name    string `json:"name"`
			Summary string `json:"summary"`
		}
		out := struct {
			Examples []row `json:"examples"`
		}{Examples: []row{}}
		for _, n := range names {
			readme, _ := fs.ReadFile(exampleApps, path.Join(dirs[n], "README.md"))
			entry, _ := fs.ReadFile(exampleApps, path.Join(dirs[n], "app.ts"))
			out.Examples = append(out.Examples, row{Name: n, Summary: exampleSummary(string(readme), string(entry))})
		}
		return wire(out)
	}
	dir, ok := dirs[name]
	if !ok {
		return nil, domain.New("not_found.example", fmt.Sprintf("no example %q; the examples are %s", name, strings.Join(names, ", ")))
	}
	files := map[string]string{}
	readme := ""
	err := fs.WalkDir(exampleApps, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(exampleApps, p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, dir+"/")
		if rel == "README.md" {
			readme = string(raw)
			return nil
		}
		files[rel] = string(raw)
		return nil
	})
	if err != nil {
		return nil, domain.Internal("read the example", err)
	}
	return wire(struct {
		Name   string            `json:"name"`
		Readme string            `json:"readme"`
		Files  map[string]string `json:"files"`
	}{name, readme, files})
}

// ---- the guide ------------------------------------------------------------------------

// guideSection is one "## ", "### " or "#### " section of the scripting
// guide: its heading, its level, and its text up to the next heading of
// its level or above (a "## " chapter runs to the next "### " too, as its
// sections are read on their own).
type guideSection struct {
	heading string
	level   int
	text    string
}

var sectionNumber = regexp.MustCompile(`^[0-9]+\.\s+`)

// headingLevel is a line's heading level (2 to 4), 0 when it is none.
func headingLevel(line string) int {
	for _, l := range []int{2, 3, 4} {
		if strings.HasPrefix(line, strings.Repeat("#", l)+" ") {
			return l
		}
	}
	return 0
}

// guideSections splits a guide by its "## ", "### " and "#### " headings (a
// heading inside a code fence is not one); what comes before the first is
// left out.
func guideSections(md string) []guideSection {
	type at struct {
		heading string
		level   int
		line    int
	}
	lines := strings.SplitAfter(md, "\n")
	var heads []at
	fenced := false
	for i, line := range lines {
		trimmed := strings.TrimRight(line, "\n")
		if strings.HasPrefix(strings.TrimSpace(trimmed), "```") {
			fenced = !fenced
		}
		if l := headingLevel(trimmed); !fenced && l > 0 {
			heads = append(heads, at{strings.TrimSpace(strings.TrimLeft(trimmed, "#")), l, i})
		}
	}
	out := make([]guideSection, 0, len(heads))
	for i, h := range heads {
		stop := max(h.level, 3)
		end := len(lines)
		for _, next := range heads[i+1:] {
			if next.level <= stop {
				end = next.line
				break
			}
		}
		out = append(out, guideSection{heading: h.heading, level: h.level, text: strings.TrimRight(strings.Join(lines[h.line:end], ""), "\n") + "\n"})
	}
	return out
}

// sectionMatches reports whether a heading is the one asked for: as
// written, without its number ("3. API reference"), or without what follows
// it in parentheses or a backticked span, ignoring case.
func sectionMatches(heading, asked string) bool {
	asked = strings.ToLower(strings.TrimSpace(strings.TrimLeft(asked, "# ")))
	h := strings.ToLower(heading)
	bare := sectionNumber.ReplaceAllString(h, "")
	short := strings.TrimSpace(strings.SplitN(bare, " (", 2)[0])
	return asked == h || asked == bare || asked == short || sectionNumber.ReplaceAllString(asked, "") == bare
}

// guideWords is a heading's or a name's words, lower case, a plural's "s"
// dropped.
func guideWords(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(w) > 3 {
			w = strings.TrimSuffix(w, "s")
		}
		out = append(out, w)
	}
	return out
}

// looselyMatches reports a loose match of a heading: the name is a part of
// it, or each of the name's words begins one of its words, ignoring case
// and plurals ("models" is "Model roles", "participants" "Participants").
func looselyMatches(heading, asked string) bool {
	a := strings.ToLower(strings.TrimSpace(strings.TrimLeft(asked, "# ")))
	if a == "" {
		return false
	}
	if strings.Contains(strings.ToLower(heading), a) {
		return true
	}
	hw, aw := guideWords(heading), guideWords(a)
	if len(aw) == 0 {
		return false
	}
	for _, w := range aw {
		if !slices.ContainsFunc(hw, func(h string) bool { return strings.HasPrefix(h, w) }) {
			return false
		}
	}
	return true
}

// findSection is the section asked for: one whose heading matches as
// written (sectionMatches), else the first that matches loosely.
func findSection(sections []guideSection, asked string) (guideSection, bool) {
	for _, match := range []func(string, string) bool{sectionMatches, looselyMatches} {
		for _, x := range sections {
			if match(x.heading, asked) {
				return x, true
			}
		}
	}
	return guideSection{}, false
}

func (s consoleSources) Guide(ctx context.Context, section string) (json.RawMessage, error) {
	if _, _, err := s.c.allow(ctx, domain.ScopeAdminRead); err != nil {
		return nil, err
	}
	if s.c.docs == nil {
		return nil, domain.New("unavailable.guide", "this node was built without the shipped documentation (arbor.WithDocs), so it has no scripting guide to read")
	}
	guide, err := fs.ReadFile(s.c.docs, scriptingGuide)
	if err != nil {
		return nil, domain.Internal("read the scripting guide", err)
	}
	sections := guideSections(string(guide))
	headings := make([]string, 0, len(sections))
	for _, x := range sections {
		headings = append(headings, x.heading)
	}
	if section == "" {
		return wire(struct {
			Sections []string `json:"sections"`
		}{headings})
	}
	if x, ok := findSection(sections, section); ok {
		return wire(struct {
			Section  string `json:"section"`
			Markdown string `json:"markdown"`
		}{x.heading, x.text})
	}
	return nil, domain.New("not_found.section", fmt.Sprintf("the scripting guide has no section %q; its sections are: %s", section, strings.Join(headings, "; ")))
}
