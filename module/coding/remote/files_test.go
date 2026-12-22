package remote_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
)

func TestReadTranslatesTheTextFormToTheEnginesResult(t *testing.T) {
	d := script(t, "read_ok")
	r, err := do(t, d, "read", map[string]any{"path": "src/app.go", "offset": 1, "limit": 50})
	require.NoError(t, err)
	d.done()
	assert.JSONEq(t, `{"path":"src/app.go","offset":1,"limit":50}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "1: package app\n2: \n3: func Run() {}\n", res["text"])
	assert.Equal(t, "3", num(res["lines"]))
	assert.Equal(t, "1", num(res["from"]))
	assert.Equal(t, "3", num(res["to"]))
	assert.NotContains(t, res, "next")
	// what the actor keeps of what it showed: the version, under the path
	assert.Equal(t, map[string]string{"src/app.go": "9f2c41d07a3b"}, r.State.Shown)
	f := body(t, r.Fact)
	assert.Equal(t, engine.FactRead, r.Fact.Kind)
	assert.Equal(t, "9f2c41d07a3b", f["hash"])
	assert.Equal(t, "src/app.go", f["path"])
}

func TestAReadThatWasCutSaysWhereToContinue(t *testing.T) {
	d := script(t, "read_cut")
	r, err := do(t, d, "read", map[string]any{"path": "big.txt"})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, "3", num(res["next"]))
	assert.Equal(t, "5400", num(res["lines"]))
	contains(t, res["text"], "[showing lines 1-2 of 5400; continue with offset=3]")
}

func TestAnEmptyFileReadsAsTheEngineSaysIt(t *testing.T) {
	r, err := do(t, script(t, "read_empty"), "read", map[string]any{"path": "empty.txt"})
	require.NoError(t, err)
	assert.Equal(t, "(the file is empty)\n", result(t, r)["text"])
}

func TestAReadOfADirectoryIsAnsweredWithItsEntries(t *testing.T) {
	d := script(t, "read_directory", "list_dir")
	r, err := do(t, d, "read", map[string]any{"path": "src"})
	require.NoError(t, err)
	d.done()
	assert.JSONEq(t, `{"path":"src","depth":1}`, d.argsOf(1))
	res := result(t, r)
	assert.Equal(t, "src", res["path"])
	assert.Equal(t, "src/ (a directory; list shows its tree)\napp.go (40 bytes)\nlib/\n", res["text"])
	assert.Nil(t, r.Fact)
}

func TestAReadRefusalKeepsTheHostsCodeReasonAndNextStep(t *testing.T) {
	_, err := do(t, script(t, "read_past_end"), "read", map[string]any{"path": "a", "offset": 9})
	e := requireCode(t, err, "req.invalid.params", false)
	assert.Equal(t, "offset 9 is past the end of the file. Now: the file has 3 lines. Next: call read with an offset from 1 to 3.", e.Reason)
	assert.Equal(t, "the file has 3 lines", detail(e, "now"))
	assert.Equal(t, "call read with an offset from 1 to 3", detail(e, "next"))
}

func TestWriteTranslatesTheShownHashToTheHostsVersion(t *testing.T) {
	d := script(t, "write_overwrote", "status_dirty")
	r, err := do(t, d, "write", map[string]any{"path": "src/app.go", "content": "x\n", "shown": "sha256:9f2c41d07a3bffffffffffffffffffffffffffffffffffffffffffffffffffff"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"src/app.go","content":"x\n","version":"9f2c41d07a3b"}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "40", num(res["bytes"]))
	assert.Equal(t, "3", num(res["lines"]))
	contains(t, res["text"], "wrote src/app.go (40 bytes, 3 lines)")
	assert.Equal(t, map[string]string{"src/app.go": "bbbbbbbbbbbb"}, r.State.Shown)
	// where the tree stands is read after the call: the head and the dirt
	require.NotNil(t, r.State.Dirty)
	assert.True(t, *r.State.Dirty)
	assert.Equal(t, "0123456789abcdef0123456789abcdef01234567", r.State.Head)
	assert.JSONEq(t, `{"limit":1}`, d.argsOf(1))
	f := body(t, r.Fact)
	assert.Equal(t, engine.FactWrite, r.Fact.Kind)
	assert.Equal(t, "9f2c41d07a3b", f["before"])
	assert.Equal(t, "bbbbbbbbbbbb", f["after"])
	assert.Equal(t, false, f["created"])
	// no diff is had of an overwrite: the fact says so, it does not make counts up
	assert.Equal(t, true, f["diff_unavailable"])
	assert.Equal(t, "remote", f["diff_why"], "the host cannot say: not a change resumed after a crash")
	assert.NotContains(t, f, "added")
}

func TestWriteOfANewFileSendsNoVersionAndCountsItsLinesAsAdded(t *testing.T) {
	d := script(t, "write_created")
	r, err := do(t, d, "write", map[string]any{"path": "src/new.go", "content": "a\nb\n"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"src/new.go","content":"a\nb\n"}`, d.argsOf(0))
	f := body(t, r.Fact)
	assert.Equal(t, true, f["created"])
	assert.Equal(t, "", f["before"])
	assert.Equal(t, "2", num(f["added"]))
	assert.Equal(t, "0", num(f["removed"]))
	assert.NotContains(t, f, "diff_unavailable")
}

