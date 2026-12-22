// Package artifacts is the artifacts resource module
// (docs/2026-10-04-design-resource.md §4): named, versioned documents that more than
// one writer changes (an agent, a participant, an operator, another session),
// and search over them and the bundle's reference files.
//
// A bundle declares the kinds it uses under uses.artifacts.kinds (Decl);
// every write is a new immutable version whose content is a blob of the
// node's domain.ArtifactStore (content-addressed) and whose index row
// (Version) lives in the module's own Store. One set of operations serves
// every caller (Module.List, Get, Versions, Write, Search): an agent's
// tools and a behavior's methods (For), a participant's and an operator's
// routes (Routes), and a test's code in-process. Who may do what is the
// caller (Caller): an agent by the kinds its definition lists
// (`.artifacts([...])`) and the kind's agents axis; a participant by the actions
// its role is granted (artifacts.read, artifacts.write, artifacts.create,
// each optionally narrowed to a kind: artifacts.write:sheet) and by what it
// owns (the creator owns what it creates); an operator, everything.
//
// The package imports domain and module only.
package artifacts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// Name is the module's name: the key a bundle declares it under
// (uses.artifacts) and the first segment of its actions.
const Name = "artifacts"

// Actions. Each may be narrowed to a kind in a grant
// ("artifacts.read:sheet"): the plain action grants it on every kind.
// Create creates an instance (its creator owns it) and writes the ones the
// caller owns; write writes, patches and deletes every instance.
const (
	ActionRead   = "artifacts.read"
	ActionWrite  = "artifacts.write"
	ActionCreate = "artifacts.create"
)

// DocsSource is reserved: the shipped reference files are that source of
// search and read, never a kind.
const DocsSource = "docs"

var (
	kindRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
)

// ValidKind reports a kind name: a lower-case letter then up to 31 of
// a-z, 0-9, _ and -; never "docs".
func ValidKind(s string) bool { return s != DocsSource && kindRE.MatchString(s) }

// ValidName reports an instance name: a letter or digit then up to 127 of
// letters, digits, _, - and .
func ValidName(s string) bool { return nameRE.MatchString(s) }

// Codes of the module's failures.
const (
	CodeVersion          = "conflict.artifact_version"      // a stale if_version
	CodeCount            = "conflict.artifact_count"        // the scope holds max_count names of the kind
	CodeTooLarge         = "req.invalid.artifact_too_large" // a version over max_bytes
	CodeContent          = "req.invalid.artifact_content"   // content the kind refuses (not JSON, the schema)
	CodeInvalidPartition = "req.invalid.partition"          // a partition-wide kind where there is no partition
)

// ---- versions -------------------------------------------------------------------------------

// ID names one instance in the index: the app, the scope key it lives
// under (scope keys, below), the kind and the name.
type ID struct {
	App   string `json:"app"`
	Scope string `json:"scope"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// Version is one row of the index: a version of an instance. Ref, Bytes
// and Mime are the content's in the blob store (under Home); a tombstone
// (Deleted) has none. Owner is the owning participant's subject ("" for
// none), set by the version that creates the instance (its first, or the
// first after a delete) and carried by the store to every later version
// of it, its tombstone included. CreatedBy is a participant id, an actor id or
// "operator:<subject>"; PostedBy the subject of a caller who wrote for the
// participant CreatedBy names ("" otherwise).
//
// The writer, whole on the row, so a version's history never needs a
// ledger: BySubject is the writer's identity subject ("" for an actor,
// which CreatedBy names), ByRole the role it wrote in ("" for an actor or
// an operator), SessionID the session the write went through ("" outside
// any), Patch the merge patch that made the version when a patch did.
// CallID is the call the version was written by: a second write of one
// call id on one instance stores nothing and answers this version.
type Version struct {
	ID
	Version   int             `json:"version"`
	Ref       string          `json:"ref,omitempty"`
	Bytes     int64           `json:"bytes"`
	Mime      string          `json:"mime,omitempty"`
	Owner     string          `json:"owner,omitempty"`
	CreatedBy string          `json:"created_by"`
	PostedBy  string          `json:"posted_by,omitempty"`
	BySubject string          `json:"by_subject,omitempty"`
	ByRole    string          `json:"by_role,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Patch     json.RawMessage `json:"patch,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	Deleted   bool            `json:"deleted,omitempty"`
}

// Path is "kind/name@version".
func (v Version) Path() string { return v.Kind + "/" + v.Name + "@" + strconv.Itoa(v.Version) }

