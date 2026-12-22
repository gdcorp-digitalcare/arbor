package floors_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The read rule holds for every kind of caller the gate admits, not only an
// audience's: an anonymous caller on its minted session token, and a
// participant whose role comes from an attribute ({attr, value}), each read
// the root they post to, and nothing of the root their gate does not admit.

// An anonymous caller, admitted to the customer role, opens a session
// through the ingress, posts to the desk and reads its reply on the session
// token; the staff room is not theirs to read.
func TestAnAnonymousCallerReadsTheRootItPostsTo(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(readGateAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceAnonymous)},
		"staff":    {domain.AdmitAudience("staff")},
		"auditor":  {domain.AdmitAudience("auditor")},
		"observer": {domain.AdmitAudience("observer")},
	}})
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", "", map[string]any{})
	require.Equal(t, http.StatusCreated, code, string(raw))
	var created struct {
		SessionID string `json:"session_id"`
		Token     string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(raw, &created))
	require.NotEmpty(t, created.Token, "an anonymous open mints a session token")
	sessions := "/v1/apps/" + app + "/sessions/" + created.SessionID

	sam := n.Identity("sam", "staff")
	_, err := arbortest.CallAs(sam.Context(n.Ctx), n.App.JoinParticipant.Coord, created.SessionID, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "staff"})
	require.NoError(t, err)
	n.Say(created.SessionID, "staffroom", "staff-post-marker", sam)

	code, raw = arbortest.HTTP(t, n, http.MethodPost, sessions+"/roots/desk/messages", created.Token, map[string]any{"payload": map[string]any{"text": "anon-post-marker"}})
	require.Less(t, code, 300, string(raw))
	n.WaitLedger(created.SessionID, func(r usecase.ReadLedgerResult) bool {
		text := arbortest.Dump(r)
		return strings.Contains(text, "desk-reply-marker anon-post-marker") && strings.Contains(text, "staffroom-reply-marker")
	})

	code, body := arbortest.HTTPGet(t, n, sessions+"/outbox", created.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "desk-reply-marker anon-post-marker", "the anonymous caller reads the desk it posts to")
	for _, m := range []string{"staffroom-reply-marker", "staff-post-marker"} {
		assert.NotContains(t, body, m, "the anonymous caller reads the staff room's %s", m)
	}
	code, body = arbortest.HTTPGet(t, n, sessions+"/roots/desk", created.Token)
	assert.Equal(t, http.StatusOK, code, body)
	code, body = arbortest.HTTPGet(t, n, sessions+"/roots/staffroom", created.Token)
	assert.Equal(t, http.StatusNotFound, code, body)
}

// A staff member whose role comes from an attribute (groups=staff, a
// managed identity's, on an audience no role admits by itself: never an
// operator's, who reads everything) reads the staff room it posts to, and
// not the desk.
func TestAParticipantAdmittedByAnAttributeReadsItsRoot(t *testing.T) {
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Auth = "users,jwt" }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(readGateAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience("customer"), domain.AdmitAudience(domain.AudienceService)},
		"staff":    {domain.AdmitAttr("groups", "staff")},
		"auditor":  {domain.AdmitAudience("auditor")},
		"observer": {domain.AdmitAudience("observer")},
	}})
	now := n.Clock.Now()
	dir := n.App.Stores.Directory
	require.NoError(t, dir.PutInvite(n.Ctx, directory.Invite{Code: "invite-attr-staff", Subject: "u_tess", Audience: "member",
		Attributes: map[string]string{"groups": "staff"}, CreatedBy: "ops", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, now))
	m, err := dir.RedeemInvite(n.Ctx, "invite-attr-staff", "Tess", now)
	require.NoError(t, err)
	tok, err := n.App.Issuer.MintIdentityToken(n.Ctx, m)
	require.NoError(t, err)

	ana := n.Identity("ana", "customer")
	sid := n.Open(app, nil).Session.ID
	sessions := "/v1/apps/" + app + "/sessions/" + sid
	_, err = arbortest.CallAs(ana.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "customer"})
	require.NoError(t, err)
	code, raw := arbortest.HTTP(t, n, http.MethodPost, sessions+"/participants", tok, map[string]any{"role": "staff"})
	require.Less(t, code, 300, "the attribute admits tess to staff: %s", raw)
	n.Say(sid, "desk", "desk-post-marker", ana)
	code, raw = arbortest.HTTP(t, n, http.MethodPost, sessions+"/roots/staffroom/messages", tok, map[string]any{"payload": map[string]any{"text": "attr-post-marker"}})
	require.Less(t, code, 300, string(raw))
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		text := arbortest.Dump(r)
		return strings.Contains(text, "staffroom-reply-marker attr-post-marker") && strings.Contains(text, "desk-reply-marker")
	})

	code, body := arbortest.HTTPGet(t, n, sessions+"/outbox", tok)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "staffroom-reply-marker attr-post-marker", "the attribute's staff member reads the staff room it posts to")
	for _, mk := range []string{"desk-reply-marker", "desk-post-marker"} {
		assert.NotContains(t, body, mk, "the staff member reads the desk's %s", mk)
	}
	code, body = arbortest.HTTPGet(t, n, sessions+"/roots/staffroom", tok)
	assert.Equal(t, http.StatusOK, code, body)
}
