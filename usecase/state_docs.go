package usecase

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonmerge"
)

// StateDocs reads the state documents a session's steps kept
// (docs/model.md §2.12 "State by its hash"): each in the session's home in
// the blob store under domain.StateRef of the hash the step's note
// records. A fork owns its documents: ForkSession copies those its copied
// steps name into the fork's home (F-5), so a read never goes through the
// origin, and an origin's purge takes none from a fork. An import holds its
// own (the archive carries them).
type StateDocs struct {
	Artifacts domain.ArtifactStore
}

// Read is the document of hash sha256 for session s; ok false when its home
// holds none (a session of a node that keeps none, a document lost).
func (d StateDocs) Read(ctx context.Context, s domain.Session, sha256 string) (json.RawMessage, bool, error) {
	if d.Artifacts == nil || sha256 == "" {
		return nil, false, nil
	}
	_, data, err := d.Artifacts.Get(ctx, s.ID, domain.StateRef(sha256))
	switch {
	case err == nil:
		return data, true, nil
	case domain.HasCode(err, "not_found"):
		return nil, false, nil
	}
	return nil, false, err
}

// StateDiffMax is the largest state document (either side) the step's
// drawer diffs: past it both documents are given and the diff is not
// computed (StepState.DiffOmitted "too_large").
const StateDiffMax = 256 << 10

// stateDiff is the merge patch from before to after and whether it is
// exact (jsonmerge.Diff), or why it is omitted: too_large past
// StateDiffMax, not_json when either side is not JSON.
func stateDiff(before, after json.RawMessage) (patch json.RawMessage, exact bool, omitted string) {
	if len(before) > StateDiffMax || len(after) > StateDiffMax {
		return nil, false, "too_large"
	}
	patch, exact, err := jsonmerge.Diff(before, after)
	if err != nil {
		return nil, false, "not_json"
	}
	return patch, exact, ""
}
