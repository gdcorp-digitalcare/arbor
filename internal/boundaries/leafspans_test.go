package boundaries

import (
	"go/ast"
	"strconv"
	"strings"
	"testing"
)

// The fleet's trace store drops a fast store call's span without asking
// whether it has a child (telemetry.TraceFilter keeps one a kept span names
// as its parent as well, but the rule is that none has one): a call span
// (telemetry.SpanEphemeralCall, telemetry.SpanStoreQuery) is started only by
// the two wrappers that hand its context to the store, and no store
// implementation starts a span or reads the tracer, so nothing is started
// under a call's context. Change this test and the filter's comment together.
func TestStoreCallSpansAreLeaves(t *testing.T) {
	makers := map[string]bool{"ephemeral_timed.go": true, "store_trace.go": true}
	seen := map[string]bool{}
	fset, files := parseModule(t)
	for _, gf := range files {
		if gf.test {
			continue
		}
		if gf.dir == "store" || strings.HasPrefix(gf.dir, "store/") || strings.HasPrefix(gf.dir, "storeerr") ||
			(strings.HasPrefix(gf.dir, "module/") && strings.Contains(gf.dir, "/store")) {
			for _, imp := range gf.f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				if p == "go.opentelemetry.io/otel/trace" || p == module+"/telemetry" {
					t.Errorf("%s: a store implementation imports %s: it could start a span under a call's span", fset.Position(imp.Pos()), p)
				}
			}
		}
		if gf.dir == "telemetry" || strings.HasPrefix(gf.dir, "telemetry/") {
			continue
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "SpanEphemeralCall" && sel.Sel.Name != "SpanStoreQuery") {
				return true
			}
			if gf.dir != "." || !makers[gf.rel] {
				t.Errorf("%s: %s outside the wrappers of the store calls: its span would no longer be known to be a leaf", fset.Position(sel.Pos()), sel.Sel.Name)
				return true
			}
			seen[gf.rel] = true
			return true
		})
	}
	for f := range makers {
		if !seen[f] {
			t.Errorf("%s no longer starts a call span: drop it from the list", f)
		}
	}
}
