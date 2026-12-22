package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The partition claim (docs/2026-10-04-design-access.md §6): a token bound to a
// partition opens, posts, joins, reads and lists only there, whatever the
// session declaration's source and whatever its scopes; a token without one behaves as
// before.

func bound(id domain.Identity, partition string) domain.Identity {
	id.Partition = partition
	return id
}

func forbidden(t *testing.T, err error, msg string) {
	t.Helper()
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "%s: %v", msg, err)
}

func TestPartitionClaim_TheGatewaySourceTakesThePartitionFromTheClaim(t *testing.T) {
	e := newCampaignEnv(t, domain.PartitionFromClaim)
	pat := bound(domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}, "redmoor")

	res, err := e.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"mood": "grim"}`)})
	require.NoError(t, err)
	assert.Equal(t, "redmoor", res.Session.Partition)
	assert.Equal(t, "redmoor", inputsOf(t, res.Session)["campaign"])

	_, err = e.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "an input naming another partition: %v", err)

	for _, id := range []domain.Identity{{Subject: "pat", Audience: "player", Scopes: customer.Scopes}, employee, domain.Anonymous()} {
		_, err = e.create.Do(as(id), usecase.CreateSessionCmd{App: "rpg"})
		forbidden(t, err, "no claim, from the claim: "+id.Subject)
	}
}

func TestPartitionClaim_NarrowsEveryOpen(t *testing.T) {
	e := newCampaignEnv(t, "")
	op := bound(employee, "redmoor")
	res, err := openIn(e, op, "redmoor")
	require.NoError(t, err, "an operator chooses the input, inside its claim")
	assert.Equal(t, "redmoor", res.Session.Partition)
	_, err = openIn(e, op, "ashfall")
	forbidden(t, err, "an operator's claim binds it too")

	attr := newCampaignEnv(t, "identity.attr:campaign")
	pat := bound(domain.Identity{Subject: "pat", Audience: "player", Attributes: map[string][]string{"campaign": {"ashfall"}}}, "redmoor")
	_, err = attr.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg"})
	forbidden(t, err, "an attribute naming another partition than the claim")

	care := newEnv(t)
	care.publishCare(t)
	_, err = care.create.Do(as(bound(customer, "redmoor")), usecase.CreateSessionCmd{App: "care"})
	forbidden(t, err, "an app with no partition is outside every claim")
	assert.NotEmpty(t, care.createCare(t, customer).Session.ID, "a token without a claim opens as before")
}

func TestPartitionClaim_PostToAnotherPartitionsAddress(t *testing.T) {
	e := newModeEnv(t, "one", domain.PartitionFromClaim)
	pat := bound(domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}, "redmoor")
	post := e.partitionPost()

	_, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "ashfall", Payload: json.RawMessage(`{"text": "x"}`)})
	forbidden(t, err, "another partition's address")
	out, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "redmoor", Payload: json.RawMessage(`{"text": "hi"}`)})
	require.NoError(t, err)
	assert.Equal(t, "redmoor", out.Session.Partition)

	// an operator bound elsewhere does not reach the running session either
	in := newModeEnv(t, "one", "")
	running, err := openIn(in, employee, "ashfall")
	require.NoError(t, err)
	_, err = in.partitionPost().Do(as(bound(employee, "redmoor")), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "ashfall", Payload: json.RawMessage(`{"text": "x"}`)})
	forbidden(t, err, "a bound operator posting to another partition")
	assert.Equal(t, []string(nil), userMessages(t, in, running.Session.ID))
}

func TestPartitionClaim_AsessionInAnotherPartitionIsRefusedBeforeTheFinerChecks(t *testing.T) {
	e := newCampaignEnv(t, "")
	ash, err := openIn(e, employee, "ashfall")
	require.NoError(t, err)
	red, err := openIn(e, employee, "redmoor")
	require.NoError(t, err)
	callers := usecase.Callers{Coord: e.coord}

	for _, id := range []domain.Identity{bound(employee, "redmoor"), bound(service, "redmoor"), bound(domain.Identity{Subject: "pat", Audience: "player"}, "redmoor")} {
		_, err := callers.Session(as(id), ash.Session.ID)
		forbidden(t, err, id.Subject)
		c, err := callers.Session(as(id), red.Session.ID)
		require.NoError(t, err, id.Subject)
		assert.Equal(t, red.Session.ID, c.Session.ID)
	}
	_, err = callers.Session(as(employee), ash.Session.ID)
	require.NoError(t, err, "no claim, as before")
	_, err = callers.Session(as(bound(employee, "redmoor")), "nope")
	assert.True(t, domain.HasCode(err, "not_found.session"), "a session that does not exist is still not found: %v", err)
}

func TestPartitionClaim_TheSessionListing(t *testing.T) {
	e := newCampaignEnv(t, "")
	for _, p := range []string{"ashfall", "redmoor", "redmoor"} {
		_, err := openIn(e, employee, p)
		require.NoError(t, err)
	}
	find := usecase.FindSessions{Coord: e.coord}
	op := bound(employee, "redmoor")

	_, err := find.Find(as(op), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{App: "rpg", Partition: "ashfall"}})
	forbidden(t, err, "?partition= naming another")
	got, err := find.Find(as(op), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{App: "rpg", Partition: "redmoor"}})
	require.NoError(t, err)
	assert.Len(t, got, 2)
	got, err = find.Find(as(op), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{App: "rpg"}})
	require.NoError(t, err)
	require.Len(t, got, 2, "without ?partition= the listing is narrowed to the claim")
	for _, s := range got {
		assert.Equal(t, "redmoor", s.Partition)
	}
	got, err = find.Find(as(op), usecase.FindSessionsQuery{Mine: true})
	require.NoError(t, err)
	for _, s := range got {
		assert.Equal(t, "redmoor", s.Partition, "mine too")
	}
	got, err = find.Find(as(employee), usecase.FindSessionsQuery{SessionFilter: domain.SessionFilter{App: "rpg"}})
	require.NoError(t, err)
	assert.Len(t, got, 3, "no claim, as before")
}

func TestPartitionClaim_PartitionReadsAndListing(t *testing.T) {
	e := newModeEnv(t, "one", domain.PartitionFromClaim)
	pat := bound(domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}, "redmoor")
	get := partitionReader{e}

	st, err := get.Do(as(pat), "rpg", "redmoor")
	require.NoError(t, err, "the claim's own partition, from the claim")
	assert.Equal(t, "redmoor", st.Partition)
	_, err = get.Do(as(pat), "rpg", "ashfall")
	forbidden(t, err, "another")
	_, err = get.Do(as(bound(employee, "redmoor")), "rpg", "ashfall")
	forbidden(t, err, "an operator bound elsewhere")

	_, err = openIn(e, bound(employee, "ashfall"), "ashfall")
	require.NoError(t, err)
	_, err = openIn(e, bound(employee, "redmoor"), "redmoor")
	require.NoError(t, err)
	parts, err := usecase.ListPartitions{Coord: e.coord}.Do(as(bound(employee, "redmoor")), "rpg")
	require.NoError(t, err)
	require.Len(t, parts, 1, "an operator's listing narrowed to the claim")
	assert.Equal(t, "redmoor", parts[0].Partition)
	parts, err = usecase.ListPartitions{Coord: e.coord}.Do(as(employee), "rpg")
	require.NoError(t, err)
	assert.Len(t, parts, 2)
}

func TestPartitionClaim_CompareReadsBothSidesInsideTheClaim(t *testing.T) {
	coord := memory.NewCoordinationStore()
	newCompareSession(t, coord, "a")
	newCompareSession(t, coord, "b")
	_, err := compareAs(as(bound(employee, "acme")), coord, usecase.CompareQuery{A: "a", B: "b"})
	forbidden(t, err, "sessions in no partition, compared by a bound operator")
	_, err = compareAs(as(employee), coord, usecase.CompareQuery{A: "a", B: "b"})
	require.NoError(t, err)
}

func TestPartitionClaim_ModuleScopes(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, publishWithModules(t, e, oneModule{}, modulesManifest))
	create := e.create
	create.Modules = oneModule{}
	c1, err := create.Do(as(employee), usecase.CreateSessionCmd{App: "tally", Params: json.RawMessage(`{"campaign": "c1"}`)})
	require.NoError(t, err)
	c2, err := create.Do(as(employee), usecase.CreateSessionCmd{App: "tally", Params: json.RawMessage(`{"campaign": "c2"}`)})
	require.NoError(t, err)
	ana := domain.Identity{Subject: "ana", Audience: "player", Scopes: []string{domain.ScopeSessionsRead}}
	for _, s := range []string{c1.Session.ID, c2.Session.ID} {
		_, err := e.coord.JoinParticipant(context.Background(), s, domain.Participant{Role: "player", Subject: "ana", Audience: "player", JoinedAt: e.clock.Now()}, 0)
		require.NoError(t, err)
	}
	access := usecase.Callers{Coord: e.coord, Apps: e.cat, Catalog: oneModule{}}
	in := bound(ana, "c1")
	op := bound(employee, "c1")

	for _, q := range []usecase.ModuleRequest{
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsPartition, Partition: "c2"},
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsSession, Session: c2.Session.ID},
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsAny, Partition: "c2"},
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsAny, Session: c2.Session.ID},
	} {
		_, err := access.Resolve(as(in), q)
		forbidden(t, err, "a participant bound to c1")
		_, err = access.Resolve(as(op), q)
		forbidden(t, err, "an operator bound to c1")
	}
	// the app scope: the module picks the place by ?partition= and
	// ?session=, so a bound caller names its own, or nothing at all
	for _, q := range []usecase.ModuleRequest{
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp, Partition: "c2"},
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp, Session: c2.Session.ID},
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp},
	} {
		_, err := access.Resolve(as(op), q)
		forbidden(t, err, "an operator bound to c1 at the app")
	}
	for _, q := range []usecase.ModuleRequest{
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp, Partition: "c1"},
		{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp, Session: c1.Session.ID},
	} {
		got, err := access.Resolve(as(op), q)
		require.NoError(t, err)
		assert.True(t, got.Caller.Privileged())
	}

	got, err := access.Resolve(as(in), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsPartition, Partition: "c1"})
	require.NoError(t, err, "its own partition")
	assert.True(t, got.Caller.May("counter.read"))
	_, err = usecase.Callers{Coord: e.coord, Apps: e.cat}.Partition(as(in), "tally", "c2")
	forbidden(t, err, "Callers.Partition")
	_, err = access.Resolve(as(employee), usecase.ModuleRequest{App: "tally", Module: "counter", Needs: domain.ModuleNeedsApp})
	require.NoError(t, err, "no claim, as before")
}
