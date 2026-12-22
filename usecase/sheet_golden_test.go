package usecase_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The sheets of real bundles (docs/2026-10-07-design-drafter.md §2), as Markdown, built
// and published on a node from their sources with their own settings: a
// bundle's declaration change shows in its sheet. With
// ARBOR_WRITE_FIXTURES=1 the test writes them; otherwise it fails when a
// sheet drifted from what is committed.
const sheetsDir = "testdata/sheets"

func TestCapabilitySheetGolden(t *testing.T) {
	n := arbortest.New(t, arbortest.WithStart(time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)))
	type golden struct{ name, dir, settings string }
	apps := []golden{
		{"10-prompts", "../examples/seed/10-prompts", "../examples/seed/10-prompts/settings.yaml"},
		{"14-skills", "../examples/seed/14-skills", "../examples/seed/14-skills/settings.yaml"},
		{"care-ts", "../examples/care-ts", ""},
	}
	got := map[string][]byte{}
	for _, g := range apps {
		app := n.PublishDir(g.dir)
		if g.settings != "" {
			s, err := arbor.ReadSettingsFile(g.settings)
			require.NoError(t, err, g.name)
			if g.name == "10-prompts" {
				// the override seed 10's README walks through: the style
				// prompt read from the store, so the sheet shows one
				_, _, err := n.App.Stores.Catalog.PutPrompt(n.Ctx, catalog.Prompt{App: app, ID: "style", Text: "Answer in one line.", By: "ops", CreatedAt: n.Clock.Now()})
				require.NoError(t, err)
				s.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@latest")}
			}
			n.PutSettings(s)
		}
		ops := n.Identity("ops", domain.AudienceEmployee)
		sheet, err := n.App.CapabilitySheet.Do(ops.Context(n.Ctx), usecase.SheetQuery{App: app})
		require.NoError(t, err, g.name)
		got[g.name+".md"] = []byte(sheet.Markdown)
	}

	if os.Getenv("ARBOR_WRITE_FIXTURES") == "1" {
		require.NoError(t, os.MkdirAll(sheetsDir, 0o755))
		for name, b := range got {
			require.NoError(t, os.WriteFile(filepath.Join(sheetsDir, name), b, 0o644))
		}
		return
	}
	for name, b := range got {
		was, err := os.ReadFile(filepath.Join(sheetsDir, name))
		require.NoError(t, err, "%s: rerun with ARBOR_WRITE_FIXTURES=1", name)
		if !bytes.Equal(was, b) {
			t.Errorf("the sheet %s drifted from the bundle (rerun with ARBOR_WRITE_FIXTURES=1 when the change is meant):\n%s", name, b)
		}
	}
}
