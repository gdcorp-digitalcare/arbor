// Package textindex is a small lexical index: text files split into
// sections at Markdown headings, ranked by BM25 over lower-cased,
// lightly stemmed tokens, with a snippet per hit and a read of one
// section whole. It imports nothing of ours; the artifacts module builds
// one over a bundle's reference files and one per searchable kind.
package textindex

import (
	"errors"
	"fmt"
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ---- the index ------------------------------------------------------------------

// Search bounds.
const (
	DefaultLimit    = 5
	MaxLimit        = 20
	MaxSnippetChars = 600
	MaxExcerptBytes = 6 << 10
)

// Section is one section of a reference file: the text under one
// Markdown heading up to the next heading (a .txt file, and the text of a
// .md file before its first heading, is one section with no heading).
type Section struct {
	Path string
	// Heading is the heading path, outermost first, joined by " > "
	// ("Combat > Initiative"); "" for text before the first heading.
	Heading string
	Level   int    // the heading's level (1-6); 0 for no heading
	Body    string // the section's own text, its heading line excluded
	// Full is the section with its subsections, its heading line included:
	// what read returns for the heading.
	Full string

	terms  map[string]int
	length int
}

// Index is a lexical index (BM25 over lower-cased tokens) of a bundle's
// reference files by section. It is immutable once built and safe for
// concurrent use; the host builds one per (app, release) and caches it.
type Index struct {
	files    map[string]string
	sections []Section // by path, then file order
	df       map[string]int
	avgLen   float64
}

// NewIndex sections and indexes files (path -> text).
func New(files map[string]string) *Index {
	ix := &Index{files: map[string]string{}, df: map[string]int{}}
	total := 0
	for _, p := range sortedKeys(files) {
		ix.files[p] = files[p]
		for _, s := range sectionText(p, files[p]) {
			s.terms = map[string]int{}
			// the heading's words count twice: a section is about its title
			for range 2 {
				for _, t := range Tokens(s.Heading) {
					s.terms[t]++
					s.length++
				}
			}
			for _, t := range Tokens(s.Body) {
				s.terms[t]++
				s.length++
			}
			for t := range s.terms {
				ix.df[t]++
			}
			total += s.length
			ix.sections = append(ix.sections, s)
		}
	}
	if len(ix.sections) > 0 {
		ix.avgLen = float64(total) / float64(len(ix.sections))
	}
	return ix
}

// Sections is every section, by path then file order.
func (ix *Index) Sections() []Section { return ix.sections }

// Files is the indexed paths, sorted.
func (ix *Index) Files() []string { return sortedKeys(ix.files) }

// Hit is one search result.
type Hit struct {
	Path    string  `json:"path"`
	Heading string  `json:"heading"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"score"`
}

// BM25 parameters.
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// Search ranks the sections allow admits (nil = all) against query and
// returns the best limit of them (1..MaxLimit; 0 = the default),
// highest score first, ties by path, then heading, then file order. A
// section matching no query token is not returned.
func (ix *Index) Search(query string, allow func(path string) bool, limit int) []Hit {
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	q := uniqueTokens(Tokens(query))
	if len(q) == 0 || len(ix.sections) == 0 {
		return []Hit{}
	}
	n := float64(len(ix.sections))
	type scored struct {
		i     int
		score float64
	}
	var hits []scored
	for i, s := range ix.sections {
		if allow != nil && !allow(s.Path) {
			continue
		}
		score := 0.0
		for _, t := range q {
			tf := float64(s.terms[t])
			if tf == 0 {
				continue
			}
			df := float64(ix.df[t])
			idf := math.Log(1 + (n-df+0.5)/(df+0.5))
			norm := 1 - bm25B + bm25B*float64(s.length)/ix.avgLen
			score += idf * tf * (bm25K1 + 1) / (tf + bm25K1*norm)
		}
		if score > 0 {
			hits = append(hits, scored{i, math.Round(score*1e4) / 1e4})
		}
	}
	sort.SliceStable(hits, func(a, b int) bool {
		x, y := hits[a], hits[b]
		if x.score != y.score {
			return x.score > y.score
		}
		sx, sy := ix.sections[x.i], ix.sections[y.i]
		if sx.Path != sy.Path {
			return sx.Path < sy.Path
		}
		if sx.Heading != sy.Heading {
			return sx.Heading < sy.Heading
		}
		return x.i < y.i
	})
	out := make([]Hit, 0, min(limit, len(hits)))
	for _, h := range hits[:min(limit, len(hits))] {
		s := ix.sections[h.i]
		out = append(out, Hit{Path: s.Path, Heading: s.Heading, Snippet: snippet(s, q), Score: h.score})
	}
	return out
}

// Excerpt is what read returns: a section whole (or the file, with no
// heading), cut to MaxExcerptBytes.
type Excerpt struct {
	Path      string `json:"path"`
	Heading   string `json:"heading,omitempty"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Read returns a file's section by heading, with its subsections: the full
// heading path or its last part, matched case-insensitively and with or
// without each part's section number ("The rules" finds "5. The rules"; the
// first such section in the file); with no heading, the whole file. The text is
// cut at MaxExcerptBytes with a marker saying so. A missing file or heading
// is a req.invalid error naming what exists.
func (ix *Index) Read(p, heading string) (Excerpt, error) {
	text, ok := ix.files[p]
	if !ok {
		return Excerpt{}, errorf(fmt.Sprintf("no reference file %q; search finds the files and sections", p))
	}
	heading = strings.TrimSpace(heading)
	if heading == "" {
		out, cut := truncate(text)
		return Excerpt{Path: p, Text: out, Truncated: cut}, nil
	}
	var headings []string
	var found *Section
	want := headingKey(heading)
	for i := range ix.sections {
		s := &ix.sections[i]
		if s.Path != p || s.Heading == "" {
			continue
		}
		headings = append(headings, s.Heading)
		if found != nil {
			continue
		}
		parts := strings.Split(s.Heading, " > ")
		if headingKey(s.Heading) == want || headingKey(parts[len(parts)-1]) == want {
			found = s
		}
	}
	if found == nil {
		if len(headings) > 30 {
			headings = append(headings[:30], "…")
		}
		return Excerpt{}, errorf(fmt.Sprintf("%s has no heading %q; its headings: %s", p, heading, strings.Join(headings, "; ")))
	}
	out, cut := truncate(found.Full)
	return Excerpt{Path: p, Heading: found.Heading, Text: out, Truncated: cut}, nil
}

// headingNumber is a heading's leading section number ("5.", "3.1", "6").
var headingNumber = regexp.MustCompile(`^\d+(\.\d+)*\.?\s+`)

// headingKey is what a heading (or a heading path A > B) is matched by: each
// part's text without its section number, lowercased, so "The rules" finds
// "5. The rules".
func headingKey(h string) string {
	parts := strings.Split(h, " > ")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		parts[i] = strings.ToLower(headingNumber.ReplaceAllString(part, ""))
	}
	return strings.Join(parts, " > ")
}

// truncate cuts text at MaxExcerptBytes (on a rune boundary) with a
// marker.
func truncate(text string) (string, bool) {
	if len(text) <= MaxExcerptBytes {
		return text, false
	}
	cut := MaxExcerptBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + fmt.Sprintf("\n…[truncated: %d of %d bytes shown; read a narrower section]", cut, len(text)), true
}

// Library is what one agent may read of a bundle's reference files: the
// index, narrowed to the docs module's path patterns.
type Library struct {
	Index *Index
	Paths []string // empty: every file
}

// Allows reports whether the library admits path p.
func (l *Library) Allows(p string) bool {
	if len(l.Paths) == 0 {
		return true
	}
	for _, pat := range l.Paths {
		if MatchPath(pat, p) {
			return true
		}
	}
	return false
}

// Search is Index.Search over the admitted files.
func (l *Library) Search(query string, limit int) []Hit {
	return l.Index.Search(query, l.Allows, limit)
}

// Read is Index.Read over the admitted files.
func (l *Library) Read(p, heading string) (Excerpt, error) {
	if !l.Allows(p) {
		return Excerpt{}, errorf(fmt.Sprintf("no reference file %q; search finds the files and sections", p))
	}
	return l.Index.Read(p, heading)
}

// ---- sectioning ------------------------------------------------------------------

var (
	atxHeading = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?[ \t]*#*[ \t]*$`)
	fenceLine  = regexp.MustCompile("^ {0,3}(```|~~~)")
)

