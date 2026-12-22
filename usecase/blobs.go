package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// Blobs is a session's stored blobs as a client puts and reads them (POST
// and GET /v1/apps/{app}/sessions/{id}/artifacts): content-addressed bytes in the
// artifact store. A caller granted session.upload (a role's may; an
// operator or a service always) puts one; a caller reads one as
// domain.Caller.ReadsBlob says (a participant reads what clients uploaded, never
// an agent's or the platform's blobs: model.md §4 "What a participant
// reads").
type Blobs struct {
	Artifacts domain.ArtifactStore
	Clock     domain.Clock
}

// Put stores data as a blob of the caller's session, by the caller's
// subject.
func (u Blobs) Put(ctx context.Context, c domain.Caller, mime string, data []byte) (domain.Artifact, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Artifact{}, err
	}
	if !c.May(domain.ActionUpload) {
		return domain.Artifact{}, c.Refuse("no session.upload grant on this session")
	}
	return u.Artifacts.Put(ctx, session.ID, mime, data, c.Identity.Subject, u.Clock.Now())
}

// Get reads the caller's session's blob ref.
func (u Blobs) Get(ctx context.Context, c domain.Caller, ref string) (domain.Artifact, []byte, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	if !c.May(domain.ActionRead) {
		return domain.Artifact{}, nil, c.Refuse("no grant to read this session")
	}
	art, data, err := u.Artifacts.Get(ctx, session.ID, ref)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	if !c.ReadsBlob(art) {
		return domain.Artifact{}, nil, c.Refuse("this artifact is an operator's read (sessions:read_all)")
	}
	return art, data, nil
}
