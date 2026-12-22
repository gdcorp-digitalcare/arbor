package boundaries

import (
	"go/ast"
	"sort"
	"strings"
	"testing"
)

// carriers are the context carriers domain may have: identity and trace
// travel in a context.Context, nothing else (CLAUDE.md, Go conventions). A
// capability is an explicit parameter: a tool gets a domain.ToolCall.
var carriers = map[string]bool{
	"WithIdentity": true, "IdentityFrom": true,
	"WithTraceContext": true, "TraceContextFrom": true,
}

// carrierFiles are the only files of package domain that may put a value on, or read
// one from, a context.
var carrierFiles = map[string]bool{"identity.go": true, "trace.go": true}

// TestNothingButIdentityAndTraceRidesTheContext fails when domain (or a
// package under it) grows a
// context carrier: an exported With…(ctx context.Context, …) installer or a
// …From(ctx context.Context) reader other than identity's and trace's, or a
// context.WithValue / ctx.Value outside their files. Capabilities that rode
// a context were undiscoverable and failed silently without an installer;
// the pattern must not come back.
func TestNothingButIdentityAndTraceRidesTheContext(t *testing.T) {
	fset, files, names := domainFiles(t)
	var bad []string
	for dir, pkg := range files {
		for i, f := range pkg {
			name := dir + "/" + names[dir][i]
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || !fn.Name.IsExported() || (dir == "domain" && carriers[fn.Name.Name]) {
					continue
				}
				params := fn.Type.Params.List
				if len(params) == 0 || !isContext(params[0].Type) {
					continue
				}
				n := fn.Name.Name
				installer := strings.HasPrefix(n, "With") && len(n) > 4 && n[4] >= 'A' && n[4] <= 'Z'
				reader := strings.HasSuffix(n, "From") && fn.Type.Params.NumFields() == 1
				if installer || reader {
					bad = append(bad, name+": "+n)
				}
			}
			if dir == "domain" && carrierFiles[names[dir][i]] {
				continue
			}
			ast.Inspect(f, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "context" && sel.Sel.Name == "WithValue" {
					bad = append(bad, name+": context.WithValue at "+fset.Position(call.Pos()).String())
				}
				if sel.Sel.Name == "Value" && len(call.Args) == 1 {
					bad = append(bad, name+": a context's Value read at "+fset.Position(call.Pos()).String())
				}
				return true
			})
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("domain carries something other than identity and trace on context.Context; make it an explicit parameter (a tool gets a domain.ToolCall):\n  %s", strings.Join(bad, "\n  "))
	}
}

func isContext(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == "context" && sel.Sel.Name == "Context"
}