func TestARepeatedWriteIsSaidToBeOne(t *testing.T) {
	r, err := do(t, script(t, "write_repeated"), "write", map[string]any{"path": "src/new.go", "content": "a\nb\n"})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "already written: a repeated call")
	assert.Equal(t, true, body(t, r.Fact)["repeated"])
}

func TestWriteRefusalsKeepTheirCodes(t *testing.T) {
	for name, code := range map[string]string{"write_version_required": "conflict.stale_read", "write_version_conflict": "conflict.stale_read"} {
		_, err := do(t, script(t, name), "write", map[string]any{"path": "src/app.go", "content": "x"})
		e := requireCode(t, err, code, false)
		assert.NotEmpty(t, detail(e, "now"), name)
		assert.NotEmpty(t, detail(e, "next"), name)
		assert.Contains(t, detailValue(e, "host_code"), "conflict.version", "the host's own code stays in the details")
		contains(t, e.Reason, " Now: ", " Next: ")
	}
}

func TestEditTranslatesTheOldAndNewStringsAndTheShownHash(t *testing.T) {
	d := script(t, "edit_ok")
	r, err := do(t, d, "edit", map[string]any{"path": "src/app.go", "old_string": "Run()", "new_string": "Run() int", "replace_all": true, "shown": "9f2c41d07a3b"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"src/app.go","edits":[{"old":"Run()","new":"Run() int","replace_all":true}],"version":"9f2c41d07a3b"}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "1", num(res["replaced"]))
	assert.NotContains(t, res, "edits")
	contains(t, res["text"], "edited src/app.go", "3: func Run() int {")
	assert.Equal(t, map[string]string{"src/app.go": "cccccccccccc"}, r.State.Shown)
	f := body(t, r.Fact)
	assert.Equal(t, engine.FactEdit, r.Fact.Kind)
	assert.Equal(t, "9f2c41d07a3b", f["before"])
	assert.Equal(t, "cccccccccccc", f["after"])
	assert.Equal(t, true, f["diff_unavailable"])
	assert.Equal(t, "remote", f["diff_why"])
}

func TestAMultiEditAnswersEachEditsOutcome(t *testing.T) {
	d := script(t, "edit_multi_partial")
	r, err := do(t, d, "edit", map[string]any{"path": "src/app.go", "edits": []map[string]any{
		{"old_string": "a", "new_string": "b"}, {"old_string": "c", "new_string": "d", "replace_all": true}}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"src/app.go","edits":[{"old":"a","new":"b","replace_all":false},{"old":"c","new":"d","replace_all":true}]}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "1", num(res["applied"]))
	outcomes := res["edits"].([]any)
	require.Len(t, outcomes, 2)
	assert.Equal(t, "applied", outcomes[0].(map[string]any)["status"])
	assert.Equal(t, "no_match", outcomes[1].(map[string]any)["status"])
	contains(t, res["text"], "edit 2: no_match: old does not occur in src/app.go")
	assert.Equal(t, []any{"applied", "no_match"}, body(t, r.Fact)["edits"])
}

func TestEditRefusesBothFormsAtOnceAndKeepsTheHostsRefusals(t *testing.T) {
	d := script(t)
	_, err := do(t, d, "edit", map[string]any{"path": "a", "old_string": "x", "new_string": "y", "edits": []map[string]any{{"old_string": "a", "new_string": "b"}}})
	requireCode(t, err, "req.invalid", false)
	assert.Empty(t, d.Calls)
	_, err = do(t, script(t, "edit_no_match"), "edit", map[string]any{"path": "a", "old_string": "x", "new_string": "y"})
	requireCode(t, err, "not_found.edit_match", false)
}

