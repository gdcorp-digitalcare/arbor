package shipped_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/docs"
)

// The console handoff (docs/console-handoff.md's header): from 2026-11-14 an
// entry is a file of its own under docs/console-handoff/, and the old file's
// entries stay as they were, never added to.
const (
	handoffPath     = "docs/console-handoff.md"
	handoffDir      = "docs/console-handoff"
	handoffHeadings = "testdata/console-handoff-headings.txt"
	handoffWhere    = "a new entry goes in a file of its own: add a file under docs/console-handoff/, named <UTC date>-<slug>.md (date -u +%F, then three to six lowercase hyphenated words), starting with # <date>: <title>; docs/console-handoff.md is no longer added to"
)

// handoffEntryName is an entry's file name: a date, then a slug of three to
// six lowercase words.
var handoffEntryName = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-[a-z0-9]+(-[a-z0-9]+){2,5}\.md$`)

// The old file's ## headings are the ones recorded when entries moved to
// files of their own, in the same order and no more.
func TestTheConsoleHandoffFileIsNoLongerAddedTo(t *testing.T) {
	raw, err := fs.ReadFile(docs.FS(), handoffPath)
	require.NoError(t, err)
	want, err := os.ReadFile(handoffHeadings)
	require.NoError(t, err)
	if problem := handoffHeadingsDiffer(string(raw), string(want)); problem != "" {
		t.Fatalf("%s: %s\n%s", handoffPath, problem, handoffWhere)
	}
}

// Every file in docs/console-handoff/ but its README is an entry, named by
// its date with its heading on the same date, and ships in arbor docs.
func TestTheConsoleHandoffEntriesAreNamedByTheirDate(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(repoRoot, filepath.FromSlash(handoffDir)))
	require.NoError(t, err)
	for _, e := range entries {
		if e.Name() == "README.md" {
			continue
		}
		var text string
		if !e.IsDir() {
			raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(handoffDir), e.Name()))
			require.NoError(t, err)
			text = string(raw)
		}
		if problem := handoffEntryProblem(e.Name(), e.IsDir(), text); problem != "" {
			t.Errorf("%s/%s: %s\n%s", handoffDir, e.Name(), problem, handoffWhere)
			continue
		}
		_, err := fs.Stat(docs.FS(), handoffDir+"/"+e.Name())
		require.NoError(t, err, "%s/%s is not shipped in arbor docs (docs/embed.go)", handoffDir, e.Name())
	}
}

// handoffHeadingsDiffer is why text's ## headings are not want's lines, or "".
func handoffHeadingsDiffer(text, want string) string {
	var got []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			got = append(got, line)
		}
	}
	wanted := strings.Split(strings.TrimRight(want, "\n"), "\n")
	if len(got) != len(wanted) {
		return "it has " + itoa(len(got)) + " ## headings, and " + itoa(len(wanted)) + " were recorded (" + handoffHeadings + ")"
	}
	for i := range got {
		if got[i] != wanted[i] {
			return "heading " + itoa(i+1) + " is " + got[i] + ", recorded as " + wanted[i]
		}
	}
	return ""
}

// handoffEntryProblem is what is wrong with an entry's file, or "".
func handoffEntryProblem(name string, dir bool, text string) string {
	if dir {
		return "a directory; an entry is one file"
	}
	m := handoffEntryName.FindStringSubmatch(name)
	if m == nil {
		return "not named <YYYY-MM-DD>-<three to six lowercase hyphenated words>.md"
	}
	if _, err := time.Parse(time.DateOnly, m[1]); err != nil {
		return "named by " + m[1] + ", not a real date"
	}
	first, _, _ := strings.Cut(text, "\n")
	if !strings.HasPrefix(first, "# "+m[1]+": ") {
		return "does not begin with a # " + m[1] + ": <title> heading, the name's date"
	}
	return ""
}

func itoa(n int) string { return strconv.Itoa(n) }
