package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Partition modes and the partition address (model.md §2.1): the mode is
// pinned on the session and refused at open; a post to a partition reaches
// its running session or opens one.

// newModeEnv is the campaign app with its partition under mode, the
// partition taken from where.
func newModeEnv(t *testing.T, mode, from string) *env {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, campaignManifestWith(mode, from))
	_, err := e.putSettings.Do(as(service), envDoc(campaignSettings()))
	require.NoError(t, err)
	e.revise(t, "rpg")
	return e
}

func (e *env) partitionPost() usecase.PostToPartition {
	return usecase.PostToPartition{Create: e.create.CreateSession, Callers: usecase.Callers{Coord: e.coord}, Post: e.post, Coord: e.coord,
		Roots: usecase.Roots{Coord: e.coord, Clock: e.clock, IDs: e.ids}, Join: usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids}}
}

func openIn(e *env, id domain.Identity, campaign string) (usecase.CreateSessionResult, error) {
	return e.create.Do(as(id), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "` + campaign + `"}`)})
}

// userMessages is the user messages a session's ledger holds, by text.
func userMessages(t *testing.T, e *env, sessionID string) []string {
	t.Helper()
	ledger, err := e.coord.LedgerSince(context.Background(), sessionID, 0, 0)
	require.NoError(t, err)
	var out []string
	for _, l := range ledger {
		if l.Entry == "message" && l.Kind == string(domain.KindUserMsg) {
			var p struct {
				Text string `json:"text"`
			}
			require.NoError(t, json.Unmarshal(l.Payload, &p))
			out = append(out, p.Text)
		}
	}
	return out
}

func TestCreateSession_PinsThePartitionMode(t *testing.T) {
	e := newModeEnv(t, "one", "")
	res, err := openIn(e, employee, "ashfall")
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionOne, res.Session.PartitionMode)
	stored, err := e.coord.GetSession(context.Background(), res.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionOne, stored.PartitionMode, "pinned on the row")

	plain := newCampaignEnv(t, "")
	res, err = openIn(plain, employee, "ashfall")
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionMany, res.Session.PartitionMode, "a partition with no mode declared is many")
	none := newEnv(t).createCare(t, customer)
	assert.Equal(t, domain.PartitionMode(""), none.Session.PartitionMode, "no partition, no mode")
}

func TestCreateSession_ModeOneRefusesASecondOpen(t *testing.T) {
	e := newModeEnv(t, "one", "")
	first, err := openIn(e, employee, "ashfall")
	require.NoError(t, err)
	_, err = openIn(e, service, "ashfall")
	require.True(t, domain.HasCode(err, domain.CodePartitionRunning), "%v", err)
	assert.Equal(t, first.Session.ID, domain.PartitionSessionOf(err))
	_, err = openIn(e, employee, "redmoor")
	require.NoError(t, err, "another partition is another")

	// the caller's key still answers the session it names
	keyed, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", ExternalID: "k1", Params: json.RawMessage(`{"campaign": "emberfall"}`)})
	require.NoError(t, err)
	again, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", ExternalID: "k1", Params: json.RawMessage(`{"campaign": "emberfall"}`)})
	require.NoError(t, err)
	assert.True(t, again.Existing)
	assert.Equal(t, keyed.Session.ID, again.Session.ID)

	// closing takes nothing: the next opens
	_, err = call0(as(employee), e.terminate.Coord, first.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	next, err := openIn(e, employee, "ashfall")
	require.NoError(t, err)
	assert.NotEqual(t, first.Session.ID, next.Session.ID)
}

func TestCreateSession_ModeOnceRefusesAfterTheClose(t *testing.T) {
	e := newModeEnv(t, "once", "")
	first, err := openIn(e, employee, "order-7")
	require.NoError(t, err)
	_, err = call0(as(employee), e.terminate.Coord, first.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	_, err = openIn(e, employee, "order-7")
	require.True(t, domain.HasCode(err, domain.CodePartitionClosed), "%v", err)
	assert.Equal(t, first.Session.ID, domain.PartitionSessionOf(err))
}

func TestPostToPartition_ModeOneReachesTheRunningSession(t *testing.T) {
	e := newModeEnv(t, "one", "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	post := e.partitionPost()

	first, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "hello"}`)})
	require.NoError(t, err)
	assert.True(t, first.Opened, "nothing ran: the post opened a session")
	require.NotNil(t, first.Open)
	assert.Equal(t, "pat", first.Session.Partition)
	assert.Equal(t, first.Open.Roots["table"], first.AgentID, "the post goes to the root it names (table)")
	assert.NotEmpty(t, first.Posted.MessageID)

	second, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "again"}`)})
	require.NoError(t, err)
	assert.False(t, second.Opened)
	assert.Nil(t, second.Open)
	assert.Equal(t, first.Session.ID, second.Session.ID, "the running session is the partition's address")
	assert.Equal(t, []string{"hello", "again"}, userMessages(t, e, first.Session.ID))

	// the partition comes from the identity: another key is not the caller's
	_, err = post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "sam", Payload: json.RawMessage(`{"text": "hi"}`)})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "%v", err)

	// after the close the next post opens the next
	_, err = call0(as(pat), e.terminate.Coord, first.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	e.clock.Advance(time.Minute)
	third, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "back"}`)})
	require.NoError(t, err)
	assert.True(t, third.Opened)
	assert.NotEqual(t, first.Session.ID, third.Session.ID)
	assert.Equal(t, []string{"back"}, userMessages(t, e, third.Session.ID))
}

