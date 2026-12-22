package domain

import "fmt"

// Roles (docs/2026-10-04-design-access.md §2 "Roles", part 4c): a bundle declares its
// roles (the seats: how many may hold one, who may take one and how; and
// what each may do), and the edge enforces them in one seam when someone
// joins, leaves or is admitted. The kernel keeps a participant and its role
// as a label (Participants.JoinParticipant, LeaveParticipant,
// IdentifyParticipant); the one rule it keeps is what must be atomic under
// concurrency: a seat count (max present in a role) and one present
// participant per subject (PlanJoin, PlanIdentify). Everything else about a
// role is here, decided before the kernel is asked.

// Seats is a session's roles as the edge enforces them: the manifest's
// declarations joined with the admission the session pinned (RoleAdmits).
type Seats struct {
	Session  Session
	Manifest Manifest
}

// SeatsOf is the session's seats.
func SeatsOf(s Session, m Manifest) Seats { return Seats{Session: s, Manifest: m} }

// JoinRequest is a request for a seat: the role, and Subject (with its
// Audience) when a grant holder invites someone (empty: the caller joins
// themselves); Name is a display name.
type JoinRequest struct {
	Role     string
	Subject  string
	Audience Audience
	Name     string
}

// Join decides a request for a seat for caller c: the participant to add
// (no id yet) and the role's max for the kernel's atomic seat count. A
// self-join needs a signed-in caller, a role joined by the caller
// themselves (self), and an admission entry matching the caller (by
// audience or attribute; the caller's own audience only); an invitation
// needs session.grant and an audience the inviter may hand out (the first
// the role admits when none is named).
func (r Seats) Join(c Caller, req JoinRequest) (Participant, int, error) {
	if req.Role == "" {
		return Participant{}, 0, Invalid("role is required", FieldDetail("role", "required", "name the role to join"))
	}
	role, ok := r.Manifest.ParticipantRoles()[req.Role]
	if !ok {
		return Participant{}, 0, Invalid("unknown role", FieldDetail("role", "unknown_role", fmt.Sprintf("the app declares no role %q", req.Role)))
	}
	admitted := RoleAdmits(r.Session, r.Manifest)[req.Role]
	p := Participant{Role: req.Role, Name: req.Name}
	id := c.Identity
	if req.Subject == "" {
		if id.Subject == Anonymous().Subject || id.Subject == "" {
			return Participant{}, 0, id.Refusal(false, "an anonymous caller cannot join a session; be invited, or join signed in")
		}
		if role.JoinMode() != ParticipantJoinSelf {
			return Participant{}, 0, Forbidden(fmt.Sprintf("role %q is joined by invitation", req.Role))
		}
		if !AdmitsIdentity(admitted, id) {
			return Participant{}, 0, Forbidden(fmt.Sprintf("role %q admits neither audience %q nor an attribute the caller carries", req.Role, id.Audience))
		}
		if req.Audience != "" && req.Audience != id.Audience {
			return Participant{}, 0, Invalid("a self-join takes the caller's audience",
				FieldDetail("audience", "not_allowed", "omit audience, or name the caller's own"))
		}
		p.Subject, p.Audience = id.Subject, id.Audience
		if p.Name == "" {
			p.Name = id.Name // the caller's own name when the request names none
		}
		return p, role.Max, nil
	}
	if !c.Holds(ActionGrant) {
		return Participant{}, 0, Forbidden("inviting a participant needs session.grant on this session")
	}
	p.Subject, p.Audience = req.Subject, req.Audience
	if p.Audience == "" {
		audiences := AdmittedAudiences(admitted)
		if len(audiences) == 0 {
			return Participant{}, 0, Invalid("audience is required",
				FieldDetail("audience", "required", fmt.Sprintf("the settings admit no audience to %q (by attribute only, or not at all); name the invitee's", req.Role)))
		}
		p.Audience = audiences[0]
	}
	if err := MayAssignAudience(id, "audience", p.Audience); err != nil {
		return Participant{}, 0, err
	}
	return p, role.Max, nil
}

// Leave decides whether caller c may take participant id out of its seat:
// the participant themselves, or a session.grant holder. An unknown id is
// not_found to a caller who may read the session, forbidden otherwise.
func (r Seats) Leave(c Caller, participantID string) error {
	before, ok := FindParticipant(r.Session, participantID)
	if ok && before.Present() && before.Subject == c.Identity.Subject {
		return nil
	}
	if c.Holds(ActionGrant) {
		return nil
	}
	if !ok && c.May(ActionRead) {
		return NotFound("participant", participantID)
	}
	return Forbidden("removing another participant needs session.grant on this session")
}

// IdentifyRequest gives an anonymous participant the identity they signed
// in with (model.md §4): Subject empty for the person themselves (the
// caller's identity, Proof the identity the session token the anonymous
// participant holds verified to), or a grant holder naming Subject and
// Audience.
type IdentifyRequest struct {
	ParticipantID string
	Subject       string
	Audience      Audience
	Proof         *Identity
}

// Identify decides who participant req.ParticipantID becomes: the caller
// themselves, signed in and holding the participant's session token; or the
// subject a session.grant holder names, with an audience it may hand out.
// The kernel then keeps id and role and refuses what must be atomic
// (PlanIdentify).
func (r Seats) Identify(c Caller, req IdentifyRequest) (string, Audience, error) {
	id := c.Identity
	if req.Subject == "" {
		if id.IsAnonymous() {
			return "", "", id.Refusal(false, "identifying a participant needs a signed-in caller")
		}
		before, found := FindParticipant(r.Session, req.ParticipantID)
		if req.Proof == nil || !found || req.Proof.Subject != before.Subject {
			return "", "", Forbidden("identifying yourself needs the participant's session token")
		}
		return id.Subject, id.Audience, nil
	}
	if !c.Holds(ActionGrant) {
		return "", "", Forbidden("identifying a participant as someone else needs session.grant on this session")
	}
	if req.Audience == "" {
		return "", "", Invalid("audience is required", FieldDetail("audience", "required", "name the identity's audience"))
	}
	if err := MayAssignAudience(id, "audience", req.Audience); err != nil {
		return "", "", err
	}
	return req.Subject, req.Audience, nil
}

// Open is the roles still open to caller c and how it could take each
// (CallerView.Join): computed only for a caller who holds no seat, since
// the kernel refuses a second seat for a subject already present. A role
// with room is open self when it is joined by the caller themselves and
// admits the caller (Join's rule), and open invite when the caller holds
// session.grant (nothing stops them inviting themselves).
func (r Seats) Open(c Caller) []JoinOption {
	if c.Participant != nil {
		return nil
	}
	admitted := RoleAdmits(r.Session, r.Manifest)
	roles := r.Manifest.ParticipantRoles()
	grant := c.Holds(ActionGrant)
	var out []JoinOption
	for _, name := range sortedRoleNames(roles) {
		role := roles[name]
		if role.Max > 0 && PresentInRole(r.Session.Participants, name) >= role.Max {
			continue
		}
		if role.JoinMode() == ParticipantJoinSelf && AdmitsIdentity(admitted[name], c.Identity) {
			out = append(out, JoinOption{Role: name, How: ParticipantJoinSelf})
		}
		if grant {
			out = append(out, JoinOption{Role: name, How: ParticipantJoinInvite})
		}
	}
	return out
}
