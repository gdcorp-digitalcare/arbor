package script

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A client tool's `to` (model.md §7.3c): the speaker, a role, a fixed
// participant, or the argument that names the addressee per call.
func TestClientToolTo(t *testing.T) {
	for raw, want := range map[string]domain.ClientToolTo{
		``:                     {},
		`"speaker"`:            {},
		`{"role":"player"}`:    {Role: "player"},
		`{"participant":"p2"}`: {Participant: "p2"},
		`{"arg":"for"}`:        {Arg: "for"},
	} {
		got, err := clientToolTo(json.RawMessage(raw))
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{`{}`, `{"role":"player","arg":"for"}`, `{"arg":""}`, `"everyone"`} {
		_, err := clientToolTo(json.RawMessage(raw))
		assert.Error(t, err, raw)
	}
}
