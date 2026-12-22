package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
)

// OpenSuccessor opens the successor a closed session owes (docs/model.md
// §2.1 "The successor"): the KernelSessionSuccessor row the close wrote
// from the outcome's successor (ctx.endSession({ successor })). The node
// makes it right after the close and on every sweep (the module host), and
// a post to the partition makes it when it finds the partition held for it
// (PostToPartition). The successor is opened on the same app, through the
// ingress the predecessor came through (its arbor.ingress,
// docs/2026-10-23-design-ingress.md §3.7) at the root it talks to, pinned on the
// revision that ingress gives now exposing that root (a split draws
// again); a predecessor opened on an explicit revision (no arbor.ingress)
// continues on that revision at that root. It opens in the predecessor's partition
// (whatever its params say), as the predecessor's
// creator (participant p1, with the scopes the row kept), with the
// predecessor's present participants in their roles. The store links both
// rows and settles the owed row in the transaction that creates it.
// Nothing is copied: the successor reads what it needs from the
// partition's memory, as any new session would.
type OpenSuccessor struct {
	Coord  domain.Sessions
	Create CreateSession
}

// Do opens the successor c owes and returns it; one already opened (a
// repeat after a lost acknowledgment, or a post that opened it first) is
// returned as it is. A refusal that no retry changes (SuccessorGivenUp:
// the inputs no longer validate, the creator is no longer admitted, the
// predecessor was purged, the ingress is gone, private to the creator, or
// yields no revision exposing the root) settles
// the row: the partition is free again,
// and the error says why. Any other failure leaves it owed for the next
// sweep.
func (u OpenSuccessor) Do(ctx context.Context, c domain.LifecycleCall) (domain.Session, error) {
	out, err := u.open(ctx, c)
	if err == nil || SuccessorGivenUp(err) {
		// opened (the store settled the row in the create's own write: this
		// is a no-op) or given up; an acknowledgment that fails leaves the
		// row for the next sweep, which settles it the same way
		_ = u.Coord.AckLifecycleCall(ctx, c.Session, c.ID)
	}
	return out, err
}

func (u OpenSuccessor) open(ctx context.Context, c domain.LifecycleCall) (domain.Session, error) {
	pred, err := u.Coord.GetSession(ctx, c.Session)
	if err != nil {
		return domain.Session{}, err
	}
	if pred.Successor != "" {
		return u.Coord.GetSession(ctx, pred.Successor)
	}
	spec, err := domain.SuccessorSpecOf(c)
	if err != nil {
		return domain.Session{}, err
	}
	res, err := u.Create.continueFrom(ctx, pred, spec)
	if domain.HasCode(err, domain.CodeSuccessorExists) {
		if pred, err = u.Coord.GetSession(ctx, c.Session); err != nil {
			return domain.Session{}, err
		}
		return u.Coord.GetSession(ctx, pred.Successor)
	}
	if err != nil {
		return domain.Session{}, err
	}
	return res.Session, nil
}

// Of opens the successor sessionID owes (Do on its owed row): the
// successor already opened when it has one; conflict.partition_continuing
// when it owes none and has none (nothing to open).
func (u OpenSuccessor) Of(ctx context.Context, sessionID string) (domain.Session, error) {
	calls, err := u.Coord.OwedLifecycleCalls(ctx, sessionID, 0)
	if err != nil {
		return domain.Session{}, err
	}
	for _, c := range calls {
		if c.Call == domain.KernelSessionSuccessor {
			return u.Do(ctx, c)
		}
	}
	pred, err := u.Coord.GetSession(ctx, sessionID)
	if err != nil {
		return domain.Session{}, err
	}
	if pred.Successor != "" {
		return u.Coord.GetSession(ctx, pred.Successor)
	}
	return domain.Session{}, domain.Conflict(domain.CodePartitionContinuing, fmt.Sprintf("session %s owes no successor", sessionID))
}

