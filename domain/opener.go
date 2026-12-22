package domain

// The opener of a session (docs/model.md §7.1, K-65). An open records its
// creator as participant p1; what a repeat of the open, and a read of the
// session's external id, ask is whether the caller is that creator. One
// derivation serves both: OpenerSeat is what the open writes for an identity
// and what a repeat compares with, so an open and its own repeat always agree.

// CreatorParticipantID is the id of the participant whose arrival made the
// session (the creator joins as p1).
const CreatorParticipantID = "p1"

// OpenerSeat is the subject and audience the open records for the identity
// that opens session sessionID: the identity's own, and for an anonymous
// caller (whose subject is the same for everyone) the session token's subject
// and the anonymous audience. A person a service acted for is recorded as the
// person (Identity.Subject; the service is in Actor, which the record does not
// keep), so "S for P" and "P" repeat each other's open, and "S for P2" is
// another caller.
func OpenerSeat(id Identity, sessionID string) (subject string, audience Audience) {
	if id.IsAnonymous() {
		return SessionTokenSubject(sessionID), AudienceAnonymous
	}
	return id.Subject, id.Audience
}

// OpenedBy says id is the creator the session's open recorded: an anonymous
// caller for a session whose creator is anonymous, an identified one for the
// creator's subject. A service's own open and a schedule's firing are the
// service's (its subject), the A2A open its caller's.
func (s Session) OpenedBy(id Identity) bool {
	creator, ok := FindParticipant(s, CreatorParticipantID)
	if !ok {
		return false
	}
	subject, audience := OpenerSeat(id, s.ID)
	if subject == "" {
		return false
	}
	return creator.Subject == subject && (creator.Audience == AudienceAnonymous) == (audience == AudienceAnonymous)
}

// ReadsEveryExternalID says the caller is told any session's external id: an
// operator, or a service holding sessions:read_all, which already reads every
// session's ledger and participants (an app's own backend finds a customer's
// session by the app's key). A service without that scope is not one, and
// neither is anonymous. A call a service makes for a person (Delegated) is the
// person's own identity, audience and scopes, with the service only in
// Actor, so it is judged as the person (identity.go, Delegated).
func (c Caller) ReadsEveryExternalID() bool {
	return c.Kind == CallerOperator || c.Kind == CallerService && c.Identity.HasScope(ScopeSessionsReadAll)
}

// SeesExternalID says the caller may be told session s's external id, and is
// answered a repeat of its open: its opener, or a caller who reads every
// external id (ReadsEveryExternalID). Anyone else, a later participant
// included, reads the session without it, since for an anonymous opener it is
// the only way back after the token expires. It is the one predicate: `existing`
// and every read of a session ask it.
func (c Caller) SeesExternalID(s Session) bool {
	return c.ReadsEveryExternalID() || s.OpenedBy(c.Identity)
}

// ErrExternalIDTaken is the refusal of an open whose external id names a
// session the caller did not open: it names nothing of that session.
func ErrExternalIDTaken() *Error {
	return Conflict(CodeDuplicate, "this external_id is already taken in this app").
		WithDetails(FieldDetail("external_id", "duplicate", "choose another external_id")).
		WithRetryable(false)
}
