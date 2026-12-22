package connections_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/connections/fakeprovider"
)

// The credential seam (docs/2026-11-10-design-connections.md §5-§7): the holders in
// the declaration's order, the first with a live token winning; a hold for
// the first holder that may serve the actor when none has one; a refusal
// when none may.

func whoAlice() domain.CallerOfRecord {
	return domain.CallerOfRecord{App: "support", Partition: "acme", Session: "s1", Agent: "worker-a", Principal: domain.ParticipantPrincipal("p1"),
		Subject: "okta|alice", CallID: "call-1"}
}

func whoShared() domain.CallerOfRecord {
	return domain.CallerOfRecord{App: "support", Partition: "acme", Session: "s1", Agent: "front", Principal: domain.AppPrincipal(), CallID: "call-2"}
}

func declAs(holders ...domain.ConnectionHolder) domain.ConnectionDecl {
	d := jiraDecl
	d.As = holders
	if len(holders) > 0 && holders[0] == domain.HolderPartition {
		d.Role = "admin"
	}
	return d
}

func TestForAnswersTheParticipantsOwnToken(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice@jira")
	f.connect(t, connections.ParticipantHolder("support", "okta|bob"), "bob@jira")
	cred, hold, err := f.m.Credentials().For(ctx, whoAlice(), "jira", jiraDecl)
	require.NoError(t, f.note(err))
	require.Nil(t, hold)
	assert.Equal(t, "jira", cred.Connection)
	assert.Equal(t, domain.HolderParticipant, cred.Holder)
	assert.Equal(t, "okta|alice", cred.ActedFor)
	assert.Equal(t, "alice@jira", f.fake.SubjectOf(cred.Access), "alice's own token, never bob's")
	assert.True(t, f.fake.Live(cred.Access))
	assert.NotContains(t, fmt.Sprintf("%v %+v", cred, cred), cred.Access)
}

// as: [participant, app]: the person's own token when she has one, the
// app's otherwise, visibly (the credential acts for no one downstream).
func TestForWalksTheHoldersInOrder(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, connections.AppHolder("support"), "app@jira")
	d := declAs(domain.HolderParticipant, domain.HolderApp)

	cred, hold, err := f.m.Credentials().For(ctx, whoAlice(), "jira", d)
	require.NoError(t, err)
	require.Nil(t, hold)
	assert.Equal(t, domain.HolderApp, cred.Holder, "alice has none: the app's stands in")
	assert.Equal(t, "", cred.ActedFor, "the app's token acts for no one downstream")
	assert.Equal(t, "app@jira", f.fake.SubjectOf(cred.Access))

	f.connect(t, alice, "alice@jira")
	cred, _, err = f.m.Credentials().For(ctx, whoAlice(), "jira", d)
	require.NoError(t, err)
	assert.Equal(t, domain.HolderParticipant, cred.Holder, "hers now wins")
	assert.Equal(t, "okta|alice", cred.ActedFor)

	// an actor acting for the app skips the participant's holder
	cred, _, err = f.m.Credentials().For(ctx, whoShared(), "jira", d)
	require.NoError(t, err)
	assert.Equal(t, domain.HolderApp, cred.Holder)

	// the declaration's order, not a fixed one
	cred, _, err = f.m.Credentials().For(ctx, whoAlice(), "jira", declAs(domain.HolderApp, domain.HolderParticipant))
	require.NoError(t, err)
	assert.Equal(t, domain.HolderApp, cred.Holder)
}

