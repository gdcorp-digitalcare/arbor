package textindex_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"errors"

	"github.com/loaapp/arbor/textindex"
)

// Reference files and search (model.md §6 "Reference files and search").

var ruleBook = map[string]string{
	"docs/rules/combat.md": `# Combat

Fights are told in rounds.

## Initiative

At the start of a fight every side rolls a die; the highest goes first,
and initiative order holds until the fight ends.

## Attacks

An attack is a roll against the target's guard.

### Harm

Harm lowers vigour; at zero a character is out of the fight.
`,
	"docs/rules/travel.md": "# Travel\n\nA journey is told in legs. Each leg costs a day of supplies.\n\n```\n# not a heading\n```\n",
	"docs/lore.txt":        "The old kingdom fell when the river froze. Nobody remembers who rang the bell.",
}

func TestDocSectionsFollowHeadings(t *testing.T) {
	ix := textindex.New(ruleBook)
	var got []string
	for _, s := range ix.Sections() {
		got = append(got, s.Path+"#"+s.Heading)
	}
	assert.Equal(t, []string{
		"docs/lore.txt#",
		"docs/rules/combat.md#Combat",
		"docs/rules/combat.md#Combat > Initiative",
		"docs/rules/combat.md#Combat > Attacks",
		"docs/rules/combat.md#Combat > Attacks > Harm",
		"docs/rules/travel.md#Travel",
	}, got, "a heading inside a code fence is text")
	attacks := ix.Sections()[3]
	assert.Equal(t, 2, attacks.Level)
	assert.NotContains(t, attacks.Body, "Harm lowers", "the body is the section's own text")
	assert.Contains(t, attacks.Full, "## Attacks", "full carries the heading line")
	assert.Contains(t, attacks.Full, "Harm lowers", "and the subsections")
	assert.NotContains(t, ix.Sections()[2].Full, "## Attacks", "a sibling ends the section")
}

func TestDocSearchRanksTheMatchingSection(t *testing.T) {
	ix := textindex.New(ruleBook)
	hits := ix.Search("who goes first? initiative", nil, 0)
	require.NotEmpty(t, hits)
	assert.Equal(t, "docs/rules/combat.md", hits[0].Path)
	assert.Equal(t, "Combat > Initiative", hits[0].Heading)
	assert.Contains(t, hits[0].Snippet, "highest goes first")
	for _, h := range hits[1:] {
		assert.Less(t, h.Score, hits[0].Score)
		assert.NotEqual(t, "docs/lore.txt", h.Path, "an unrelated section does not match at all")
	}
	// plurals fold: "journeys" finds the journey
	hits = ix.Search("journeys and supplies", nil, 3)
	require.NotEmpty(t, hits)
	assert.Equal(t, "Travel", hits[0].Heading)

	assert.Empty(t, ix.Search("the of and", nil, 5), "stop words alone match nothing")
	assert.Empty(t, ix.Search("dragon", nil, 5))
}

func TestDocSearchLimitsAndFilters(t *testing.T) {
	ix := textindex.New(ruleBook)
	assert.Len(t, ix.Search("fight", nil, 1), 1)
	only := func(p string) bool { return p == "docs/lore.txt" }
	hits := ix.Search("fight river", only, 5)
	require.Len(t, hits, 1)
	assert.Equal(t, "docs/lore.txt", hits[0].Path)

	lib := &textindex.Library{Index: ix, Paths: []string{"docs/rules/**"}}
	for _, h := range lib.Search("river fight journey", 20) {
		assert.True(t, strings.HasPrefix(h.Path, "docs/rules/"), h.Path)
	}
	_, err := lib.Read("docs/lore.txt", "")
	assert.True(t, errors.Is(err, textindex.ErrNotFound), "a file outside the paths is not there")

	// snippets are bounded
	big := map[string]string{"docs/big.md": "# Big\n\n" + strings.Repeat("filler words here ", 200) + "the needle is here " + strings.Repeat("more filler ", 200)}
	h := textindex.New(big).Search("needle", nil, 1)
	require.Len(t, h, 1)
	assert.LessOrEqual(t, len([]rune(h[0].Snippet)), textindex.MaxSnippetChars)
	assert.Contains(t, h[0].Snippet, "needle")
	assert.True(t, strings.HasPrefix(h[0].Snippet, "…"))
}