// Posts racing to a one partition with nothing running land in one
// session: the opens the store refuses post to the one that won.
func TestPostToPartition_ConcurrentPostsLandInOneSession(t *testing.T) {
	e := newModeEnv(t, "one", "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	post := e.partitionPost()
	const n = 8
	res := make([]usecase.PostToPartitionResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i], errs[i] = post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "m"}`)})
		}()
	}
	wg.Wait()
	opened := 0
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, res[0].Session.ID, res[i].Session.ID, "every post reaches the one session")
		if res[i].Opened {
			opened++
		}
	}
	assert.Equal(t, 1, opened, "one post opened it")
	assert.Len(t, userMessages(t, e, res[0].Session.ID), n, "every message landed in it")
}

func TestPostToPartition_ModeManyOpensEveryTime(t *testing.T) {
	e := newCampaignEnv(t, "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	post := e.partitionPost()
	a, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "one"}`)})
	require.NoError(t, err)
	b, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "two"}`)})
	require.NoError(t, err)
	assert.True(t, a.Opened)
	assert.True(t, b.Opened)
	assert.NotEqual(t, a.Session.ID, b.Session.ID)
	assert.Equal(t, []string{"one"}, userMessages(t, e, a.Session.ID))
	assert.Equal(t, []string{"two"}, userMessages(t, e, b.Session.ID))
}

func TestPostToPartition_ModeOnceIsRefusedAfterTheClose(t *testing.T) {
	e := newModeEnv(t, "once", "")
	post := e.partitionPost()
	first, err := post.Do(as(employee), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "order-7", Payload: json.RawMessage(`{"text": "place it"}`)})
	require.NoError(t, err)
	assert.True(t, first.Opened)
	assert.Equal(t, "order-7", inputsOf(t, first.Session)["campaign"], "the address is the partition input")
	again, err := post.Do(as(employee), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "order-7", Payload: json.RawMessage(`{"text": "and this"}`)})
	require.NoError(t, err)
	assert.Equal(t, first.Session.ID, again.Session.ID, "while it runs, once reaches it")

	_, err = call0(as(employee), e.terminate.Coord, first.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	_, err = post.Do(as(employee), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "order-7", Payload: json.RawMessage(`{"text": "more"}`)})
	require.True(t, domain.HasCode(err, domain.CodePartitionClosed), "%v", err)
	assert.Equal(t, first.Session.ID, domain.PartitionSessionOf(err))
}

// The path always names its root (docs/2026-11-06-design-exposure.md D3): a post to
// a partition naming none is req.invalid.params, field root, code
// required, and opens nothing.
func TestPostToPartition_APostNamesItsRoot(t *testing.T) {
	e := newModeEnv(t, "one", "")
	for _, ingress := range []string{"", catalog.IngressLatest} {
		_, err := e.partitionPost().Do(as(employee), usecase.PostToPartitionCmd{App: "rpg", Ingress: ingress, Partition: "ashfall", Payload: json.RawMessage(`{"text": "x"}`)})
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "ingress %q: %v", ingress, err)
		de := domain.As(err)
		require.Len(t, de.Details, 1)
		assert.Equal(t, "root", de.Details[0].Field)
		assert.Equal(t, "required", de.Details[0].Code)
	}
	found, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{App: "rpg"})
	require.NoError(t, err)
	assert.Empty(t, found, "nothing opened")
}

func TestPostToPartition_Refusals(t *testing.T) {
	e := newModeEnv(t, "one", "")
	post := e.partitionPost()
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	_, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "ashfall", Payload: json.RawMessage(`{"text": "x"}`)})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "from the input only an operator or a service chooses: %v", err)

	_, err = post.Do(as(employee), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "two words", Payload: json.RawMessage(`{"text": "x"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)

	_, err = post.Do(as(employee), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "ashfall", Params: json.RawMessage(`{"campaign": "redmoor"}`),
		Payload: json.RawMessage(`{"text": "x"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "the input names another partition: %v", err)

	care := newEnv(t)
	care.publishCare(t)
	_, err = care.partitionPost().Do(as(customer), usecase.PostToPartitionCmd{App: "care", Root: "one", Partition: "acme", Payload: json.RawMessage(`{"text": "x"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidPartition), "an app with no partition has no partition address: %v", err)

	// a refused post opens nothing
	found, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{App: "rpg"})
	require.NoError(t, err)
	assert.Empty(t, found)
}

