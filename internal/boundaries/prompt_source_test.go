package boundaries

import (
	"go/ast"
	"testing"
)

// B9, docs/2026-10-23-design-overlay.md §4, closed by O1 (§8: the service source
// removed). The service prompt source is gone: no non-test Go file
// implements a prompt service (a method Resolve(ctx, app, id, ref)
// answering a catalog.Prompt), and the names that carried one
// (catalog.PromptSource, Deps.PromptSources, WithPromptSource,
// domain.PromptFromService) appear in no non-test file, nor does a
// usecase.CreateSession literal set a Prompts field.
//
// Moved here from the root package's overlay_verification_test.go: it
// walked the repository from the root package's directory, so the listing
// of every directory it opened (docs/ among them, and the repository root
// with CLAUDE.md and the Makefile beside it) was an input of the root
// package's cached result (CLAUDE.md "Test inputs").
func TestTheServicePromptSourceHasNoImplementationOrCallerOutsideTests(t *testing.T) {
	fset, files := parseModule(t)
	var resolvers, strays []string
	walked := 0
	for _, gf := range files {
		if gf.test {
			continue
		}
		walked++
		ast.Inspect(gf.f, func(node ast.Node) bool {
			switch x := node.(type) {
			case *ast.FuncDecl:
				if x.Recv != nil && x.Name.Name == "Resolve" && x.Type.Params.NumFields() == 4 && x.Type.Results.NumFields() == 3 {
					if res := exprString(x.Type.Results.List[0].Type); res == "Prompt" || res == "catalog.Prompt" {
						resolvers = append(resolvers, fset.Position(x.Pos()).String())
					}
				}
			case *ast.Ident:
				switch x.Name {
				case "PromptSource", "PromptSources", "WithPromptSource", "PromptFromService":
					strays = append(strays, fset.Position(x.Pos()).String())
				}
			case *ast.CompositeLit:
				if exprString(x.Type) != "usecase.CreateSession" {
					break
				}
				for _, el := range x.Elts {
					kv, ok := el.(*ast.KeyValueExpr)
					if k, isIdent := kv.Key.(*ast.Ident); ok && isIdent && k.Name == "Prompts" {
						strays = append(strays, fset.Position(kv.Pos()).String()+" Prompts: "+exprString(kv.Value))
					}
				}
			}
			return true
		})
	}
	if walked <= 100 {
		t.Errorf("the walk saw %d non-test files, not the tree", walked)
	}
	if len(resolvers) > 0 {
		t.Errorf("an implementation of a prompt service: %v", resolvers)
	}
	if len(strays) > 0 {
		t.Errorf("the service source named: %v", strays)
	}
}

// exprString is a selector or an identifier as written ("catalog.Prompt",
// "WithPromptSource"); "" for anything else.
func exprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		if p := exprString(x.X); p != "" {
			return p + "." + x.Sel.Name
		}
	}
	return ""
}
