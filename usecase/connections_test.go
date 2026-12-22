package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog/catalogtest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

const connManifest = `{"app":"support","roots":["front"],"session":{"exposed":["front"],"partition":{"by":"tenant"},
 "roles":{"user":{"max":1,"principal":true},"admin":{"max":2}}},"inputs":{"tenant":{"type":"string"}},"agents":{"front":{}},
 "uses":{"connections":{
   "jira":{"provider":"atlassian","scopes":["read:jira-work"]},
   "repo":{"provider":"github","as":"app"},
   "team":{"provider":"microsoft","as":"partition","role":"admin"},
   "either":{"provider":"google","as":["participant","app"]}}}}`

// flowRec is a ConnectionFlow that records what it was asked.
type flowRec struct {
	authorized []usecase.ConnectionAuthorizeCmd
	revoked    []usecase.ConnectionHolderRef
	status     map[usecase.ConnectionHolderRef][]usecase.ConnectionRecord
}

func (f *flowRec) Authorize(_ context.Context, cmd usecase.ConnectionAuthorizeCmd) (usecase.ConnectionAuthorization, error) {
	f.authorized = append(f.authorized, cmd)
	return usecase.ConnectionAuthorization{URL: "https://auth.example/authorize", State: "s"}, nil
}
func (f *flowRec) Callback(context.Context, usecase.ConnectionCallbackCmd) (usecase.ConnectionConnected, error) {
	return usecase.ConnectionConnected{}, nil
}
func (f *flowRec) Revoke(_ context.Context, h usecase.ConnectionHolderRef, _ string) (bool, error) {
	f.revoked = append(f.revoked, h)
	return true, nil
}
func (f *flowRec) Status(_ context.Context, h usecase.ConnectionHolderRef) ([]usecase.ConnectionRecord, error) {
	return f.status[h], nil
}

// sessions resolves the one session it holds, its participants by subject.
type sessions struct{ s domain.Session }

// SessionIn models usecase.Callers.SessionIn: another app's session is not found.
func (s sessions) SessionIn(ctx context.Context, app, id string) (domain.Caller, error) {
	if id != s.s.ID || app != s.s.App {
		return domain.Caller{}, domain.NotFound("session", id)
	}
	return domain.SessionCaller(domain.IdentityFrom(ctx), s.s), nil
}

func connFixture(t *testing.T) (*flowRec, usecase.AuthorizeConnection, usecase.ReadConnections, usecase.RevokeConnection) {
	t.Helper()
	cat := catmem.New()
	catalogtest.Publish(t, cat, "support", json.RawMessage(connManifest), []byte("js"))
	s := domain.Session{ID: "s1", App: "support", Partition: "acme", Participants: []domain.Participant{
		{ID: "p1", Role: "user", Subject: "alice", JoinedAt: time.Unix(1, 0)},
		{ID: "p2", Role: "admin", Subject: "carol", JoinedAt: time.Unix(1, 0)},
	}}
	f := &flowRec{status: map[usecase.ConnectionHolderRef][]usecase.ConnectionRecord{}}
	callers := sessions{s}
	return f, usecase.AuthorizeConnection{Catalog: cat, Callers: callers, Flow: f}, usecase.ReadConnections{Catalog: cat, Callers: callers, Flow: f},
		usecase.RevokeConnection{Catalog: cat, Callers: callers, Flow: f}
}

func callerAt(id domain.Identity) (context.Context, domain.Caller) {
	return domain.WithIdentity(context.Background(), id), domain.AppCaller(id, "support")
}

var (
	aliceID = domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer, Scopes: []string{domain.ScopeSessionsWrite}}
	carolID = domain.Identity{Subject: "carol", Audience: domain.AudienceCustomer, Scopes: []string{domain.ScopeSessionsWrite}}
	adminID = domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminWrite, domain.ScopeAdminRead}}
)

// Who holds an authorization (docs/2026-11-10-design-connections.md §4, §7): the
// caller's own subject for a participant's connection, the app for an
// admin's, the session's partition for a member of the declared role.
func TestAuthorizeConnectionPicksTheHolder(t *testing.T) {
	f, auth, _, _ := connFixture(t)
	ctx, c := callerAt(aliceID)
	_, err := auth.Do(ctx, c, usecase.AuthorizeConnectionCmd{App: "support", Name: "jira"})
	require.NoError(t, err)
	_, err = auth.Do(ctx, c, usecase.AuthorizeConnectionCmd{App: "support", Name: "jira", Session: "s1", ReturnTo: "https://app.example"})
	require.NoError(t, err)
	actx, ac := callerAt(adminID)
	_, err = auth.Do(actx, ac, usecase.AuthorizeConnectionCmd{App: "support", Name: "repo"})
	require.NoError(t, err)
	cctx, cc := callerAt(carolID)
	_, err = auth.Do(cctx, cc, usecase.AuthorizeConnectionCmd{App: "support", Name: "team", Session: "s1"})
	require.NoError(t, err)
	_, err = auth.Do(actx, ac, usecase.AuthorizeConnectionCmd{App: "support", Name: "either", Holder: "app"})
	require.NoError(t, err)

	require.Len(t, f.authorized, 5)
	assert.Equal(t, usecase.ConnectionHolderRef{App: "support", Kind: domain.HolderParticipant, Key: "alice"}, f.authorized[0].Holder)
	assert.Equal(t, "atlassian", f.authorized[0].Decl.Provider)
	assert.Equal(t, "s1", f.authorized[1].Session)
	assert.Equal(t, "https://app.example", f.authorized[1].ReturnTo)
	assert.Equal(t, usecase.ConnectionHolderRef{App: "support", Kind: domain.HolderApp}, f.authorized[2].Holder)
	assert.Equal(t, usecase.ConnectionHolderRef{App: "support", Kind: domain.HolderPartition, Key: "acme"}, f.authorized[3].Holder)
	assert.Equal(t, domain.HolderApp, f.authorized[4].Holder.Kind)
}

