package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// PostToPartition is a post to a partition (docs/model.md §2.1, "The
// partition address"): a session is addressed by its id, and a partition is
// a second address. Under one and once the post reaches the partition's
// running session or opens one; under many every post opens a new session;
// under once, after its session ended, it is refused
// (domain.CodePartitionClosed, naming it). An open is CreateSession's, with
// the same ingress and admission rules, at the root named (the address is
// the partition: from the input it is the input's value, from the identity
// it must be the caller's own); the message is PostMessage's, to the root
// named, by its definition name (docs/2026-11-06-design-exposure.md D4), as the caller
// resolved against that session: an internal root refuses whoever is not
// Arbor's own machinery (auth.forbidden). A running session whose pinned
// revision has no such root refuses the post (CodePartitionRoot): the
// partition is still on a revision without it. Two posts racing to open a
// one partition yield one session: the store refuses the second open
// (domain.CodePartitionRunning), and that post goes to the session that
// won.
type PostToPartition struct {
	Create  CreateSession
	Callers interface {
		Session(ctx context.Context, sessionID string) (domain.Caller, error)
	}
	Post  PostMessage
	Coord domain.Sessions
	// Roots opens the caller's own instance of an instanced root the post
	// names (Roots.OpenRoot, as the session routes do), made on demand.
	Roots Roots
	// Join seats a caller the root's open rule admits who has no seat in
	// the running session the post reached (K-42.1). Its Coord nil: no
	// caller is joined, and a caller with no seat is refused as any post.
	Join JoinParticipant
	// Successors opens the successor a session ended naming, when the
	// partition is held for it (conflict.partition_continuing, model.md
	// §2.1 "The successor"): the post lands in it. Nil: the refusal
	// reaches the caller, retryable (the node opens it right after the
	// close).
	Successors interface {
		Of(ctx context.Context, sessionID string) (domain.Session, error)
	}
}

// PostToPartitionCmd is the partition, the message, and what an open takes
// when the post opens a session.
type PostToPartitionCmd struct {
	App       string
	Partition string
	// the message, as a session message post has it
	Kind         domain.MessageKind
	Payload      json.RawMessage
	TraceContext string
	// Ingress and Root are the address's: an open goes through the
	// ingress ("" is latest) at the root, and the message goes to the root
	// (by its definition name; required: there is no default root) whether
	// the post opened the session or reached a running one.
	Ingress string
	Root    string
	// for an open (CreateSessionCmd's): the inputs (the partition input is
	// the address), labels and the caller's contract
	Params   json.RawMessage
	Labels   map[string]string
	Contract string
	// Steps is the open's steps cap over the settings' (CreateSessionCmd.Steps,
	// model.md §2.7), as any open takes it. A post that reaches a running
	// session ignores it: that session's caps were set at its open.
	Steps domain.StepsConfig
	// MessageID is the post's id when Arbor's own machinery names it
	// (PostMessageCmd.MessageID): the post is idempotent on it.
	MessageID string
	// Key is the caller's idempotency key (PostMessageCmd.Key,
	// CreateSessionCmd.Key): the message is keyed by it, and the open the
	// post makes derives its external id from it, so the retry of a post
	// that applied reaches the session it opened (one key, one session,
	// one message) in every partition mode.
	Key string
}

// CodePartitionRoot refuses a post to a root the partition's running
// session's revision does not have (docs/2026-10-23-design-ingress.md §3.5), with
// details revision and root. Not retryable: the session keeps its
// revision.
const CodePartitionRoot = "conflict.partition_root"

// PostToPartitionResult is the session the post reached, whether it was
// opened for it (and the open's answer: roots, token, warnings), and the
// message.
type PostToPartitionResult struct {
	Session domain.Session
	Opened  bool
	Open    *CreateSessionResult
	AgentID string
	Posted  PostMessageResult
	// Joined is the participant this post seated: the caller had no seat in
	// the running session, the root's open rule admitted them, and they
	// were joined in that role on the way in (K-42.1). Nil when they were
	// already there, or the post opened the session.
	Joined *domain.Participant
	// Instance is the row of an instanced root the post reached, by the
	// caller's key (AgentID is its id); nil for a singleton root.
	Instance *PartitionInstance
}

// PartitionInstance is the instance of an instanced root a post to a
// partition reached: the caller's key for the root's mode, and whether this
// post made the row.
type PartitionInstance struct {
	Key     string
	Created bool
}