// sectionText splits one file into sections. A .txt file is one section; a
// .md file splits at ATX headings outside code fences, each section carrying
// its heading path. Text before the first heading is a section with no
// heading when it is not blank.
func sectionText(p, text string) []Section {
	if !strings.HasSuffix(p, ".md") {
		return []Section{{Path: p, Body: text, Full: text}}
	}
	lines := strings.SplitAfter(text, "\n")
	type mark struct {
		line, level int
		title       string
	}
	var heads []mark
	fence := ""
	for i, ln := range lines {
		trimmed := strings.TrimRight(ln, "\r\n")
		if m := fenceLine.FindStringSubmatch(trimmed); m != nil {
			switch {
			case fence == "":
				fence = m[1]
			case fence == m[1]:
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		if m := atxHeading.FindStringSubmatch(trimmed); m != nil {
			heads = append(heads, mark{line: i, level: len(m[1]), title: strings.TrimSpace(m[2])})
		}
	}
	join := func(from, to int) string { return strings.Join(lines[from:to], "") }
	var out []Section
	first := len(lines)
	if len(heads) > 0 {
		first = heads[0].line
	}
	if pre := join(0, first); strings.TrimSpace(pre) != "" {
		out = append(out, Section{Path: p, Body: pre, Full: pre})
	}
	var stack []mark
	for i, h := range heads {
		for len(stack) > 0 && stack[len(stack)-1].level >= h.level {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, h)
		titles := make([]string, 0, len(stack))
		for _, s := range stack {
			titles = append(titles, s.title)
		}
		next := len(lines)
		if i+1 < len(heads) {
			next = heads[i+1].line
		}
		end := len(lines) // the next heading at this level or above
		for _, o := range heads[i+1:] {
			if o.level <= h.level {
				end = o.line
				break
			}
		}
		out = append(out, Section{Path: p, Heading: strings.Join(titles, " > "), Level: h.level,
			Body: join(h.line+1, next), Full: join(h.line, end)})
	}
	return out
}

// ---- tokens ----------------------------------------------------------------------

// docStopWords are left out of the index and of queries.
var docStopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true, "by": true,
	"do": true, "does": true, "for": true, "from": true, "how": true, "if": true, "in": true, "into": true,
	"is": true, "it": true, "its": true, "of": true, "on": true, "or": true, "that": true, "the": true,
	"their": true, "then": true, "there": true, "this": true, "to": true, "was": true, "what": true,
	"when": true, "where": true, "which": true, "who": true, "with": true, "you": true, "your": true,
}

// Tokens is text as the index reads it: lower-cased runs of letters and
// digits, stop words and one-letter words dropped, a plural folded to its
// singular ("rules" → "rule", "parties" → "party").
func Tokens(text string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if docStopWords[w] || (utf8.RuneCountInString(w) < 2 && !unicode.IsDigit([]rune(w)[0])) {
			continue
		}
		out = append(out, stemDoc(w))
	}
	return out
}

