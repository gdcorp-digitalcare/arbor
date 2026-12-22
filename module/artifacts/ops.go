package artifacts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonmerge"
)

// The operations (docs/2026-10-04-design-resource.md §4): list, get, versions,
// write (whole, patch, delete) and search, the same for every caller. An
// agent's tool, a behavior's method, a participant's or an operator's route and
// a test's in-process call each build an Access (the scope, the caller,
// the pinned declaration) and call these; the rules are Caller's.

// ListQuery is what a list selects: of Kind ("" = every kind the caller
// reads), names starting with Prefix, and with Mine only the instances the
// caller owns.
type ListQuery struct {
	Kind   string
	Prefix string
	Mine   bool
}

// kindOf is a declared kind, or not_found.artifact_kind.
func kindOf(d Decl, kind string) (Kind, error) {
	k, ok := d.Kinds[kind]
	if !ok {
		return Kind{}, domain.NotFound("artifact_kind", kind)
	}
	return k, nil
}

// actorKind is a declared kind the actor lists, or an error naming the
// kinds it may use.
func actorKind(d Decl, a ActorCaller, kind string, write bool) (Kind, error) {
	k, declared := d.Kinds[kind]
	switch {
	case !declared || !a.Config.Reads(kind) || !actorAdmitted(k, a):
		return Kind{}, domain.Invalid(fmt.Sprintf("artifact kind %q is not one this agent uses (kinds: %s)", kind, joinKinds(a.Config.Kinds)),
			domain.FieldDetail("kind", "unknown_kind", "a kind the agent lists in .artifacts()"))
	case write && !a.Config.Writes(kind):
		return Kind{}, domain.Forbidden(fmt.Sprintf("this agent reads %s artifacts but does not write them (writes: %s)", kind, joinKinds(a.Config.Write)))
	}
	return k, nil
}

func joinKinds(ks []string) string {
	if len(ks) == 0 {
		return "none"
	}
	out := ks[0]
	for _, k := range ks[1:] {
		out += ", " + k
	}
	return out
}

// listKinds is the kinds a list covers for the caller.
func listKinds(acc Access, kind string) ([]string, error) {
	if kind != "" {
		if _, err := kindOf(acc.Decl, kind); err != nil {
			return nil, err
		}
		if a := acc.Caller.Actor; a != nil {
			if _, err := actorKind(acc.Decl, *a, kind, false); err != nil {
				return nil, err
			}
		}
		return []string{kind}, nil
	}
	if a := acc.Caller.Actor; a != nil {
		return a.Config.Kinds, nil
	}
	return acc.Decl.KindNames(), nil
}

// List is the instances the caller sees in the scope (latest live
// versions), newest first, then by path.
func (m *Module) List(ctx context.Context, acc Access, q ListQuery) ([]Version, error) {
	w, err := m.whereOf(ctx, acc.Scope)
	if err != nil {
		return nil, err
	}
	kinds, err := listKinds(acc, q.Kind)
	if err != nil {
		return nil, err
	}
	out := []Version{}
	for _, kn := range kinds {
		k, ok := acc.Decl.Kinds[kn]
		if !ok {
			continue
		}
		if a := acc.Caller.Actor; a != nil && !actorAdmitted(k, *a) {
			continue
		}
		keys, tree := readKeys(k, w, acc.Caller)
		if len(keys) == 0 && tree == "" {
			continue
		}
		f := Filter{App: w.app, Scopes: keys, SessionTree: tree, Kind: kn, Prefix: q.Prefix}
		if q.Mine {
			if f.Owner = acc.Caller.subject(); f.Owner == "" {
				continue
			}
		}
		rows, err := m.store.List(ctx, f)
		if err != nil {
			return nil, err
		}
		for _, v := range rows {
			if acc.Caller.visible(v, k) {
				out = append(out, v)
			}
		}
	}
	sortNewest(out)
	return out, nil
}

// sortNewest orders versions newest first, then by path.
func sortNewest(vs []Version) {
	sort.SliceStable(vs, func(i, j int) bool {
		if !vs[i].CreatedAt.Equal(vs[j].CreatedAt) {
			return vs[i].CreatedAt.After(vs[j].CreatedAt)
		}
		return vs[i].Path() < vs[j].Path()
	})
}