// Ties are broken by path, then heading: the same query over the same files
// answers the same way every time.
func TestDocSearchIsDeterministic(t *testing.T) {
	files := map[string]string{
		"docs/b.md": "# Same\n\nwolf",
		"docs/a.md": "# Same\n\nwolf",
		"docs/c.md": "# Other\n\nwolf",
	}
	first := textindex.New(files).Search("wolf", nil, 10)
	require.Len(t, first, 3)
	assert.Equal(t, []string{"docs/a.md", "docs/b.md", "docs/c.md"}, []string{first[0].Path, first[1].Path, first[2].Path})
	for range 20 {
		assert.Equal(t, first, textindex.New(files).Search("wolf", nil, 10))
	}
}

func TestDocReadReturnsASectionBounded(t *testing.T) {
	ix := textindex.New(ruleBook)
	r, err := ix.Read("docs/rules/combat.md", "attacks")
	require.NoError(t, err)
	assert.Equal(t, "Combat > Attacks", r.Heading)
	assert.Contains(t, r.Text, "Harm lowers vigour")
	assert.False(t, r.Truncated)
	r, err = ix.Read("docs/rules/combat.md", "Combat > Initiative")
	require.NoError(t, err)
	assert.Contains(t, r.Text, "highest goes first")
	r, err = ix.Read("docs/lore.txt", "")
	require.NoError(t, err)
	assert.Equal(t, ruleBook["docs/lore.txt"], r.Text)

	_, err = ix.Read("docs/rules/combat.md", "Dragons")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Combat > Initiative", "names the headings there are")
	_, err = ix.Read("docs/nope.md", "")
	assert.True(t, errors.Is(err, textindex.ErrNotFound))

	long := textindex.New(map[string]string{"docs/long.md": "# Long\n\n" + strings.Repeat("é", textindex.MaxExcerptBytes)})
	r, err = long.Read("docs/long.md", "Long")
	require.NoError(t, err)
	assert.True(t, r.Truncated)
	assert.Contains(t, r.Text, "[truncated:")
	assert.Less(t, len(r.Text), textindex.MaxExcerptBytes+200)
}

// A numbered heading is found by its text, with or without its number, in
// any case (walkthrough 2026-10-25 §1 item 5).
func TestDocReadMatchesANumberedHeadingByItsText(t *testing.T) {
	ix := textindex.New(map[string]string{"docs/brief.md": "# The brief\n\n## 5. The rules\n\nStage first.\n\n### 5.1 Publishing\n\nAsk first.\n\n## 6 Next\n\nLater.\n"})
	for _, h := range []string{"5. The rules", "The rules", "the RULES", "The brief > The rules", "The brief > 5. the rules"} {
		r, err := ix.Read("docs/brief.md", h)
		require.NoError(t, err, h)
		assert.Equal(t, "The brief > 5. The rules", r.Heading, h)
		assert.Contains(t, r.Text, "Stage first.", h)
	}
	r, err := ix.Read("docs/brief.md", "publishing")
	require.NoError(t, err)
	assert.Contains(t, r.Text, "Ask first.")
	r, err = ix.Read("docs/brief.md", "next")
	require.NoError(t, err)
	assert.Contains(t, r.Text, "Later.")
	_, err = ix.Read("docs/brief.md", "rules 5")
	require.Error(t, err)
}

func TestMatchPath(t *testing.T) {
	for pat, cases := range map[string]map[string]bool{
		"docs/rules/**":   {"docs/rules/combat.md": true, "docs/rules/x/y.md": true, "docs/lore.txt": false},
		"docs/**/*.txt":   {"docs/lore.txt": true, "docs/a/b/c.txt": true, "docs/a.md": false},
		"docs/rules":      {"docs/rules/combat.md": true, "docs/rulesx.md": false},
		"docs/rules/*.md": {"docs/rules/combat.md": true, "docs/rules/x/y.md": false},
	} {
		for p, want := range cases {
			assert.Equal(t, want, textindex.MatchPath(pat, p), "%s ~ %s", pat, p)
		}
	}
}