// Do runs the use case.
func (u PostToPartition) Do(ctx context.Context, cmd PostToPartitionCmd) (PostToPartitionResult, error) {
	if cmd.Partition == "" {
		return PostToPartitionResult{}, domain.Invalid("a partition is required", domain.FieldDetail("partition", "required", "the partition to post to"))
	}
	if cmd.Root == "" {
		return PostToPartitionResult{}, domain.Invalid("a post to a partition names the root it posts to",
			domain.FieldDetail("root", "required", "a post to a partition names its root, by its definition name"))
	}
	open := CreateSessionCmd{App: cmd.App, Partition: cmd.Partition, Params: cmd.Params, Labels: cmd.Labels,
		Ingress: cmd.Ingress, Root: cmd.Root, Contract: cmd.Contract, Steps: cmd.Steps, Key: cmd.Key}
	o, err := u.Create.prepare(ctx, open)
	if rootRefused(err) {
		// no revision the ingress yields would open at the root: a running
		// session of the partition is still the address, and its revision
		// answers for the root (postTo: CodePartitionRoot, or the root's
		// exposure)
		open.Root = ""
		if probe, perr := u.Create.prepare(ctx, open); perr == nil && probe.mode.Exclusive() {
			running := domain.Session{Definition: domain.Definition{App: cmd.App, Partition: probe.partition, PartitionMode: probe.mode}}
			if rerr := partitionRefusal(ctx, u.Coord, running); domain.HasCode(rerr, domain.CodePartitionRunning) {
				return u.postTo(ctx, domain.PartitionSessionOf(rerr), nil, cmd, arrival{})
			}
		}
	}
	if err != nil {
		return PostToPartitionResult{}, err
	}
	return u.reach(ctx, o, cmd, false)
}

// rootRefused says an open was refused for its root: no revision has it
// (CodeIngressRoot), or it is internal to the caller (auth.forbidden
// naming the root).
func rootRefused(err error) bool {
	if domain.HasCode(err, CodeIngressRoot) {
		return true
	}
	if !domain.HasCode(err, domain.CodeForbidden) {
		return false
	}
	for _, d := range domain.As(err).Details {
		if d.Field == "root" {
			return true
		}
	}
	return false
}

// reach posts cmd's message to the session the opening o addresses: the
// partition's running one under one and once (a successor it waits for
// opened), else a session it opens.
func (u PostToPartition) reach(ctx context.Context, o opening, cmd PostToPartitionCmd, retried bool) (PostToPartitionResult, error) {
	at := arrival{o: &o, retried: retried}
	if cmd.Key != "" {
		// a keyed post: the session its key's open made, when one did,
		// is the address, whatever the mode says of the partition (the
		// retry of a post that opened it, its reply lost)
		if res, ok, err := u.Create.existing(ctx, o.identity, o.cmd); err != nil {
			return PostToPartitionResult{}, err
		} else if ok {
			return u.postTo(ctx, res.Session.ID, &res, cmd, at)
		}
	}
	if o.mode.Exclusive() {
		probe := domain.Session{Definition: domain.Definition{App: cmd.App, Partition: o.partition, PartitionMode: o.mode}}
		err := partitionRefusal(ctx, u.Coord, probe)
		if domain.HasCode(err, domain.CodePartitionRunning) {
			return u.postTo(ctx, domain.PartitionSessionOf(err), nil, cmd, at)
		}
		if err != nil {
			return PostToPartitionResult{}, err
		}
	}
	res, err := u.Create.open(ctx, o)
	if domain.HasCode(err, domain.CodePartitionRunning) {
		// a concurrent post opened it first: that session is the address
		return u.postTo(ctx, domain.PartitionSessionOf(err), nil, cmd, at)
	}
	if domain.HasCode(err, domain.CodePartitionContinuing) && u.Successors != nil {
		// the partition's session ended naming its successor, not yet
		// opened: the post opens it (as the node would) and lands in it
		next, serr := u.Successors.Of(ctx, domain.PartitionSessionOf(err))
		if serr != nil {
			return PostToPartitionResult{}, serr
		}
		return u.postTo(ctx, next.ID, nil, cmd, at)
	}
	if err != nil {
		return PostToPartitionResult{}, err
	}
	return u.postTo(ctx, res.Session.ID, &res, cmd, at)
}