func TestListPartitions_Mode(t *testing.T) {
	e := newModeEnv(t, "once", "")
	mode, err := usecase.ListPartitions{Coord: e.coord, Catalog: e.cat}.Mode(as(employee), "rpg")
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionOnce, mode, "the latest release's")
	plain := newCampaignEnv(t, "")
	mode, err = usecase.ListPartitions{Coord: plain.coord, Catalog: plain.cat}.Mode(as(employee), "rpg")
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionMany, mode)
	mode, err = usecase.ListPartitions{Coord: plain.coord, Catalog: plain.cat}.Mode(as(employee), "nothing")
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionMode(""), mode, "an app with no release has none")
	mode, err = usecase.ListPartitions{Coord: plain.coord}.Mode(as(employee), "rpg")
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionMode(""), mode, "no catalog, no mode")
}

// readPartition is GetPartition as the route runs it: the caller resolved
// at the partition first (Callers.Partition), then the read.
func (e *env) readPartition(id domain.Identity, app, partition string) (usecase.PartitionState, error) {
	ctx := as(id)
	c, err := usecase.Callers{Coord: e.coord, Apps: e.cat}.Partition(ctx, app, partition)
	if err != nil {
		return usecase.PartitionState{}, err
	}
	return usecase.GetPartition{Coord: e.coord, Catalog: e.cat}.Do(ctx, c, app, partition)
}

// partitionReader is readPartition as a value with GetPartition's old
// shape, for the scenarios below.
type partitionReader struct{ e *env }

func (r partitionReader) Do(ctx context.Context, app, partition string) (usecase.PartitionState, error) {
	return r.e.readPartition(domain.IdentityFrom(ctx), app, partition)
}