// find is the instance kind/name the caller names (scope: a key it gave,
// or its cell's), at version (0: the latest live one), visible to it.
func (m *Module) find(ctx context.Context, acc Access, w where, kind, name, scope string, version int) (Version, Kind, error) {
	k, err := kindOf(acc.Decl, kind)
	if err != nil {
		return Version{}, Kind{}, err
	}
	var keys []string
	if a := acc.Caller.Actor; a != nil {
		if k, err = actorKind(acc.Decl, *a, kind, false); err != nil {
			return Version{}, Kind{}, err
		}
		keys, _ = readKeys(k, w, acc.Caller)
	} else {
		key, err := writeKey(kind, k, w, acc.Caller, scope)
		if err != nil {
			return Version{}, Kind{}, err
		}
		keys = []string{key}
	}
	var last error = NotFound(ID{Kind: kind, Name: name}, version)
	for _, key := range keys {
		v, err := m.store.Get(ctx, ID{App: w.app, Scope: key, Kind: kind, Name: name}, version)
		if err != nil {
			last = err
			continue
		}
		if !acc.Caller.visible(v, k) {
			continue
		}
		return v, k, nil
	}
	return Version{}, Kind{}, last
}

// Get is one version (0: the latest) of an instance the caller sees, and
// with content its bytes (none for a tombstone). scope names the key for
// a participant or an operator ("": the kind's own in the call's scope).
func (m *Module) Get(ctx context.Context, acc Access, p Path, scope string, content bool) (Version, []byte, error) {
	w, err := m.whereOf(ctx, acc.Scope)
	if err != nil {
		return Version{}, nil, err
	}
	v, _, err := m.find(ctx, acc, w, p.Kind, p.Name, scope, p.Version)
	if err != nil || !content || v.Deleted {
		return v, nil, err
	}
	data, err := m.content(ctx, v)
	return v, data, err
}

// Versions is an instance's history (tombstones included), oldest first,
// when the caller sees its latest version (a deleted one: its last).
func (m *Module) Versions(ctx context.Context, acc Access, kind, name, scope string) ([]Version, error) {
	w, err := m.whereOf(ctx, acc.Scope)
	if err != nil {
		return nil, err
	}
	k, err := kindOf(acc.Decl, kind)
	if err != nil {
		return nil, err
	}
	var keys []string
	if a := acc.Caller.Actor; a != nil {
		if k, err = actorKind(acc.Decl, *a, kind, false); err != nil {
			return nil, err
		}
		keys, _ = readKeys(k, w, acc.Caller)
	} else {
		key, err := writeKey(kind, k, w, acc.Caller, scope)
		if err != nil {
			return nil, err
		}
		keys = []string{key}
	}
	for _, key := range keys {
		all, err := m.store.Versions(ctx, ID{App: w.app, Scope: key, Kind: kind, Name: name})
		if domain.HasCode(err, "not_found") {
			continue
		}
		if err != nil {
			return nil, err
		}
		// the latest version carries the instance's owner (a tombstone its
		// deleted instance's): an owner of an earlier instance of the name
		// reads nothing of the one created after its delete
		if acc.Caller.mayReadKind(kind, k) {
			return all, nil
		}
		if acc.Caller.visible(all[len(all)-1], k) {
			return ownLife(all), nil // seen only as its owner
		}
	}
	return nil, NotFound(ID{Kind: kind, Name: name}, 0)
}

// Write is one write of a named artifact: whole content (Content), a
// merge patch of a structured kind (Patch), or a delete. IfVersion is the
// optimistic check (nil: none). Owner names the owning participant (by id,
// p2, present in the actor's session) when an actor creates an instance, of
// any kind (ignored afterwards: an owner is never moved). CallID makes the write idempotent: a second write with one
// call id on one instance stores nothing and answers the version the first
// stored (Written.Replayed). Scope names the key for a participant or an
// operator ("": the kind's own in the call's scope). Mime is a text kind's
// content mime when it is not the kind's.
type Write struct {
	Kind, Name string
	Content    []byte
	Mime       string
	Patch      json.RawMessage
	Delete     bool
	IfVersion  *int
	Owner      string
	CallID     string
	Scope      string
}

// Written is what a write stored. Unchanged says the write would not have
// changed the content, mime or owner (nothing was stored; Version is the
// current one);
// Replayed that the call id had written already (Version is what it
// wrote). Changed is what a write of a structured kind changed (Changes),
// MoreChanged how many changes past the cap it leaves out.
type Written struct {
	Version     Version
	Unchanged   bool
	Replayed    bool
	Changed     map[string]FieldChange
	MoreChanged int
}

// Stored reports a write that stored a new version (one a step records).
func (r Written) Stored() bool { return !r.Unchanged && !r.Replayed }

