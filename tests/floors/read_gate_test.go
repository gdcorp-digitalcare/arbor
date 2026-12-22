package floors_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A participant reads a root only if its gate admits their role
// (docs/2026-11-06-design-exposure.md D3: the post path's rule, now the read
// side's too). The app below has a desk the customers talk to, a staff room
// only staff talk to (a singleton) and a staff queue (an instanced root, one
// instance per staff member). A customer's read of the session, on every
// surface a participant has, carries nothing of the staff room or the queue:
// not a reply it sent to everyone, not a staff member's post it echoed, not
// the rows of its actors.
const readGateAppTS = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk').receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    ctx.emit('reply', { text: 'desk-reply-marker ' + m.body.text });
  }
}).participants(['customer']);

const staffroom = actor('staffroom').receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    ctx.emit('reply', { text: 'staffroom-reply-marker ' + m.body.text });
  }
}).participants(['staff']);

const staffqueue = actor('staffqueue').receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    ctx.emit('reply', { text: 'staffqueue-reply-marker ' + m.body.text });
  }
}).participants(['staff']).instance('participant');

export default bundle({
  app: 'readgate',
  roots: [desk, staffroom, staffqueue],
  session: { roles: {
    customer: { max: 4, principal: true },
    staff: { max: 4 },
    auditor: { max: 2, may: ['ledger.read'] },
    observer: { max: 2 },
  }, exposed: [desk, staffroom, staffqueue] },
});
`

// staffMarkers are what only a staff member may read: what the staff room
// and the staff queue said to everyone, and the staff member's own post as
// they echoed it.
var staffMarkers = []string{"staffroom-reply-marker", "staffqueue-reply-marker", "staff-post-marker", "queue-post-marker"}

type readGateFixture struct {
	n                          *arbortest.Node
	app, sid                   string
	ana, sam, audrey, operator arbortest.Caller
	staffroom, queue, desk     string // agent ids
}

func newReadGateFixture(t *testing.T) *readGateFixture {
	t.Helper()
	n := arbortest.New(t)
	f := &readGateFixture{n: n}
	f.app = n.Publish(fstest.MapFS{"app.ts": {Data: []byte(readGateAppTS)}})
	n.PutSettings(domain.AppSettings{App: f.app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience("customer"), domain.AdmitAudience(domain.AudienceService)},
		"staff":    {domain.AdmitAudience("staff")},
		"auditor":  {domain.AdmitAudience("auditor")},
		"observer": {domain.AdmitAudience("observer")},
	}})
	f.ana, f.sam, f.audrey = n.Identity("ana", "customer"), n.Identity("sam", "staff"), n.Identity("audrey", "auditor")
	f.operator = n.Identity("ops", domain.AudienceEmployee)
	f.sid = n.Open(f.app, nil).Session.ID
	for role, c := range map[string]arbortest.Caller{"customer": f.ana, "staff": f.sam, "auditor": f.audrey} {
		_, err := arbortest.CallAs(c.Context(n.Ctx), n.App.JoinParticipant.Coord, f.sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: role})
		require.NoError(t, err, "%s joins as %s", c.Subject, role)
	}
	n.Say(f.sid, "desk", "desk-post-marker", f.ana)
	n.Say(f.sid, "staffroom", "staff-post-marker", f.sam)
	n.Say(f.sid, "staffqueue", "queue-post-marker", f.sam)
	n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		text := arbortest.Dump(r)
		for _, m := range append([]string{"desk-reply-marker"}, staffMarkers...) {
			if !strings.Contains(text, m) {
				return false
			}
		}
		return true
	})
	agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, f.sid)
	require.NoError(t, err)
	for _, a := range agents {
		switch {
		case a.ParentID != "":
		case a.Template() == "desk":
			f.desk = a.ID
		case a.Template() == "staffroom":
			f.staffroom = a.ID
		case a.Template() == "staffqueue":
			f.queue = a.ID
		}
	}
	require.NotEmpty(t, f.desk)
	require.NotEmpty(t, f.staffroom)
	require.NotEmpty(t, f.queue)
	return f
}

func (f *readGateFixture) path(rest string) string {
	return "/v1/apps/" + f.app + "/sessions/" + f.sid + rest
}

// noStaff asserts body carries nothing a customer may not read.
func (f *readGateFixture) noStaff(t *testing.T, what, body string) {
	t.Helper()
	for _, m := range staffMarkers {
		assert.NotContains(t, body, m, "%s: a customer reads %s", what, m)
	}
	for name, id := range map[string]string{"the staff room": f.staffroom, "the staff queue": f.queue} {
		assert.NotContains(t, body, id, "%s: a customer reads the row of %s", what, name)
	}
}

// customerReads is every read of a participant a session has, as the
// customer, held to the rule: the outbox, the session and its forest, the
// views, a root's own read and the tails.
func (f *readGateFixture) customerReads(t *testing.T) {
	t.Helper()
	n, tok := f.n, f.ana.Token

	code, body := arbortest.HTTPGet(t, n, f.path("/outbox"), tok)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "desk-reply-marker", "the customer reads the desk's reply")
	f.noStaff(t, "outbox", body)

	for _, rest := range []string{"", "/view/overview", "/view/topology", "/view/topology/actors/staffroom", "/view/topology/actors/staffqueue", "/participants"} {
		code, body = arbortest.HTTPGet(t, n, f.path(rest), tok)
		f.noStaff(t, "GET "+rest+" ("+http.StatusText(code)+")", body)
	}

	// the staff's roots are not the customer's to open, read or tail
	for _, rest := range []string{"/roots/staffroom", "/roots/staffqueue", "/roots/staffroom/events", "/roots/staffqueue/events",
		"/agents/" + f.staffroom + "/events", "/agents/" + f.queue + "/events"} {
		code, body = readFor(t, n, f.path(rest), tok)
		assert.GreaterOrEqual(t, code, 400, "GET %s: a customer reads a root whose gate does not admit them (%d)", rest, code)
		f.noStaff(t, "GET "+rest, body)
	}
	code, _ = readFor(t, n, f.path("/roots/staffroom/events?follow=true"), tok)
	assert.GreaterOrEqual(t, code, 400, "a customer follows the staff room")

	// the ledger and the activity are the ledger readers' alone
	for _, rest := range []string{"/view/ledger", "/view/activity", "/ledger"} {
		code, body = arbortest.HTTPGet(t, n, f.path(rest), tok)
		assert.Equal(t, http.StatusForbidden, code, "GET %s as a customer: %s", rest, body)
		f.noStaff(t, "GET "+rest, body)
	}

	// what the customer reads is still there
	code, body = readFor(t, n, f.path("/roots/desk"), tok)
	assert.Equal(t, http.StatusOK, code, body)
}

func TestACustomerReadsNothingOfARootWhoseGateDoesNotAdmitThem(t *testing.T) {
	f := newReadGateFixture(t)
	f.customerReads(t)
}

func TestACustomerReadsNothingOfAnArchivedSessionsStaffRoots(t *testing.T) {
	f := newReadGateFixture(t)
	svc := arbortest.Caller{Identity: arbortest.Service}
	arbortest.CloseAndWait(t, f.n, f.sid, svc)
	_, err := arbortest.ArchiveAs(svc.Context(f.n.Ctx), f.n.App, f.sid)
	require.NoError(t, err)
	code, body := arbortest.HTTPGet(t, f.n, f.path("/outbox"), f.ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "desk-reply-marker", "the archived outbox still reads the desk's reply")
	f.noStaff(t, "archived outbox", body)
	for _, rest := range []string{"", "/view/overview", "/view/topology"} {
		code, body = arbortest.HTTPGet(t, f.n, f.path(rest), f.ana.Token)
		f.noStaff(t, "archived GET "+rest+" ("+http.StatusText(code)+")", body)
	}
	for _, rest := range []string{"/roots/staffroom", "/roots/staffqueue"} {
		code, body = readFor(t, f.n, f.path(rest), f.ana.Token)
		assert.GreaterOrEqual(t, code, 400, "archived GET %s as a customer (%d)", rest, code)
		f.noStaff(t, "archived GET "+rest, body)
	}
}

// The same rule the other way: staff do not read the desk, whose gate admits
// customers only, in the outbox, the forest or as a root.
func TestAStaffMemberReadsNothingOfTheDesk(t *testing.T) {
	f := newReadGateFixture(t)
	code, body := arbortest.HTTPGet(t, f.n, f.path("/outbox"), f.sam.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, "desk-reply-marker")
	assert.NotContains(t, body, "desk-post-marker")
	code, body = arbortest.HTTPGet(t, f.n, f.path(""), f.sam.Token)
	require.Equal(t, http.StatusOK, code, body)
	var got struct {
		Agents []struct{ ID string }
	}
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	for _, a := range got.Agents {
		assert.NotEqual(t, f.desk, a.ID, "the desk's row in staff's forest")
	}
	code, _ = readFor(t, f.n, f.path("/roots/desk"), f.sam.Token)
	assert.GreaterOrEqual(t, code, 400)
}

// The rows that must not change: whom a gate admits reads what they read
// before, and the operator and a ledger reader read every root.
func TestWhomAGateAdmitsReadsItsRootAsBefore(t *testing.T) {
	f := newReadGateFixture(t)

	code, body := arbortest.HTTPGet(t, f.n, f.path("/outbox"), f.sam.Token)
	require.Equal(t, http.StatusOK, code, body)
	for _, m := range []string{"staffroom-reply-marker", "staffqueue-reply-marker"} {
		assert.Contains(t, body, m, "staff reads %s", m)
	}
	for _, rest := range []string{"/roots/staffroom", "/roots/staffqueue"} {
		code, body = readFor(t, f.n, f.path(rest), f.sam.Token)
		assert.Equal(t, http.StatusOK, code, "staff reads %s: %s", rest, body)
	}
	code, _ = readFor(t, f.n, f.path("/roots/staffroom/events"), f.sam.Token)
	assert.Equal(t, http.StatusOK, code, "staff tails the staff room")

	code, body = arbortest.HTTPGet(t, f.n, f.path("/outbox"), f.ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "desk-reply-marker", "the customer reads the desk")
	code, body = readFor(t, f.n, f.path("/roots/desk"), f.ana.Token)
	assert.Equal(t, http.StatusOK, code, "the customer reads the desk root: %s", body)

	for name, c := range map[string]arbortest.Caller{"the operator": f.operator, "a ledger reader": f.audrey} {
		code, body = arbortest.HTTPGet(t, f.n, f.path("/outbox"), c.Token)
		require.Equal(t, http.StatusOK, code, body)
		for _, m := range append([]string{"desk-reply-marker"}, staffMarkers[:2]...) {
			assert.Contains(t, body, m, "%s reads %s", name, m)
		}
		code, body = arbortest.HTTPGet(t, f.n, f.path("/view/ledger"), c.Token)
		assert.Equal(t, http.StatusOK, code, "%s reads the ledger view: %s", name, body)
		assert.Contains(t, body, "staffroom-reply-marker", name)
		code, body = arbortest.HTTPGet(t, f.n, f.path("/view/activity"), c.Token)
		assert.Equal(t, http.StatusOK, code, "%s reads the activity view: %s", name, body)
		code, body = arbortest.HTTPGet(t, f.n, f.path(""), c.Token)
		require.Equal(t, http.StatusOK, code, body)
		assert.Contains(t, body, f.staffroom, "%s sees the staff room in the forest", name)
		assert.Contains(t, body, f.queue, "%s sees the staff queue in the forest", name)
	}
}

// The premise of the rule: a root's gate turns into grants once, at the open,
// keyed by role (usecase.participantGrants: post and tail on each exposed
// root for each role it admits), and a join gives a seat in a role without
// touching them. So a participant who joins an open session later reads what
// its role's gate admits, and a role no gate admits reads no root.
func TestAParticipantWhoJoinsLaterReadsWhatItsRolesGateAdmits(t *testing.T) {
	f := newReadGateFixture(t)
	join := func(subject string, aud domain.Audience, role string) arbortest.Caller {
		c := f.n.Identity(subject, aud)
		_, err := arbortest.CallAs(c.Context(f.n.Ctx), f.n.App.JoinParticipant.Coord, f.sid, "", f.n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: role})
		require.NoError(t, err, "%s joins as %s", subject, role)
		return c
	}
	cy, sue, olly := join("cy", "customer", "customer"), join("sue", "staff", "staff"), join("olly", "observer", "observer")

	read := func(c arbortest.Caller, rest string) (int, string) {
		code, body := readFor(t, f.n, f.path(rest), c.Token)
		return code, body
	}
	code, body := read(cy, "/outbox")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "desk-reply-marker", "a late customer reads the desk")
	f.noStaff(t, "a late customer's outbox", body)
	code, _ = read(cy, "/roots/desk")
	assert.Equal(t, http.StatusOK, code)
	code, _ = read(cy, "/roots/staffroom")
	assert.GreaterOrEqual(t, code, 400)

	code, body = read(sue, "/outbox")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "staffroom-reply-marker", "a late staff member reads the staff room")
	assert.NotContains(t, body, "desk-reply-marker")
	code, _ = read(sue, "/roots/staffroom")
	assert.Equal(t, http.StatusOK, code)
	code, _ = read(sue, "/roots/desk")
	assert.GreaterOrEqual(t, code, 400)

	code, body = read(olly, "/outbox")
	require.Equal(t, http.StatusOK, code, body)
	f.noStaff(t, "an observer's outbox", body)
	assert.NotContains(t, body, "desk-reply-marker", "a role no gate admits reads no root")
	for _, root := range []string{"desk", "staffroom"} {
		code, _ = read(olly, "/roots/"+root)
		assert.GreaterOrEqual(t, code, 400, root)
	}
}