func TestPatchSaysAMoveOnceAndEachFileAsAFact(t *testing.T) {
	d := script(t, "patch_ok")
	r, err := do(t, d, "patch", map[string]any{"patch": "*** Begin Patch\n*** End Patch"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"patch":"*** Begin Patch\n*** End Patch"}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "4", num(res["files"]))
	assert.Equal(t, "Success. Updated the following files:\nA docs/a.md\nM src/app.go\nR old.txt -> new.txt\nD gone.txt\n", res["text"])
	require.Len(t, r.Facts, 4)
	byPath := map[string]map[string]any{}
	for _, f := range r.Facts {
		assert.Equal(t, engine.FactEdit, f.Kind)
		b := object(t, f.Body)
		byPath[b["path"].(string)] = b
		assert.Equal(t, "patch", b["via"])
	}
	assert.Equal(t, "old.txt", byPath["new.txt"]["from"])
	assert.Equal(t, "333333333333", byPath["new.txt"]["before"])
	assert.Equal(t, "333333333333", byPath["new.txt"]["after"])
	assert.NotContains(t, byPath["gone.txt"], "after")
	assert.Equal(t, map[string]string{"docs/a.md": "111111111111", "src/app.go": "222222222222", "new.txt": "333333333333"}, r.State.Shown)
}

func TestPatchFactsCountTheLinesThePatchAddsAndRemoves(t *testing.T) {
	patch := "*** Begin Patch\n*** Add File: docs/a.md\n+one\n+two\n*** Update File: src/app.go\n@@ func Run\n context\n-old\n+new\n+newer\n" +
		"*** Update File: old.txt\n*** Move to: new.txt\n@@\n-a\n+b\n*** Delete File: gone.txt\n*** End Patch"
	r, err := do(t, script(t, "patch_ok"), "patch", map[string]any{"patch": patch})
	require.NoError(t, err)
	by := map[string]map[string]any{}
	for _, fc := range r.Facts {
		b := object(t, fc.Body)
		by[b["path"].(string)] = b
	}
	assert.Equal(t, "2", num(by["docs/a.md"]["added"]))
	assert.Equal(t, "0", num(by["docs/a.md"]["removed"]))
	assert.Equal(t, "2", num(by["src/app.go"]["added"]))
	assert.Equal(t, "1", num(by["src/app.go"]["removed"]))
	assert.Equal(t, "1", num(by["new.txt"]["added"]))
	assert.Equal(t, "1", num(by["new.txt"]["removed"]))
	// a deleted file's lines are not in the patch: unavailable, and said to be the host's
	assert.Equal(t, true, by["gone.txt"]["diff_unavailable"])
	assert.Equal(t, "remote", by["gone.txt"]["diff_why"])
	assert.NotContains(t, by["gone.txt"], "added")
}

func TestPatchRefusals(t *testing.T) {
	_, err := do(t, script(t, "patch_bad"), "patch", map[string]any{"patch": "x"})
	requireCode(t, err, "req.invalid.patch", false)
	d := script(t)
	_, err = do(t, d, "patch", map[string]any{"patch": "  "})
	requireCode(t, err, "req.invalid", false)
	assert.Empty(t, d.Calls)
}

func TestListRendersTheEnginesTree(t *testing.T) {
	d := script(t, "list_ok")
	r, err := do(t, d, "list", map[string]any{"depth": 3})
	require.NoError(t, err)
	assert.JSONEq(t, `{"depth":3}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "src/\n  app.go (40 bytes)\nREADME.md (1200 bytes)\n", res["text"])
	assert.Equal(t, false, res["truncated"])
}

func TestAListOfADirectoryIsIndentedUnderItsName(t *testing.T) {
	r, err := do(t, script(t, "list_dir"), "list", map[string]any{"path": "src"})
	require.NoError(t, err)
	assert.Equal(t, "src/\n  app.go (40 bytes)\n  lib/\n", result(t, r)["text"])
}

func TestACutListSaysSo(t *testing.T) {
	r, err := do(t, script(t, "list_cut"), "list", nil)
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, true, res["truncated"])
	contains(t, res["text"], "[showing 1 of 900 entries;")
}

func TestOutlineGroupsDefinitionsByFile(t *testing.T) {
	d := script(t, "outline_ok")
	r, err := do(t, d, "outline", map[string]any{"path": "src"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"src"}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "src/app.go\n  3: func Run() int {\n  9: func (a *App) Stop() {\nsrc/util.go\n  (no definitions found)\n", res["text"])
	assert.Equal(t, "2", num(res["total"]))
	assert.Equal(t, "3", num(res["files"]))
	assert.Equal(t, false, res["truncated"])
}

func TestGlobListsPathsAndSaysWhenNoneMatch(t *testing.T) {
	d := script(t, "glob_ok")
	r, err := do(t, d, "glob", map[string]any{"pattern": "*.go", "path": "src", "limit": 10})
	require.NoError(t, err)
	assert.JSONEq(t, `{"pattern":"*.go","path":"src","limit":10}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "src/b.go\nsrc/a.go\n", res["text"])
	assert.Equal(t, []any{"src/b.go", "src/a.go"}, res["paths"])
	assert.Equal(t, "2", num(res["total"]))

	r, err = do(t, script(t, "glob_none"), "glob", map[string]any{"pattern": "*.zig", "path": "src"})
	require.NoError(t, err)
	assert.Equal(t, "no files match *.zig under src\n", result(t, r)["text"])
	assert.Equal(t, []any{}, result(t, r)["paths"])

	r, err = do(t, script(t, "glob_cut"), "glob", map[string]any{"pattern": "*.go"})
	require.NoError(t, err)
	assert.Equal(t, true, result(t, r)["truncated"])
	contains(t, result(t, r)["text"], "[showing 2 of 350 files, newest first; 348 more")
}

