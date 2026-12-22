package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// promptManifest is manifestV2JSON whose "one" reads a store prompt at a
// tag, declaring two more: dm_intro from the store (latest) and from the
// bundle's own file.
func promptManifest(extra string) string {
	m := strings.Replace(manifestV2JSON, `"instructions": "var:FRONT_PROMPT"`, `"instructions": "prompt:store:tone@stable"`, 1)
	return strings.Replace(m, `"app": "care",`, `"app": "care",
  "prompts": [{"id": "dm_intro", "source": "store"}, {"id": "dm_intro", "source": "file"}`+extra+`],
  "prompt_files": {"dm_intro": "Shipped DM."},`, 1)
}

func (e *env) putPrompt(t *testing.T, id, text string) catalog.Prompt {
	t.Helper()
	p, _, err := e.cat.PutPrompt(context.Background(), catalog.Prompt{App: "care", ID: id, Text: text, By: "operator:alice", CreatedAt: e.clock.Now()})
	require.NoError(t, err)
	return p
}

func pinnedPrompts(t *testing.T, s domain.Session) map[string]domain.PinnedPrompt {
	t.Helper()
	var p domain.SessionParams
	require.NoError(t, json.Unmarshal(s.Params, &p))
	return p.Prompts
}

// Every declared prompt is resolved once, by its own source, and pinned with
// its text under the declaration's "<source>:<id>", with the pointer that
// chose it and the store version it resolved to: the same id from the store
// and from the bundle's file are two prompts, neither a fallback for the
// other.
func TestCreateSession_PinsPromptsBySource(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptManifest(""))
	e.putCare(t, careSettings())
	e.putPrompt(t, "dm_intro", "DM v1")
	e.putPrompt(t, "dm_intro", "DM v2")
	e.putPrompt(t, "tone", "Be warm.")
	e.putPrompt(t, "tone", "Be terse.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "tone", Tag: "stable", Version: 1}))

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.PinnedPrompt{
		"store:dm_intro": {Version: 2, From: "store:dm_intro", Text: "DM v2"},
		"file:dm_intro":  {From: "file:prompts/dm_intro.md", Text: "Shipped DM."},
		"store:tone":     {Version: 1, From: "store:tone@stable", Text: "Be warm."},
	}, pinnedPrompts(t, res.Session))

	// The pin is the session's: a later edit reaches new sessions only.
	e.putPrompt(t, "dm_intro", "DM v3")
	got, err := e.coord.GetSession(context.Background(), res.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, "DM v2", pinnedPrompts(t, got)["store:dm_intro"].Text)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	assert.Equal(t, "DM v3", pinnedPrompts(t, res.Session)["store:dm_intro"].Text)
}

// A bare ref ("v1", "canary") is no pointer: only "<source>:<id>@<ref>"
// is, and a put of a bare one is a shape error naming the prompt's key.
func TestPutAppSettings_BareRefIsNoOverride(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptManifest(`, {"id": "greet", "source": "store", "ref": "stable"}`))
	s := careSettings()
	s.Prompts = map[string]domain.PromptValue{"dm_intro": domain.PromptPointer("v1"), "greet": domain.PromptPointer("canary")}
	_, err := e.putSettings.Do(as(service), envDoc(s))
	codes := detailCodesOf(t, err)
	assert.Equal(t, "format", codes["prompt.dm_intro"])
	assert.Equal(t, "format", codes["prompt.greet"])
}

// A prompt given inline (prompt.<id>: {"text": ...}) is pinned as given,
// from "text", and is what the declaration's readers read; the store and
// the bundle's file are not asked.
func TestCreateSession_InlinePromptPinsTheText(t *testing.T) {
	e := newEnv(t)
	m := strings.Replace(manifestV2JSON, `"instructions": "var:FRONT_PROMPT"`, `"instructions": "prompt:file:style"`, 1)
	m = strings.Replace(m, `"app": "care",`, `"app": "care", "prompt_files": {"style": "Shipped style."},`, 1)
	e.publishManifest(t, m)
	s := careSettings()
	s.Prompts = map[string]domain.PromptValue{"style": domain.InlinePrompt("Be brief, inline.")}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.PinnedPrompt{"file:style": {From: domain.PromptFromText, Text: "Be brief, inline."}}, pinnedPrompts(t, res.Session))
	text, err := domain.ResolveInstructions("prompt:file:style", domain.ParamsOf(res.Session))
	require.NoError(t, err)
	assert.Equal(t, "Be brief, inline.", text)
}

// A prompt its source does not have fails the creation, as a missing var
// does: nothing is created, and nothing falls back to another source.
func TestCreateSession_MissingPromptFailsFast(t *testing.T) {
	cases := map[string]struct {
		instructions string
		code         string
	}{
		"store prompt":       {"prompt:store:nope", domain.CodePromptNotFound},
		"store tag":          {"prompt:store:dm_intro@stable", catalog.CodePromptTagNotFound},
		"file not shipped":   {"prompt:file:nope", domain.CodePromptNotFound},
		"store, file exists": {"prompt:store:shipped", domain.CodePromptNotFound},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			m := strings.Replace(manifestV2JSON, `"instructions": "var:FRONT_PROMPT"`, `"instructions": "`+c.instructions+`"`, 1)
			m = strings.Replace(m, `"app": "care",`, `"app": "care", "prompt_files": {"shipped": "Shipped."},`, 1)
			e.publishManifest(t, m)
			e.putCare(t, careSettings())
			e.putPrompt(t, "dm_intro", "DM v1")

			_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
			assert.True(t, domain.HasCode(err, c.code), "%v", err)
			found, ferr := e.coord.FindSessions(context.Background(), domain.SessionFilter{App: "care"})
			require.NoError(t, ferr)
			assert.Empty(t, found, "nothing was created")
		})
	}
}

// The bundle ships the default; settings override it by naming a source and
// version (model.md §6 "Prompts"): no override pins the shipped text, an
// override pins what its source resolves under the declaration's key,
// records the pointer, and is what the instructions read. One that does
// not resolve fails the creation.
func TestCreateSession_NamedOverrideOfShippedDefault(t *testing.T) {
	e := newEnv(t)
	m := strings.Replace(manifestV2JSON, `"instructions": "var:FRONT_PROMPT"`, `"instructions": "prompt:file:style"`, 1)
	m = strings.Replace(m, `"app": "care",`, `"app": "care", "prompt_files": {"style": "Shipped style."},`, 1)
	e.publishManifest(t, m)
	e.putCare(t, careSettings())

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.PinnedPrompt{"file:style": {From: "file:prompts/style.md", Text: "Shipped style."}}, pinnedPrompts(t, res.Session),
		"no override: the shipped default")

	s := careSettings()
	s.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@stable")}
	e.putCare(t, s)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	assert.True(t, domain.HasCode(err, domain.CodePromptNotFound), "an override the store lacks fails, never falls back: %v", err)

	e.putPrompt(t, "style", "Store style v1.")
	e.putPrompt(t, "style", "Store style v2.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "style", Tag: "stable", Version: 1}))
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	pins := pinnedPrompts(t, res.Session)
	assert.Equal(t, map[string]domain.PinnedPrompt{"file:style": {Version: 1, From: "store:style@stable", Text: "Store style v1."}}, pins,
		"the declaration's pin, recording the pointer that chose it and the version it resolved to")
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))
	text, err := domain.ResolveInstructions("prompt:file:style", params)
	require.NoError(t, err)
	assert.Equal(t, "Store style v1.", text, "the declaration reads the override's pin")
}
