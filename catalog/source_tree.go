package catalog

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// A release's sources as the console shows them (the release tree and the
// release diff views): the files a build was made from (Build.Source), as
// a tree by directory, and the files two releases differ on, each with a
// unified diff. Projections of Source, nothing stored.

// SourceNode is one node of a release's source tree: a directory (Kind
// SourceDir, Children its entries, Size the sum of theirs) or a file (Kind
// by its extension: ts, md, yaml or other; Size its bytes). Path is the
// node's path from the sources' root; Name its last segment. Directories
// come before files, each by name.
type SourceNode struct {
	Name     string       `json:"name"`
	Path     string       `json:"path"`
	Kind     string       `json:"kind"`
	Size     int          `json:"size"`
	Children []SourceNode `json:"children,omitempty"`
}

// The kinds of a SourceNode.
const (
	SourceDir   = "dir"
	SourceTS    = "ts"
	SourceMD    = "md"
	SourceYAML  = "yaml"
	SourceOther = "other"
)

// SourceKind is a file's kind by its extension.
func SourceKind(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".ts", ".tsx", ".mts", ".cts":
		return SourceTS
	case ".md":
		return SourceMD
	case ".yaml", ".yml":
		return SourceYAML
	}
	return SourceOther
}

// SourceTree is files (path → content) as a tree: the root's entries.
func SourceTree(files map[string]string) []SourceNode {
	root := &SourceNode{Kind: SourceDir}
	for _, p := range sortedKeys(files) {
		segs := strings.Split(strings.Trim(p, "/"), "/")
		dir := root
		for i, seg := range segs[:len(segs)-1] {
			dir = childDir(dir, seg, strings.Join(segs[:i+1], "/"))
		}
		dir.Children = append(dir.Children, SourceNode{Name: segs[len(segs)-1], Path: strings.Join(segs, "/"), Kind: SourceKind(p), Size: len(files[p])})
	}
	finishDir(root)
	if root.Children == nil {
		return []SourceNode{}
	}
	return root.Children
}

func childDir(dir *SourceNode, name, p string) *SourceNode {
	for i := range dir.Children {
		if dir.Children[i].Kind == SourceDir && dir.Children[i].Name == name {
			return &dir.Children[i]
		}
	}
	dir.Children = append(dir.Children, SourceNode{Name: name, Path: p, Kind: SourceDir, Children: []SourceNode{}})
	return &dir.Children[len(dir.Children)-1]
}

// finishDir sorts a directory's entries and sums its size, at every depth.
func finishDir(dir *SourceNode) {
	dir.Size = 0
	for i := range dir.Children {
		if dir.Children[i].Kind == SourceDir {
			finishDir(&dir.Children[i])
		}
		dir.Size += dir.Children[i].Size
	}
	sort.SliceStable(dir.Children, func(i, j int) bool {
		a, b := dir.Children[i], dir.Children[j]
		if (a.Kind == SourceDir) != (b.Kind == SourceDir) {
			return a.Kind == SourceDir
		}
		return a.Name < b.Name
	})
}

// FileChange is one file two releases' sources differ on: Change added,
// removed or changed (ChangeAdded, …), Diff the unified diff from the old
// file to the new (an added file against nothing, a removed one to
// nothing), with three lines of context.
type FileChange struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Diff   string `json:"diff"`
}

// DiffSources is every file from and to (path → content) differ on, by
// path; an unchanged file is not listed.
func DiffSources(from, to map[string]string) []FileChange {
	paths := map[string]bool{}
	for p := range from {
		paths[p] = true
	}
	for p := range to {
		paths[p] = true
	}
	out := []FileChange{}
	for _, p := range sortedKeys(paths) {
		a, inA := from[p]
		b, inB := to[p]
		switch {
		case inA && !inB:
			out = append(out, FileChange{Path: p, Change: ChangeRemoved, Diff: UnifiedDiff("a/"+p, "/dev/null", a, "")})
		case !inA && inB:
			out = append(out, FileChange{Path: p, Change: ChangeAdded, Diff: UnifiedDiff("/dev/null", "b/"+p, "", b)})
		case a != b:
			out = append(out, FileChange{Path: p, Change: ChangeChanged, Diff: UnifiedDiff("a/"+p, "b/"+p, a, b)})
		}
	}
	return out
}