func TestGrepInFilesModeReadsPagesFromTheStartUntilTheAskedItemsAreInHand(t *testing.T) {
	d := script(t, "grep_files_1", "grep_files_2")
	r, err := do(t, d, "grep", map[string]any{"pattern": "Run", "include": "*.go", "limit": 3})
	require.NoError(t, err)
	d.done()
	assert.JSONEq(t, `{"pattern":"Run","mode":"files","limit":100,"include":"*.go"}`, d.argsOf(0))
	assert.JSONEq(t, `{"pattern":"Run","mode":"files","limit":100,"include":"*.go","cursor":"q1"}`, d.argsOf(1))
	res := result(t, r)
	assert.Equal(t, "a.go (100)\nb.go (40)\nc.go (10)\n", res["text"])
	assert.Equal(t, "3", num(res["total"]))
	assert.Equal(t, false, res["truncated"])
}

func TestGrepOffsetSkipsItemsAndNextIsAnItemOffset(t *testing.T) {
	d := script(t, "grep_files_1")
	r, err := do(t, d, "grep", map[string]any{"pattern": "Run", "limit": 1, "offset": 1})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, true, res["truncated"])
	assert.Equal(t, "2", num(res["next"]))
	assert.Equal(t, "b.go (40)\n[showing items 2-2 of 3; continue with offset=2, or narrow with path, include or a more specific pattern]\n", res["text"])
}

func TestGrepCountAndContentAndTooMany(t *testing.T) {
	r, err := do(t, script(t, "grep_count"), "grep", map[string]any{"pattern": "x", "mode": "count"})
	require.NoError(t, err)
	assert.Equal(t, "a.go: 3\ntotal: 3 matches in 1 files\n", result(t, r)["text"])

	d := script(t, "grep_content")
	r, err = do(t, d, "grep", map[string]any{"pattern": "func", "mode": "content"})
	require.NoError(t, err)
	assert.Equal(t, "src/app.go:3: func Run() int {\nsrc/app.go:9: func (a *App) Stop() {\n", result(t, r)["text"])
	assert.Equal(t, "2", num(result(t, r)["total"]))

	r, err = do(t, script(t, "grep_too_many"), "grep", map[string]any{"pattern": "x", "mode": "content"})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, "2", num(res["total"]))
	contains(t, res["text"], "a.go (3000)", "[5000 lines match in 2 files")

	_, err = do(t, script(t, "grep_bad_pattern"), "grep", map[string]any{"pattern": "("})
	requireCode(t, err, "req.invalid.params", false)
}

var _ = strings.Contains
var _ remote.Daemon = (*fake)(nil)
var _ = json.Marshal

// The text form's separator is a line of its own: a header value that ends in
// the same three characters does not split the text there.
func TestTheTextFormSplitsOnlyOnTheSeparatorLine(t *testing.T) {
	d := (&fake{t: t}).then(step{tool: "read", res: remote.Result{Text: "path: docs/---\nversion: 9f2c41d07a3b\nlines: 1-2\ntotal_lines: 2\ncut: false\n---\n1: a\n2: ---\n"}})
	r, err := do(t, d, "read", map[string]any{"path": "docs/---"})
	require.NoError(t, err)
	assert.Equal(t, "docs/---", result(t, r)["path"])
	assert.Equal(t, "1: a\n2: ---\n", result(t, r)["text"])

	d = (&fake{t: t}).then(step{tool: "read", res: remote.Result{Text: "---\n1: x\n"}})
	_, err = do(t, d, "read", map[string]any{"path": "a"})
	require.NoError(t, err) // a header with no facts is a header all the same
}
