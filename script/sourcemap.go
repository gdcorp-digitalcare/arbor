package script

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// sourceMap is a consumer for a JSON source map, version 3 (the build's
// external map, script/build): enough to turn a position in bundle.js back
// into the source file, line and column it came from. stdlib only.
type sourceMap struct {
	sources []string
	// lines[i] is generated line i+1's segments that name a source, sorted
	// by generated column.
	lines [][]segment
}

// segment is one decoded mapping: a generated column (0-based) and the
// source position it came from (source index, 0-based line and column).
type segment struct {
	genCol, src, line, col int
}

// parseSourceMap decodes the mappings of a v3 source map.
func parseSourceMap(raw []byte) (*sourceMap, error) {
	var m struct {
		Version  int      `json:"version"`
		Sources  []string `json:"sources"`
		Mappings string   `json:"mappings"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("source map: %w", err)
	}
	if m.Version != 3 {
		return nil, fmt.Errorf("source map: version %d, want 3", m.Version)
	}
	sm := &sourceMap{sources: m.Sources}
	// Every field but the generated column is a delta from the previous
	// segment anywhere in the map; the generated column resets per line.
	var src, line, col int
	for _, l := range strings.Split(m.Mappings, ";") {
		var segs []segment
		genCol := 0
		for _, s := range strings.Split(l, ",") {
			if s == "" {
				continue
			}
			f, err := decodeVLQ(s)
			if err != nil {
				return nil, err
			}
			genCol += f[0]
			if len(f) < 4 {
				continue // a generated position with no source
			}
			src, line, col = src+f[1], line+f[2], col+f[3]
			if src < 0 || src >= len(m.Sources) || line < 0 || col < 0 {
				return nil, fmt.Errorf("source map: segment %q out of range", s)
			}
			segs = append(segs, segment{genCol: genCol, src: src, line: line, col: col})
		}
		sort.SliceStable(segs, func(i, j int) bool { return segs[i].genCol < segs[j].genCol })
		sm.lines = append(sm.lines, segs)
	}
	return sm, nil
}

const base64Chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// decodeVLQ decodes one segment's base64 VLQ fields.
func decodeVLQ(s string) ([]int, error) {
	var out []int
	value, shift := 0, 0
	for i := 0; i < len(s); i++ {
		d := strings.IndexByte(base64Chars, s[i])
		if d < 0 {
			return nil, fmt.Errorf("source map: bad base64 %q in %q", s[i], s)
		}
		value += (d & 31) << shift
		if d&32 != 0 {
			shift += 5
			if shift > 30 {
				return nil, fmt.Errorf("source map: VLQ overflow in %q", s)
			}
			continue
		}
		n := value >> 1
		if value&1 != 0 {
			n = -n
		}
		out = append(out, n)
		value, shift = 0, 0
	}
	if shift != 0 {
		return nil, errors.New("source map: truncated VLQ in " + strconv.Quote(s))
	}
	if len(out) != 1 && len(out) != 4 && len(out) != 5 {
		return nil, fmt.Errorf("source map: segment %q has %d fields", s, len(out))
	}
	return out, nil
}

// lookup maps a generated position (line 1-based, column 0-based) to its
// source: the file and a 1-based line and column. ok is false when the
// line has no segment at or before the column.
func (m *sourceMap) lookup(line, col int) (file string, srcLine, srcCol int, ok bool) {
	if m == nil || line < 1 || line > len(m.lines) {
		return "", 0, 0, false
	}
	segs := m.lines[line-1]
	i := sort.Search(len(segs), func(i int) bool { return segs[i].genCol > col }) - 1
	if i < 0 {
		return "", 0, 0, false
	}
	s := segs[i]
	return m.sources[s.src], s.line + 1, s.col + 1, true
}

// bundleFrame is a position in the compiled bundle as Sobek prints it in a
// stack: bundle.js:<line>:<column>(<pc>), the column 1-based, optionally
// inside the parentheses of an "at fn (...)" frame.
var bundleFrame = regexp.MustCompile(`(\()?bundle\.js:(\d+):(\d+)(\(\d+\))?(\))?`)

// rewrite maps every bundle.js position in text to its source, keeping the
// original in parentheses: "at beforeTurn (app.ts:5:11) (bundle.js:40:13(4))".
// A position the map does not cover is left as it was.
func (m *sourceMap) rewrite(text string) string {
	if m == nil {
		return text
	}
	return bundleFrame.ReplaceAllStringFunc(text, func(match string) string {
		g := bundleFrame.FindStringSubmatch(match)
		line, _ := strconv.Atoi(g[2])
		col, _ := strconv.Atoi(g[3])
		file, sl, sc, ok := m.lookup(line, col-1)
		if !ok {
			return match
		}
		orig := "bundle.js:" + g[2] + ":" + g[3] + g[4]
		mapped := fmt.Sprintf("%s:%d:%d", file, sl, sc)
		if g[1] != "" && g[5] != "" {
			return "(" + mapped + ") (" + orig + ")"
		}
		return g[1] + mapped + " (" + orig + ")" + g[5]
	})
}

// scriptError is a value thrown or rejected in the sandbox, as text: the
// value's string form and, for an Error, its stack. The App rewrites the
// stack through the bundle's source map before the error leaves a turn.
type scriptError struct {
	msg, stack string
	mapped     bool
	// tool is the failure a thrown ToolError states (toolFailureOf); a tool
	// handler's call returns it in the error's place.
	tool *domain.Error
}

func (e *scriptError) Error() string {
	if e.stack == "" {
		return e.msg
	}
	return e.msg + "\n" + e.stack
}

// mapStack rewrites the positions of the script error in err's chain, once,
// through the app's source map; err is returned either way, its chain
// intact. It must run where the script error is made, before anything wraps
// it: fmt.Errorf fixes its text when it wraps.
func (a *App) mapStack(err error) error {
	if err == nil || a == nil || a.sourceMap == nil {
		return err
	}
	var se *scriptError
	if errors.As(err, &se) && !se.mapped {
		se.msg, se.stack, se.mapped = a.sourceMap.rewrite(se.msg), a.sourceMap.rewrite(se.stack), true
	}
	return err
}