// With no live token the answer is a hold for the first holder that may
// serve the actor: addressed to the participant (by id), the partition's
// role, or the operators; its authorize URL minted for that holder, the
// session the call came from its state's.
func TestForHoldsForTheFirstHolder(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	cases := []struct {
		name   string
		who    domain.CallerOfRecord
		decl   domain.ConnectionDecl
		holder domain.ConnectionHolder
		to     domain.CallAddressee
	}{
		{"participant", whoAlice(), jiraDecl, domain.HolderParticipant, domain.CallAddressee{Participant: "p1"}},
		{"participant then app", whoAlice(), declAs(domain.HolderParticipant, domain.HolderApp), domain.HolderParticipant, domain.CallAddressee{Participant: "p1"}},
		{"shared root, participant then app", whoShared(), declAs(domain.HolderParticipant, domain.HolderApp), domain.HolderApp, domain.CallAddressee{Operators: true}},
		{"partition", whoShared(), declAs(domain.HolderPartition), domain.HolderPartition, domain.CallAddressee{Role: "admin"}},
		{"app", whoAlice(), declAs(domain.HolderApp), domain.HolderApp, domain.CallAddressee{Operators: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cred, hold, err := f.m.Credentials().For(ctx, c.who, "jira", c.decl)
			require.NoError(t, f.note(err))
			require.NotNil(t, hold)
			assert.Empty(t, cred.Access)
			assert.Equal(t, "jira", hold.Connection)
			assert.Equal(t, c.holder, hold.Holder)
			assert.Equal(t, c.to, hold.To)
			require.True(t, strings.HasPrefix(hold.URL, fakeprovider.Base+"/authorize?"), hold.URL)
			// the URL is a real start of the flow, for that holder
			back, err := f.fake.Consent(hold.URL, "someone@jira")
			require.NoError(t, err)
			q := mustQuery(t, back)
			done, err := f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
			require.NoError(t, f.note(err))
			assert.Equal(t, c.holder, done.Holder.Kind)
			assert.Equal(t, "s1", done.Session)
			// and the next ask has the token
			cred, hold, err = f.m.Credentials().For(ctx, c.who, "jira", c.decl)
			require.NoError(t, err)
			assert.Nil(t, hold)
			assert.Equal(t, c.holder, cred.Holder)
			require.NoError(t, f.m.Credentials().Expire(ctx, c.who, cred))
		})
	}
	f.assertNoSecrets(t)
}

// An actor acting for the app asking for a participant-only connection is
// refused before anything leaves: no flow is started.
func TestForRefusesAnActorNoHolderServes(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	_, hold, err := f.m.Credentials().For(ctx, whoShared(), "jira", jiraDecl)
	require.Error(t, err)
	assert.Nil(t, hold)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.Contains(t, err.Error(), "this actor acts for the app, not a participant; send the work to the participant's actor")

	unplaced := whoShared()
	unplaced.Partition = ""
	_, _, err = f.m.Credentials().For(ctx, unplaced, "jira", declAs(domain.HolderPartition))
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

// A token the downstream refused is expired: the next ask holds again.
func TestExpireMakesTheNextAskHold(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice@jira")
	cred, _, err := f.m.Credentials().For(ctx, whoAlice(), "jira", jiraDecl)
	require.NoError(t, err)
	require.NoError(t, f.m.Credentials().Expire(ctx, whoAlice(), cred))
	_, hold, err := f.m.Credentials().For(ctx, whoAlice(), "jira", jiraDecl)
	require.NoError(t, err)
	require.NotNil(t, hold, "expired: hold again")
	st, err := f.m.Credentials().Status(ctx, whoAlice(), "jira", jiraDecl)
	require.NoError(t, err)
	assert.Equal(t, domain.ConnectionStatus{Name: "jira", Holder: domain.HolderParticipant, Expired: true, Scopes: st.Scopes, ExpiresAt: st.ExpiresAt}, st)
}

// A token that exists but cannot be refreshed now is the refresh's error,
// retryable: the next holder does not stand in for it.
func TestForAnswersARefreshThatCannotRunNow(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice@jira")
	f.connect(t, connections.AppHolder("support"), "app@jira")
	f.clock.Advance(2 * time.Hour)
	f.fake.Fail(fakeprovider.Refresh, fakeprovider.Failure{Status: 503, Error: "temporarily_unavailable"})
	_, hold, err := f.m.Credentials().For(ctx, whoAlice(), "jira", declAs(domain.HolderParticipant, domain.HolderApp))
	require.Error(t, err)
	assert.Nil(t, hold)
	assert.True(t, domain.IsRetryable(err), "%v", err)
}

// Status walks the same order and never carries a token.
func TestStatusWalksTheOrder(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	d := declAs(domain.HolderParticipant, domain.HolderApp)
	st, err := f.m.Credentials().Status(ctx, whoAlice(), "jira", d)
	require.NoError(t, err)
	assert.Equal(t, domain.ConnectionStatus{Name: "jira", Holder: domain.HolderParticipant}, st, "none: the first holder, not connected")

	f.connect(t, connections.AppHolder("support"), "app@jira")
	st, err = f.m.Credentials().Status(ctx, whoAlice(), "jira", d)
	require.NoError(t, err)
	assert.True(t, st.Connected)
	assert.Equal(t, domain.HolderApp, st.Holder)
	require.NotNil(t, st.ExpiresAt)
	assert.Equal(t, []string{"read:jira-work", "offline_access"}, st.Scopes)

	_, err = f.m.Credentials().Status(ctx, whoShared(), "jira", jiraDecl)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden))
}

