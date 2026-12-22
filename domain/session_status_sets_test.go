package domain_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Every SessionStatus constant of session.go is in exactly one of the live
// and the ended sets (a store reads each status class by a positive IN list
// of one of them): a new status that neither places fails here. The constants
// are read from the const block itself, so the test has no list to forget;
// SessionStatusAll is a filter's value, not a status.
func TestEverySessionStatusIsLiveOrEnded(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "session.go", nil, 0)
	require.NoError(t, err)
	var consts []string
	values := map[string]string{}
	for _, d := range file.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, sp := range g.Specs {
			v := sp.(*ast.ValueSpec)
			id, ok := v.Type.(*ast.Ident)
			if !ok || id.Name != "SessionStatus" {
				continue
			}
			for i, n := range v.Names {
				if n.Name == "SessionStatusAll" || i >= len(v.Values) {
					continue
				}
				lit, ok := v.Values[i].(*ast.BasicLit)
				require.True(t, ok, n.Name)
				consts = append(consts, n.Name)
				values[n.Name] = lit.Value[1 : len(lit.Value)-1]
			}
		}
	}
	require.NotEmpty(t, consts)
	placed := map[string]int{}
	for _, s := range domain.LiveSessionStatuses() {
		placed[string(s)]++
	}
	for _, s := range domain.EndedSessionStatuses() {
		placed[string(s)]++
	}
	for _, c := range consts {
		assert.Equal(t, 1, placed[values[c]], "%s (%q) is in exactly one of LiveSessionStatuses and EndedSessionStatuses", c, values[c])
	}
	assert.Len(t, placed, len(consts), "the two lists name only statuses session.go declares")
}
