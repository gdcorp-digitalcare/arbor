package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func TestRekeyIDsReplacesWholeTokensOnly(t *testing.T) {
	ids := map[string]string{"a-1": "x-9", "a-12": "y-7"}
	assert.Equal(t, `{"to":"x-9","c":{"y-7":1},"t":"spawned x-9, a-123 and ba-1"}`,
		domain.RekeyIDs(`{"to":"a-1","c":{"a-12":1},"t":"spawned a-1, a-123 and ba-1"}`, ids))
	assert.Equal(t, "x-9", domain.RekeyIDs("a-1", ids))
	assert.Equal(t, "/x-9/y-7", domain.RekeyIDs("/a-1/a-12", ids))
	assert.Nil(t, domain.RekeyJSON(nil, ids))
}

func TestForkGrantsGiveTheForkerTheSubjectGrants(t *testing.T) {
	grants := []domain.Grant{
		{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"}, Actions: []domain.Action{domain.ActionPost}, AgentID: "a-1"},
		{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "employee"}, Actions: []domain.Action{domain.ActionRead}},
	}
	got := domain.ForkGrants(grants, "op", map[string]string{"a-1": "b-1"})
	assert.Equal(t, domain.Principal{Kind: domain.PrincipalSubject, Value: "op"}, got[0].Principal)
	assert.Equal(t, "b-1", got[0].AgentID)
	assert.Equal(t, grants[1], got[1])
	assert.Equal(t, "cust-1", grants[0].Principal.Value, "the origin's grants are not touched")
}

func TestForkPointsAreWriteEnds(t *testing.T) {
	ends := []int64{3, 7, 12}
	for _, at := range ends {
		assert.True(t, domain.IsForkPoint(ends, at), "%d", at)
	}
	for at, want := range map[int64][2]int64{1: {0, 3}, 5: {3, 7}, 8: {7, 12}, 13: {12, 0}} {
		assert.False(t, domain.IsForkPoint(ends, at), "%d", at)
		before, after := domain.NearestForkPoints(ends, at)
		assert.Equal(t, want, [2]int64{before, after}, "%d", at)
		b, a := domain.ForkPointsOf(domain.ErrForkPosition("s1", at, before, after))
		assert.Equal(t, want, [2]int64{b, a}, "%d: the refusal carries them", at)
	}
	err := domain.ErrForkPosition("s1", 1, 0, 3)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
	assert.Len(t, domain.As(err).Details, 2, "no detail for a side with no write end")
	b, a := domain.ForkPointsOf(nil)
	assert.Zero(t, b+a)
}

func TestComposeForkIDsCoversEveryGeneration(t *testing.T) {
	// a fork of a fork: the origin (f1) copied o-1 and o-2 as f1-1 and f1-2;
	// the new fork copies f1-1 only
	prior := map[string]string{"o-1": "f1-1", "o-2": "f1-2"}
	ids := map[string]string{"f1-1": "f2-1"}
	got := domain.ComposeForkIDs(prior, ids)
	assert.Equal(t, map[string]string{"f1-1": "f2-1", "o-1": "f2-1", "o-2": "f1-2"}, got)
	// applied once to the origin's origin's bytes, it is the two re-keys in a row
	doc := `{"a":"o-1","b":"o-2","x":"o-3"}`
	assert.Equal(t, domain.RekeyIDs(domain.RekeyIDs(doc, prior), ids), domain.RekeyIDs(doc, got))
	assert.Equal(t, `{"a":"f2-1","b":"f1-2","x":"o-3"}`, domain.RekeyIDs(doc, got))
	assert.Nil(t, domain.ComposeForkIDs(nil, nil))
}

func TestForkRekeyAppliesThroughTheForkPoint(t *testing.T) {
	r := domain.ForkRekey{IDs: map[string]string{"a-1": "b-1"}, Through: 10}
	assert.Equal(t, `{"to":"b-1"}`, string(r.JSON(10, json.RawMessage(`{"to":"a-1"}`))))
	assert.Equal(t, `{"to":"a-1"}`, string(r.JSON(11, json.RawMessage(`{"to":"a-1"}`))), "the fork's own rows are read as stored")
	assert.False(t, domain.ForkRekey{Through: 10}.Applies(1), "no ids, nothing to re-key")
}

func TestBlobRefIsTheBytesSHA256(t *testing.T) {
	assert.Equal(t, "", domain.BlobRef(nil))
	assert.Equal(t, "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a", domain.BlobRef(json.RawMessage(`{}`)))
	assert.NotEqual(t, domain.BlobRef(json.RawMessage(`{"a":1}`)), domain.BlobRef(json.RawMessage(`{"a": 1}`)), "no canonicalization")
}