func TestAuthorizeConnectionRefusals(t *testing.T) {
	f, auth, _, _ := connFixture(t)
	ctx, c := callerAt(aliceID)
	for name, cmd := range map[string]usecase.AuthorizeConnectionCmd{
		"not.declared": {App: "support", Name: "wiki"},
		"auth.app":     {App: "support", Name: "repo"},
		"req.holder":   {App: "support", Name: "jira", Holder: "app"},
		"req.session":  {App: "support", Name: "team"},
		"auth.role":    {App: "support", Name: "team", Session: "s1"},
		"not.session":  {App: "support", Name: "jira", Session: "s9"},
		"not.app":      {App: "billing", Name: "jira"},
	} {
		_, err := auth.Do(ctx, c, cmd)
		require.Error(t, err, name)
		switch name[:3] {
		case "not":
			assert.True(t, domain.HasCode(err, "not_found"), "%s: %v", name, err)
		case "aut":
			assert.True(t, domain.HasCode(err, "auth"), "%s: %v", name, err)
		case "req":
			assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
		}
	}
	anon := domain.Anonymous()
	actx, ac := callerAt(anon)
	_, err := auth.Do(actx, ac, usecase.AuthorizeConnectionCmd{App: "support", Name: "jira"})
	assert.True(t, domain.HasCode(err, "auth"), "an anonymous caller names its session: %v", err)
	bob := domain.Identity{Subject: "bob", Audience: domain.AudienceCustomer}
	bctx, bc := callerAt(bob)
	_, err = auth.Do(bctx, bc, usecase.AuthorizeConnectionCmd{App: "support", Name: "jira", Session: "s1"})
	assert.True(t, domain.HasCode(err, "auth"), "not a participant of the session: %v", err)
	assert.Empty(t, f.authorized, "nothing reached the flow")
}

// The listing is the holder's declared connections with their status.
func TestReadConnections(t *testing.T) {
	f, _, read, revoke := connFixture(t)
	alice := usecase.ConnectionHolderRef{App: "support", Kind: domain.HolderParticipant, Key: "alice"}
	exp := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	f.status[alice] = []usecase.ConnectionRecord{{Name: "jira", Provider: "atlassian", Scopes: []string{"read:jira-work"}, ObtainedAt: exp.Add(-time.Hour), ExpiresAt: exp, Refreshable: true}}
	ctx, c := callerAt(aliceID)
	got, err := read.Do(ctx, c, usecase.ReadConnectionsQuery{App: "support"})
	require.NoError(t, err)
	assert.Equal(t, domain.HolderParticipant, got.Holder)
	require.Len(t, got.Connections, 2, "jira and either: the participant's")
	assert.Equal(t, "either", got.Connections[0].Name)
	assert.False(t, got.Connections[0].Connected)
	assert.Equal(t, "jira", got.Connections[1].Name)
	assert.True(t, got.Connections[1].Connected)
	assert.True(t, got.Connections[1].ExpiresAt.Equal(exp))
	assert.True(t, got.Connections[1].Refresh, "a refresh token is held: the fact, never the token")
	assert.False(t, got.Connections[0].Refresh, "not connected: none held")

	actx, ac := callerAt(adminID)
	got, err = read.Do(actx, ac, usecase.ReadConnectionsQuery{App: "support", Holder: "app"})
	require.NoError(t, err)
	assert.Len(t, got.Connections, 2, "repo and either: the app's")
	_, err = read.Do(ctx, c, usecase.ReadConnectionsQuery{App: "support", Holder: "app"})
	assert.True(t, domain.HasCode(err, "auth"), "%v", err)

	out, err := revoke.Do(ctx, c, usecase.RevokeConnectionCmd{App: "support", Name: "jira"})
	require.NoError(t, err)
	assert.True(t, out.AtProvider)
	assert.Equal(t, []usecase.ConnectionHolderRef{alice}, f.revoked)
}

// What the app declares (GET /v1/apps/{app}/connections/declared): every
// connection of its latest release, by name, with its recipe, its holders
// in order, its scopes and its role; no holder is resolved, so a front end
// renders its connect buttons before any session.
func TestReadDeclaredConnections(t *testing.T) {
	cat := catmem.New()
	catalogtest.Publish(t, cat, "support", json.RawMessage(connManifest), []byte("js"))
	read := usecase.ReadDeclaredConnections{Catalog: cat}
	got, err := read.Do(domain.WithIdentity(context.Background(), aliceID), "support")
	require.NoError(t, err)
	assert.Equal(t, "support", got.App)
	assert.Equal(t, []usecase.DeclaredConnection{
		{Name: "either", Provider: "google", As: []domain.ConnectionHolder{domain.HolderParticipant, domain.HolderApp}, Scopes: []string{}},
		{Name: "jira", Provider: "atlassian", As: []domain.ConnectionHolder{domain.HolderParticipant}, Scopes: []string{"read:jira-work"}},
		{Name: "repo", Provider: "github", As: []domain.ConnectionHolder{domain.HolderApp}, Scopes: []string{}},
		{Name: "team", Provider: "microsoft", As: []domain.ConnectionHolder{domain.HolderPartition}, Scopes: []string{}, Role: "admin"},
	}, got.Connections)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"as":["participant","app"]`)

	_, err = read.Do(context.Background(), "nope")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}