// Tombstone is the tombstone Store.Delete stores for v: its instance,
// writer and call, no content, no patch, Deleted.
func Tombstone(v Version) Version {
	v.Ref, v.Bytes, v.Mime, v.Owner, v.Patch, v.Deleted = "", 0, "", "", nil, true
	return v
}

// NotFound is the not-found error of an instance (a version when > 0).
func NotFound(id ID, version int) *domain.Error {
	name := id.Kind + "/" + id.Name
	if version > 0 {
		name += "@" + strconv.Itoa(version)
	}
	return domain.NotFound("artifact", name)
}

// StaleVersion is the conflict of a stale if_version.
func StaleVersion(id ID, want, latest int) *domain.Error {
	return domain.Conflict(CodeVersion, fmt.Sprintf("%s/%s is at version %d, not %d: read it again and decide", id.Kind, id.Name, latest, want)).WithRetryable(false)
}

// CheckIfVersion is the if_version rule every store applies.
func CheckIfVersion(id ID, ifVersion *int, latest int) error {
	if ifVersion != nil && *ifVersion != latest {
		return StaleVersion(id, *ifVersion, latest)
	}
	return nil
}

// SortVersions orders latest rows by kind, name, scope.
func SortVersions(vs []Version) {
	sort.Slice(vs, func(i, j int) bool {
		a, b := vs[i], vs[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Scope < b.Scope
	})
}

// Filter selects instances of an app for Store.List: under one of Scopes
// (exact keys), or anywhere in the session SessionTree names
// ("session:<id>" and every key below it); of Kind, with a name starting
// with Prefix, and owned by the subject Owner when set. No scopes and no
// tree: every scope.
type Filter struct {
	App         string
	Scopes      []string
	SessionTree string
	Kind        string
	Prefix      string
	Owner       string
	// Tombstoned lists an instance whose latest version is a tombstone too
	// (the tombstone): what a fork as of an earlier time needs, since the
	// name may have been live then.
	Tombstoned bool
}

// Admits reports whether f selects an instance (Owner aside: AdmitsVersion).
func (f Filter) Admits(id ID) bool {
	if id.App != f.App || f.Kind != "" && id.Kind != f.Kind || !strings.HasPrefix(id.Name, f.Prefix) {
		return false
	}
	if len(f.Scopes) == 0 && f.SessionTree == "" {
		return true
	}
	if slices.Contains(f.Scopes, id.Scope) {
		return true
	}
	return f.SessionTree != "" && InSessionTree(id.Scope, f.SessionTree)
}

// AdmitsVersion reports whether f selects an instance whose latest version
// is v: Admits, and the owner when f names one.
func (f Filter) AdmitsVersion(v Version) bool {
	return f.Admits(v.ID) && (f.Owner == "" || v.Owner == f.Owner)
}

// Store is the module's index of versions (docs/2026-10-04-design-resource.md §1: a
// module's storage is its own). Implementations: store/memory,
// store/sqlite, store/postgres; the contract is storetest.
//
// Put stores v as the instance's next version (one past its latest,
// tombstones included; 1 for a new name), assigned atomically: two
// concurrent puts never share a number. With v.CallID set, a put on an
// instance that already has a version of that call id stores nothing and
// returns that version with stored false, whatever ifVersion says (a
// retried call). Otherwise, with ifVersion set, the latest version must be
// *ifVersion (0: the name has none) or the put fails
// conflict.artifact_version and stores nothing. A put whose content (Ref,
// content-addressed), Mime and owner equal the live latest version's
// stores nothing and returns that version with stored false (identical
// writes store nothing: found by a live run whose model wrote one sheet
// eight times in a turn). A put or a delete on a name whose latest version
// is live keeps that version's Owner whatever v says (an owner is set when
// the instance is created and never moved); a put that creates the name or
// revives it after a delete stores v's Owner (the new creator's, "" for
// none). Deleted is
// ignored (Delete writes tombstones). The writer's fields, CallID and Patch
// are stored as given and returned on every read.
//
// Delete writes a tombstone (Tombstone(v)) as the next version of the
// instance v names, with the call id and ifVersion rules of Put;
// not_found.artifact when the name has no live latest version (and no
// version of v's call id).
//
// Get is one version (0: the latest, which is not_found.artifact when the
// name has none or its latest is a tombstone); an explicit version that is
// a tombstone is returned with Deleted.
//
// List is the latest live version of every instance the filter admits
// (with Tombstoned, the latest version whatever it is), ordered by kind,
// name, scope; empty, never an error, when none.
//
// Versions is every version of an instance, tombstones included, oldest
// first; not_found.artifact when it has none.
//
// DeleteSession removes every version under the session's keys
// ("session:<id>" and below) of app; DeleteScope every version under one
// scope key exactly. Each returns how many instances went, and is
// idempotent.
//
// CopySession copies every version under "session:<from>" (that key
// exactly: the session-wide instances) written at or before asOf (all of
// them when asOf is zero) to "session:<to>", rows as they are (versions,
// writers, call ids); a version the fork already has is left alone, so a
// repeat changes nothing. A name whose first version came after asOf is
// absent in the fork.
type Store interface {
	Put(ctx context.Context, v Version, ifVersion *int) (Version, bool, error)
	Delete(ctx context.Context, v Version, ifVersion *int) (Version, bool, error)
	Get(ctx context.Context, id ID, version int) (Version, error)
	List(ctx context.Context, f Filter) ([]Version, error)
	Versions(ctx context.Context, id ID) ([]Version, error)
	DeleteSession(ctx context.Context, app, session string) (int, error)
	DeleteScope(ctx context.Context, app, scope string) (int, error)
	CopySession(ctx context.Context, app, from, to string, asOf time.Time) error
	// SessionScopesAfter is the (app, scope) pairs of the session scopes
	// ("session:<id>" and below; the app's and a partition's are no
	// session's) that hold a version, in app then scope order, at most limit
	// of those after the pair after (the zero ScopeKey starts): the
	// consistency checker's sweep, read from the index on (app, scope).
	SessionScopesAfter(ctx context.Context, after ScopeKey, limit int) ([]ScopeKey, error)
	// SessionRows is what the session's tree holds of an app (its own scope
	// and the scopes under it): how many versions, and when the newest was
	// written (what DeleteSession removes). The zero SessionRows is nothing.
	SessionRows(ctx context.Context, app, session string) (SessionRows, error)
}

// ScopeKey is an app's scope: the checker's sweep reads in this order.
// Rows, on what a sweep returns, is how many versions the scope holds: the
// index entries the sweep read for it (a cursor's Rows is not read).
type ScopeKey struct {
	App, Scope string
	Rows       int
}

// SessionScopeFloor is the lowest scope of a session ("session:<id>…"): the
// sweep starts no lower. The scopes of sessions are those from it up to, not
// including, "session;" (the byte after the colon), compared bytewise.
const SessionScopeFloor = "session:"

// SweepSessionScopes is the sweep of the session scopes of every app, in
// app then scope order, at most limit past the cursor after, for the stores
// that read one app at a time: scopes is one app's session scopes past a
// scope (bytewise, bounded to the session range, at most n), nextApp the
// first app after another (false for none). An app that keeps no session
// scope costs one nextApp call, never a read of its other scopes.
func SweepSessionScopes(ctx context.Context, after ScopeKey, limit int,
	scopes func(ctx context.Context, app, afterScope string, n int) ([]ScopeKey, error),
	nextApp func(ctx context.Context, after string) (string, bool, error)) ([]ScopeKey, error) {
	var out []ScopeKey
	app, scope := after.App, after.Scope
	for len(out) < limit {
		if scope < SessionScopeFloor {
			scope = SessionScopeFloor
		}
		got, err := scopes(ctx, app, scope, limit-len(out))
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
		if len(out) >= limit {
			break
		}
		next, ok, err := nextApp(ctx, app)
		if err != nil || !ok {
			return out, err
		}
		app, scope = next, ""
	}
	return out, nil
}

// SessionRows is what the artifacts module holds of one session.
type SessionRows struct {
	Versions int
	// Newest is when the newest version was written (zero for none).
	Newest time.Time
}

// ---- scope keys and homes ---------------------------------------------------------------------

// Scope keys: where an instance lives in the index. One per cell of the
// two axes that names a different set of sessions or agents: "app",
// "partition:<p>", "session:<id>" (among all or listed definitions), and
// for the agent-private cells "session:<id>/agent:<actor>" (self) and
// "session:<id>/group:<spawn group>" (subtree).
const (
	ScopeApp            = "app"
	scopePartitionKey   = "partition:"
	scopeSessionKey     = "session:"
	scopeAgentSegment   = "/agent:"
	scopeSubtreeSegment = "/group:"
)

// PartitionScope is a partition's key.
func PartitionScope(p string) string { return scopePartitionKey + p }

// SessionScope is a session's own key.
func SessionScope(id string) string { return scopeSessionKey + id }

// ScopeAcross is the across a scope key names.
func ScopeAcross(scope string) Across {
	switch {
	case scope == ScopeApp:
		return AcrossApp
	case strings.HasPrefix(scope, scopePartitionKey):
		return AcrossPartition
	}
	return AcrossSession
}

// ScopeSession is the session a session-wide key names; "" otherwise.
func ScopeSession(scope string) string {
	if !strings.HasPrefix(scope, scopeSessionKey) {
		return ""
	}
	id, _, _ := strings.Cut(strings.TrimPrefix(scope, scopeSessionKey), "/")
	return id
}

// ScopePartition is the partition a partition-wide key names; "" otherwise.
func ScopePartition(scope string) string {
	if !strings.HasPrefix(scope, scopePartitionKey) {
		return ""
	}
	return strings.TrimPrefix(scope, scopePartitionKey)
}

// InSessionTree reports whether scope is session's own key or one below it.
func InSessionTree(scope, session string) bool {
	base := SessionScope(session)
	return scope == base || strings.HasPrefix(scope, base+"/")
}

// Home is where an instance's content lives in the blob store
// (domain.ArtifactStore keys blobs by a home): a session-wide instance's
// under its session, so a session's deletion takes it; a partition's under
// "artifacts~<app>~p~<partition>" and the app's under "artifacts~<app>~app",
// homes of the module's own that no session id can be (a session id never
// holds "~") and that DeleteScope's caller removes (Module.DeletePartition).
func Home(app, scope string) string {
	if id := ScopeSession(scope); id != "" {
		return id
	}
	if p := ScopePartition(scope); p != "" {
		return "artifacts~" + url.PathEscape(app) + "~p~" + url.PathEscape(p)
	}
	return "artifacts~" + url.PathEscape(app) + "~app"
}

// ---- references -------------------------------------------------------------------------------

// Path names an instance (and a version) as the model and the tools write
// it: "kind/name" or "kind/name@3".
type Path struct {
	Kind    string
	Name    string
	Version int // 0: the latest
}

// String is "kind/name" or "kind/name@v".
func (p Path) String() string {
	s := p.Kind + "/" + p.Name
	if p.Version > 0 {
		s += "@" + strconv.Itoa(p.Version)
	}
	return s
}

// ParsePath reads "kind/name[@version]".
func ParsePath(s string) (Path, error) {
	s = strings.TrimSpace(s)
	kind, rest, ok := strings.Cut(s, "/")
	if !ok {
		return Path{}, fmt.Errorf("%q is not kind/name[@version]", s)
	}
	p := Path{Kind: kind, Name: rest}
	if name, v, ok := strings.Cut(rest, "@"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Path{}, fmt.Errorf("%q: a version is a positive number", s)
		}
		p.Name, p.Version = name, n
	}
	if !ValidKind(p.Kind) || !ValidName(p.Name) {
		return Path{}, fmt.Errorf("%q is not kind/name[@version]", s)
	}
	return p, nil
}

