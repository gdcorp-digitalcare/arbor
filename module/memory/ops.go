package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// MaxTextBytes bounds one note's text.
const MaxTextBytes = 32 << 10

// MaxDescriptionBytes bounds one note's description.
const MaxDescriptionBytes = 200

// CodeNoPartition refuses a partition note where there is no partition.
const CodeNoPartition = "req.invalid.partition"

// Viewer is who reads or writes: an actor of a session (Actor set), or a
// person at a scope: an operator, who sees and deletes everything there and
// writes what the declaration allows (Within), or
// a participant, who sees the notes among all and writes the declared ones
// among all.
type Viewer struct {
	App, Partition, Session string
	Actor                   *module.ActorScope
	Operator                bool
	By                      string // who a write is stamped with
}

// ActorViewer is an actor as a viewer.
func ActorViewer(a module.ActorScope) Viewer {
	return Viewer{App: a.Session.App, Partition: a.Session.Partition, Session: a.Session.ID, Actor: &a, By: a.Actor}
}

// SpawnGroup is the spawn group an actor writes its subtree notes into:
// its parent's id, or its own for a root. The group of P's children is P's
// id, so P reads both SpawnGroup(P) and P.
func SpawnGroup(a module.ActorScope) string {
	if a.Parent != "" {
		return a.Parent
	}
	return a.Actor
}

// filter is every place the viewer may read: its session, its partition,
// the app.
func (v Viewer) filter(key string) Filter {
	f := Filter{App: v.App, AppWide: true, Key: key}
	if v.Session != "" {
		f.Sessions = []string{v.Session}
	}
	if v.Partition != "" {
		f.Partitions = []string{v.Partition}
	}
	return f
}

// Visible is the visibility rule, the one function every reader applies:
// whether v sees n. Place: a session note is the viewer's session's, a
// partition note its partition's, an app note its app's. Among: all,
// anyone; actor, the writer; definition, every instance of the writer's
// definition; subtree, the spawn group the owner names; a group, an actor
// whose definition the group lists. A person sees what is among all; an
// operator everything at the places it reads.
func Visible(n Note, v Viewer, d Decl) bool {
	if n.App != v.App {
		return false
	}
	switch n.Across() {
	case AcrossSession:
		if v.Session == "" || n.Session != v.Session {
			return false
		}
	case AcrossPartition:
		if v.Partition == "" || n.Partition != v.Partition {
			return false
		}
	}
	if v.Operator {
		return true
	}
	if n.Among == AmongAll {
		return n.Owner == ""
	}
	a := v.Actor
	if a == nil {
		return false
	}
	switch n.Among {
	case AmongActor:
		return n.Owner == a.Actor
	case AmongDefinition:
		return a.Definition != "" && n.Owner == a.Definition
	case AmongSubtree:
		return n.Owner == SpawnGroup(*a) || n.Owner == a.Actor
	}
	g := n.Among.Group()
	return d.InGroup(g, a.Definition) && n.Owner == g
}

// ownerOf is the owner a note of scope s written by v has.
func ownerOf(s Scope, v Viewer) string {
	switch s.Among {
	case AmongAll:
		return ""
	case AmongActor:
		if v.Actor != nil {
			return v.Actor.Actor
		}
	case AmongDefinition:
		if v.Actor != nil {
			return v.Actor.Definition
		}
	case AmongSubtree:
		if v.Actor != nil {
			return SpawnGroup(*v.Actor)
		}
	default:
		return string(s.Among)
	}
	return ""
}

// place is the ref of key at scope s, written or read by v; a partition
// note where there is no partition is refused, as is a note among actors
// for a person (who is none) unless an owner is given.
func place(s Scope, v Viewer, key, owner string) (Ref, error) {
	ref := Ref{App: v.App, Among: s.Among, Key: key, Owner: owner}
	if owner == "" {
		ref.Owner = ownerOf(s, v)
	}
	switch s.Across {
	case AcrossSession:
		if v.Session == "" {
			return Ref{}, domain.Invalid(fmt.Sprintf("note %q is a session's, and there is no session here", key), domain.FieldDetail("session", "required", "a session note needs ?session="))
		}
		ref.Session = v.Session
	case AcrossPartition:
		if v.Partition == "" {
			return Ref{}, &domain.Error{Code: CodeNoPartition, Reason: fmt.Sprintf("note %q is shared across the partition, and this session is in none", key),
				Details: []domain.Detail{domain.FieldDetail("scope", "no_partition", "a partition note needs a session in a partition")}}
		}
		ref.Partition = v.Partition
	}
	switch s.Among {
	case AmongActor, AmongDefinition, AmongSubtree:
		if ref.Owner == "" {
			return Ref{}, domain.Invalid(fmt.Sprintf("note %q is among %s: name its owner", key, s.Among), domain.FieldDetail("owner", "required", "the actor, definition or spawn group the note belongs to"))
		}
	}
	return ref, nil
}

