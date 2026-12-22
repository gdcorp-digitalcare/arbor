package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// withPeers is a manifest of three roots (front, assistant, and an instanced
// desk), a template child, and the given peers section.
func withPeers(peers string) json.RawMessage {
	return json.RawMessage(`{
	  "app": "support",
	  "roots": ["front", "assistant", "desk"], "session": {"exposed": ["front", "assistant", "desk"]},
	  "agents": {
	    "front": {"modules": {"subagents": {"templates": [{"template": "helper"}]}}},
	    "assistant": {"modules": {}},
	    "desk": {"modules": {}, "instance": "participant"},
	    "helper": {"modules": {}}
	  },
	  "peers": ` + peers + `
	}`)
}

// Peer edges (model.md §2.1): a directed grant between two roots of the
// bundle, singleton or instanced, declared once.
func TestParseManifest_PeerEdges(t *testing.T) {
	m, err := domain.ParseManifest(withPeers(`[{"from":"assistant","to":"front"},{"from":"front","to":"assistant"}]`))
	require.NoError(t, err)
	assert.Equal(t, []domain.PeerEdge{{From: "assistant", To: "front"}, {From: "front", To: "assistant"}}, m.Peers)
	assert.Equal(t, []string{"front"}, m.PeersOf("assistant"))
	assert.Equal(t, []string{"assistant"}, m.PeersOf("front"))
	assert.Empty(t, m.PeersOf("helper"))

	raw, err := json.Marshal(m)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"peers":[{"from":"assistant","to":"front"},{"from":"front","to":"assistant"}]`)
	m, err = domain.ParseManifest(withPeers(`[]`))
	require.NoError(t, err)
	raw, err = json.Marshal(m)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"peers"`, "no edges, no key")
}

func TestParseManifest_PeerEdgeViolations(t *testing.T) {
	cases := map[string]struct {
		peers, field, code string
	}{
		"from missing":        {`[{"to":"front"}]`, "peers[0].from", "required"},
		"to missing":          {`[{"from":"front"}]`, "peers[0].to", "required"},
		"from not a root":     {`[{"from":"helper","to":"front"}]`, "peers[0].from", "not_root"},
		"to not an agent":     {`[{"from":"front","to":"nobody"}]`, "peers[0].to", "not_root"},
		"to itself":           {`[{"from":"front","to":"front"}]`, "peers[0].to", "self"},
		"duplicate":           {`[{"from":"front","to":"assistant"},{"from":"front","to":"assistant"}]`, "peers[1]", "duplicate"},
		"instanced to itself": {`[{"from":"desk","to":"desk"}]`, "peers[0].to", "self"},
		"instanced duplicate": {`[{"from":"desk","to":"front"},{"from":"desk","to":"front"}]`, "peers[1]", "duplicate"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(withPeers(tc.peers))
			codes := detailCodes(t, err)
			assert.Equal(t, tc.code, codes[tc.field], "%v", codes)
		})
	}
}

// An edge may join instanced roots (field report 2026-10-28, decision 18):
// from an instanced root, to one, or both ways.
func TestParseManifest_PeerEdgesJoinInstancedRoots(t *testing.T) {
	m, err := domain.ParseManifest(withPeers(`[{"from":"desk","to":"front"},{"from":"front","to":"desk"}]`))
	require.NoError(t, err)
	assert.Equal(t, []string{"front"}, m.PeersOf("desk"))
	assert.Equal(t, []string{"desk"}, m.PeersOf("front"))
}

// PeerGrants is what every row of a root definition holds by the bundle's
// edges: the definition address of each root it may send to (RootAddress),
// the same for a singleton's row and each instance's.
func TestManifest_PeerGrants(t *testing.T) {
	m, err := domain.ParseManifest(withPeers(`[{"from":"assistant","to":"front"},{"from":"assistant","to":"desk"},{"from":"desk","to":"front"}]`))
	require.NoError(t, err)
	assert.Equal(t, []domain.Address{domain.RootAddress("front"), domain.RootAddress("desk")}, m.PeerGrants("assistant"))
	assert.Equal(t, []domain.Address{domain.RootAddress("front")}, m.PeerGrants("desk"), "an instanced root's rows")
	assert.Empty(t, m.PeerGrants("front"), "one way")
}