// diffContext is the lines of context a hunk keeps around a change.
const diffContext = 3

// maxDiffCells bounds the line-matching table of one file's diff (the
// lines that differ after the common head and tail, old times new): past
// it the differing middle is shown as removed and added whole.
const maxDiffCells = 4 << 20

// UnifiedDiff is the unified diff of a to b under the names given: the
// header and the hunks, "" when they are equal.
func UnifiedDiff(nameA, nameB, a, b string) string {
	if a == b {
		return ""
	}
	ops := lineOps(splitLines(a), splitLines(b))
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", nameA, nameB)
	for start := 0; start < len(ops); {
		// the next change
		for start < len(ops) && ops[start].kind == ' ' {
			start++
		}
		if start == len(ops) {
			break
		}
		lo := max(start-diffContext, 0)
		// extend while the next change is within twice the context
		last, end := start, start
		for end < len(ops) {
			if ops[end].kind != ' ' {
				last = end
			} else if end-last > 2*diffContext {
				break
			}
			end++
		}
		hi := min(last+1+diffContext, len(ops))
		writeHunk(&out, ops[lo:hi])
		start = hi
	}
	return out.String()
}

// lineOp is one line of an edit script: ' ' kept, '-' removed, '+' added,
// with its line numbers (1-based) in a and b.
type lineOp struct {
	kind   byte
	text   string
	ai, bi int
}

func writeHunk(w *strings.Builder, ops []lineOp) {
	aStart, bStart, aLen, bLen := 0, 0, 0, 0
	for _, op := range ops {
		if op.kind != '+' {
			if aLen == 0 {
				aStart = op.ai
			}
			aLen++
		}
		if op.kind != '-' {
			if bLen == 0 {
				bStart = op.bi
			}
			bLen++
		}
	}
	if aLen == 0 {
		aStart = ops[0].ai - 1
	}
	if bLen == 0 {
		bStart = ops[0].bi - 1
	}
	fmt.Fprintf(w, "@@ -%s +%s @@\n", hunkRange(aStart, aLen), hunkRange(bStart, bLen))
	for _, op := range ops {
		w.WriteByte(op.kind)
		w.WriteString(op.text)
		w.WriteByte('\n')
	}
}

func hunkRange(start, n int) string {
	if n == 1 {
		return fmt.Sprint(start)
	}
	return fmt.Sprintf("%d,%d", start, n)
}

// splitLines is s's lines, a final newline ending the last rather than
// starting another.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// lineOps is the edit script from a to b: the common head and tail kept,
// the middle matched by longest common subsequence (or, past
// maxDiffCells, removed and added whole).
func lineOps(a, b []string) []lineOp {
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	var ops []lineOp
	ai, bi := 1, 1
	keep := func(text string) {
		ops = append(ops, lineOp{' ', text, ai, bi})
		ai++
		bi++
	}
	del := func(text string) { ops = append(ops, lineOp{'-', text, ai, bi}); ai++ }
	add := func(text string) { ops = append(ops, lineOp{'+', text, ai, bi}); bi++ }
	for _, l := range a[:head] {
		keep(l)
	}
	ma, mb := a[head:len(a)-tail], b[head:len(b)-tail]
	if len(ma)*len(mb) > maxDiffCells {
		for _, l := range ma {
			del(l)
		}
		for _, l := range mb {
			add(l)
		}
	} else {
		// lcs[i][j]: the longest common subsequence of ma[i:] and mb[j:]
		w := len(mb) + 1
		lcs := make([]int32, (len(ma)+1)*w)
		for i := len(ma) - 1; i >= 0; i-- {
			for j := len(mb) - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
				} else {
					lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(ma) || j < len(mb) {
			switch {
			case i < len(ma) && j < len(mb) && ma[i] == mb[j]:
				keep(ma[i])
				i++
				j++
			case i < len(ma) && (j == len(mb) || lcs[(i+1)*w+j] >= lcs[i*w+j+1]):
				del(ma[i])
				i++
			default:
				add(mb[j])
				j++
			}
		}
	}
	for _, l := range a[len(a)-tail:] {
		keep(l)
	}
	return ops
}
