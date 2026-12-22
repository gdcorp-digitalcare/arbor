package loop

import (
	"os"
	"strings"
	"testing"
)

// names is the stage names of one group, in order.
func names[F any](ss []stage[F]) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.name
	}
	return out
}

// TestThePipelineIsTheDocumentedOrder pins the one table of stages
// (pipeline.go) to its copy in docs/2026-10-04-design-agent.md: order is behavior, so a
// change to either is a change to both.
func TestThePipelineIsTheDocumentedOrder(t *testing.T) {
	raw, err := os.ReadFile("../docs/2026-10-04-design-agent.md")
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string][]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 || !strings.Contains(cells[2], ";") {
			continue
		}
		var stages []string
		for _, s := range strings.Split(cells[2], ";") {
			stages = append(stages, strings.TrimSpace(s))
		}
		documented[strings.TrimSpace(cells[1])] = stages
	}
	want := map[string][]string{
		"prepare (once)":                  names(pipeline.prepare),
		"intake (the batch)":              names(pipeline.intake),
		"per model call: window":          names(pipeline.window),
		"per model call: before":          names(pipeline.beforeModel),
		"per model call: after the reply": names(pipeline.afterReply),
		"per tool call: before":           names(pipeline.beforeCall),
		"per tool call: after":            names(pipeline.afterCall),
		"end of turn: state":              names(pipeline.endState),
	}
	for group, code := range want {
		doc, ok := documented[group]
		if !ok {
			t.Errorf("docs/2026-10-04-design-agent.md has no row %q", group)
			continue
		}
		if strings.Join(doc, "; ") != strings.Join(code, "; ") {
			t.Errorf("%s:\n doc  %s\n code %s", group, strings.Join(doc, "; "), strings.Join(code, "; "))
		}
	}
	if got := names(pipeline.afterTurn); len(got) != 1 || got[0] != "wrap-up lever" {
		t.Errorf("after the turn: %v", got)
	}
}
