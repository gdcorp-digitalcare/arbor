package usecase_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/usecase"
)

// A root that may end its own session (model.md §7.5) says so, in a cell,
// its row's summary and the Markdown; a root that did not declare it has
// no such cell.
func TestCapabilitySheet_ActorsEndsSession(t *testing.T) {
	e := newSheetEnv(t)
	e.release(t, strings.Replace(sheetManifest, `"kind": "actor",
      "modules": {"wiretap"`, `"kind": "actor",
      "ends_session": true,
      "modules": {"wiretap"`, 1), "d2")
	s := e.sheet(t, usecase.SheetQuery{Release: "2.0.0"})
	actors := sheetSection(t, s, usecase.SheetActors)

	watch := sheetRow(t, actors, "watch")
	assert.Contains(t, watch.Cells["ends session"], "ctx.endSession")
	assert.Equal(t, "actor · internal root · ends its session", watch.Text)
	_, has := sheetRow(t, actors, "front").Cells["ends session"]
	assert.False(t, has, "front did not declare it")
	assert.Contains(t, s.Markdown, "  - wiretaps: front and its descendants\n  - ends session: yes")
}
