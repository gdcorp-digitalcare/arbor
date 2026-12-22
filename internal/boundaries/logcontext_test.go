package boundaries

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// bareLogLines are the context-free slog calls allowed to stay, by file and
// message, each with the reason no context is in scope. Keep it short: a
// line belongs here only when there is truly no context to pass, never
// because threading one is work.
var bareLogLines = map[string]string{
	// The model breaker's callbacks (model/breaker: Config.OnChange,
	// Fleet.OnError) carry no context: a circuit's transition and the
	// shared store's failure are the fleet's, not one turn's, and the
	// breaker's API (Allow(key)) takes none.
	"behavior.go: model circuit changed":       "the breaker's OnChange callback has no context",
	"behavior.go: fleet breaker: shared store": "the breaker's OnError callback has no context",
}

// notLoggers are receivers whose Debug/Info/Warn/Error is not slog's.
var notLoggers = map[string]bool{"t": true, "T": true, "tb": true, "b": true, "require": true, "assert": true, "http": true}

// slogLevels are the context-free methods of *slog.Logger (and the slog
// package's functions of the same names).
var slogLevels = map[string]bool{"Debug": true, "Info": true, "Warn": true, "Error": true}

// TestLogLinesCarryTheirContext fails on a context-free slog call
// (logger.Info(msg, …), slog.Warn(msg, …), …) in a non-test Go file
// outside bareLogLines. The OTEL bridge (otelslog, telemetry.New) stamps a
// log record with the trace and span of the context it is handed, and the
// stderr tee reads the same context for trace_id/span_id: a line logged
// without one carries no trace, so a session's logs (GET
// /v1/apps/{app}/sessions/{id}/logs) cannot be joined to the turn and the step that
// wrote them (CLAUDE.md, Observability). Use InfoContext(ctx, …) and its
// siblings, threading the caller's context into a helper that logs.
//
// The check is syntactic (no type information): any call of Debug, Info,
// Warn or Error with arguments is taken for a logger's, except on the
// receivers in notLoggers (a test helper's testing.TB, testify's require
// and assert, net/http's Error). A new non-logger method of those names
// joins notLoggers, never bareLogLines.
func TestLogLinesCarryTheirContext(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var bad []string
	seen := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "refs" || rel == "depcheck" || rel == "sdk" || rel == "examples" ||
				(strings.HasPrefix(d.Name(), ".") && rel != ".") || d.Name() == "node_modules" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !slogLevels[sel.Sel.Name] || len(call.Args) == 0 {
				return true
			}
			if notLoggers[lastName(sel.X)] {
				return true
			}
			msg, _ := message(call.Args[0])
			key := rel + ": " + msg
			if _, ok := bareLogLines[key]; ok {
				seen[key] = true
				return true
			}
			bad = append(bad, fset.Position(call.Pos()).String()+": "+sel.Sel.Name+"("+strconv.Quote(msg)+", …)")
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("a log line without its context carries no trace or span (the OTEL bridge reads them from the context): use InfoContext(ctx, …), WarnContext, ErrorContext or DebugContext, threading the caller's context:\n  %s", strings.Join(bad, "\n  "))
	}
	for key := range bareLogLines {
		if !seen[key] {
			t.Errorf("bareLogLines lists %q, which no longer logs bare: drop it from the list", key)
		}
	}
}

// lastName is the last identifier of a receiver expression: logger for
// logger, Logger for n.d.Logger, logger for s.logger().
func lastName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.CallExpr:
		return lastName(x.Fun)
	case *ast.ParenExpr:
		return lastName(x.X)
	}
	return ""
}

// message is a call's first argument as a log message: a string literal,
// or a concatenation whose leftmost operand is one ("schedules: "+what).
func message(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			s, err := strconv.Unquote(x.Value)
			return s, err == nil
		}
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			s, ok := message(x.X)
			return s + "…", ok
		}
	}
	return "", false
}