func stemDoc(w string) string {
	switch {
	case len(w) > 4 && strings.HasSuffix(w, "ies"):
		return w[:len(w)-3] + "y"
	case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && !strings.HasSuffix(w, "is"):
		return w[:len(w)-1]
	}
	return w
}

func uniqueTokens(ts []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range ts {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// snippet is up to MaxSnippetChars of the section's text (its body,
// whitespace collapsed), around the first word a query token matches; the
// start of the body when none does.
func snippet(s Section, q []string) string {
	body := strings.Join(strings.Fields(s.Body), " ")
	if body == "" {
		body = s.Heading
	}
	words := strings.Fields(body)
	at := 0 // rune offset of each word's start
	start := 0
	for _, w := range words {
		matched := false
		for _, t := range Tokens(w) {
			if containsTok(q, t) {
				matched = true
			}
		}
		if matched {
			start = at
			break
		}
		at += utf8.RuneCountInString(w) + 1
	}
	runes := []rune(body)
	if len(runes) <= MaxSnippetChars {
		return body
	}
	// a little context before the match
	from := max(0, start-120)
	for from > 0 && runes[from-1] != ' ' {
		from--
	}
	budget := MaxSnippetChars
	prefix, suffix := "", ""
	if from > 0 {
		prefix = "…"
		budget--
	}
	to := min(len(runes), from+budget)
	if to < len(runes) {
		suffix = "…"
		to--
	}
	return prefix + strings.TrimSpace(string(runes[from:to])) + suffix
}

func containsTok(q []string, t string) bool {
	for _, x := range q {
		if x == t {
			return true
		}
	}
	return false
}

// MatchPath reports whether p matches pat: segment by segment, "**"
// matching any number of segments (none included) and any other segment a
// path.Match pattern; a pattern with no wildcard also matches every file
// under it as a directory ("docs/rules" matches "docs/rules/combat.md").
func MatchPath(pat, p string) bool {
	if !strings.ContainsAny(pat, "*?[") {
		return p == pat || strings.HasPrefix(p, strings.TrimSuffix(pat, "/")+"/")
	}
	return matchSegs(strings.Split(pat, "/"), strings.Split(p, "/"))
}

func matchSegs(pat, p []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(p); i++ {
				if matchSegs(pat[1:], p[i:]) {
					return true
				}
			}
			return false
		}
		if len(p) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], p[0]); !ok {
			return false
		}
		pat, p = pat[1:], p[1:]
	}
	return len(p) == 0
}

// ErrNotFound is what Read and Library.Read wrap when the file or the
// heading is not there (errors.Is); the message names what exists.
var ErrNotFound = errors.New("not found")

func errorf(msg string) error { return fmt.Errorf("%s: %w", msg, ErrNotFound) }

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
