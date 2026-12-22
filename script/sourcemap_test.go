package script

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeVLQ(t *testing.T) {
	for in, want := range map[string][]int{
		"AAAA":  {0, 0, 0, 0},
		"AACA":  {0, 0, 1, 0},
		"D":     {-1},
		"gBADC": {16, 0, -1, 1},
		"2HAAA": {123, 0, 0, 0},
	} {
		got, err := decodeVLQ(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, bad := range []string{"g", "A!AA", "AA"} {
		_, err := decodeVLQ(bad)
		assert.Error(t, err, bad)
	}
}

// Two generated lines: line 1 maps column 0 to a.ts 1:1 and column 4 to
// a.ts 3:3; line 2 maps column 2 to b.ts 10:1 (the source index and line
// are deltas carried across lines).
const tinyMap = `{"version":3,"sources":["a.ts","b.ts"],"names":[],"mappings":"AAAA,IAEE;ECOF"}`

func TestSourceMapLookup(t *testing.T) {
	sm, err := parseSourceMap([]byte(tinyMap))
	require.NoError(t, err)
	cases := []struct {
		line, col int
		file      string
		sl, sc    int
		ok        bool
	}{
		{1, 0, "a.ts", 1, 1, true},
		{1, 3, "a.ts", 1, 1, true}, // the segment at or before the column
		{1, 4, "a.ts", 3, 3, true},
		{1, 99, "a.ts", 3, 3, true},
		{2, 1, "", 0, 0, false}, // before the line's first segment
		{2, 2, "b.ts", 10, 1, true},
		{3, 0, "", 0, 0, false}, // past the map
	}
	for _, c := range cases {
		file, sl, sc, ok := sm.lookup(c.line, c.col)
		assert.Equal(t, c.ok, ok, "%d:%d", c.line, c.col)
		assert.Equal(t, c.file, file, "%d:%d", c.line, c.col)
		assert.Equal(t, c.sl, sl, "%d:%d", c.line, c.col)
		assert.Equal(t, c.sc, sc, "%d:%d", c.line, c.col)
	}

	_, err = parseSourceMap([]byte(`{"version":2,"sources":[],"mappings":""}`))
	assert.Error(t, err)
	_, err = parseSourceMap([]byte(`{"version":3,"sources":["a.ts"],"mappings":"ACAA"}`))
	assert.Error(t, err, "a source index past the sources")
}

// A stack's bundle.js positions read as the source's, the original kept in
// parentheses; one the map does not cover is left alone. Sobek's columns
// are 1-based.
func TestSourceMapRewrite(t *testing.T) {
	sm, err := parseSourceMap([]byte(tinyMap))
	require.NoError(t, err)
	in := "Error: boom\n\tat beforeTurn (bundle.js:1:5(12))\n\tat bundle.js:2:3(4)\n\tat other (bundle.js:9:1(0))\n"
	want := "Error: boom\n\tat beforeTurn (a.ts:3:3) (bundle.js:1:5(12))\n\tat b.ts:10:1 (bundle.js:2:3(4))\n\tat other (bundle.js:9:1(0))\n"
	assert.Equal(t, want, sm.rewrite(in))
	var none *sourceMap
	assert.Equal(t, in, none.rewrite(in))
}
