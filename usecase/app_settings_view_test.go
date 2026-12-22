package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The app's view/settings: the environment document's keys with what
// latest pinned and their origin, the document's version and last put.
func TestRevisionsView_TheAppsSettings(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	cat, views := revisionsFixture(t, now)
	putEnv(t, cat, `{"var":{"TONE":"bright","A":"1"},"model":{"fast":{"model":"m","api_key":"sk-live"}}}`)
	v, err := views.SettingsView(context.Background(), "care")
	require.NoError(t, err)
	require.NotNil(t, v.Latest)
	assert.Equal(t, 2, v.Latest.Revision)
	require.NotNil(t, v.Document)
	assert.Positive(t, v.Document.Version)
	byKey := map[string]usecase.AppSettingsKey{}
	for _, k := range v.Keys {
		byKey[k.Key] = k
	}
	assert.Equal(t, "bright", byKey["var.TONE"].Value)
	assert.Equal(t, "warm", byKey["var.TONE"].Pinned, "what latest pinned")
	assert.Equal(t, "environment", byKey["var.TONE"].Origin)
	assert.NotEqual(t, "sk-live", byKey["model.fast.api_key"].Value, "a credential redacted")
}

// An app with no environment document reads none: the document is left
// out (as the catalog says, not_found), never a version 0 put at the zero
// instant that reads as a real document, and its keys are none.
func TestRevisionsView_TheAppsSettingsWithNoDocument(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	cat := catmem.New()
	catalogtest.Publish(t, cat, "care", json.RawMessage(revManifest), []byte("a"))
	_, err := cat.GetAppSettingsDoc(context.Background(), "care", catalog.SettingsEnvironment)
	require.True(t, domain.HasCode(err, "not_found"), "no document: %v", err)
	views := usecase.AppViews{Env: usecase.EnvViews{Catalog: cat, Clock: fixedClock{now},
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care", LatestRevision: 1}}, nil
		}}}
	v, err := views.SettingsView(context.Background(), "care")
	require.NoError(t, err)
	assert.Nil(t, v.Document)
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &body))
	assert.NotContains(t, body, "document", "no document: none on the wire")
	assert.JSONEq(t, `[]`, string(body["keys"]))
}
