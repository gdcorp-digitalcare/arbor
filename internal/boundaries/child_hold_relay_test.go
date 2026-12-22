package boundaries

import (
	"go/ast"
	"sort"
	"strings"
	"testing"
)

// childHoldRelayUsers are the files of non-test code that name the relay a
// parent answers its child's held call through (usecase.AnswerChildHold and
// its input, ChildHoldAnswer), each with its reason
// (docs/2026-12-19-design-child-holds.md). The relay is the node's: an
// actor's code reaches it through arbor:node's holds.answer, whose answerer
// is the activation's actor, and no model reaches it. A tool of the loop, a
// module, a route or any other file naming it is a way for a model, a
// participant or another actor to answer a hold that is not theirs, so it is
// listed here first, with its reason, or it does not ship.
var childHoldRelayUsers = map[string]string{
	"usecase/answer_child_hold.go": "the use case: checks the answerer is the holder's parent and the call is addressed to it",
	"app.go":                       "wires the use case into the App",
	"relay_module.go":              "relayAnswerer: arbor:relay's seam over the use case",
	"relaymod/relaymod.go":         "arbor:relay: the call the actor's code makes, the answerer and the session read from the activation",
}

// TestNoModelToolReachesTheChildHoldRelay fails when non-test code outside
// childHoldRelayUsers names the child-hold relay. Test files and the
// packages whose path has a segment ending in "test" are not checked.
func TestNoModelToolReachesTheChildHoldRelay(t *testing.T) {
	fset, files := parseModule(t)
	seen := map[string]bool{}
	var bad []string
	for _, gf := range files {
		if gf.test || testHelper(gf.dir) {
			continue
		}
		rel := gf.rel
		ast.Inspect(gf.f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || (id.Name != "AnswerChildHold" && id.Name != "ChildHoldAnswer") {
				return true
			}
			if _, listed := childHoldRelayUsers[rel]; listed {
				seen[rel] = true
				return true
			}
			bad = append(bad, fset.Position(id.Pos()).String()+": names "+id.Name)
			return true
		})
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("the child-hold relay is named outside childHoldRelayUsers (a parent's code answers its child's hold through arbor:node, and no model reaches it):\n  %s", strings.Join(bad, "\n  "))
	}
	for rel := range childHoldRelayUsers {
		if !seen[rel] {
			t.Errorf("childHoldRelayUsers lists %s, which no longer names the relay: drop it from the list", rel)
		}
	}
}

// relayModuleImports are the packages of Arbor the relay module may import:
// the same listing as the module's doc says (domain, script, usecase). It
// reaches no store, no catalog and no other module.
var relayModuleImports = map[string]bool{"domain": true, "script": true, "usecase": true}

// TestTheRelayModuleImportsOnlyWhatItIsListed fails when relaymod imports
// another package of Arbor than relayModuleImports names.
func TestTheRelayModuleImportsOnlyWhatItIsListed(t *testing.T) {
	_, files := parseModule(t)
	var bad []string
	checked := 0
	for _, gf := range files {
		if gf.dir != "relaymod" || gf.test {
			continue
		}
		checked++
		for _, imp := range gf.f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			rest, ok := strings.CutPrefix(p, "github.com/loaapp/arbor/")
			if !ok {
				continue
			}
			if !relayModuleImports[rest] {
				bad = append(bad, gf.rel+": imports "+p)
			}
		}
	}
	if checked == 0 {
		t.Fatal("relaymod holds no file: the rule checks nothing")
	}
	if len(bad) > 0 {
		t.Errorf("relaymod imports more than domain, script and usecase:\n  %s", strings.Join(bad, "\n  "))
	}
}
