package shipped_test

import (
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/loaapp/arbor/docs"
)

// The backlog's two open files (docs/bugs.md, docs/roadmap.md) each open with
// a count of their rows, "**N open P1, N open P2 and N open P3**, and N with no
// priority", counted by the file's own rule: a row is a top-level list item
// ("- " at the start of a line, the lines indented under it its own), and its
// priority is the first one its label names. The label is the row's leading
// parenthesized notes and bold spans; a priority the row's body mentions is
// not its label's. The roadmap's milestone section holds the milestone's
// criteria and lines, counted as no priority. Two pull requests that each move
// a row both edit the line, so it drifts; this test holds it to the rows.

// backlogMilestone is the roadmap section whose rows carry no priority.
const backlogMilestone = "Arbor stability, the current milestone"

var (
	backlogCountLine = regexp.MustCompile(`\*\*(\d+) open P1, (\d+) open P2 and (\d+) open P3\*\*, and (\d+) with no priority`)
	backlogPriority  = regexp.MustCompile(`\bP([0-3])\b`)
)

// backlogRow is one counted row: its priority ("P0" to "P3", or "" for none),
// where it starts and how it opens, for a failure's message.
type backlogRow struct {
	priority string
	line     int
	opening  string
}

// backlogLabel is the row's label: from the row's text (its "- " dropped),
// the leading run of parenthesized notes (balanced) and bold spans.
func backlogLabel(text string) string {
	var b strings.Builder
	rest := text
	for {
		trimmed := strings.TrimLeft(rest, " ")
		b.WriteString(rest[:len(rest)-len(trimmed)])
		rest = trimmed
		switch {
		case strings.HasPrefix(rest, "("):
			depth, end := 0, -1
			for i, r := range rest {
				if r == '(' {
					depth++
				} else if r == ')' {
					depth--
					if depth == 0 {
						end = i + 1
						break
					}
				}
			}
			if end < 0 {
				return b.String() + rest
			}
			b.WriteString(rest[:end])
			rest = rest[end:]
		case strings.HasPrefix(rest, "**"):
			end := strings.Index(rest[2:], "**")
			if end < 0 {
				return b.String() + rest
			}
			b.WriteString(rest[:end+4])
			rest = rest[end+4:]
		default:
			return b.String()
		}
	}
}

// backlogRows reads a backlog file's rows and their priorities.
func backlogRows(text string) []backlogRow {
	lines := strings.Split(text, "\n")
	var rows []backlogRow
	section := ""
	var cur []string
	start := 0
	done := func() {
		if cur == nil {
			return
		}
		joined := strings.Join(cur, " ")
		p := ""
		if section != backlogMilestone {
			if m := backlogPriority.FindStringSubmatch(backlogLabel(strings.TrimPrefix(joined, "- "))); m != nil {
				p = "P" + m[1]
			}
		}
		opening := cur[0]
		if len(opening) > 100 {
			opening = opening[:100] + "…"
		}
		rows = append(rows, backlogRow{priority: p, line: start, opening: opening})
		cur = nil
	}
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "#"):
			done()
			if strings.HasPrefix(l, "## ") {
				section = strings.TrimPrefix(l, "## ")
			}
		case strings.HasPrefix(l, "- "):
			done()
			cur, start = []string{l}, i+1
		case cur != nil && (strings.HasPrefix(l, " ") || l == ""):
			// a row's own lines, and the blank lines inside it, until a line
			// that starts at the margin
			if l != "" {
				cur = append(cur, strings.TrimSpace(l))
			}
		default:
			done()
		}
	}
	done()
	return rows
}

func TestTheBacklogsCountLinesAreTheirRows(t *testing.T) {
	for _, path := range []string{"docs/bugs.md", "docs/roadmap.md"} {
		t.Run(path, func(t *testing.T) {
			raw, err := fs.ReadFile(docs.FS(), path)
			if err != nil {
				t.Fatal(err)
			}
			text := string(raw)
			m := backlogCountLine.FindStringSubmatch(text)
			if m == nil {
				t.Fatalf("%s: no count line (**N open P1, N open P2 and N open P3**, and N with no priority)", path)
			}
			stated := map[string]int{}
			for i, k := range []string{"P1", "P2", "P3", ""} {
				stated[k], _ = strconv.Atoi(m[i+1])
			}
			counted := map[string][]backlogRow{}
			for _, r := range backlogRows(text) {
				counted[r.priority] = append(counted[r.priority], r)
			}
			if n := len(counted["P0"]); n > 0 {
				t.Errorf("%s: %d open P0 rows, which the count line has no place for", path, n)
			}
			for _, k := range []string{"P1", "P2", "P3", ""} {
				if got := len(counted[k]); got != stated[k] {
					name := k
					if name == "" {
						name = "no priority"
					}
					var list strings.Builder
					for _, r := range counted[k] {
						fmt.Fprintf(&list, "\n  %s:%d %s", path, r.line, r.opening)
					}
					t.Errorf("%s: the count line says %d %s, the rows are %d (the first priority each row's label names):%s",
						path, stated[k], name, got, list.String())
				}
			}
		})
	}
}
