package redis_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoTransactionalPipelineInTheStore fails when this package's non-test
// source opens a MULTI/EXEC transaction: TxPipeline, TxPipelined, Watch or
// Multi on a client, or the word MULTI in a string (a raw command).
//
// Why: when a server answers MULTI with an error (LOADING after a restart
// or a failover), go-redis 9.22.0 (txPipelineReadQueued) returns at once
// without reading the replies still coming, and does not count a Redis
// error as a bad connection, so the connection goes back to the pool with
// replies unread; the next command on it reads another command's reply
// (`can't parse array/set/push reply: ":1"`), and the commands that did run
// ran outside any transaction.
//
// What to use: one Lua call (redis.NewScript, Run: EVALSHA with EVAL as the
// fallback), the key in KEYS, as HashSet does. Change this test and that
// reason together, never one alone.
func TestNoTransactionalPipelineInTheStore(t *testing.T) {
	banned := map[string]bool{"TxPipeline": true, "TxPipelined": true, "Watch": true, "Multi": true}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	scanned := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		scanned++
		ast.Inspect(f, func(n ast.Node) bool {
			var what string
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if banned[n.Sel.Name] {
					what = "." + n.Sel.Name
				}
			case *ast.BasicLit:
				if n.Kind == token.STRING {
					if v, err := strconv.Unquote(n.Value); err == nil {
						for _, w := range strings.FieldsFunc(strings.ToUpper(v), func(r rune) bool { return r < 'A' || r > 'Z' }) {
							if w == "MULTI" {
								what = "the string MULTI"
							}
						}
					}
				}
			}
			if what != "" {
				t.Errorf("%s: %s opens a transactional pipeline. The client leaves a refused transaction's replies unread on a pooled connection (go-redis 9.22.0, txPipelineReadQueued), so the next command on it reads another command's reply. Use one Lua call (redis.NewScript(...).Run, the key in KEYS) as HashSet does",
					fset.Position(n.Pos()), what)
			}
			return true
		})
	}
	if scanned == 0 {
		t.Fatal("the guard scanned no source file")
	}
}
