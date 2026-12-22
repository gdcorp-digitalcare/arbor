package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestPromptIDsTagsAndRefs(t *testing.T) {
	for _, id := range []string{"a", "dm_intro", "dm-intro2", "x" + strings.Repeat("a", 63)} {
		assert.True(t, domain.ValidPromptID(id), id)
	}
	for _, id := range []string{"", "Dm", "1a", "_a", "care/x", "a b", "x" + strings.Repeat("a", 64)} {
		assert.False(t, domain.ValidPromptID(id), id)
	}
	for _, tag := range []string{"stable", "latest", "canary-2", "v", "va", "x" + strings.Repeat("a", 31)} {
		assert.True(t, domain.ValidPromptTag(tag), tag)
	}
	for _, tag := range []string{"", "Stable", "v1", "v12", "x" + strings.Repeat("a", 32)} {
		assert.False(t, domain.ValidPromptTag(tag), tag)
	}
	for _, ref := range []string{"", "latest", "stable", "v1", "v42"} {
		assert.True(t, domain.ValidPromptRef(ref), ref)
	}
	for _, ref := range []string{"v0", "V1", "x@y", "3"} {
		assert.False(t, domain.ValidPromptRef(ref), ref)
	}
	n, ok := domain.PromptRefVersion("v12")
	assert.True(t, ok)
	assert.Equal(t, 12, n)
	_, ok = domain.PromptRefVersion("stable")
	assert.False(t, ok)

	d, ok := domain.ParsePromptReference("store:dm_intro@stable")
	require.True(t, ok)
	assert.Equal(t, domain.PromptDecl{ID: "dm_intro", Source: "store", Ref: "stable"}, d)
	assert.Equal(t, "store:dm_intro", d.Key())
	d, ok = domain.ParsePromptReference("file:dm_intro@v3")
	require.True(t, ok)
	assert.Equal(t, domain.PromptDecl{ID: "dm_intro", Source: "file"}, d, "a file has one text: its ref is dropped")
	for _, bad := range []string{"dm_intro", "care/x", "web:dm_intro", "service:dm_intro", "store:Bad", "store:a@x@y", "store:"} {
		_, ok = domain.ParsePromptReference(bad)
		assert.False(t, ok, bad)
	}
}

// The configuration gives a declared prompt a pointer or a text
// (prompt.<id>); only the shape is checked (a tag's existence is the
// store's, at session creation).
func TestSettingsPromptValuesShape(t *testing.T) {
	base := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}}
	ok := base
	ok.Prompts = map[string]domain.PromptValue{"dm_intro": domain.PromptPointer("store:dm_intro@stable"), "closing": domain.PromptPointer("file:prompts/closing.md"),
		"style": domain.InlinePrompt("Be brief.")}
	require.NoError(t, domain.ValidateSettingsShape(ok))

	bad := base
	bad.Prompts = map[string]domain.PromptValue{"Bad": domain.PromptPointer("store:x@stable"), "dm_intro": domain.InlinePrompt(" "), "closing": domain.PromptPointer("x@y"),
		"bare": domain.PromptPointer("stable"), "svc": domain.PromptPointer("service:svc@v3"), "file": domain.PromptPointer("file:file")}
	codes := detailCodes(t, domain.ValidateSettingsShape(bad))
	assert.Equal(t, "format", codes["prompt.Bad"])
	assert.Equal(t, "required", codes["prompt.dm_intro"], "an inline prompt has a text")
	assert.Equal(t, "format", codes["prompt.closing"])
	assert.Equal(t, "format", codes["prompt.bare"], "a bare ref is not a pointer")
	assert.Equal(t, "format", codes["prompt.svc"], "there is no service source")
	assert.Equal(t, "format", codes["prompt.file"], "a file pointer names the bundle's file, file:prompts/<id>.md")
}

// A prompt value is a pointer (a JSON string) or a text ({"text": ...}).
func TestPromptValueJSON(t *testing.T) {
	var vs map[string]domain.PromptValue
	require.NoError(t, json.Unmarshal([]byte(`{"a":"store:a@stable","b":{"text":"Be brief."}}`), &vs))
	assert.Equal(t, map[string]domain.PromptValue{"a": domain.PromptPointer("store:a@stable"), "b": domain.InlinePrompt("Be brief.")}, vs)
	raw, err := json.Marshal(vs)
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":"store:a@stable","b":{"text":"Be brief."}}`, string(raw))
	for _, bad := range []string{`""`, `3`, `{}`, `{"txt":"x"}`} {
		var v domain.PromptValue
		assert.Error(t, json.Unmarshal([]byte(bad), &v), bad)
	}
	assert.Equal(t, domain.PromptFromText, domain.InlinePrompt("x").From())
	assert.Equal(t, "store:a", domain.PromptPointer("store:a").From())
}