// postTo posts the message to the root named (cmd.Root, by its definition
// name) in the session as the caller resolved against it (PostMessage asks
// Caller.Reaches and the root's exposure); opened is the open's answer
// when the post opened it. A session whose revision has no such root
// refuses it (CodePartitionRoot).
func (u PostToPartition) postTo(ctx context.Context, sessionID string, opened *CreateSessionResult, cmd PostToPartitionCmd, at arrival) (PostToPartitionResult, error) {
	c, err := u.Callers.Session(ctx, sessionID)
	if err != nil {
		return PostToPartitionResult{}, err
	}
	s := *c.Session
	m, err := u.Create.rootDefined(s, cmd.Root)
	if err != nil {
		return PostToPartitionResult{}, err
	}
	instanced := m.IsInstanced(cmd.Root)
	var to string
	if !instanced {
		if to, err = u.Create.rootIn(ctx, s, cmd.Root); err != nil {
			return PostToPartitionResult{}, err
		}
	}
	// the session closed under the seat or the instance: the partition's
	// next session (or its successor, or partition_closed under once) is
	// the address now, once
	closed := func() (PostToPartitionResult, error) {
		if at.o == nil || at.retried {
			return PostToPartitionResult{}, domain.Conflict(domain.CodeSessionClosing, fmt.Sprintf("session %q is closing", sessionID)).WithRetryable(true)
		}
		return u.reach(ctx, *at.o, cmd, true)
	}
	var joined *domain.Participant
	if opened == nil {
		reaches := func(c domain.Caller) bool { return c.Reaches(domain.ActionPost, domain.AgentByID(to)) }
		if instanced {
			reaches = instanceReached(s, m, cmd.Root)
		}
		var again bool
		if c, joined, again, err = u.seat(ctx, c, reaches, cmd.Root); err != nil {
			return PostToPartitionResult{}, err
		} else if again {
			return closed()
		}
	}
	var inst *PartitionInstance
	if instanced {
		t, err := u.Roots.OpenRoot(ctx, c, cmd.Root, domain.ActionPost)
		if err != nil {
			if opened == nil && domain.HasCode(err, domain.CodeSessionClosing) {
				return closed()
			}
			return PostToPartitionResult{}, err
		}
		to, inst = t.Agent.ID, &PartitionInstance{Key: t.Key, Created: t.Created}
	}
	posted, err := u.Post.Do(ctx, c, PostMessageCmd{AgentID: to, Kind: cmd.Kind, Payload: cmd.Payload, TraceContext: cmd.TraceContext, MessageID: cmd.MessageID, Key: cmd.Key})
	if err != nil {
		return PostToPartitionResult{}, err
	}
	if opened != nil {
		s = opened.Session
	}
	return PostToPartitionResult{Session: s, Opened: opened != nil, Open: opened, AgentID: to, Posted: posted, Joined: joined, Instance: inst}, nil
}

// arrival is how a post came to postTo: the opening it was prepared from
// and whether the address was already tried again, once, after a session
// closed under a join. The zero value is a post with no opening to try
// again from.
type arrival struct {
	o       *opening
	retried bool
}

// seat joins the caller c, who reached the running session with no seat,
// in the role the root's open rule gives them, judged at the session's
// pinned revision and settings (K-42.1): the same decision a self-join
// makes (domain.Seats.Join: a role joined by invitation, an anonymous
// caller, or an audience the role does not admit is refused) and the
// kernel's seat count. A caller who is seated, or reaches the root without
// a seat (a service), is not joined. Every refusal leaves c as it was, so
// the post is refused as it always was, with no code of its own. again says
// the session closed under the join. Another post of the same subject
// having joined first is a seat: c is resolved again.
func (u PostToPartition) seat(ctx context.Context, c domain.Caller, reaches func(domain.Caller) bool, root string) (_ domain.Caller, joined *domain.Participant, again bool, _ error) {
	if u.Join.Coord == nil || c.Participant != nil || reaches(c) {
		return c, nil, false, nil
	}
	s := *c.Session
	m, err := domain.ManifestOf(s)
	if err != nil {
		return c, nil, false, err
	}
	rev, err := u.Create.Catalog.GetRevision(ctx, s.App, s.Revision)
	if err != nil {
		return c, nil, false, err
	}
	role, err := settingsOf(s.App, rev, m).OpenRole(m, root, c.Identity)
	if err != nil {
		return c, nil, false, nil // admitted to no role: refused as ever
	}
	res, err := u.Join.Join(ctx, c, JoinParticipantCmd{Role: role})
	switch {
	case err == nil:
		joined = &res.Participant
	case domain.HasCode(err, domain.CodeParticipantPresent):
		// the same subject's other post seated them first
	case domain.HasCode(err, domain.CodeSessionClosing):
		return c, nil, true, nil
	case domain.HasCode(err, domain.CodeForbidden), domain.HasCode(err, domain.CodeUnauthenticated), domain.HasCode(err, domain.CodeInvalidParams),
		domain.HasCode(err, domain.CodeParticipantsFull):
		return c, nil, false, nil
	default:
		return c, nil, false, err
	}
	c, err = u.Callers.Session(ctx, s.ID)
	return c, joined, false, err
}

