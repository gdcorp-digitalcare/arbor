package catalog_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func TestValidatePrompt(t *testing.T) {
	require.NoError(t, catalog.ValidatePrompt(catalog.Prompt{App: "care", ID: "dm_intro", Text: "You are the DM."}))
	err := catalog.ValidatePrompt(catalog.Prompt{App: "", ID: "Bad", Text: "  "})
	codes := detailCodes(t, err)
	assert.Equal(t, "required", codes["app"])
	assert.Equal(t, "format", codes["id"])
	assert.Equal(t, "required", codes["text"])
	err = catalog.ValidatePrompt(catalog.Prompt{App: "care", ID: "big", Text: strings.Repeat("x", domain.MaxPromptBytes+1)})
	assert.Equal(t, "range.size", detailCodes(t, err)["text"])

	require.NoError(t, catalog.ValidatePromptTag(catalog.PromptTag{App: "care", ID: "dm_intro", Tag: "stable", Version: 1}))
	err = catalog.ValidatePromptTag(catalog.PromptTag{App: "care", ID: "dm_intro", Tag: "v2", Version: 0})
	codes = detailCodes(t, err)
	assert.Equal(t, "format", codes["tag"])
	assert.Equal(t, "range", codes["version"])
}