// Preview is the start of content as a placeholder and a listing show it:
// at most n bytes, cut on a rune boundary, whitespace folded.
func Preview(content []byte, n int) string {
	s := strings.Join(strings.Fields(string(content)), " ")
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// ---- events -----------------------------------------------------------------------------------

// The entries a write from a step emits on the writing actor's outbox (For
// none): facts and references, never content.
const (
	EventWritten = "artifact_written" // a version was written (Event)
	EventDeleted = "artifact_deleted" // a tombstone version was written (Event)
)

// MaxEventPatch is the largest patch an artifact_written entry carries; a
// bigger one is left out (the version is whole in the store).
const MaxEventPatch = 8 << 10

// Event is an artifact_written or artifact_deleted entry. AgentID is the
// writing actor's; By is CreatedBy. Owner is the instance's owning
// subject. Patch is the merge patch that made the version, when there was
// one and it fits MaxEventPatch.
type Event struct {
	AgentID   string          `json:"agent_id,omitempty"`
	Kind      string          `json:"kind"`
	Name      string          `json:"name"`
	Scope     string          `json:"scope"`
	Version   int             `json:"version"`
	Ref       string          `json:"ref,omitempty"`
	Bytes     int64           `json:"bytes,omitempty"`
	By        string          `json:"by"`
	PostedBy  string          `json:"posted_by,omitempty"`
	Owner     string          `json:"owner,omitempty"`
	Patch     json.RawMessage `json:"patch,omitempty"`
	Partition string          `json:"partition,omitempty"`
}

// EventOf is the entry type and body recording a stored version.
func EventOf(v Version, agentID string) (string, json.RawMessage) {
	p := Event{AgentID: agentID, Kind: v.Kind, Name: v.Name, Scope: v.Scope, Version: v.Version, Ref: v.Ref, Bytes: v.Bytes, By: v.CreatedBy, PostedBy: v.PostedBy,
		Owner: v.Owner, Partition: ScopePartition(v.Scope)}
	if len(v.Patch) > 0 && len(v.Patch) <= MaxEventPatch {
		p.Patch = v.Patch
	}
	typ := EventWritten
	if v.Deleted {
		typ, p.Ref, p.Bytes = EventDeleted, "", 0
	}
	raw, _ := json.Marshal(p)
	return typ, raw
}

// ---- pins: agent state ------------------------------------------------------------------------

// Pins: how many artifacts an agent keeps in its window at once, and how
// big a pinned version may be.
const (
	DefaultMaxPins = 2
	MaxPinBytes    = 8 << 10
)

// Pin is one pinned instance: the agent's cell decides its scope.
type Pin struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// String is "kind/name".
func (p Pin) String() string { return p.Kind + "/" + p.Name }

// State is the module's part of an agent's state (state.artifacts): the
// pinned artifacts, in pin order. It rides the agent's state, committed
// with the call that changed it; there are no pin events.
type State struct {
	Pinned []Pin `json:"pinned"`
}

// StateOf reads the module's state; empty when none or malformed.
func StateOf(raw json.RawMessage) State {
	var s State
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// ---- changes ----------------------------------------------------------------------------------

// FieldChange is one field a write changed: its value before and after
// (null when absent).
type FieldChange struct {
	From json.RawMessage `json:"from"`
	To   json.RawMessage `json:"to"`
}

// MaxChanges bounds the changes a write result lists; the rest are counted.
const MaxChanges = 10

// changeDepth is how deep Changes follows objects present on both sides.
const changeDepth = 3

// Changes is what changed between two versions of a structured artifact:
// by dotted path, the fields whose values differ, following objects
// present on both sides to depth 3 (a deeper object, an array, or a field
// present on one side only is reported whole, null for the absent side).
// At most MaxChanges are returned, the first by path; more is how many
// were left out. Content that is not a JSON object on both sides changes
// nothing here.
func Changes(before, after []byte) (changed map[string]FieldChange, more int) {
	var b, a any
	if decodeValue(before, &b) != nil || decodeValue(after, &a) != nil {
		return nil, 0
	}
	bo, ok1 := b.(map[string]any)
	ao, ok2 := a.(map[string]any)
	if !ok1 || !ok2 {
		return nil, 0
	}
	all := map[string]FieldChange{}
	diffObjects("", bo, ao, 1, all)
	paths := make([]string, 0, len(all))
	for p := range all {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, 0
	}
	changed = map[string]FieldChange{}
	for i, p := range paths {
		if i == MaxChanges {
			return changed, len(paths) - MaxChanges
		}
		changed[p] = all[p]
	}
	return changed, 0
}

func diffObjects(prefix string, before, after map[string]any, depth int, out map[string]FieldChange) {
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	for k := range keys {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		bv, inB := before[k]
		av, inA := after[k]
		bo, okB := bv.(map[string]any)
		ao, okA := av.(map[string]any)
		if inB && inA && okB && okA && depth < changeDepth {
			diffObjects(path, bo, ao, depth+1, out)
			continue
		}
		bj, aj := canonicalJSON(bv, inB), canonicalJSON(av, inA)
		if !bytes.Equal(bj, aj) {
			out[path] = FieldChange{From: bj, To: aj}
		}
	}
}

// canonicalJSON is v as JSON with sorted keys; null when absent.
func canonicalJSON(v any, present bool) json.RawMessage {
	if !present {
		return json.RawMessage(`null`)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return raw
}

// sameContent says whether two contents of a kind are the same version's:
// a structured kind's compare as JSON values, a text kind's byte for byte.
func sameContent(k Kind, a, b []byte) bool {
	if !k.Structured() {
		return bytes.Equal(a, b)
	}
	var av, bv any
	if decodeValue(a, &av) != nil || decodeValue(b, &bv) != nil {
		return bytes.Equal(a, b)
	}
	return bytes.Equal(canonicalJSON(av, true), canonicalJSON(bv, true))
}

func decodeValue(raw []byte, v *any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data after the JSON value")
	}
	return nil
}
