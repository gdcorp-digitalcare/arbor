package usecase

import (
	"sort"
	"strings"

	"github.com/loaapp/arbor/catalog"
)

// sheetCellOrder is the order a row's cells are written in; cells not
// listed follow by name ("tool <name>" among them).
func sheetCellOrder() []string {
	return []string{"kind", "place", "model", "instructions", "participants", "instance", "modules",
		"spawns", "wiretaps", "peers", "ends session", "client events", "docs", "skills", "registry tools", "source", "ref", "override", "version"}
}

// SheetMarkdown is the sheet as Markdown, readable by a person and by an
// agent: a heading per section, its text (the README's own headings
// moved under the section's), then a bullet per row (a task-list box when
// the row is a check) with its cells as bullets under it.
func SheetMarkdown(s Sheet) string {
	var b strings.Builder
	b.WriteString("# Capability sheet: " + s.App + "\n\n")
	if s.Release == "" {
		b.WriteString("No code release yet: the newest build")
	} else {
		b.WriteString("Code release " + s.Release)
	}
	if s.Revision > 0 {
		b.WriteString("; configuration of revision " + catalog.RevisionName(s.Revision))
	}
	b.WriteString(".\n")
	for _, sec := range s.Sections {
		b.WriteString("\n## " + sec.Title + "\n")
		if text := strings.TrimSpace(sec.Text); text != "" {
			b.WriteString("\n" + demoteHeadings(text) + "\n")
		}
		if len(sec.Rows) > 0 {
			b.WriteString("\n")
		}
		for _, r := range sec.Rows {
			b.WriteString("- ")
			if r.OK != nil {
				if *r.OK {
					b.WriteString("[x] ")
				} else {
					b.WriteString("[ ] ")
				}
			}
			b.WriteString("**" + r.Label + "**")
			if r.Text != "" {
				b.WriteString(": " + oneLine(r.Text))
			}
			b.WriteString("\n")
			for _, k := range cellKeys(r.Cells) {
				b.WriteString("  - " + k + ": " + oneLine(r.Cells[k]) + "\n")
			}
		}
	}
	return b.String()
}

func cellKeys(cells map[string]string) []string {
	rank := map[string]int{}
	for i, k := range sheetCellOrder() {
		rank[k] = i
	}
	keys := make([]string, 0, len(cells))
	for k := range cells {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ri, iok := rank[keys[i]]
		rj, jok := rank[keys[j]]
		switch {
		case iok && jok:
			return ri < rj
		case iok != jok:
			return iok
		}
		return keys[i] < keys[j]
	})
	return keys
}

// demoteHeadings moves a text's Markdown headings two levels down, so a
// README's "# Title" sits under the sheet's "## About"; fenced code is
// left as it is.
func demoteHeadings(text string) string {
	lines := strings.Split(text, "\n")
	fenced := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if !fenced && strings.HasPrefix(l, "#") {
			lines[i] = "##" + l
		}
	}
	return strings.Join(lines, "\n")
}

// oneLine keeps a row's text on its bullet.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ")), " ")
}
