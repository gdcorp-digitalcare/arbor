package boundaries

import (
	"go/ast"
	"sort"
	"testing"
)

// A per-call placeholder's value ({app}, {partition}: names a caller or an
// end user chooses) is expanded in one place, the model provider's headers,
// which resolves the references of the value as written and substitutes
// into what is left (secrets.ResolveTemplate). Another caller says so here,
// with its test that no substituted value is ever resolved. Change the test and this list together, never one alone.
var placeholderExpanders = map[string]bool{"model/providers": true}

func TestPlaceholdersAreExpandedOnlyWhereListed(t *testing.T) {
	_, files := parseModule(t)
	got := map[string]bool{}
	for _, gf := range files {
		if gf.test || gf.dir == "domain" || gf.dir == "secrets" {
			continue
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "ResolveTemplate" || sel.Sel.Name == "ResolveTemplateParts") {
				got[gf.dir] = true
			}
			return true
		})
	}
	var dirs []string
	for d := range got {
		dirs = append(dirs, d)
		if !placeholderExpanders[d] {
			t.Errorf("%s expands header placeholders and is not in placeholderExpanders", d)
		}
	}
	sort.Strings(dirs)
	for d := range placeholderExpanders {
		if !got[d] {
			t.Errorf("placeholderExpanders lists %s, which no longer expands placeholders: drop it", d)
		}
	}
}
