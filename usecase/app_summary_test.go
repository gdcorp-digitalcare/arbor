package usecase_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/usecase"
)

// A3: an app's short summary is the bundle's declared one when it has
// one, else the About's first sentence with its Markdown stripped (no
// heading, no emphasis, a link's text, code's words), at most 160
// characters.
func TestAnAppsSummary(t *testing.T) {
	about := func(text string) usecase.Sheet {
		return usecase.Sheet{Sections: []usecase.SheetSection{{Key: usecase.SheetAbout, Text: text}}}
	}
	assert.Equal(t, "Books travel for the team.", usecase.AppSummaryOf("Books travel for the team.", about("# Ignored\n\nThe About.")))
	assert.Equal(t, "Care is a desk for orders.", usecase.AppSummaryOf("", about("# Care\n\n> **Care** is a [desk](https://x.example) for `orders`.\nIt does more.")))
	assert.Equal(t, "A desk that answers every question about orders and refunds without a break", usecase.AppSummaryOf("", about("- A desk that answers every question about orders\n  and refunds without a break")))
	long := usecase.AppSummaryOf("", about(strings.Repeat("word ", 100)))
	assert.LessOrEqual(t, len([]rune(long)), 160)
	assert.True(t, strings.HasSuffix(long, "…"))
	assert.Empty(t, usecase.AppSummaryOf("", usecase.Sheet{}))
}