// patchAttempts is how often a patch without if_version re-reads and
// re-applies when another writer moved the instance in between: a merge
// patch changes only its own fields, so it is applied to the newest
// version, never over it.
const patchAttempts = 3

// Write writes, patches or deletes an instance as the caller.
func (m *Module) Write(ctx context.Context, acc Access, wr Write) (Written, error) {
	w, err := m.whereOf(ctx, acc.Scope)
	if err != nil {
		return Written{}, err
	}
	k, err := kindOf(acc.Decl, wr.Kind)
	if err != nil {
		return Written{}, err
	}
	c := acc.Caller
	if a := c.Actor; a != nil {
		if k, err = actorKind(acc.Decl, *a, wr.Kind, true); err != nil {
			return Written{}, err
		}
	}
	if !ValidName(wr.Name) {
		return Written{}, domain.Invalid(fmt.Sprintf("artifact name %q: a letter or digit then up to 127 of letters, digits, _, - and .", wr.Name),
			domain.FieldDetail("name", "format.name", "a letter or digit then up to 127 of letters, digits, _, - and ."))
	}
	scope, err := writeKey(wr.Kind, k, w, c, wr.Scope)
	if err != nil {
		return Written{}, err
	}
	// a participant's write through a session that ended is refused, as a post
	// is: what lives on past it is written at the partition
	if c.Actor == nil && w.session != nil && w.session.Status != domain.SessionRunning && ScopeAcross(scope) == AcrossSession {
		return Written{}, domain.Conflict(domain.CodeSessionClosing, fmt.Sprintf("session %q is %s: it takes no more writes", w.session.ID, w.session.Status)).WithRetryable(false)
	}
	id := ID{App: w.app, Scope: scope, Kind: wr.Kind, Name: wr.Name}
	wc := writer{id: id}
	switch {
	case c.Actor != nil:
		wc.by = c.Actor.ID
		if w.session != nil {
			wc.session = w.session.ID
		}
		if wr.Owner != "" {
			if w.session == nil {
				return Written{}, domain.Invalid("owner names a participant of the session", domain.FieldDetail("owner", "unknown_participant", "a participant id (p1, p2 …)"))
			}
			p, ok := domain.FindParticipant(*w.session, wr.Owner)
			if !ok || !p.Present() {
				return Written{}, domain.Invalid(fmt.Sprintf("owner %q is not a present participant of this session", wr.Owner), domain.FieldDetail("owner", "unknown_participant", "a participant id (p1, p2 …)"))
			}
			wc.owner = p.Subject // the participant the actor names; none when it names none
		}
	default:
		id := c.Edge.Identity
		wc.bySubject = id.Subject
		if id.Actor != nil {
			wc.postedBy = id.Actor.Subject
		}
		wc.by = "operator:" + id.Subject
		if p := c.Edge.Participant; p != nil {
			wc.by, wc.role = p.ID, p.Role
		}
		if w.session != nil {
			wc.session = w.session.ID
		}
		if c.mayOwn() {
			wc.owner = c.subject() // a signed-in participant; an operator owns nothing
		}
	}
	if wr.CallID != "" {
		// a retried call answers what it wrote, before any other check (its
		// if_version is stale by its own write)
		if v, ok, err := m.byCall(ctx, id, wr.CallID); err != nil || ok {
			if err == nil && c.Actor == nil {
				// on the route a repeat is the first write's only when its
				// request is the same, as a keyed post's is
				same, serr := m.sameRequest(ctx, v, k, wr)
				if serr != nil {
					return Written{}, serr
				}
				if !same {
					return Written{}, domain.Conflict(domain.CodeIdempotencyKey, fmt.Sprintf("call id %q wrote %s/%s already with other content: send a new Idempotency-Key for a different request, or the same body again", wr.CallID, wr.Kind, wr.Name)).
						WithDetails(domain.Detail{Field: domain.IdempotencyKeyHeader, Code: "reused", Message: "send a new key for a different request, or the same body again"}).
						WithRetryable(false)
				}
			}
			return Written{Version: v, Replayed: ok}, err
		}
	}
	limits, err := m.limitsOf(ctx, w)
	if err != nil {
		return Written{}, err
	}
	for attempt := 1; ; attempt++ {
		res, err := m.writeOnce(ctx, c, k, wc, wr, limits)
		if err == nil || len(wr.Patch) == 0 || wr.IfVersion != nil || attempt >= patchAttempts || !domain.HasCode(err, CodeVersion) {
			if err == nil && res.Stored() {
				m.dropIndex(id)
			}
			return res, err
		}
	}
}

