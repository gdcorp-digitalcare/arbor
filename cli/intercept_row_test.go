package cli

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A fault's schedule reads in the flag itself (docs/2026-10-21-design-eval.md §5.3,
// §10): <cutpoint>=fault,after:<n>[,every:<n>], beside the JSON form, so a
// chaos row is one word: kernel:commit=fault,after:3.
func TestAnInterceptRowTakesAFaultsScheduleInline(t *testing.T) {
	for in, want := range map[string]string{
		"kernel:commit=fault,after:3":        `{"cutpoint":"kernel:commit","mode":"fault","after":3}`,
		"kernel:lease=fault,every:2":         `{"cutpoint":"kernel:lease","mode":"fault","every":2}`,
		"tool:lookup=fault,after:2,every:3":  `{"cutpoint":"tool:lookup","mode":"fault","after":2,"every":3}`,
		`kernel:commit=fault:{"after":3}`:    `{"cutpoint":"kernel:commit","mode":"fault","after":3}`,
		"kernel:ephemeral=fault":             `{"cutpoint":"kernel:ephemeral","mode":"fault"}`,
		"http:api.example.com=fault,every:1": `{"cutpoint":"http:api.example.com","mode":"fault","every":1}`,
	} {
		row, err := interceptRow(in)
		require.NoError(t, err, in)
		got, err := json.Marshal(row)
		require.NoError(t, err)
		assert.JSONEq(t, want, string(got), in)
	}
	for _, bad := range []string{"kernel:commit=fault,after", "kernel:commit=fault,after:x", "kernel:commit=fault,after:-1", "kernel:commit=fault,colour:3", "tool:x=stub,after:2", "kernel:commit=fault,after:3:{}"} {
		_, err := interceptRow(bad)
		assert.Error(t, err, bad)
	}
}
