package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func pf(v float64) *float64 { return &v }

func cfProvider() catalog.Provider {
	return catalog.Provider{
		Name: "cf", API: "chat", BaseURL: "https://gw.example/v1/${ACCOUNT}/compat",
		Headers: map[string]string{"cf-aig-authorization": "Bearer ${CLOUDFLARE_GW_API_TOKEN}"},
		Models: []catalog.ProviderModel{
			{ID: "llama-3.3", Price: &domain.ModelPrice{Input: pf(0.3), Output: pf(0.6), CacheRead: pf(0), CacheWrite: pf(0)}},
			{ID: "qwen3-30b", Offered: true, Note: "cheap, fast", Reasoning: "low"},
		},
	}
}

// Resolution where the session's definition is pinned
// (docs/2026-10-08-design-providers.md §2): the provider's endpoint first, the
// configuration's own fields on top, then the layering that exists (the
// node's base, settings.model, the bundle's defaults); the session pins the
// resolved config with the provider's name. A provider deleted afterwards
// does not touch the session; a new one is refused as a publish would be.
func TestCreateSession_ResolvesTheProvider(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.create.BaseModel = domain.ModelConfig{Model: "base", API: "chat", BaseURL: "http://local/v1", APIKey: "k-base"}
	require.NoError(t, e.cat.PutProvider(ctx, cfProvider()))
	e.publishManifest(t, manifestModelsJSON)
	s := careSettings()
	s.Model = &domain.ModelConfig{Provider: "cf", Model: "qwen3-30b", Headers: map[string]string{"x-extra": "1"}}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	models := pinnedModels(t, res.Session)
	cf := domain.ModelConfig{Provider: "cf", Model: "qwen3-30b", API: "chat", BaseURL: "https://gw.example/v1/${ACCOUNT}/compat", Reasoning: "low",
		Headers: map[string]string{"cf-aig-authorization": "Bearer ${CLOUDFLARE_GW_API_TOKEN}", "x-extra": "1"}}
	assert.Equal(t, cf, models["two"], "the provider's endpoint, the model's reasoning, the override's header; none of the node's key")
	helper := cf
	helper.MaxTokens = 200
	assert.Equal(t, helper, models["helper"], "the bundle's defaults on top")

	deleted, err := e.cat.DeleteProvider(ctx, "cf")
	require.NoError(t, err)
	require.True(t, deleted)
	got, err := e.coord.GetSession(ctx, res.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, cf, pinnedModels(t, got)["two"], "the pin holds the resolved config")
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	assert.Equal(t, []domain.Detail{domain.FieldDetail("app.model.provider", "not_found", `provider "cf" does not exist`)}, domain.As(err).Details)
}

// A session whose settings name no provider never reads the providers: a
// catalog that cannot list them does not stop it.
func TestCreateSession_NoProviderReadsNone(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	e.putCare(t, careSettings())
	e.cat.FailWhen(func(op string) error {
		if op == "ListProviders" {
			return errors.New("not to be read")
		}
		return nil
	})
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
}

// A provider that does not exist blocks the operator's publish
// (req.invalid.settings, <field>.provider not_found); a model its list
// lacks is a warning; the non-strict publish records both.
func TestPublishRevision_BlocksOnAMissingProvider(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.publishCare(t)
	s := careSettings()
	s.Models = map[string]domain.ModelConfig{"fast": {Provider: "cf", Model: "gone"}}
	e.putCare(t, s)
	publish := usecase.PublishRevision{Coord: e.cat, Clock: e.clock}

	_, err := publish.Do(as(service), usecase.PublishRevisionCmd{App: "care", Strict: true})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	assert.Contains(t, domain.As(err).Details, domain.FieldDetail("model.fast.provider", "not_found", `provider "cf" does not exist`))

	revs, err := e.cat.ListRevisions(ctx, "care")
	require.NoError(t, err)
	assert.Contains(t, revs[len(revs)-1].Requirements, domain.FieldDetail("model.fast.provider", "not_found", `provider "cf" does not exist`),
		"the non-strict publish (putCare's revise) recorded it")

	require.NoError(t, e.cat.PutProvider(ctx, cfProvider()))
	s.Vars["TONE"] = "cool" // another settings version, so the publish mints a revision
	_, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	res, err := publish.Do(as(service), usecase.PublishRevisionCmd{App: "care", Strict: true})
	require.NoError(t, err)
	assert.Contains(t, res.Warnings, domain.FieldDetail("model.fast.model", "not_listed", `model "gone" is not in provider "cf"'s list (the list may be stale: refresh it)`))
}

func sheetOf(prices map[string]domain.ModelPrice) usecase.SheetPricer {
	return func(_ context.Context, api, model string) (domain.ModelPrice, bool) {
		p, ok := prices[api+"/"+model]
		return p, ok
	}
}

