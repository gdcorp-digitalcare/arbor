package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Participants (model.md §4 "Participants"): who is in a session's
// conversation, by role.

// JoinParticipant is the join use case.
type JoinParticipant interface {
	Join(ctx context.Context, c domain.Caller, cmd usecase.JoinParticipantCmd) (usecase.JoinResult, error)
}

// LeaveParticipant is the leave use case.
type LeaveParticipant interface {
	Do(ctx context.Context, c domain.Caller, cmd usecase.LeaveParticipantCmd) (domain.Participant, error)
}

// IdentifyParticipant is the identify use case (what session.promote was).
type IdentifyParticipant interface {
	Do(ctx context.Context, c domain.Caller, cmd usecase.IdentifyParticipantCmd) (domain.Participant, error)
}

// ListParticipants is the participant listing.
type ListParticipants interface {
	Do(ctx context.Context, c domain.Caller) ([]domain.Participant, error)
}

// SessionTokenHeader carries the anonymous participant's session token on
// an identify call, whose Authorization is the signed-in identity's.
const SessionTokenHeader = "X-Arbor-Session-Token"

// participantJSON is a participant on the wire.
type participantJSON struct {
	ID       string          `json:"id"`
	Role     string          `json:"role"`
	Subject  string          `json:"subject"`
	Audience domain.Audience `json:"audience"`
	Name     string          `json:"name,omitempty"`
	JoinedAt time.Time       `json:"joined_at"`
	LeftAt   *time.Time      `json:"left_at,omitempty"`
}

func toParticipantJSON(p domain.Participant) participantJSON {
	return participantJSON{ID: p.ID, Role: p.Role, Subject: p.Subject, Audience: p.Audience, Name: p.Name, JoinedAt: p.JoinedAt, LeftAt: p.LeftAt}
}

func toParticipantsJSON(ps []domain.Participant) []participantJSON {
	out := make([]participantJSON, 0, len(ps))
	for _, p := range ps {
		out = append(out, toParticipantJSON(p))
	}
	return out
}

func unavailableParticipants() error {
	return domain.New("unavailable.participants", "this node does not serve participants")
}

func writeParticipant(w http.ResponseWriter, status int, p domain.Participant) {
	writeJSON(w, status, struct {
		Participant participantJSON `json:"participant"`
	}{toParticipantJSON(p)})
}

// listParticipants is GET /v1/apps/{app}/sessions/{id}/participants: everyone who
// joined, present or left, in id order.
func (s *Server) listParticipants(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.ListParticipants == nil {
		return unavailableParticipants()
	}
	ps, err := s.deps.ListParticipants.Do(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		Participants []participantJSON `json:"participants"`
	}{toParticipantsJSON(ps)})
	return nil
}

// joinParticipant is POST /v1/apps/{app}/sessions/{id}/participants {role, subject?,
// audience?, name?}: the caller joins (no subject), or a session.grant
// holder invites the subject. 201 {participant}; a retry of a join that
// landed (same subject, role, audience and name) answers the row, with
// "repeated": true.
func (s *Server) joinParticipant(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.JoinParticipant == nil {
		return unavailableParticipants()
	}
	var body struct {
		Role     string `json:"role"`
		Subject  string `json:"subject"`
		Audience string `json:"audience"`
		Name     string `json:"name"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	res, err := s.deps.JoinParticipant.Join(r.Context(), c, usecase.JoinParticipantCmd{Role: body.Role,
		Subject: body.Subject, Audience: domain.Audience(body.Audience), Name: body.Name})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, struct {
		Participant participantJSON `json:"participant"`
		Repeated    bool            `json:"repeated,omitempty"` // a join the node had already made: the row the subject holds
	}{toParticipantJSON(res.Participant), res.Repeated})
	return nil
}

// leaveParticipant is DELETE /v1/apps/{app}/sessions/{id}/participants/{pid}: the
// participant leaves, or a session.grant holder removes them. 200
// {participant} with left_at.
func (s *Server) leaveParticipant(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.LeaveParticipant == nil {
		return unavailableParticipants()
	}
	p, err := s.deps.LeaveParticipant.Do(r.Context(), c, usecase.LeaveParticipantCmd{ParticipantID: r.PathValue("pid")})
	if err != nil {
		return err
	}
	writeParticipant(w, http.StatusOK, p)
	return nil
}

// identifyParticipant is POST /v1/apps/{app}/sessions/{id}/participants/{pid}/identify
// {subject?, audience?}: the anonymous participant signed in. With no
// subject the signed-in caller identifies themselves and proves they are
// the participant with its session token in X-Arbor-Session-Token
// (authenticated like a bearer token); with a subject a session.grant
// holder names the identity. 200 {participant}.
func (s *Server) identifyParticipant(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.IdentifyParticipant == nil {
		return unavailableParticipants()
	}
	var body struct {
		Subject  string `json:"subject"`
		Audience string `json:"audience"`
	}
	if err := decodeJSON(w, r, &body, true); err != nil {
		return err
	}
	cmd := usecase.IdentifyParticipantCmd{ParticipantID: r.PathValue("pid"),
		Subject: body.Subject, Audience: domain.Audience(body.Audience)}
	if tok := strings.TrimSpace(r.Header.Get(SessionTokenHeader)); tok != "" {
		proof, err := s.verifySessionToken(r, tok)
		if err != nil {
			return err
		}
		cmd.Proof = &proof
	}
	p, err := s.deps.IdentifyParticipant.Do(r.Context(), c, cmd)
	if err != nil {
		return err
	}
	writeParticipant(w, http.StatusOK, p)
	return nil
}

// verifySessionToken authenticates a session token through the node's
// authenticator chain, as if it were the request's bearer token; only a
// session token (an anonymous session subject) is a proof.
func (s *Server) verifySessionToken(r *http.Request, tok string) (domain.Identity, error) {
	c := domain.Credential{Scheme: domain.CredentialBearer, Token: tok}
	id, handled, err := s.deps.Authentication.Authenticate(r.Context(), c, "")
	if err != nil || !handled || !strings.HasPrefix(id.Subject, domain.SessionTokenSubject("")) {
		return domain.Identity{}, domain.Unauthenticated(SessionTokenHeader + " is not a valid session token")
	}
	return id, nil
}
