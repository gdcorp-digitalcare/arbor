package memory

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nightlyRunsConsistency is the switch of the consistency checker's invariant
// in the nightly (the conductor's word, 2026-12-17, after a dispatched stress
// run with it on read zero findings): TestStressSequential, which the
// nightly's memory leg selects, runs with it.
const nightlyRunsConsistency = true

// The nightly's memory leg runs `go test -run <pattern> ./store/memory/`
// (scripts/scheduled-inputs.sh, the memory case). The tests that pattern
// selects run the consistency checker's invariant exactly as
// nightlyRunsConsistency says: with it off, none may build a stress budget
// with Consistency on (a rename must not put one back); with it on,
// TestStressSequential is the one that does, so the switch cannot fall off
// unseen either.
func TestTheNightlysStressSelectionRunsTheConsistencyInvariantAsSwitched(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "scheduled-inputs.sh"))
	require.NoError(t, err)
	m := regexp.MustCompile(`(?m)^\s*memory\)[^\n]*\brun=(\S+)`).FindSubmatch(script)
	require.NotNil(t, m, "the memory leg's -run pattern is in scripts/scheduled-inputs.sh")
	pattern := regexp.MustCompile(strings.Trim(string(m[1]), `'"`))

	files, err := filepath.Glob("*_test.go")
	require.NoError(t, err)
	var selected, withInvariant []string
	for _, file := range files {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		require.NoError(t, err)
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || !pattern.MatchString(fn.Name.Name) {
				continue
			}
			selected = append(selected, fn.Name.Name)
			if setsConsistency(fn) {
				withInvariant = append(withInvariant, fn.Name.Name)
			}
		}
	}
	assert.NotEmpty(t, selected, "the pattern %q selects the stress tests", pattern)
	if nightlyRunsConsistency {
		assert.Equal(t, []string{"TestStressSequential"}, withInvariant, "with the switch on, the nightly's sequential run (and it alone) carries the invariant")
		return
	}
	assert.Empty(t, withInvariant, "tests the nightly selects (-run %s) must not run with Consistency on", pattern)

	// the one that does run it is not selected
	var runs []string
	for _, file := range files {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		require.NoError(t, err)
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") && setsConsistency(fn) {
				runs = append(runs, fn.Name.Name)
			}
		}
	}
	assert.NotEmpty(t, runs, "the invariant still has a test that runs it")
	for _, n := range runs {
		assert.False(t, pattern.MatchString(n), "%s runs the invariant and the nightly's pattern selects it", n)
	}
}

// setsConsistency says fn's body gives a Consistency field anything but false
// (the switch's own name, nightlyRunsConsistency, counts as what the switch
// says).
func setsConsistency(fn *ast.FuncDecl) bool {
	found := false
	ast.Inspect(fn, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Consistency" {
			v, ok := kv.Value.(*ast.Ident)
			switch {
			case ok && v.Name == "nightlyRunsConsistency":
				found = found || nightlyRunsConsistency
			case !ok || v.Name != "false":
				found = true
			}
		}
		return true
	})
	return found
}