// Op is one operation's arguments, as methods, tools and routes take them.
type Op struct {
	Key         string `json:"key"`
	Text        string `json:"text"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
	Owner       string `json:"owner"` // operators only: whose note among actors
	// Route: the call is a route's, its key a client's Idempotency-Key, and a
	// repeat under it with another request is refused conflict.idempotency_key
	// (K-63), as an artifact route's and a post's are. Never decoded from a
	// body. The agent's tools and a behavior's methods keep first-wins: a
	// recorded call reruns on resume and may legitimately write new text
	// under the same call id (docs/scripting.md, ctx.use(module).call), so
	// its repeat answers the first result whatever it carries.
	Route bool `json:"-"`
}

// resolve is the scope of key for a write or delete by v: a declared key's
// declared scope (another is refused); otherwise the scope given, or
// working memory, which the declaration must allow an actor. A participant
// writes only declared keys among all; an operator any key at any scope
// here (a delete), and a write is held to the declaration after (Within).
func resolve(op Op, v Viewer, d Decl) (Scope, error) {
	key := op.Key
	if !ValidKey(key) {
		return Scope{}, domain.Invalid(fmt.Sprintf("note key %q: 1 to 128 bytes, no whitespace", key), domain.FieldDetail("key", "format", "1 to 128 bytes, no whitespace"))
	}
	given, err := ParseScope(op.Scope)
	if err != nil {
		return Scope{}, domain.Invalid("scope: "+err.Error(), domain.FieldDetail("scope", "enum", err.Error()))
	}
	decl, declared := d.Declared(key)
	if declared {
		sc := decl.Scope()
		if op.Scope != "" && given.OrDefault() != sc && !v.Operator {
			return Scope{}, declaredElsewhere(key, sc)
		}
		if op.Scope == "" || !v.Operator {
			given = sc
		}
	}
	if op.Scope == "" && !declared {
		if v.Actor == nil {
			given = Scope{AcrossApp, AmongAll}
			if v.Session != "" {
				given = Scope{AcrossSession, AmongAll}
			} else if v.Partition != "" {
				given = Scope{AcrossPartition, AmongAll}
			}
		} else {
			given = WorkingMemory
		}
	}
	sc := given.OrDefault()
	switch {
	case v.Operator:
		return sc, nil
	case v.Actor == nil:
		if !declared || sc.Among != AmongAll {
			return Scope{}, domain.Forbidden(fmt.Sprintf("a participant writes only the notes the app declares among all; %q is not one", key))
		}
		return sc, nil
	case !declared && !d.Allows(sc):
		return Scope{}, notAllowed(sc)
	}
	if g := sc.Among.Group(); g != "" && !d.InGroup(g, v.Actor.Definition) {
		return Scope{}, domain.Forbidden(fmt.Sprintf("note %q is among %s, and you are not", key, g))
	}
	return sc, nil
}

func declaredElsewhere(key string, sc Scope) error {
	return domain.Invalid(fmt.Sprintf("note %q is declared at %s", key, sc), domain.FieldDetail("scope", "declared", "the declaration fixes this key's scope: "+sc.String()))
}

func notAllowed(sc Scope) error {
	return domain.Invalid(fmt.Sprintf("an undeclared key is remembered at %s only; this app allows no %s", WorkingMemory, sc),
		domain.FieldDetail("scope", "not_allowed", "declare the key, or list the scope in uses.memory.scopes"))
}

// Within refuses a write of key at sc outside what the declaration names,
// whoever writes it (live RPG kernel run N8: an operator's write of a
// declared key at another scope stored an undeclared note beside it): a
// declared key is written at its declared scope only; an undeclared key in
// working memory or at a scope uses.memory.scopes lists. The refusal is
// the actor's: req.invalid, the scope detail "declared" or "not_allowed".
// A delete is not held to it, so an operator still removes a note an
// earlier declaration allowed.
func Within(key string, sc Scope, d Decl) error {
	if decl, ok := d.Declared(key); ok {
		if decl.Scope() != sc {
			return declaredElsewhere(key, decl.Scope())
		}
		return nil
	}
	if !d.Allows(sc) {
		return notAllowed(sc)
	}
	return nil
}

func (m *Module) callOf(v Viewer, callID string) Call {
	return Call{App: v.App, Session: v.Session, By: v.By, ID: callID, At: m.clock.Now()}
}

// Write creates or replaces a note as v (idempotent on callID), inside
// what the declaration names (Within) for every writer.
func (m *Module) Write(ctx context.Context, v Viewer, d Decl, callID string, op Op) (Result, error) {
	op.Key = strings.TrimSpace(op.Key)
	sc, err := resolve(op, v, d)
	if err != nil {
		return Result{}, err
	}
	if err := Within(op.Key, sc, d); err != nil {
		return Result{}, err
	}
	if len(op.Text) > MaxTextBytes {
		return Result{}, domain.Invalid(fmt.Sprintf("note %q is %d bytes; at most %d", op.Key, len(op.Text), MaxTextBytes), domain.FieldDetail("text", "range.size", fmt.Sprintf("at most %d bytes", MaxTextBytes)))
	}
	desc := strings.Join(strings.Fields(op.Description), " ")
	if desc == "" {
		if decl, ok := d.Declared(op.Key); ok {
			desc = decl.Description
		}
	}
	if len(desc) > MaxDescriptionBytes {
		return Result{}, domain.Invalid("a description is at most 200 bytes", domain.FieldDetail("description", "range.size", "at most 200 bytes"))
	}
	owner := ""
	if v.Operator {
		owner = op.Owner
	}
	ref, err := place(sc, v, op.Key, owner)
	if err != nil {
		return Result{}, err
	}
	call := m.callOf(v, callID)
	call.Digest = requestDigest("write", ref.App, ref.Partition, ref.Session, string(ref.Among), ref.Owner, ref.Key, desc, op.Text)
	res, err := m.store.Put(ctx, Write{Ref: ref, Description: desc, Text: op.Text, Call: call})
	return sameRequest(res, err, call, op.Route)
}

// requestDigest is a hash of the request a call makes: its parts, each
// length-prefixed so two different requests never encode the same.
func requestDigest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s;", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sameRequest is the store's answer to a call, unless the call is a route's
// (Op.Route) and its id was already used by another request (the digest the
// store recorded with it differs): then conflict.idempotency_key, as a post
// and an artifact route give. The store answers a repeat with the first
// result and its digest; the comparison is here so every store shares it.
// A tool's or a method's repeat answers the first result (Op.Route says
// why). The digest is not part of what the module returns.
func sameRequest(res Result, err error, c Call, route bool) (Result, error) {
	if err != nil {
		return Result{}, err
	}
	if route && c.ID != "" && res.Digest != c.Digest {
		return Result{}, domain.ErrIdempotencyKey()
	}
	res.Digest = ""
	return res, nil
}

// Delete removes a note as v (idempotent on callID). A note's identity is
// its scope and owner as well as its key (live RPG rerun N4), so:
//
//   - with a scope, the note of key at that scope is the one removed;
//   - without one, the notes of key v may write are looked up: exactly one
//     is removed, whatever its scope; several are refused (req.invalid,
//     the scopes to choose from in the reason and the scope detail); none
//     falls back to the key's default scope (resolve), as with a scope.
//
// Deleting a note that is not there is not an error here: Result.Deleted
// is false and Result.Scope is where it was looked for (the route answers
// 404, the tool and the method deleted: false).
func (m *Module) Delete(ctx context.Context, v Viewer, d Decl, callID string, op Op) (Result, error) {
	op.Key = strings.TrimSpace(op.Key)
	// The digest is of the request as made (key, scope and owner as given),
	// not of the note it resolved to: a retry after the delete finds no
	// note and resolves to the default scope, the same request.
	call := m.callOf(v, callID)
	owner := ""
	if v.Operator {
		owner = op.Owner
	}
	call.Digest = requestDigest("delete", op.Key, op.Scope, owner)
	sc, err := resolve(op, v, d)
	if err != nil && (op.Scope != "" || !ValidKey(op.Key)) {
		return Result{}, err
	}
	if op.Scope == "" {
		found, lerr := m.writable(ctx, v, d, op)
		if lerr != nil {
			return Result{}, lerr
		}
		switch len(found) {
		case 0:
		case 1:
			return m.deleteNote(ctx, found[0].Ref(), call, op.Route)
		default:
			scopes := make([]string, 0, len(found))
			for _, n := range found {
				s := n.Scope().String()
				if v.Operator && n.Owner != "" {
					s += " (owner " + n.Owner + ")"
				}
				scopes = append(scopes, s)
			}
			return Result{}, domain.Invalid(fmt.Sprintf("note %q is at %d scopes you may write: %s; name the one to delete with scope", op.Key, len(found), strings.Join(scopes, ", ")),
				domain.FieldDetail("scope", "ambiguous", "one of "+strings.Join(scopes, ", ")))
		}
	}
	if err != nil {
		return Result{}, err
	}
	ref, err := place(sc, v, op.Key, owner)
	if err != nil {
		return Result{}, err
	}
	return m.deleteNote(ctx, ref, call, op.Route)
}

func (m *Module) deleteNote(ctx context.Context, ref Ref, call Call, route bool) (Result, error) {
	res, err := m.store.Delete(ctx, ref, call)
	return sameRequest(res, err, call, route)
}

// writable is the notes of op.Key v sees and may write (and, for an
// operator naming one, of op.Owner): a note whose scope v may write the key
// at, and whose owner is the one v writes it as (an operator: any).
func (m *Module) writable(ctx context.Context, v Viewer, d Decl, op Op) ([]Note, error) {
	ns, err := m.List(ctx, v, d, "", op.Key)
	if err != nil {
		return nil, err
	}
	var out []Note
	for _, n := range ns {
		if v.Operator && op.Owner != "" && n.Owner != op.Owner {
			continue
		}
		sc, err := resolve(Op{Key: op.Key, Scope: n.Scope().String()}, v, d)
		if err != nil || sc != n.Scope() {
			continue
		}
		if !v.Operator {
			ref, err := place(sc, v, op.Key, "")
			if err != nil || ref != n.Ref() {
				continue
			}
		}
		out = append(out, n)
	}
	return out, nil
}

// NoteNotFound is the route's answer to a delete that removed nothing: it
// names the scope looked in.
func NoteNotFound(r Result) error {
	return &domain.Error{Code: "not_found.note", Reason: fmt.Sprintf("no note %q at %s (a note is its key at a scope and owner: name the scope, and an operator the owner, of the one to delete)", r.Key, r.Scope)}
}

// List is every note v sees, widest first; scope, when set, only that
// scope's (an across alone: every among of it).
func (m *Module) List(ctx context.Context, v Viewer, d Decl, scope, key string) ([]Note, error) {
	sc, err := ParseScope(scope)
	if err != nil {
		return nil, domain.Invalid("scope: "+err.Error(), domain.FieldDetail("scope", "enum", err.Error()))
	}
	all, err := m.store.List(ctx, v.filter(key))
	if err != nil {
		return nil, err
	}
	out := []Note{}
	for _, n := range all {
		if !Visible(n, v, d) || (sc.Across != "" && n.Across() != sc.Across) || (sc.Among != "" && n.Among != sc.Among) {
			continue
		}
		out = append(out, n)
	}
	return out, nil
}

// Read is the note of key v sees: at the scope given, else at its declared
// scope, else the narrowest one.
func (m *Module) Read(ctx context.Context, v Viewer, d Decl, key, scope string) (Note, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Note{}, false, domain.Invalid("key is required", domain.FieldDetail("key", "required", "key is required"))
	}
	ns, err := m.List(ctx, v, d, scope, key)
	if err != nil || len(ns) == 0 {
		return Note{}, false, err
	}
	if decl, ok := d.Declared(key); ok {
		for _, n := range ns {
			if n.Scope() == decl.Scope() {
				return n, true, nil
			}
		}
	}
	return ns[len(ns)-1], true, nil
}

// NoteJSON is a note as methods, tools and routes return it.
type NoteJSON struct {
	Key         string    `json:"key"`
	Text        string    `json:"text,omitempty"`
	Description string    `json:"description,omitempty"`
	Scope       string    `json:"scope"`
	Across      Across    `json:"across"`
	Among       Among     `json:"among"`
	Owner       string    `json:"owner,omitempty"`
	Partition   string    `json:"partition,omitempty"`
	Session     string    `json:"session,omitempty"`
	Declared    bool      `json:"declared"`
	By          string    `json:"by,omitempty"`
	Version     int64     `json:"version"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// JSONOf is n on the wire; withText false leaves the text out (an index).
func JSONOf(n Note, d Decl, withText bool) NoteJSON {
	out := NoteJSON{Key: n.Key, Description: n.Description, Scope: n.Scope().String(), Across: n.Across(), Among: n.Among, Owner: n.Owner,
		Partition: n.Partition, Session: n.Session, Declared: d.Pushed(n), By: n.By, Version: n.Version, UpdatedAt: n.UpdatedAt}
	if withText {
		out.Text = n.Text
	}
	return out
}

// PartitionCount is one partition's notes, for an operator's list of an
// app's partitions.
type PartitionCount struct {
	Partition string
	Notes     int
	LastAt    time.Time
}

// PartitionNotes counts every partition's notes of an app (an operator's
// read: a partition with notes and no session yet is one).
func (m *Module) PartitionNotes(ctx context.Context, app string) ([]PartitionCount, error) {
	ns, err := m.store.List(ctx, Filter{App: app, AllPartitions: true})
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	var out []PartitionCount
	for _, n := range ns {
		i, ok := at[n.Partition]
		if !ok {
			out = append(out, PartitionCount{Partition: n.Partition})
			i = len(out) - 1
			at[n.Partition] = i
		}
		out[i].Notes++
		if n.UpdatedAt.After(out[i].LastAt) {
			out[i].LastAt = n.UpdatedAt
		}
	}
	return out, nil
}
