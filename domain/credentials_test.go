package domain_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The holders that may serve an actor, in the declaration's order: a
// participant's only to an actor acting for one, a partition's only in a
// session placed in one, the app's always.
func TestCallerOfRecordHoldersInOrder(t *testing.T) {
	s := domain.Session{ID: "s1", App: "support", Partition: "acme", Participants: []domain.Participant{{ID: "p1", Subject: "okta|alice"}}}
	alice := domain.CallerOfRecordOf(s, domain.Agent{ID: "a1", Principal: domain.ParticipantPrincipal("p1")}, "call-1")
	assert.Equal(t, domain.CallerOfRecord{App: "support", Partition: "acme", Session: "s1", Agent: "a1", Principal: domain.ParticipantPrincipal("p1"),
		Subject: "okta|alice", CallID: "call-1"}, alice)
	shared := domain.CallerOfRecordOf(s, domain.Agent{ID: "a0"}, "")
	assert.Equal(t, domain.AppPrincipal(), shared.Principal, "the zero principal is the app's")
	unplaced := shared
	unplaced.Partition = ""

	all := domain.ConnectionDecl{Provider: "x", As: domain.ConnectionHolders{domain.HolderParticipant, domain.HolderPartition, domain.HolderApp}}
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderParticipant, domain.HolderPartition, domain.HolderApp}, alice.Holders(all))
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderPartition, domain.HolderApp}, shared.Holders(all))
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderApp}, unplaced.Holders(all))

	appFirst := domain.ConnectionDecl{Provider: "x", As: domain.ConnectionHolders{domain.HolderApp, domain.HolderParticipant}}
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderApp, domain.HolderParticipant}, alice.Holders(appFirst), "the declaration's order")

	person := domain.ConnectionDecl{Provider: "x"}
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderParticipant}, alice.Holders(person), "participant by default")
	assert.Empty(t, shared.Holders(person))

	gone := alice
	gone.Subject = "" // a participant the session no longer holds
	assert.Empty(t, gone.Holders(person))
}

// The refusal says what is wrong in the words the model reads, under
// auth.forbidden.
func TestConnectionPrincipalRefusal(t *testing.T) {
	shared := domain.CallerOfRecord{App: "support", Session: "s1", Principal: domain.AppPrincipal()}
	err := domain.ConnectionPrincipalRefusal("jira", shared, domain.ConnectionDecl{Provider: "x"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden))
	assert.Equal(t, "connection jira is a participant's: this actor acts for the app, not a participant; send the work to the participant's actor", domain.As(err).Reason)
	assert.False(t, domain.IsRetryable(err))

	err = domain.ConnectionPrincipalRefusal("team", shared, domain.ConnectionDecl{Provider: "x", As: domain.ConnectionHolders{domain.HolderPartition}, Role: "admin"})
	assert.Contains(t, domain.As(err).Reason, "in no partition")
}

// A credential and a hold never print what they carry.
func TestCredentialPrintsNoToken(t *testing.T) {
	c := domain.ConnectionCredential{Connection: "jira", Holder: domain.HolderParticipant, ActedFor: "okta|alice", Key: "okta|alice", Access: "tok-SECRET-1"}
	for _, s := range []string{fmt.Sprint(c), fmt.Sprintf("%v %+v %#v %s", c, c, c, c)} {
		assert.NotContains(t, s, "tok-SECRET-1")
	}
	assert.Equal(t, "Bearer tok-SECRET-1", c.Authorization())
	assert.Equal(t, "participant:okta|alice", c.HolderID())

	h := &domain.ConnectionHold{Connection: "jira", URL: "https://auth.example/authorize?state=STATE-1", Holder: domain.HolderParticipant, To: domain.CallAddressee{Participant: "p1"}}
	assert.NotContains(t, h.Error(), "STATE-1")
	assert.Contains(t, h.Error(), "participant p1")
}