// sameRequest reports whether wr is the request that stored v: the same
// delete flag, mime, patch (as recorded, compacted) and, for a whole write,
// content bytes (the stored blob is read: the version keeps a ref, no
// digest).
func (m *Module) sameRequest(ctx context.Context, v Version, k Kind, wr Write) (bool, error) {
	if v.Deleted != wr.Delete {
		return false, nil
	}
	if wr.Delete {
		return true, nil
	}
	mime := k.ContentMime()
	if !k.Structured() && wr.Mime != "" {
		mime = wr.Mime
	}
	if v.Mime != mime {
		return false, nil
	}
	if len(wr.Patch) > 0 {
		return bytes.Equal(v.Patch, compactJSON(wr.Patch)), nil
	}
	if len(v.Patch) > 0 {
		return false, nil
	}
	data, err := m.content(ctx, v)
	if err != nil {
		return false, err
	}
	return bytes.Equal(data, wr.Content), nil
}

// writer is who writes where, as the version row records it.
type writer struct {
	id        ID
	by        string
	postedBy  string
	bySubject string
	role      string
	session   string
	owner     string
}

// byCall is the version of the instance call wrote, if it wrote one.
func (m *Module) byCall(ctx context.Context, id ID, call string) (Version, bool, error) {
	all, err := m.store.Versions(ctx, id)
	if domain.HasCode(err, "not_found") {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, err
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].CallID == call {
			return all[i], true, nil
		}
	}
	return Version{}, false, nil
}

// ownLife is the versions of the instance the latest of all belongs to:
// those after the last tombstone before it (the latest itself may be its
// own tombstone). An owner is shown these, never an earlier instance of
// the name another owned.
func ownLife(all []Version) []Version {
	start := 0
	for i := len(all) - 2; i >= 0; i-- {
		if all[i].Deleted {
			start = i + 1
			break
		}
	}
	return all[start:]
}

// judgedVersion is the version a write was judged against: cur's, or for
// a name with no live version its latest (a tombstone's), 0 when it has
// none.
func (m *Module) judgedVersion(ctx context.Context, id ID, cur *Version) (int, error) {
	if cur != nil {
		return cur.Version, nil
	}
	all, err := m.store.Versions(ctx, id)
	switch {
	case domain.HasCode(err, "not_found"):
		return 0, nil
	case err != nil:
		return 0, err
	}
	last := all[len(all)-1]
	if !last.Deleted {
		// created since the write read it: it judged a new name
		return 0, StaleVersion(id, 0, last.Version)
	}
	return last.Version, nil
}