// Put validates, keeps a redacted credential, stamps who and when; every
// read is redacted and carries the sheet's price beside the typed one.
func TestProviders_PutReadDelete(t *testing.T) {
	e := newEnv(t)
	sheet := sheetOf(map[string]domain.ModelPrice{"chat/qwen3-30b": {Input: pf(0.1), Output: pf(0.2), CacheRead: pf(0), CacheWrite: pf(0)}})
	put := usecase.PutProvider{Store: e.cat, Clock: e.clock, SheetPrice: sheet, EnvRefs: testEnvRefs(t)}
	get := usecase.GetProvider{Store: e.cat, SheetPrice: sheet}
	ops := domain.WithIdentity(context.Background(), domain.Identity{Subject: "ops@example"})

	_, err := put.Do(ops, "Bad Name", cfProvider())
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	bad := cfProvider()
	bad.API = "grpc"
	_, err = put.Do(ops, "cf", bad)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	fresh := cfProvider()
	fresh.APIKey = domain.Redacted
	_, err = put.Do(ops, "cf", fresh)
	assert.True(t, domain.HasCode(err, "req.invalid"), "nothing stored to keep: %v", err)

	p := cfProvider()
	p.Name = "ignored"
	p.APIKey = "sk-literal"
	p.Headers["x-literal"] = "lit"
	view, err := put.Do(ops, "cf", p)
	require.NoError(t, err)
	assert.Equal(t, "cf", view.Name, "the path names it")
	assert.Equal(t, domain.Redacted, view.APIKey)
	assert.Equal(t, domain.Redacted, view.Headers["x-literal"])
	assert.Equal(t, "Bearer ${CLOUDFLARE_GW_API_TOKEN}", view.Headers["cf-aig-authorization"], "a reference is shown as written")
	assert.Equal(t, "ops@example", view.UpdatedBy)
	assert.True(t, view.UpdatedAt.Equal(T0))
	require.Len(t, view.Models, 2)
	assert.Nil(t, view.Models[0].SheetPrice, "the sheet does not name llama-3.3")
	assert.NotNil(t, view.Models[0].Price)
	assert.Equal(t, pf(0.1), view.Models[1].SheetPrice.Input)

	stored, err := e.cat.GetProvider(context.Background(), "cf")
	require.NoError(t, err)
	assert.Equal(t, "sk-literal", stored.APIKey, "stored as given")

	// the editor's round trip of what it was shown keeps the credentials
	e.clock.Advance(time.Minute)
	back := view.Provider
	back.Models = cfProvider().Models
	back.Note = "edited"
	_, err = put.Do(ops, "cf", back)
	require.NoError(t, err)
	stored, err = e.cat.GetProvider(context.Background(), "cf")
	require.NoError(t, err)
	assert.Equal(t, "sk-literal", stored.APIKey)
	assert.Equal(t, "lit", stored.Headers["x-literal"])
	assert.Equal(t, "edited", stored.Note)

	got, err := get.Do(context.Background(), "cf")
	require.NoError(t, err)
	assert.Equal(t, domain.Redacted, got.APIKey)
	all, err := usecase.ListProviders{Store: e.cat, SheetPrice: sheet}.Do(context.Background())
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, domain.Redacted, all[0].APIKey)
	names, err := usecase.ListProviders{Store: e.cat}.Names(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"cf"}, names)

	offered, err := usecase.ListProviderModels{Store: e.cat, SheetPrice: sheet}.Do(context.Background(), "cf", true)
	require.NoError(t, err)
	require.Len(t, offered, 1)
	assert.Equal(t, "qwen3-30b", offered[0].ID)
	every, err := usecase.ListProviderModels{Store: e.cat}.Do(context.Background(), "cf", false)
	require.NoError(t, err)
	assert.Len(t, every, 2)

	del := usecase.DeleteProvider{Store: e.cat}
	require.NoError(t, del.Do(context.Background(), "cf"))
	assert.True(t, domain.HasCode(del.Do(context.Background(), "cf"), "not_found.provider"))
	_, err = get.Do(context.Background(), "cf")
	assert.True(t, domain.HasCode(err, "not_found.provider"))
}

// A refresh keeps the curation for ids still served, drops the gone, adds
// the new un-offered and stamps ListedAt; an endpoint that cannot list
// keeps the ids and says so; any other failure changes nothing. The lister
// is asked with the provider's endpoint (references unresolved: the
// registry resolves them).
func TestRefreshProvider(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	require.NoError(t, e.cat.PutProvider(ctx, cfProvider()))
	var asked domain.ModelConfig
	var listed []string
	var failWith error
	refresh := usecase.RefreshProvider{Store: e.cat, Clock: e.clock, List: func(_ context.Context, ep domain.ModelConfig) ([]string, error) {
		asked = ep
		return listed, failWith
	}}

	listed = []string{"qwen3-30b", "mistral-7b"}
	e.clock.Advance(time.Hour)
	view, err := refresh.Do(ctx, "cf")
	require.NoError(t, err)
	assert.Equal(t, cfProvider().Endpoint(), asked)
	assert.Equal(t, []string{"mistral-7b", "qwen3-30b"}, []string{view.Models[0].ID, view.Models[1].ID})
	assert.False(t, view.Models[0].Offered, "new: un-offered")
	assert.True(t, view.Models[1].Offered, "kept: the curation")
	assert.Equal(t, "cheap, fast", view.Models[1].Note)
	assert.True(t, view.ListedAt.Equal(T0.Add(time.Hour)))
	assert.Empty(t, view.Listing)

	failWith = domain.New(domain.CodeCannotListModels, "no models route")
	view, err = refresh.Do(ctx, "cf")
	require.NoError(t, err, "cannot list is an answer, not a failure")
	assert.Equal(t, catalog.ListingUnavailable, view.Listing)
	assert.Len(t, view.Models, 2, "the ids are kept")

	failWith = domain.Unavailable("down", nil)
	_, err = refresh.Do(ctx, "cf")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
	stored, err := e.cat.GetProvider(ctx, "cf")
	require.NoError(t, err)
	assert.Equal(t, catalog.ListingUnavailable, stored.Listing, "a failure changed nothing")

	_, err = refresh.Do(ctx, "nope")
	assert.True(t, domain.HasCode(err, "not_found.provider"))
}
