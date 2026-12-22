package runtime

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// turnIdentity is the identity a turn runs as (docs/model.md §4.1 "The
// identity a turn runs as"): the speaker of what woke it.
//
//   - The last user message in the batch that names anyone decides: it is
//     the one the agent is answering. Its speaker (domain.Message.Speaker,
//     the platform's field, never the payload) names a present participant
//     of the session: the turn runs as that participant's subject, audience
//     and scopes (the scopes its identity carried when it joined or last
//     posted, which the row keeps). A message posted for someone
//     (posted_by) with no speaker runs as the poster's subject with the
//     session's audience grant.
//   - With no such user message, the last message of any kind that names a
//     speaker decides alike: a child's report carries the speaker of the
//     turn that sent it, and so does a timer, a message from another actor
//     and a binding's delivery of an outbox entry (stampSends), so the
//     chain holds through any depth.
//   - A speaker who left or is unknown, and a batch that names nobody (a
//     participant fact, a boot), fall back to the principal
//     (principalIdentity).
//
// The participants ride the session row the turn has already read, so this
// costs no store call. The runtime decides no scopes of its own: it copies
// the participant row's, and the other cases carry none; a caller that
// decides access (the console module's wiring at the root) unions in the
// scopes the deployment's authorizer maps the audience to.
func turnIdentity(ses domain.Session, batch []domain.Message) domain.Identity {
	sp, postedBy := wokenBy(batch)
	if sp != nil {
		if pt, ok := presentSpeaker(ses, sp); ok {
			return domain.Identity{Subject: pt.Subject, Audience: pt.Audience, Scopes: slices.Clone(pt.Scopes)}
		}
	} else if postedBy != "" {
		return domain.Identity{Subject: postedBy, Audience: creatorIdentity(ses).Audience}
	}
	return principalIdentity(ses)
}

// wokenBy is the speaker of what woke a turn, as turnIdentity reads it:
// the last user message's that names a speaker or a poster (postedBy when
// it names only a poster), else the last message's of any kind that names
// a speaker; nil and "" when nothing in the batch names anyone.
func wokenBy(batch []domain.Message) (sp *domain.Speaker, postedBy string) {
	for i := len(batch) - 1; i >= 0; i-- {
		m := batch[i]
		if m.Kind != domain.KindUserMsg {
			continue
		}
		if m.Speaker != nil && m.Speaker.Participant != "" {
			return m.Speaker, ""
		}
		if p := postedByOf(m.Payload); p != "" {
			return nil, p
		}
	}
	for i := len(batch) - 1; i >= 0; i-- {
		if m := batch[i]; m.Speaker != nil && m.Speaker.Participant != "" {
			return m.Speaker, ""
		}
	}
	return nil, ""
}

// postedByOf is the posted_by a user message's payload carries: who posted
// for someone (the platform's, PostMessage; stampSpeaker strips one an
// actor wrote), or "".
func postedByOf(payload json.RawMessage) string {
	var p struct {
		PostedBy string `json:"posted_by"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return ""
	}
	return p.PostedBy
}

// presentSpeaker is the present participant sp names, with a subject.
func presentSpeaker(ses domain.Session, sp *domain.Speaker) (domain.Participant, bool) {
	for _, pt := range ses.Participants {
		if pt.ID == sp.Participant && pt.Present() && pt.Subject != "" {
			return pt, true
		}
	}
	return domain.Participant{}, false
}

// principalIdentity is the fallback a turn nobody present woke runs as
// (docs/model.md §4 "Participants": the principal role is the one turns
// derive identity from): the first present participant, in join order, in
// the principal role the session's pinned definition declares, with its
// row's subject, audience and scopes; else the session's creator from its
// grants (creatorIdentity). Never a seat chosen by its id.
func principalIdentity(ses domain.Session) domain.Identity {
	if m, err := domain.ManifestOf(ses); err == nil {
		if role := m.PrincipalRole(); role != "" {
			for _, pt := range ses.Participants {
				if pt.Role == role && pt.Present() && pt.Subject != "" {
					return domain.Identity{Subject: pt.Subject, Audience: pt.Audience, Scopes: slices.Clone(pt.Scopes)}
				}
			}
		}
	}
	return creatorIdentity(ses)
}

// creatorIdentity is the session's creator as its grants name it: the
// first subject grant's subject (else the session token's subject) and the
// first audience grant's audience (else anonymous), with no scopes.
func creatorIdentity(ses domain.Session) domain.Identity {
	id := domain.Identity{Subject: domain.SessionTokenSubject(ses.ID), Audience: domain.AudienceAnonymous}
	subjectSet, audienceSet := false, false
	for _, g := range ses.Grants {
		switch g.Principal.Kind {
		case domain.PrincipalSubject:
			if !subjectSet {
				id.Subject = g.Principal.Value
				subjectSet = true
			}
		case domain.PrincipalAudience:
			if !audienceSet {
				id.Audience = domain.Audience(g.Principal.Value)
				audienceSet = true
			}
		}
	}
	return id
}

// turnSpeaker is the speaker a turn ran as: the one turnIdentity read
// (wokenBy), when that participant is present. Nil when the turn was woken
// by nobody present (it ran as the principal, or as a poster). It is what
// the platform stamps on every message the turn sends (stampSends): an
// actor speaks as the person who woke it, and as no one else.
func turnSpeaker(ses domain.Session, batch []domain.Message) *domain.Speaker {
	sp, _ := wokenBy(batch)
	if sp == nil {
		return nil
	}
	if _, ok := presentSpeaker(ses, sp); !ok {
		return nil
	}
	return domain.CloneSpeaker(sp)
}

// stampSpeaker is the body of a user message an actor sends to another
// actor with a speaker or posted_by the actor wrote itself removed: the
// speaker is the send's field (domain.Send.Speaker, the turn's own), the one
// place it is kept (defect pass P5), and the payload carries no copy.
func stampSpeaker(body json.RawMessage, speaker *domain.Speaker) json.RawMessage {
	s := bytes.TrimSpace(body)
	if len(s) == 0 || s[0] != '{' {
		return body
	}
	obj := map[string]json.RawMessage{}
	if json.Unmarshal(s, &obj) != nil {
		return body
	}
	_, hadSpeaker := obj["speaker"]
	_, hadPostedBy := obj["posted_by"]
	if !hadSpeaker && !hadPostedBy {
		return body
	}
	delete(obj, "speaker")
	delete(obj, "posted_by")
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}