func TestGetPartition(t *testing.T) {
	e := newModeEnv(t, "one", "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	sam := domain.Identity{Subject: "sam", Audience: "player", Scopes: customer.Scopes}
	get := partitionReader{e}

	st, err := get.Do(as(employee), "rpg", "pat")
	require.NoError(t, err)
	assert.Equal(t, usecase.PartitionState{App: "rpg", Partition: "pat", Mode: domain.PartitionOne}, st, "a partition nothing opened yet")

	opened, err := e.partitionPost().Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "hi"}`)})
	require.NoError(t, err)
	for _, id := range []domain.Identity{employee, pat} {
		st, err = get.Do(as(id), "rpg", "pat")
		require.NoError(t, err)
		assert.Equal(t, usecase.PartitionState{App: "rpg", Partition: "pat", Mode: domain.PartitionOne, Running: opened.Session.ID,
			RunningRevision: opened.Session.Revision, Roots: []string{"table"}, Sessions: 1}, st, id.Subject)
	}
	_, err = get.Do(as(sam), "rpg", "pat")
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "neither an operator nor in it: %v", err)

	_, err = call0(as(pat), e.terminate.Coord, opened.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	st, err = get.Do(as(employee), "rpg", "pat")
	require.NoError(t, err)
	assert.Equal(t, usecase.PartitionState{App: "rpg", Partition: "pat", Mode: domain.PartitionOne, Sessions: 1, Ended: 1}, st)
}

// GetPartition counts its partition at the store (K-42): the tally of that
// partition alone, never the app's partition listing, and the same counts
// the listing gives: every session of it (closed, forked and replayed
// included), the ended among them, and the newest running one that is not
// a fork, past a page of newer forks.
func TestGetPartitionCountsAtTheStoreAsTheListingDoes(t *testing.T) {
	e := newModeEnv(t, "many", "identity.subject")
	ctx := context.Background()
	opened, err := e.partitionPost().Do(as(domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}),
		usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "hi"}`)})
	require.NoError(t, err)
	base := opened.Session
	put := func(id, partition string, status domain.SessionStatus, at time.Duration, fork bool, kind domain.SessionKind) {
		s := base
		s.ID, s.Status, s.CreatedAt, s.ExternalID, s.Kind = id, status, base.CreatedAt.Add(at), "", kind
		s.Definition.Partition = partition
		s.ForkedFrom = nil
		if fork {
			s.ForkedFrom = &domain.ForkOrigin{Session: base.ID}
		}
		require.NoError(t, e.coord.CreateSession(ctx, s, nil, nil, nil))
	}
	put("older-running", "pat", domain.SessionRunning, -time.Hour, false, "")
	put("closed", "pat", domain.SessionClosed, time.Minute, false, "")
	put("replay", "pat", domain.SessionRunning, 2*time.Minute, false, domain.SessionReplay)
	for i := 0; i < domain.DefaultFindLimit+5; i++ {
		put(fmt.Sprintf("fork-%03d", i), "pat", domain.SessionRunning, time.Hour+time.Duration(i)*time.Second, true, "")
	}
	put("elsewhere", "sam", domain.SessionRunning, 3*time.Hour, false, "")

	st, err := e.readPartition(employee, "rpg", "pat")
	require.NoError(t, err)
	parts, err := e.coord.ListPartitions(ctx, "rpg")
	require.NoError(t, err)
	i := slices.IndexFunc(parts, func(p domain.PartitionSummary) bool { return p.Partition == "pat" })
	require.GreaterOrEqual(t, i, 0)
	p := parts[i]
	assert.Equal(t, p.RunningSession, st.Running)
	assert.Equal(t, base.ID, st.Running, "the newest running session that is not a fork, past a page of newer forks")
	assert.Equal(t, p.Sessions, st.Sessions)
	assert.Equal(t, p.Sessions-p.Running, st.Ended)
	assert.Equal(t, 1+1+1+1+domain.DefaultFindLimit+5, st.Sessions)
	assert.Equal(t, 1, st.Ended)
}

// The open answers an erasing partition with the store's code, retryable,
// and nothing is stored; once the mark is cleared the same open lands.
func TestCreateSession_RefusedWhileThePartitionIsBeingErased(t *testing.T) {
	e := newModeEnv(t, "many", "")
	ctx := context.Background()
	require.NoError(t, e.coord.MarkPartitionErasing(ctx, "rpg", "ashfall", e.clock.Now().Add(time.Hour)))
	_, err := openIn(e, employee, "ashfall")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePartitionErasing), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	_, err = openIn(e, employee, "redmoor")
	require.NoError(t, err, "another partition is not erased")
	require.NoError(t, e.coord.MarkPartitionErasing(ctx, "rpg", "ashfall", time.Time{}))
	_, err = openIn(e, employee, "ashfall")
	require.NoError(t, err)
}