// A tool call's hold waits on the holder's connection: the callback that
// connects the holder answers every call waiting on it (whatever session
// the flow started from), once; a receive's (no call) waits on nothing.
func TestTheCallbackAnswersTheCallsWaiting(t *testing.T) {
	var answered []connections.Wait
	f := newFlow(t, func(d *connections.Deps, _ *fakeprovider.Provider) {
		d.Answer = func(_ context.Context, w connections.Wait) error {
			answered = append(answered, w)
			if w.CallID == "call-gone" {
				return domain.Conflict(domain.CodeNoPendingCall, "not waiting")
			}
			return nil
		}
	})
	ctx := context.Background()
	who := whoAlice()
	_, hold, err := f.m.Credentials().For(ctx, who, "jira", jiraDecl)
	require.NoError(t, err)
	require.NotNil(t, hold)
	other := whoAlice()
	other.Session, other.Agent, other.CallID = "s2", "worker-b", "call-9"
	_, _, err = f.m.Credentials().For(ctx, other, "jira", jiraDecl)
	require.NoError(t, err)
	gone := whoAlice()
	gone.CallID = "call-gone"
	_, _, err = f.m.Credentials().For(ctx, gone, "jira", jiraDecl)
	require.NoError(t, err)
	inReceive := whoAlice()
	inReceive.CallID = ""
	_, _, err = f.m.Credentials().For(ctx, inReceive, "jira", jiraDecl)
	require.NoError(t, err)
	bob := whoAlice()
	bob.Subject, bob.CallID = "okta|bob", "call-bob"
	_, _, err = f.m.Credentials().For(ctx, bob, "jira", jiraDecl)
	require.NoError(t, err)

	// alice connects from the first hold's URL
	back, err := f.fake.Consent(hold.URL, "alice@jira")
	require.NoError(t, err)
	q := mustQuery(t, back)
	done, err := f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
	require.NoError(t, err)
	assert.Equal(t, 2, done.Answered)
	assert.Equal(t, 1, done.Unanswered, "a call answered meanwhile is dropped")
	require.Len(t, answered, 3, "alice's three calls, never bob's, never the receive's")
	calls := map[string]string{}
	for _, w := range answered {
		calls[w.CallID] = w.Session + "/" + w.Agent
		assert.Equal(t, alice, w.Holder)
		assert.Equal(t, "jira", w.Name)
		assert.True(t, w.ExpiresAt.Equal(t0.Add(domain.DefaultHeldTimeout)))
	}
	assert.Equal(t, map[string]string{"call-1": "s1/worker-a", "call-9": "s2/worker-b", "call-gone": "s1/worker-a"}, calls)

	// a second authorization answers nobody: the waits were taken
	answered = nil
	f.connect(t, alice, "alice@jira")
	assert.Empty(t, answered)
}

// Live is the walk without the hold: nothing is minted or kept waiting.
func TestLiveMintsNothing(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	_, ok, err := f.m.Credentials().Live(ctx, whoAlice(), "jira", jiraDecl)
	require.NoError(t, err)
	assert.False(t, ok)
	n, err := f.store.SweepStates(ctx, t0.Add(24*time.Hour))
	require.NoError(t, err)
	assert.Zero(t, n, "no authorize state minted")
	n, err = f.store.SweepWaits(ctx, t0.Add(24*time.Hour))
	require.NoError(t, err)
	assert.Zero(t, n, "no wait kept")
	f.connect(t, alice, "alice@jira")
	cred, ok, err := f.m.Credentials().Live(ctx, whoAlice(), "jira", jiraDecl)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "alice@jira", f.fake.SubjectOf(cred.Access))
	_, _, err = f.m.Credentials().Live(ctx, whoShared(), "jira", jiraDecl)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden))
}
