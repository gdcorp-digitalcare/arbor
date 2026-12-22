package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// Participants (docs/model.md §4 "Participants"): join, leave, identify,
// list. Each change is decided in the roles' one seam (domain.Seats: the
// bundle's role declarations and the session's admission, at the edge),
// then made by the kernel's participant operation, which keeps only what
// must be atomic (a seat count, one present participant per subject). The
// roots that admit participants hear of it through their binding to the
// session's facts, in the same write.

// JoinParticipantCmd joins a session in a role. With no Subject the caller
// joins themselves (self-join: the role's join mode is self and the pinned
// settings admit the caller's audience to it); with a Subject a caller
// holding session.grant invites that identity (any join mode; Audience
// defaults to the first audience the settings admit to the role).
type JoinParticipantCmd = domain.JoinRequest

// JoinParticipant is the join use case.
type JoinParticipant struct {
	Coord interface {
		domain.Participants
	}
	Clock domain.Clock
	IDs   domain.IDGen
}

// JoinResult is a join's answer: the participant, and Repeated when the
// subject already held that seat and the row it holds is answered (a retry
// of a join that landed).
type JoinResult struct {
	Participant domain.Participant
	Repeated    bool
}

// Do runs the use case and answers the participant.
func (u JoinParticipant) Do(ctx context.Context, c domain.Caller, cmd JoinParticipantCmd) (domain.Participant, error) {
	res, err := u.Join(ctx, c, cmd)
	return res.Participant, err
}

// Join runs the use case. A subject already present in the same role, with
// the same audience and name, is a retry of a join that landed (the first
// attempt's answer lost): the row is answered, marked Repeated, and nothing
// is written. Another role, audience or name is still
// conflict.participant_present.
func (u JoinParticipant) Join(ctx context.Context, c domain.Caller, cmd JoinParticipantCmd) (JoinResult, error) {
	seats, err := seatsOf(c)
	if err != nil {
		return JoinResult{}, err
	}
	p, max, err := seats.Join(c, cmd)
	if err != nil {
		return JoinResult{}, err
	}
	for _, e := range seats.Session.Participants {
		if e.Present() && e.Subject == p.Subject && e.Role == p.Role && e.Audience == p.Audience && e.Name == p.Name {
			return JoinResult{Participant: e, Repeated: true}, nil
		}
	}
	p.JoinedAt = u.Clock.Now()
	// The row keeps the scopes of the identity that joined (model.md §4.1
	// "The identity a turn runs as"): the caller's when it joins itself; an
	// invitee's are unknown until they post (PostMessage refreshes them).
	if p.Subject == c.Identity.Subject {
		p.Scopes = domain.NormalizeScopes(c.Identity.Scopes)
	}
	joined, err := u.Coord.JoinParticipant(ctx, seats.Session.ID, p, max)
	return JoinResult{Participant: joined}, err
}

// LeaveParticipantCmd removes a participant: the participant themselves, or
// a caller holding session.grant.
type LeaveParticipantCmd struct {
	ParticipantID string
}

// LeaveParticipant is the leave use case. Leaving twice is not an error.
type LeaveParticipant struct {
	Coord interface {
		domain.Participants
	}
	Clock domain.Clock
	IDs   domain.IDGen
}

// Do runs the use case.
func (u LeaveParticipant) Do(ctx context.Context, c domain.Caller, cmd LeaveParticipantCmd) (domain.Participant, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Participant{}, err
	}
	if err := domain.SeatsOf(session, domain.Manifest{}).Leave(c, cmd.ParticipantID); err != nil {
		return domain.Participant{}, err
	}
	return u.Coord.LeaveParticipant(ctx, session.ID, cmd.ParticipantID, u.Clock.Now())
}

// IdentifyParticipantCmd gives an anonymous participant (the creator who
// opened the session with a session token) the identity they signed in
// with: same id and role, new subject and audience (model.md §4; this is
// what session.promote was). Two callers may do it:
//   - the signed-in person themselves (Subject empty): the caller's
//     identity is the new one, and Proof is the identity the protocol
//     verified from the session token the anonymous participant holds; its
//     subject must be the participant's;
//   - a caller holding session.grant (an application's backend) naming Subject
//     and Audience.
type IdentifyParticipantCmd = domain.IdentifyRequest

// IdentifyParticipant is the identify use case. It is idempotent on the
// same subject; a participant identified as someone else is
// conflict.session_principal.
type IdentifyParticipant struct {
	Coord interface {
		domain.Participants
	}
	Clock domain.Clock
	IDs   domain.IDGen
}

// Do runs the use case.
func (u IdentifyParticipant) Do(ctx context.Context, c domain.Caller, cmd IdentifyParticipantCmd) (domain.Participant, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Participant{}, err
	}
	subject, audience, err := domain.SeatsOf(session, domain.Manifest{}).Identify(c, cmd)
	if err != nil {
		return domain.Participant{}, err
	}
	// The participant takes the scopes of the identity it becomes when that
	// is the caller (the person signing in). A grant holder naming the
	// subject does not speak for its scopes: the row's stand when the
	// subject is already the participant's, none otherwise, until the
	// person posts (PostMessage).
	var scopes []string
	if subject == c.Identity.Subject && !c.Identity.IsDelegated() {
		scopes = c.Identity.Scopes
	} else if before, ok := domain.FindParticipant(session, cmd.ParticipantID); ok && before.Subject == subject {
		scopes = before.Scopes
	}
	return u.Coord.IdentifyParticipant(ctx, session.ID, cmd.ParticipantID, subject, audience, scopes, u.Clock.Now())
}

// seatsOf is the caller's session's seats: the session and the manifest it
// pins.
func seatsOf(c domain.Caller) (domain.Seats, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Seats{}, err
	}
	m, err := sessionManifest(session)
	if err != nil {
		return domain.Seats{}, err
	}
	return domain.SeatsOf(session, m), nil
}

// ListParticipants is everyone who joined the session, present or left, in
// id order, to a caller who may read the session.
type ListParticipants struct {
}

// Do runs the query.
func (u ListParticipants) Do(ctx context.Context, c domain.Caller) ([]domain.Participant, error) {
	session, err := callerSession(c)
	if err != nil {
		return nil, err
	}
	if !c.May(domain.ActionRead) {
		return nil, c.Refuse("no read grant on this session")
	}
	if session.Participants == nil {
		return []domain.Participant{}, nil
	}
	return c.ParticipantsRead(session.Participants), nil
}

// sessionManifest is the tree the session pinned (domain.Definition): a
// session's use cases read it from the session, never from the catalog.
func sessionManifest(session domain.Session) (domain.Manifest, error) {
	return domain.ManifestOf(session)
}