func (m *Module) writeOnce(ctx context.Context, c Caller, k Kind, wc writer, wr Write, limits map[string]domain.ArtifactLimits) (Written, error) {
	id := wc.id
	var cur *Version
	latest, err := m.store.Get(ctx, id, 0)
	switch {
	case err == nil:
		cur = &latest
	case domain.HasCode(err, "not_found"):
	default:
		return Written{}, err
	}
	if !c.writable(wr.Kind, k, cur) {
		return Written{}, domain.Forbidden(fmt.Sprintf("you may not write %s/%s", wr.Kind, wr.Name))
	}
	now := m.clock.Now()
	row := Version{ID: id, CreatedBy: wc.by, PostedBy: wc.postedBy, BySubject: wc.bySubject, ByRole: wc.role, SessionID: wc.session, CallID: wr.CallID, CreatedAt: now}
	ifVersion := wr.IfVersion
	if wr.IfVersion != nil && cur != nil && *wr.IfVersion != cur.Version {
		return Written{}, StaleVersion(id, *wr.IfVersion, cur.Version) // stale already: say so before any work
	}
	if ifVersion == nil && !c.writesAny(wr.Kind) {
		// admitted by what it judged (the name is new, or the caller owns
		// it): the store writes it only on that version, so a writer that
		// created, or deleted and created, the name in between is never
		// written over (conflict.artifact_version)
		judged, err := m.judgedVersion(ctx, id, cur)
		if err != nil {
			return Written{}, err
		}
		ifVersion = &judged
	}
	if wr.Delete {
		if cur == nil {
			return Written{}, NotFound(id, 0)
		}
		v, stored, err := m.store.Delete(ctx, row, ifVersion)
		if err != nil {
			return Written{}, err
		}
		return Written{Version: v, Replayed: !stored}, nil
	}
	content, mime := wr.Content, k.ContentMime()
	if !k.Structured() && wr.Mime != "" {
		mime = wr.Mime
	}
	// the current version's content: a patch's base, and what a structured
	// write's changes are counted against
	var base []byte
	known := false
	if cur != nil {
		base, err = m.content(ctx, *cur)
		switch {
		case err == nil:
			known = true
		case len(wr.Patch) > 0:
			return Written{}, err
		}
	}
	var patch json.RawMessage
	if len(wr.Patch) > 0 {
		patch = compactJSON(wr.Patch)
		if !k.Structured() {
			return Written{}, domain.Invalid(fmt.Sprintf("%s artifacts hold text: write them whole, a patch is for structured kinds", wr.Kind), domain.FieldDetail("patch", "not_applicable", "the kind has no schema"))
		}
		if cur == nil {
			return Written{}, NotFound(id, 0)
		}
		if content, err = jsonmerge.Apply(base, wr.Patch); err != nil {
			return Written{}, domain.Invalid("the patch is not JSON: "+err.Error(), domain.FieldDetail("patch", "format.json", err.Error()))
		}
		if ifVersion == nil {
			v := cur.Version
			ifVersion = &v // applied to cur: land on it or re-read
		}
	}
	if err := checkContent(wr.Kind, k, content); err != nil {
		return Written{}, err
	}
	if known && cur.Mime == mime && sameContent(k, base, content) {
		// a write that changes nothing, whole or patch (found by the first
		// live artifact runs, 2026-10-04: a patch applied again made a
		// version each time; a weak model wrote one sheet eight times in a
		// turn): nothing is stored; the result names the current version
		return Written{Version: *cur, Unchanged: true}, nil
	}
	lim := k.LimitsFor(wr.Kind, limits)
	if len(patch) > lim.MaxBytes {
		return Written{}, &domain.Error{Code: CodeTooLarge,
			Reason:  fmt.Sprintf("the patch to %s/%s is %d bytes; a %s version (and a patch) holds at most %d", wr.Kind, wr.Name, len(patch), wr.Kind, lim.MaxBytes),
			Details: []domain.Detail{domain.FieldDetail("patch", "range.size", fmt.Sprintf("at most %d bytes", lim.MaxBytes))}}
	}
	if len(content) > lim.MaxBytes {
		return Written{}, &domain.Error{Code: CodeTooLarge,
			Reason:  fmt.Sprintf("%s/%s would be %d bytes; a %s version holds at most %d", wr.Kind, wr.Name, len(content), wr.Kind, lim.MaxBytes),
			Details: []domain.Detail{domain.FieldDetail("content", "range.size", fmt.Sprintf("at most %d bytes", lim.MaxBytes))}}
	}
	if cur == nil || cur.Deleted {
		live, err := m.store.List(ctx, Filter{App: id.App, Scopes: []string{id.Scope}, Kind: id.Kind})
		if err != nil {
			return Written{}, err
		}
		if len(live) >= lim.MaxCount {
			return Written{}, domain.Conflict(CodeCount, fmt.Sprintf("this scope holds %d %s artifacts, the most it may; delete one first", len(live), wr.Kind)).WithRetryable(false)
		}
	}
	blob, err := m.blobs.Put(ctx, Home(id.App, id.Scope), mime, content, wc.by, now)
	if err != nil {
		return Written{}, fmt.Errorf("store %s/%s content: %w", wr.Kind, wr.Name, err)
	}
	row.Ref, row.Bytes, row.Mime, row.Patch = blob.Ref, blob.Bytes, mime, patch
	if cur == nil {
		// the write creates the instance (or creates it again after a
		// delete): its owner is the writer's; a later write never moves it
		// (the store keeps the live instance's)
		row.Owner = wc.owner
	}
	v, stored, err := m.store.Put(ctx, row, ifVersion)
	if err != nil {
		return Written{}, err
	}
	res := Written{Version: v}
	if !stored {
		// the store's own no-ops: this call's earlier write, or the same
		// content landing from a concurrent writer
		res.Replayed = row.CallID != "" && v.CallID == row.CallID
		res.Unchanged = !res.Replayed
	}
	if stored && known && k.Structured() {
		res.Changed, res.MoreChanged = Changes(base, content)
	}
	return res, nil
}

// compactJSON is raw without insignificant whitespace (as it rides in an
// event and on the version row).
func compactJSON(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return raw
	}
	return buf.Bytes()
}
