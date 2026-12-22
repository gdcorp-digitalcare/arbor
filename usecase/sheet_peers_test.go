package usecase_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/usecase"
)

// A root with outgoing peer edges (model.md §2.1) says whom it may send to,
// in a cell, its row's summary and the Markdown; a root without has no
// such cell.
func TestCapabilitySheet_ActorsPeers(t *testing.T) {
	e := newSheetEnv(t)
	e.release(t, strings.Replace(sheetManifest, `"roots": ["front", "watch"],`, `"roots": ["front", "watch"],
  "peers": [{"from": "watch", "to": "front"}],`, 1), "d2")
	s := e.sheet(t, usecase.SheetQuery{Release: "2.0.0"})
	actors := sheetSection(t, s, usecase.SheetActors)

	watch := sheetRow(t, actors, "watch")
	assert.Equal(t, "may send to front", watch.Cells["peers"])
	assert.Equal(t, "actor · internal root · may send to front", watch.Text)
	_, has := sheetRow(t, actors, "front").Cells["peers"]
	assert.False(t, has, "front holds no edge")

	assert.Contains(t, s.Markdown, "- **watch**: actor · internal root · may send to front\n  - kind: actor\n  - place: internal root\n  - wiretaps: front and its descendants\n  - peers: may send to front\n")
}
