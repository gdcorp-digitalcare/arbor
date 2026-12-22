package usecase

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// An app's short summary (the app's view/overview head.summary, views/apps
// apps[].summary): the bundle's declared one-line summary
// (domain.Manifest.Summary, bundle({ summary })) when it has one, else
// the About's first sentence with its Markdown stripped, at most
// AppSummaryMax characters.

// AppSummaryMax is the characters an app's summary keeps.
const AppSummaryMax = 160

var (
	mdImage    = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	mdLink     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	mdListMark = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)
	mdSentence = regexp.MustCompile(`[.!?](?:\s|$)`)
)

// AppSummaryOf is an app's summary: declared, else the first sentence of
// the sheet's About.
func AppSummaryOf(declared string, s Sheet) string {
	if d := strings.TrimSpace(declared); d != "" {
		return clipRunes(d, AppSummaryMax)
	}
	for _, sec := range s.Sections {
		if sec.Key == SheetAbout {
			return clipRunes(firstSentenceOf(plainParagraph(sec.Text)), AppSummaryMax)
		}
	}
	return ""
}

// plainParagraph is a Markdown text's first paragraph that is no heading,
// as plain text: its lines joined, quote and list marks, emphasis and code
// marks dropped, a link or an image its text.
func plainParagraph(md string) string {
	var words []string
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" && len(words) > 0:
			return strings.Join(words, " ")
		case line == "", strings.HasPrefix(line, "#"), strings.HasPrefix(line, "```"), strings.HasPrefix(line, "<"):
			continue
		}
		line = strings.TrimSpace(strings.TrimLeft(line, "> "))
		line = mdListMark.ReplaceAllString(line, "")
		line = mdImage.ReplaceAllString(line, "$1")
		line = mdLink.ReplaceAllString(line, "$1")
		line = strings.NewReplacer("**", "", "__", "", "`", "", "*", "").Replace(line)
		if line = strings.TrimSpace(line); line != "" {
			words = append(words, line)
		}
	}
	return strings.Join(words, " ")
}

// firstSentenceOf is s to its first sentence's end.
func firstSentenceOf(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if loc := mdSentence.FindStringIndex(s); loc != nil {
		return s[:loc[0]+1]
	}
	return s
}

// clipRunes is s cut to n characters, the cut marked.
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimRight(string([]rune(s)[:n-1]), " ") + "…"
}