// instanceReached says the caller reaches the instance of an instanced
// root without a seat: its key resolves (a label the session carries) and
// it holds post on the row it would reach. A caller whose key needs a seat
// (a participant's or a role's) does not; one whose key can never resolve
// (a key-keyed root, a label the session lacks) is left to OpenRoot to
// refuse, with its own code, and is not seated for it.
func instanceReached(s domain.Session, m domain.Manifest, root string) func(domain.Caller) bool {
	mode := m.Agents[root].InstanceMode()
	return func(c domain.Caller) bool {
		key, err := c.InstanceKey(mode)
		if err != nil {
			return !domain.HasCode(err, domain.CodeForbidden)
		}
		return c.Reaches(domain.ActionPost, domain.Agent{ID: "(new)", SessionID: s.ID, DefinitionURN: domain.DefinitionURN(s.App, root, s.Release), InstanceKey: key})
	}
}

// rootDefined is s's manifest when its pinned revision has the root named
// (by its definition name), else CodePartitionRoot.
func (u CreateSession) rootDefined(s domain.Session, root string) (domain.Manifest, error) {
	m, err := domain.ManifestOf(s)
	if err != nil {
		return m, err
	}
	if !slices.Contains(m.Roots, root) {
		name := catalog.RevisionName(s.Revision)
		return m, domain.Conflict(CodePartitionRoot, fmt.Sprintf("session %s of partition %q runs %s, which has no root %q", s.ID, s.Partition, name, root)).
			WithDetails(domain.Detail{Field: "revision", Code: "running", Message: "the revision the partition's session runs", Value: name},
				domain.Detail{Field: "root", Code: "not_defined", Message: "the root the post names", Value: root}).WithRetryable(false)
	}
	return m, nil
}

// rootIn is the id of the root named in session s, by its definition name,
// as s's pinned revision has it: CodePartitionRoot when the revision does
// not. An instanced root names no one row: the partition address goes
// through Roots.OpenRoot for it (postTo).
func (u CreateSession) rootIn(ctx context.Context, s domain.Session, root string) (string, error) {
	m, err := u.rootDefined(s, root)
	if err != nil {
		return "", err
	}
	if m.IsInstanced(root) {
		return "", domain.New(domain.CodeInvalidParams, fmt.Sprintf("root %q is instanced: reach its instance through the caller's own key", root))
	}
	agents, err := u.Coord.ListAgents(ctx, s.ID)
	if err != nil {
		return "", err
	}
	for _, a := range agents {
		if a.ParentID == "" && a.InstanceKey == "" && a.Template() == root {
			return a.ID, nil
		}
	}
	return "", domain.NotFound("agent", s.ID+"/"+root)
}

// PartitionState is a partition as GetPartition answers it: the app's mode
// (the latest release's), the running session a post would reach (the
// newest running one that is not a fork; "" when none runs) with the
// revision it runs and the roots that revision exposes (a post to a root
// it lacks is refused, CodePartitionRoot), and how many sessions it holds
// and how many of them ended.
type PartitionState struct {
	App             string               `json:"app"`
	Partition       string               `json:"partition"`
	Mode            domain.PartitionMode `json:"mode"`
	Running         string               `json:"running_session,omitempty"`
	RunningRevision int                  `json:"running_revision,omitempty"`
	Roots           []string             `json:"roots,omitempty"`
	Sessions        int                  `json:"sessions"`
	Ended           int                  `json:"ended"`
}

// GetPartition answers a partition's state (GET
// /v1/apps/{app}/partitions/{key}) to an operator or a service, to a
// present participant of one of its sessions, or to a caller whose own
// partition it is (the latest revision's session declaration takes the
// partition from the identity, and the caller's is this one); anyone else
// is auth.forbidden. An app that declares no partition is
// req.invalid.partition.
type GetPartition struct {
	Coord   domain.Sessions
	Catalog catalog.Store
}