// SuccessorGivenUp says a successor's open failed in a way no retry
// changes: a request the app refuses (req.*), an identity it no longer
// admits (auth.*), something gone (not_found.*), or a conflict that is not
// retryable. Anything else (the store or the catalog unavailable, an
// internal error, a retryable conflict) is tried again.
func SuccessorGivenUp(err error) bool {
	e := domain.As(err)
	if e == nil || e.Retryable {
		return false
	}
	for _, prefix := range []string{"req", "auth", "not_found", "conflict"} {
		if domain.HasCode(err, prefix) {
			return true
		}
	}
	return false
}

// continueFrom opens pred's successor with spec (OpenSuccessor): as its
// creator, through its ingress, at its entry root, in its partition.
func (u CreateSession) continueFrom(ctx context.Context, pred domain.Session, spec domain.SuccessorSpec) (CreateSessionResult, error) {
	if len(pred.Participants) == 0 {
		return CreateSessionResult{}, domain.New(domain.CodeInvalidSuccessor, fmt.Sprintf("session %s has no creator to open its successor as", pred.ID))
	}
	creator := pred.Participants[0]
	identity := domain.Identity{Subject: creator.Subject, Audience: creator.Audience, Scopes: creator.Scopes}
	if creator.Audience == domain.AudienceAnonymous {
		identity = domain.Anonymous()
	}
	ctx = domain.WithIdentity(ctx, identity)
	// through its ingress at its entry root, taking the revision the
	// ingress gives now; a predecessor of the explicit open (no ingress)
	// continues on its own revision
	root, err := u.entryRootOf(ctx, pred)
	if err != nil {
		return CreateSessionResult{}, err
	}
	cmd := CreateSessionCmd{App: pred.App, Params: spec.Params, Labels: spec.Labels, Root: root, successorOf: &pred}
	if cmd.Ingress = pred.Labels[domain.LabelIngress]; cmd.Ingress == "" {
		cmd.Revision = pred.Revision
	}
	o, err := u.prepare(ctx, cmd)
	if err != nil {
		return CreateSessionResult{}, err
	}
	return u.open(ctx, o)
}

// successorPartition is the inputs of pred's successor in pred's
// partition: the release's partition input set to it (a successor's params
// naming another are overruled). A release that declares no partition
// where pred had one is refused (req.invalid.successor).
func successorPartition(m domain.Manifest, pred domain.Session, params json.RawMessage) (string, json.RawMessage, error) {
	if pred.Partition == "" {
		return "", params, nil
	}
	if m.PartitionInput() == "" {
		return "", nil, domain.New(domain.CodeInvalidSuccessor, fmt.Sprintf("app %q declares no partition any more: session %s, in partition %q, has no successor", pred.App, pred.ID, pred.Partition))
	}
	fields := map[string]json.RawMessage{}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &fields); err != nil {
			return "", nil, domain.Invalid("inputs must be a JSON object", domain.FieldDetail("params", "format.json", "inputs must be a JSON object"))
		}
	}
	key, _ := json.Marshal(pred.Partition)
	fields[m.PartitionInput()] = key
	out, err := json.Marshal(fields)
	if err != nil {
		return "", nil, domain.Internal("encode inputs", err)
	}
	return pred.Partition, out, nil
}

// carriedParticipants are pred's present participants but its creator,
// who join its successor under their ids, in their roles, at now (a role
// the successor's release does not declare drops its holder).
func carriedParticipants(m domain.Manifest, pred *domain.Session, now time.Time) []domain.Participant {
	if pred == nil {
		return nil
	}
	var out []domain.Participant
	for i, p := range pred.Participants {
		if i == 0 || !p.Present() {
			continue
		}
		if len(m.Session.Roles) > 0 {
			if _, ok := m.Session.Roles[p.Role]; !ok {
				continue
			}
		}
		p.JoinedAt = now
		p.Scopes = domain.NormalizeScopes(p.Scopes)
		out = append(out, p)
	}
	return out
}
