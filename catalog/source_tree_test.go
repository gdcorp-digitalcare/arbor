package catalog_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/catalog"
)

func TestSourceTreeNestsByDirectory(t *testing.T) {
	got := catalog.SourceTree(map[string]string{
		"app.ts":             "export default 1;\n",
		"arbor.yaml":         "name: care\n",
		"prompts/welcome.md": "hi",
		"src/a/b.ts":         "b",
		"src/c.tsx":          "cc",
		"data.json":          "{}",
	})
	assert.Equal(t, []catalog.SourceNode{
		{Name: "prompts", Path: "prompts", Kind: catalog.SourceDir, Size: 2, Children: []catalog.SourceNode{
			{Name: "welcome.md", Path: "prompts/welcome.md", Kind: catalog.SourceMD, Size: 2},
		}},
		{Name: "src", Path: "src", Kind: catalog.SourceDir, Size: 3, Children: []catalog.SourceNode{
			{Name: "a", Path: "src/a", Kind: catalog.SourceDir, Size: 1, Children: []catalog.SourceNode{
				{Name: "b.ts", Path: "src/a/b.ts", Kind: catalog.SourceTS, Size: 1},
			}},
			{Name: "c.tsx", Path: "src/c.tsx", Kind: catalog.SourceTS, Size: 2},
		}},
		{Name: "app.ts", Path: "app.ts", Kind: catalog.SourceTS, Size: 18},
		{Name: "arbor.yaml", Path: "arbor.yaml", Kind: catalog.SourceYAML, Size: 11},
		{Name: "data.json", Path: "data.json", Kind: catalog.SourceOther, Size: 2},
	}, got)
	assert.Equal(t, []catalog.SourceNode{}, catalog.SourceTree(nil))
}

func TestDiffSourcesListsEachFileWithAUnifiedDiff(t *testing.T) {
	from := map[string]string{"a.ts": "one\ntwo\nthree\n", "gone.md": "bye\n", "same.ts": "x\n"}
	to := map[string]string{"a.ts": "one\n2\nthree\n", "new.ts": "hi\nthere\n", "same.ts": "x\n"}
	got := catalog.DiffSources(from, to)
	assert.Equal(t, []catalog.FileChange{
		{Path: "a.ts", Change: catalog.ChangeChanged, Diff: "--- a/a.ts\n+++ b/a.ts\n@@ -1,3 +1,3 @@\n one\n-two\n+2\n three\n"},
		{Path: "gone.md", Change: catalog.ChangeRemoved, Diff: "--- a/gone.md\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n"},
		{Path: "new.ts", Change: catalog.ChangeAdded, Diff: "--- /dev/null\n+++ b/new.ts\n@@ -0,0 +1,2 @@\n+hi\n+there\n"},
	}, got)
}

// Changes far apart are two hunks, each with three lines of context;
// changes near each other share one.
func TestUnifiedDiffHunks(t *testing.T) {
	var a []string
	for i := 1; i <= 20; i++ {
		a = append(a, "l"+string(rune('a'+i)))
	}
	b := append([]string(nil), a...)
	b[1] = "X"  // line 2
	b[16] = "Y" // line 17
	got := catalog.UnifiedDiff("a", "b", strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	assert.Equal(t, "--- a\n+++ b\n"+
		"@@ -1,5 +1,5 @@\n "+a[0]+"\n-"+a[1]+"\n+X\n "+a[2]+"\n "+a[3]+"\n "+a[4]+"\n"+
		"@@ -14,7 +14,7 @@\n "+a[13]+"\n "+a[14]+"\n "+a[15]+"\n-"+a[16]+"\n+Y\n "+a[17]+"\n "+a[18]+"\n "+a[19]+"\n", got)

	c := append([]string(nil), a...)
	c[1], c[6] = "X", "Z" // lines 2 and 7: within twice the context
	got = catalog.UnifiedDiff("a", "b", strings.Join(a, "\n")+"\n", strings.Join(c, "\n")+"\n")
	assert.Equal(t, 1, strings.Count(got, "@@ -"), got)
	assert.Contains(t, got, "@@ -1,10 +1,10 @@")
	assert.Equal(t, "", catalog.UnifiedDiff("a", "b", "same", "same"))
}