// A prompt instruction reads the session's pinned text by source and id;
// an unpinned prompt is not_found.prompt; a target that is no
// <source>:<id> passes through.
func TestResolveInstructionsPrompt(t *testing.T) {
	params := domain.SessionParams{Prompts: map[string]domain.PinnedPrompt{
		"store:dm_intro": {Version: 3, From: "store:dm_intro@stable", Text: "You are the DM."},
		"file:dm_intro":  {From: "file:prompts/dm_intro.md", Text: "Shipped DM."},
	}}
	got, err := domain.ResolveInstructions("prompt:store:dm_intro", params)
	require.NoError(t, err)
	assert.Equal(t, "You are the DM.", got)
	got, err = domain.ResolveInstructions("prompt:store:dm_intro@stable", params)
	require.NoError(t, err)
	assert.Equal(t, "You are the DM.", got, "one version per source and id is pinned; the ref chose it at creation")
	got, err = domain.ResolveInstructions("prompt:file:dm_intro", params)
	require.NoError(t, err)
	assert.Equal(t, "Shipped DM.", got, "the reference names its source")

	_, err = domain.ResolveInstructions("prompt:store:other", params)
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "%v", err)

	got, err = domain.ResolveInstructions("prompt:care/x", params)
	require.NoError(t, err)
	assert.Equal(t, "prompt:care/x", got)
}

// A pointer names the store (by version, tag or latest) or the bundle's
// own file; a bare ref is no pointer.
func TestParsePromptPointer(t *testing.T) {
	d, ok := domain.ParsePromptPointer("store:style@stable")
	require.True(t, ok)
	assert.Equal(t, domain.PromptDecl{ID: "style", Source: "store", Ref: "stable"}, d)
	d, ok = domain.ParsePromptPointer("file:prompts/style.md")
	require.True(t, ok)
	assert.Equal(t, domain.PromptDecl{ID: "style", Source: "file"}, d)
	for _, bad := range []string{"", "stable", "file:style", "file:prompts/Style.md", "file:prompts/style.txt", "service:style@v3", "disk:style", "store:Style", "store:style@Not"} {
		_, ok := domain.ParsePromptPointer(bad)
		assert.False(t, ok, bad)
	}
	assert.Equal(t, "file:prompts/style.md", domain.PromptPointerOf(domain.PromptDecl{ID: "style", Source: "file"}))
	assert.Equal(t, "store:style", domain.PromptPointerOf(domain.PromptDecl{ID: "style", Source: "store"}))
	assert.Equal(t, "store:style@v2", domain.PromptPointerOf(domain.PromptDecl{ID: "style", Source: "store", Ref: "v2"}))
}

// What a session pins for a declaration: the configuration's value by id
// (a pointer to resolve, or a text), else the declaration's own.
func TestChoosePrompt(t *testing.T) {
	file := domain.PromptDecl{ID: "style", Source: "file"}
	store := domain.PromptDecl{ID: "style", Source: "store"}
	assert.Equal(t, domain.PromptChoice{Target: file, From: "file:prompts/style.md"}, domain.ChoosePrompt(file, nil))
	assert.Equal(t, domain.PromptChoice{Target: domain.PromptDecl{ID: "style", Source: "store", Ref: "stable"}, From: "store:style@stable", Configured: true},
		domain.ChoosePrompt(file, map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@stable")}))
	assert.Equal(t, domain.PromptChoice{Target: store, Text: "Be brief.", Inline: true, From: domain.PromptFromText, Configured: true},
		domain.ChoosePrompt(store, map[string]domain.PromptValue{"style": domain.InlinePrompt("Be brief.")}))
	assert.Equal(t, domain.PromptChoice{Target: file, From: "file:prompts/style.md"},
		domain.ChoosePrompt(file, map[string]domain.PromptValue{"style": domain.PromptPointer("stable")}), "a bare ref leaves the declaration alone")
	assert.Equal(t, domain.PromptChoice{Target: store, From: "store:style"},
		domain.ChoosePrompt(store, map[string]domain.PromptValue{"other": domain.PromptPointer("store:other@stable")}), "a value for another id")
}

// A declaration reads the pin under its key; loadPrompt without a source
// reads by declared id, and two different pins of one id are ambiguous.
func TestPinnedPromptLookup(t *testing.T) {
	p := domain.SessionParams{Prompts: map[string]domain.PinnedPrompt{
		"file:style": {Version: 3, From: "store:style@stable", Text: "Store."},
		"file:rules": {From: "file:prompts/rules.md", Text: "Rules."},
	}}
	text, err := p.PromptText("file:style")
	require.NoError(t, err)
	assert.Equal(t, "Store.", text)
	text, err = p.PromptText("file:rules")
	require.NoError(t, err)
	assert.Equal(t, "Rules.", text)
	_, err = p.PromptText("file:nope")
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound))

	pin, found, ambiguous := p.PromptByID("style")
	assert.True(t, found && !ambiguous)
	assert.Equal(t, "Store.", pin.Text)

	p.Prompts["store:style"] = domain.PinnedPrompt{Version: 3, From: "store:style@stable", Text: "Store."}
	pin, found, ambiguous = p.PromptByID("style")
	assert.True(t, found && !ambiguous, "two declarations of one id, one value: one pin")
	assert.Equal(t, "Store.", pin.Text)

	p.Prompts["store:rules"] = domain.PinnedPrompt{Version: 1, From: "store:rules", Text: "Stored rules."}
	_, found, ambiguous = p.PromptByID("rules")
	assert.False(t, found)
	assert.True(t, ambiguous, "two sources, two texts: say which")
}
