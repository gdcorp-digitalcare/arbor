package floors_test

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
)

// Another participant's subject and audience are the operator's record
// (the participant_joined, participant_left and participant_identified
// facts, the participants list and the session's rows carry them): a
// participant who is not an operator reads their own, never another's.
// ana is a customer; sam (staff) and audrey (auditor, who holds
// ledger.read) are the others, each with a subject and an audience that
// appear nowhere else in what ana may read.

// othersIdentity is what ana must never read: sam's and audrey's subjects
// and audiences as the wire spells them.
var othersIdentity = []string{
	`"subject":"sam"`, `"subject": "sam"`, `"audience":"staff"`, `"audience": "staff"`,
	`"subject":"audrey"`, `"subject": "audrey"`, `"audience":"auditor"`, `"audience": "auditor"`,
	`"sam"`, `"audrey"`,
	// not the bare "auditor": it is audrey's role as well as her audience,
	// and a role is everyone's to read ({participant, role, name}); her
	// audience is held by `"audience":"auditor"` above
}

func noOthersIdentity(t *testing.T, what, body string) {
	t.Helper()
	for _, m := range othersIdentity {
		assert.NotContains(t, body, m, "%s: a customer reads another participant's identity (%s)\n%s", what, m, body)
	}
}

// boundedSSE reads the stream at path as token until stop says the body so
// far is enough or the hang guard (10s) lapses; it answers the status and
// the frames read.
func boundedSSE(t *testing.T, n *arbortest.Node, path, token string, stop func(string) bool) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(n.Ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	var b strings.Builder
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		b.WriteString(sc.Text())
		b.WriteByte('\n')
		if stop(b.String()) {
			break
		}
	}
	return res.StatusCode, b.String()
}

// The outbox, read once and followed: the join facts of the others.
func TestACustomerReadsNoOtherParticipantsIdentityOnTheOutbox(t *testing.T) {
	f := newReadGateFixture(t)
	tok := f.ana.Token

	code, body := arbortest.HTTPGet(t, f.n, f.path("/outbox"), tok)
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, "participant_joined", "the join facts are on the outbox: the test reads what is served")
	t.Logf("outbox as served to ana:\n%s", body)
	noOthersIdentity(t, "outbox", body)

	// the follow (arbor session follow): the same entries live
	code, frames := boundedSSE(t, f.n, f.path("/outbox?follow=true&poll=50ms"), tok, func(s string) bool {
		return strings.Count(s, "participant_joined") >= 3 && strings.Contains(s, "desk-reply-marker")
	})
	require.Equal(t, http.StatusOK, code, frames)
	require.Contains(t, frames, "participant_joined")
	t.Logf("outbox follow as served to ana:\n%s", frames)
	noOthersIdentity(t, "outbox follow", frames)
}

// A leave lands on the outbox as a fact too (participant_left).
func TestACustomerReadsNoOtherParticipantsIdentityOnALeave(t *testing.T) {
	f := newReadGateFixture(t)
	n := f.n

	// sam leaves (an identify is a session.grant holder's, or an anonymous
	// participant's: not reachable from this fixture's callers)
	pid := participantIDOf(t, f, "sam")
	code, raw := arbortest.HTTP(t, n, http.MethodDelete, f.path("/participants/"+pid), f.sam.Token, nil)
	require.Less(t, code, 300, string(raw))

	code, body := arbortest.HTTPGet(t, n, f.path("/outbox"), f.ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	t.Logf("outbox as served to ana after sam left:\n%s", body)
	assert.Contains(t, body, "participant_left", "the leave is a fact on the outbox")
	noOthersIdentity(t, "outbox after a leave", body)
}

// The participants list and the session row.
func TestACustomerReadsNoOtherParticipantsIdentityInTheListOrTheSession(t *testing.T) {
	f := newReadGateFixture(t)
	for _, rest := range []string{"/participants", ""} {
		code, body := arbortest.HTTPGet(t, f.n, f.path(rest), f.ana.Token)
		require.Equal(t, http.StatusOK, code, body)
		t.Logf("GET %q as served to ana:\n%s", rest, body)
		noOthersIdentity(t, "GET "+rest, body)
	}
}

// The views a participant reaches, and the ledger readers' surfaces, which
// are refused outright.
func TestACustomerReadsNoOtherParticipantsIdentityInTheViewsOrTheLedger(t *testing.T) {
	f := newReadGateFixture(t)
	for _, rest := range []string{"/view/overview", "/view/topology", "/view/topology/actors/desk", "/roots/desk"} {
		code, body := readFor(t, f.n, f.path(rest), f.ana.Token)
		t.Logf("GET %s as served to ana (%d):\n%s", rest, code, body)
		noOthersIdentity(t, "GET "+rest, body)
	}
	for _, rest := range []string{"/view/chat", "/view/ledger", "/view/activity", "/ledger", "/logs", "/costs"} {
		code, body := arbortest.HTTPGet(t, f.n, f.path(rest), f.ana.Token)
		assert.Equal(t, http.StatusForbidden, code, "GET %s as a customer: %s", rest, body)
		noOthersIdentity(t, "GET "+rest, body)
	}
	// the root's tail, a bounded read of what it replays
	code, frames := boundedSSE(t, f.n, f.path("/roots/desk/events"), f.ana.Token, func(s string) bool { return strings.Contains(s, "desk-reply-marker") })
	assert.Equal(t, http.StatusOK, code, frames)
	t.Logf("desk tail as served to ana:\n%s", frames)
	noOthersIdentity(t, "desk tail", frames)
}

// An operator reads the record whole: the control for the tests above.
func TestAnOperatorReadsTheIdentitiesTheRecordHolds(t *testing.T) {
	f := newReadGateFixture(t)
	code, body := arbortest.HTTPGet(t, f.n, f.path("/outbox"), f.operator.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"subject":"sam"`, "the record works for an operator")
	assert.Contains(t, body, `"audience":"staff"`)
}

func participantIDOf(t *testing.T, f *readGateFixture, subject string) string {
	t.Helper()
	s, err := f.n.App.Stores.Coord.GetSession(f.n.Ctx, f.sid)
	require.NoError(t, err)
	for _, p := range s.Participants {
		if p.Subject == subject {
			return p.ID
		}
	}
	t.Fatalf("no participant %s", subject)
	return ""
}
