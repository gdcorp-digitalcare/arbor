package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// describeManifest is a one-root manifest whose root carries d and whose
// exposed entry carries annotations.
func describeManifest(t *testing.T, d *domain.Describe, annotations map[string]json.RawMessage) json.RawMessage {
	t.Helper()
	m := domain.Manifest{App: "desk", Roots: []string{"front"},
		Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front", Annotations: annotations}}},
		Agents:  map[string]domain.AgentDef{"front": {Instructions: "help", Modules: map[string]json.RawMessage{}, Describe: d}}}
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	return raw
}

func fieldCodes(err error) []string {
	var out []string
	for _, d := range domain.As(err).Details {
		out = append(out, d.Field+":"+d.Code)
	}
	return out
}

// A definition's describe and an exposed root's annotations travel in the
// manifest as given: what the edges read (a card, the generated package's
// documentation, the console), never the kernel.
func TestDescribeAndAnnotationsRoundTripTheManifest(t *testing.T) {
	d := &domain.Describe{Summary: "The front desk", Description: "Answers questions about orders.", Tags: []string{"support"}, Examples: []string{"Where is my order?"}}
	ann := map[string]json.RawMessage{"a2a.provider": json.RawMessage(`{"organization":"Acme","url":"https://acme.test"}`)}
	m, err := domain.ParseManifest(describeManifest(t, d, ann))
	require.NoError(t, err)
	assert.Equal(t, d, m.Agents["front"].Describe)
	e, ok := m.Exposure("front")
	require.True(t, ok)
	assert.JSONEq(t, `{"organization":"Acme","url":"https://acme.test"}`, string(e.Annotations["a2a.provider"]))
}

// The shorthand of an exposed root (its name) still reads, and has no
// annotations.
func TestAnExposedRootByNameHasNoAnnotations(t *testing.T) {
	var e domain.ExposedRoot
	require.NoError(t, json.Unmarshal([]byte(`"front"`), &e))
	assert.Nil(t, e.Annotations)
}

// An annotation's key is namespaced, <consumer>.<key>, so two consumers
// never read each other's: a bare key, an upper-case one or one with an
// empty segment is refused at build.
func TestAnnotationKeysAreNamespaced(t *testing.T) {
	for _, key := range []string{"a2a.skills", "a2a.provider", "acme-ui.icon_url", "x.y.z"} {
		_, err := domain.ParseManifest(describeManifest(t, nil, map[string]json.RawMessage{key: json.RawMessage(`1`)}))
		assert.NoError(t, err, key)
	}
	for _, key := range []string{"skills", "A2A.skills", "a2a.", ".skills", "a2a..x", "2a.x", "a2a.Skills", "a2a.sk ills"} {
		_, err := domain.ParseManifest(describeManifest(t, nil, map[string]json.RawMessage{key: json.RawMessage(`1`)}))
		require.Error(t, err, key)
		assert.Contains(t, fieldCodes(err), "session.exposed[0].annotations."+key+":format.annotation_key", key)
	}
}

// All the annotations of one root are bounded (MaxAnnotationsBytes): the
// manifest is pinned on every session.
func TestAnnotationsAreCappedPerRoot(t *testing.T) {
	big := json.RawMessage(`"` + strings.Repeat("x", domain.MaxAnnotationsBytes) + `"`)
	_, err := domain.ParseManifest(describeManifest(t, nil, map[string]json.RawMessage{"a2a.skills": big}))
	require.Error(t, err)
	assert.Contains(t, fieldCodes(err), "session.exposed[0].annotations:max_bytes")

	half := json.RawMessage(`"` + strings.Repeat("x", domain.MaxAnnotationsBytes/2-64) + `"`)
	_, err = domain.ParseManifest(describeManifest(t, nil, map[string]json.RawMessage{"a2a.skills": half, "a2a.provider": half}))
	assert.NoError(t, err, "two values under the cap together")
	_, err = domain.ParseManifest(describeManifest(t, nil, map[string]json.RawMessage{"a2a.skills": half, "a2a.provider": half, "a2a.more": half}))
	assert.Error(t, err, "the cap is on all the root's annotations")
}

// A value is JSON (anything but nothing).
func TestAnAnnotationIsAJSONValue(t *testing.T) {
	_, err := domain.ParseManifest(describeManifest(t, nil, map[string]json.RawMessage{"a2a.skills": json.RawMessage(`null`)}))
	require.Error(t, err)
	assert.Contains(t, fieldCodes(err), "session.exposed[0].annotations.a2a.skills:required")
}

// A describe is short prose an edge shows: a one-line summary, a
// description, tags and examples, each bounded; an empty tag or example
// is refused.
func TestDescribeIsChecked(t *testing.T) {
	cases := map[string]struct {
		d     domain.Describe
		field string
	}{
		"summary on two lines": {domain.Describe{Summary: "a\nb"}, "agents.front.describe.summary:format.line"},
		"summary too long":     {domain.Describe{Summary: strings.Repeat("s", domain.MaxDescribeSummary+1)}, "agents.front.describe.summary:max_length"},
		"description too long": {domain.Describe{Description: strings.Repeat("d", domain.MaxDescribeDescription+1)}, "agents.front.describe.description:max_length"},
		"an empty tag":         {domain.Describe{Tags: []string{"ok", " "}}, "agents.front.describe.tags[1]:required"},
		"a tag too long":       {domain.Describe{Tags: []string{strings.Repeat("t", domain.MaxDescribeTag+1)}}, "agents.front.describe.tags[0]:max_length"},
		"too many tags":        {domain.Describe{Tags: strings.Split(strings.Repeat("t,", domain.MaxDescribeItems)+"t", ",")}, "agents.front.describe.tags:max_items"},
		"an empty example":     {domain.Describe{Examples: []string{""}}, "agents.front.describe.examples[0]:required"},
		"an example too long":  {domain.Describe{Examples: []string{strings.Repeat("e", domain.MaxDescribeExample+1)}}, "agents.front.describe.examples[0]:max_length"},
		"too many examples":    {domain.Describe{Examples: strings.Split(strings.Repeat("e,", domain.MaxDescribeItems)+"e", ",")}, "agents.front.describe.examples:max_items"},
	}
	for name, c := range cases {
		d := c.d
		_, err := domain.ParseManifest(describeManifest(t, &d, nil))
		require.Error(t, err, name)
		assert.Contains(t, fieldCodes(err), c.field, name)
	}
	_, err := domain.ParseManifest(describeManifest(t, &domain.Describe{Summary: "fine"}, nil))
	assert.NoError(t, err)
}
