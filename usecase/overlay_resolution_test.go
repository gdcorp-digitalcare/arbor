package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// One resolution path (docs/2026-10-23-design-overlay.md §3.7): a session's pins are
// resolved from one document, the revision's configuration with the
// replay's overlay over it, so a key works the same whichever door it came
// in by.

// A pointer in an overlay resolves at creation as the configuration's
// does: prompt.style pointing at the store by a tag pins that tag's
// version, with the pointer as written; one that does not resolve fails
// the creation (not_found), and nothing is written.
func TestCreateSession_APointerInAnOverlayResolvesLikeTheConfigurations(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptedManifest)
	e.putPrompt(t, "style", "Be warm, from the store.")
	terse := e.putPrompt(t, "style", "Be terse.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "style", Tag: "terse", Version: terse.Version}))

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Kind: domain.SessionReplay,
		Overlay: overlayOf(t, `{"prompt.style": "store:style@terse"}`)})
	require.NoError(t, err)
	assert.Equal(t, domain.PinnedPrompt{Text: "Be terse.", From: "store:style@terse", Version: terse.Version}, pinnedPrompts(t, res.Session)["file:style"])
	assert.Equal(t, overlayOf(t, `{"prompt.style": "store:style@terse"}`), domain.ParamsOf(res.Session).Overlay, "recorded as given")

	before, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Kind: domain.SessionReplay,
		Overlay: overlayOf(t, `{"prompt.style": "store:style@nowhere"}`)})
	require.True(t, domain.HasCode(err, "not_found"), "%v", err)
	after, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Len(t, after, len(before), "nothing written")
}

// A pointer resolved before the open (CreateSessionCmd.Resolutions: an
// evals run's, resolved when it started) is pinned as given and the store
// is not read for it, so a tag moved since changes nothing; a pointer the
// resolutions do not hold resolves now.
func TestCreateSession_APointerResolvedBeforeIsPinnedAsResolved(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptedManifest)
	v1 := e.putPrompt(t, "style", "Stable v1.")
	v2 := e.putPrompt(t, "style", "Stable v2.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "style", Tag: "stable", Version: v2.Version}))
	resolved := domain.PromptResolutions{"store:style@stable": {Text: "Stable v1.", From: "store:style@stable", Version: v1.Version}}

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Kind: domain.SessionReplay,
		Overlay: overlayOf(t, `{"prompt.style": "store:style@stable"}`), Resolutions: resolved})
	require.NoError(t, err)
	assert.Equal(t, domain.PinnedPrompt{Text: "Stable v1.", From: "store:style@stable", Version: v1.Version}, pinnedPrompts(t, res.Session)["file:style"])

	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Kind: domain.SessionReplay,
		Overlay: overlayOf(t, `{"prompt.style": "store:style"}`), Resolutions: resolved})
	require.NoError(t, err)
	assert.Equal(t, domain.PinnedPrompt{Text: "Stable v2.", From: "store:style", Version: v2.Version}, pinnedPrompts(t, res.Session)["file:style"], "another pointer resolves now")
}

// An actor's keys other than its model take effect through an overlay as
// through the configuration (O1 refused them, not_built): its caps, its
// lifetime and its guardrails are pinned for it, and a tool it may not
// load (actor.<n>.tools.<tool>: false) is pinned for the loop to leave out.
func TestCreateSession_AnActorsKeysInAnOverlayTakeEffect(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptedManifest)
	o := overlayOf(t, `{
	  "actor.one.caps": [{"counter": "steps", "scope": "actor", "thresholds": [{"at": 9, "action": "stop"}]}],
	  "actor.one.lifetime.max": "2h", "actor.one.guardrails": {"per_turn_cap": {"lookup": 2}},
	  "actor.one.tools.lookup": false}`)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Kind: domain.SessionReplay, Overlay: o})
	require.NoError(t, err)
	p := domain.ParamsOf(res.Session)
	require.Len(t, p.AgentCaps["one"], 1)
	assert.Equal(t, int64(9), p.AgentCaps["one"][0].Thresholds[0].At)
	assert.Equal(t, domain.Duration(2*time.Hour), p.Lifetimes["one"].Max)
	assert.Equal(t, map[string]int{"lookup": 2}, p.Guardrails["one"].PerTurnCap)
	assert.Equal(t, map[string]map[string]bool{"one": {"lookup": false}}, p.ActorTools)

	plain, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Kind: domain.SessionReplay})
	require.NoError(t, err)
	q := domain.ParamsOf(plain.Session)
	assert.Empty(t, q.AgentCaps)
	assert.Empty(t, q.ActorTools)
	assert.Empty(t, q.Guardrails)
}

// The configuration's tool.<name> keys are pinned as an overlay's are
// (SessionParams.ToolDefs, written from the one document): a revision
// whose configuration tunes lookup's text gives every new session that
// text, and an overlay's key goes over it key by key.
func TestCreateSession_TheConfigurationsToolKeysArePinned(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptedManifest)
	s := careSettings()
	s.Tools = map[string]domain.ToolTuning{"lookup": {Name: "find_order", Description: "Finds an order.", Params: map[string]domain.ParamTuning{"order": {Description: "its id"}}}}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, s.Tools, domain.ParamsOf(res.Session).ToolDefs)

	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Kind: domain.SessionReplay,
		Overlay: overlayOf(t, `{"tool.lookup.description": "Looks an order up."}`)})
	require.NoError(t, err)
	assert.Equal(t, domain.ToolTuning{Name: "find_order", Description: "Looks an order up.", Params: map[string]domain.ParamTuning{"order": {Description: "its id"}}},
		domain.ParamsOf(res.Session).ToolDefs["lookup"])
}

// A fork with an overlay and no revision goes over the document of the
// origin's own revision, and a pointer the overlay leaves keeps the text
// the origin pinned, whatever its tag names now; the overlay's own
// pointer resolves now.
func TestForkSession_AnOverlayKeepsTheOriginsPinsForWhatItLeaves(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptedManifest)
	v1 := e.putPrompt(t, "style", "Stable v1.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "style", Tag: "stable", Version: v1.Version}))
	s := careSettings()
	s.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@stable")}
	e.putCare(t, s)
	created, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	require.Equal(t, "Stable v1.", pinnedPrompts(t, created.Session)["file:style"].Text)
	v2 := e.putPrompt(t, "style", "Stable v2.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "style", Tag: "stable", Version: v2.Version}))
	at := forkPointOf(t, e, created.Session.ID)
	u := e.forker(true)

	res, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at,
		Overlay: overlayOf(t, `{"tool.lookup.description": "overlaid"}`)})
	require.NoError(t, err)
	p := domain.ParamsOf(res.Session)
	assert.Equal(t, domain.PinnedPrompt{Text: "Stable v1.", From: "store:style@stable", Version: v1.Version}, p.Prompts["file:style"], "the origin's pin")
	assert.Equal(t, "overlaid", p.ToolDefs["lookup"].Description)
	assert.Equal(t, created.Session.Revision, res.Session.Revision)
	mark, _ := domain.ForkOf(res.Session.Params)
	assert.Zero(t, mark.Revision, "no fork onto a revision")

	res, err = call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at,
		Overlay: overlayOf(t, `{"prompt.style": "store:style@stable"}`)})
	require.NoError(t, err)
	assert.Equal(t, "Stable v1.", domain.ParamsOf(res.Session).Prompts["file:style"].Text, "the origin's resolution of the same pointer")

	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(res.Session.Params, &raw))
	assert.NotContains(t, raw, "overlay", "a fork records its overlay on its mark")
}