// Do runs the query for c, the caller resolved at the partition
// (Callers.Partition: its standing there): the session declaration's
// partition source decides whether the partition is the caller's own.
func (u GetPartition) Do(ctx context.Context, c domain.Caller, app, partition string) (PartitionState, error) {
	if !domain.ValidPartition(partition) {
		return PartitionState{}, domain.Invalid(fmt.Sprintf("partition %q is malformed", partition), domain.FieldDetail("partition", "format.partition", "a partition matches "+domain.PartitionPattern))
	}
	rev, ok, err := labeledRevision(ctx, u.Catalog, app, catalog.LabelLatest)
	if err != nil {
		return PartitionState{}, err
	}
	if !ok {
		return PartitionState{}, domain.NotFound("app", app)
	}
	_, b, err := releaseBuild(ctx, u.Catalog, app, rev.ReleaseVersion)
	if err != nil {
		return PartitionState{}, err
	}
	m, err := domain.ParseManifest(b.Manifest)
	if err != nil {
		return PartitionState{}, err
	}
	if m.PartitionInput() == "" {
		return PartitionState{}, domain.New(domain.CodeInvalidPartition, fmt.Sprintf("app %q declares no partition", app))
	}
	if err := mayReadPartition(c, app, partition, m); err != nil {
		return PartitionState{}, err
	}
	out := PartitionState{App: app, Partition: partition, Mode: m.PartitionModeOf()}
	if err := u.counts(ctx, &out); err != nil {
		return PartitionState{}, err
	}
	if out.Running != "" {
		if err := u.running(ctx, &out); err != nil {
			return PartitionState{}, err
		}
	}
	return out, nil
}

// counts fills in the partition's sessions, the ended among them and its
// running session, read at the store for this partition alone (K-42): the
// tally counts every session of it, the archived, the forks and the
// replays included, as ListPartitions does; the running session is the
// newest running one that is not a fork (a replay is not listed).
func (u GetPartition) counts(ctx context.Context, out *PartitionState) error {
	t, err := u.Coord.TallySessions(ctx, domain.SessionFilter{App: out.App, Partition: out.Partition, Status: domain.SessionStatusAll, Kind: domain.SessionKindAny},
		domain.TallyQuery{ByRevision: true})
	if err != nil {
		return err
	}
	running := 0
	for _, r := range t.Revisions {
		out.Sessions += r.Count
		if r.Status == domain.SessionRunning {
			running += r.Count
		}
	}
	out.Ended = out.Sessions - running
	if running == 0 {
		return nil
	}
	// the listing's order is the newest first: the first that is not a
	// fork, paged past the forks
	f := domain.SessionFilter{App: out.App, Partition: out.Partition, Status: domain.SessionRunning}
	for {
		page, err := u.Coord.FindSessions(ctx, f)
		if err != nil {
			return err
		}
		for _, s := range page {
			if s.ForkedFrom == nil {
				out.Running = s.ID
				return nil
			}
		}
		if len(page) < domain.DefaultFindLimit {
			return nil
		}
		last := domain.CursorOf(page[len(page)-1])
		f.After = &last
	}
}

// running fills in the running session's revision and the roots that
// revision exposes.
func (u GetPartition) running(ctx context.Context, out *PartitionState) error {
	s, err := u.Coord.GetSession(ctx, out.Running)
	if err != nil {
		return err
	}
	m, err := domain.ManifestOf(s)
	if err != nil {
		return err
	}
	out.RunningRevision, out.Roots = s.Revision, m.ExposedRoots()
	return nil
}

// mayReadPartition is GetPartition's access rule, asked of the caller
// resolved at the partition: an operator or a service, a present
// participant of one of its sessions (its standing), or a caller whose own
// partition the session declaration takes from its identity; anyone else
// is refused (c.Refuse: 401 for an anonymous caller where the app admits
// none, else 403).
func mayReadPartition(c domain.Caller, app, partition string, m domain.Manifest) error {
	if c.Scope.App != app || c.Scope.Partition != partition {
		return domain.Internal(fmt.Sprintf("the caller was resolved at %s/%s, not at partition %q of app %q", c.Scope.App, c.Scope.Partition, partition, app), nil)
	}
	if c.Privileged() || c.Participant != nil {
		return nil
	}
	if !c.Identity.IsAnonymous() && c.Identity.Subject != "" {
		if src := m.PartitionFrom(); src.FromIdentity() {
			if mine, _, err := domain.ResolvePartition(m, src, c, nil); err == nil && mine == partition {
				return nil
			}
		}
	}
	return c.Refuse(fmt.Sprintf("partition %q of app %q is not the caller's", partition, app))
}
