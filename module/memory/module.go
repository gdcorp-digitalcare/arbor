// Package memory is the memory module (docs/2026-10-04-design-resource.md §3): notes
// are notes, scope is a filter. One store of keyed texts, on two axes: how
// far a note reaches (session, partition, app) and among whom (actor,
// definition, subtree, all, or a group the declaration names). An agent's
// private working memory is session/actor. Actors, operators and participants
// write through the same four operations (write, read, list, delete), each
// write idempotent on its call id and stamped with who wrote it.
//
// A declared note (uses.memory.notes) is pushed: its full text is in every
// tail that may see it. Any other key is indexed: its key and description
// are in the tail, its text one recall away.
//
// The module brings its own storage (Store, with an in-memory, a SQLite and
// a Postgres implementation under store/ and the contract in storetest);
// the kernel's ledger never rebuilds it.
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Name is the module's name.
const Name = "memory"

// Actions.
const (
	ActionRead  = "memory.read"
	ActionWrite = "memory.write"
)

// Tool names.
const (
	ToolRemember = "remember"
	ToolRecall   = "recall"
	ToolForget   = "forget"
)

// Module is the memory module over a store.
type Module struct {
	store Store
	clock domain.Clock
}

var _ module.Module = (*Module)(nil)

// New is the module over store, stamping writes with clock.
func New(store Store, clock domain.Clock) *Module {
	return &Module{store: store, clock: clock}
}

// Store is the module's store.
func (m *Module) Store() Store { return m.store }

// Name is "memory".
func (m *Module) Name() string { return Name }

// Declare checks uses.memory and pins it canonical.
func (m *Module) Declare(raw json.RawMessage) (module.Declared, error) {
	d, err := Check(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(d)
}

// SessionClosed keeps everything: a closed session's notes are still read.
func (m *Module) SessionClosed(context.Context, module.SessionRef) error { return nil }

// SessionDeleted removes the session's notes (and the record of the calls
// made from it). Partition and app notes stay.
func (m *Module) SessionDeleted(ctx context.Context, s module.SessionRef) error {
	return m.store.DeleteSession(ctx, s.App, s.ID)
}

// DeletePartition removes the notes kept across a partition (a
// partition's erase, module.PartitionDeleter); "" is none.
func (m *Module) DeletePartition(ctx context.Context, app, partition string) error {
	return m.store.DeletePartition(ctx, app, partition)
}

var _ module.PartitionDeleter = (*Module)(nil)

// SessionExport is the session's notes, in the store's order:
// {"notes": [Note]}. Partition and app notes are not the session's.
func (m *Module) SessionExport(ctx context.Context, s module.SessionRef) (json.RawMessage, error) {
	notes, err := m.store.List(ctx, Filter{App: s.App, Sessions: []string{s.ID}})
	if err != nil {
		return nil, err
	}
	if notes == nil {
		notes = []Note{}
	}
	return json.Marshal(struct {
		Notes []Note `json:"notes"`
	}{notes})
}

// SessionForked copies the origin's session notes to the fork as they
// stood at the fork's position (asOf, the time of the origin's ledger entry
// there), read from the session notes' history (Store.CopySession): a note
// rewritten after the position reads its earlier text, one deleted after it
// is copied, one written after it is absent; a zero asOf copies them as
// they stand. Partition and app notes are shared, not copied.
func (m *Module) SessionForked(ctx context.Context, from, to module.SessionRef, at int64, asOf time.Time) error {
	return m.SessionForkedAs(ctx, from, to, at, asOf, nil)
}

var _ module.ActorForker = (*Module)(nil)

// SessionForkedAs is SessionForked with the fork's new actor ids: a note
// among an actor, or a spawn group (named by its parent's id), is the fork's
// actor's.
func (m *Module) SessionForkedAs(ctx context.Context, from, to module.SessionRef, _ int64, asOf time.Time, actors map[string]string) error {
	return m.store.CopySession(ctx, from.App, from.ID, to.ID, actors, asOf)
}

var _ module.SessionImporter = (*Module)(nil)

// SessionImported gives a session imported from an archive the session
// notes its export holds ({"notes": [Note]}, SessionExport's): each written
// to the imported session, its owner renamed through actors when it names
// one (a note among an actor or a spawn group), as its writer wrote it
// then (by, at). A note the session already has with that text is left
// alone, so the call made again writes nothing; the versions and the
// history start again (the export holds each note's latest state only). An export that is not the
// module's is refused; an empty one restores nothing.
func (m *Module) SessionImported(ctx context.Context, s, _ module.SessionRef, export json.RawMessage, actors map[string]string) error {
	if len(export) == 0 || string(export) == "null" {
		return nil
	}
	var in struct {
		Notes []Note `json:"notes"`
	}
	if err := json.Unmarshal(export, &in); err != nil {
		return domain.Invalid("the memory export is not a list of notes", domain.FieldDetail("export", "format.json", err.Error()))
	}
	for _, n := range in.Notes {
		if n.Session == "" {
			continue // a partition's or the app's: not the session's
		}
		owner := n.Owner
		if o, ok := actors[owner]; ok {
			owner = o
		}
		ref := Ref{App: s.App, Session: s.ID, Among: n.Among, Owner: owner, Key: n.Key}
		if _, err := m.store.Put(ctx, Write{Ref: ref, Description: n.Description, Text: n.Text,
			Call: Call{App: s.App, Session: s.ID, By: n.By, ID: "import:" + s.ID + ":" + string(n.Among) + ":" + owner + ":" + n.Key, At: n.UpdatedAt}}); err != nil {
			return err
		}
	}
	return nil
}

// For is the module as one actor sees it.
func (m *Module) For(a module.ActorScope, d module.Declared) module.Capability {
	return actorCap{m: m, v: ActorViewer(a), d: decode(d)}
}

// Actions: read and write.
func (m *Module) Actions() []module.Action {
	return []module.Action{
		{Name: ActionRead, Description: "read the notes"},
		{Name: ActionWrite, Description: "write and delete the notes"},
	}
}

// Views: the notes as a list.
// Settings is nil: the module has no section of the configuration of its own.
func (m *Module) Settings() *module.Settings { return nil }

func (m *Module) Views() []module.View {
	return []module.View{{Name: "notes", Title: "Notes", Kind: domain.ModuleViewList, Route: "/notes",
		Columns: []string{"key", "scope", "owner", "partition", "session", "text", "by", "version", "updated_at"}}}
}

// ---- one actor ----------------------------------------------------------------------------

type actorCap struct {
	m *Module
	v Viewer
	d Decl
}

func decodeOp(args json.RawMessage) (Op, error) {
	var op Op
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &op); err != nil {
			return Op{}, domain.Invalid("arguments are {key, text?, description?, scope?}", domain.FieldDetail("", "format", err.Error()))
		}
	}
	op.Owner = "" // an actor's notes among actors are its own
	return op, nil
}

func (k actorCap) Methods() map[string]module.Method {
	return map[string]module.Method{
		"write": func(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			op, err := decodeOp(args)
			if err != nil {
				return nil, err
			}
			r, err := k.m.Write(ctx, k.v, k.d, call.CallID, op)
			if err != nil {
				return nil, err
			}
			if !r.Unchanged {
				noteFact(call, OpRemember, r)
			}
			return json.Marshal(r)
		},
		"delete": func(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			op, err := decodeOp(args)
			if err != nil {
				return nil, err
			}
			r, err := k.m.Delete(ctx, k.v, k.d, call.CallID, op)
			if err != nil {
				return nil, err
			}
			if r.Deleted {
				noteFact(call, OpForget, r)
			}
			// deleted is always said, false included (Result omits it)
			return json.Marshal(map[string]any{"key": r.Key, "scope": r.Scope, "deleted": r.Deleted})
		},
		"read": func(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			op, err := decodeOp(args)
			if err != nil {
				return nil, err
			}
			n, ok, err := k.m.Read(ctx, k.v, k.d, op.Key, op.Scope)
			if err != nil {
				return nil, err
			}
			if !ok {
				return json.Marshal(map[string]any{"found": false, "key": op.Key})
			}
			return json.Marshal(struct {
				Found bool `json:"found"`
				NoteJSON
			}{true, JSONOf(n, k.d, true)})
		},
		"list": func(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			op, err := decodeOp(args)
			if err != nil {
				return nil, err
			}
			ns, err := k.m.List(ctx, k.v, k.d, op.Scope, "")
			if err != nil {
				return nil, err
			}
			out := make([]NoteJSON, 0, len(ns))
			for _, n := range ns {
				out = append(out, JSONOf(n, k.d, true))
			}
			return json.Marshal(map[string]any{"notes": out})
		},
	}
}

// Tools: remember, recall, forget.
func (k actorCap) Tools() []module.Tool {
	scopes := []string{WorkingMemory.String()}
	scopes = append(scopes, k.d.Scopes...)
	var declared, keys []string
	for _, key := range sortedKeys(k.d.Notes) {
		sc := k.d.Notes[key].Scope()
		if g := sc.Among.Group(); g != "" && !k.d.InGroup(g, k.v.Actor.Definition) {
			continue
		}
		declared = append(declared, key+" ("+Audience(sc)+")")
		keys = append(keys, key)
	}
	rememberDesc := "Keeps a short note under a key, so it stays one recall away after the conversation moves on: a preference, a decision, an identifier. " +
		"Keys are short snake_case (lowercase letters, digits, underscores, at most 48 characters); keep the text short (a few hundred characters). " +
		"Never remember credentials or card numbers, nor your own conversation. Writing an existing key replaces it."
	if len(declared) > 0 {
		rememberDesc += " The app's own notes, which everyone they reach sees in full: " + strings.Join(declared, ", ") + "; write one only when your instructions say so."
	}
	if len(scopes) > 1 {
		rememberDesc += " scope (optional): who else sees an undeclared key: " + strings.Join(scopes, ", ") + " (default " + WorkingMemory.String() + ": only you)."
	}
	props := map[string]any{
		"key":         map[string]any{"type": "string", "description": "a short snake_case name, e.g. pet or account_id, or one of the app's notes"},
		"text":        map[string]any{"type": "string", "description": "what to keep, kept short"},
		"description": map[string]any{"type": "string", "description": "optional: one line saying what the note holds, shown in your index"},
	}
	if len(scopes) > 1 {
		props["scope"] = map[string]any{"type": "string", "enum": scopes}
	}
	keyOnly := map[string]any{"type": "object", "properties": map[string]any{"key": map[string]any{"type": "string", "description": "a key from your notes or your working-memory index"}}, "required": []string{"key"}}
	return []module.Tool{
		{Name: ToolRemember, Description: rememberDesc, Annotations: domain.ToolAnnotations{Idempotent: true},
			Parameters: mustJSON(map[string]any{"type": "object", "properties": props, "required": []string{"key", "text"}}),
			Call:       k.remember, Keys: keys},
		{Name: ToolRecall, Description: "Brings a note back into your context by its key: one from your working-memory index, or any note you can see. " +
			"When an answer depends on something you were told before, call recall(key) before answering; never guess a name, code or number you cannot see. " +
			"A key that does not exist yet answers {found: false} with the keys that do: that is not an error, so do not retry it.",
			Annotations: domain.ToolAnnotations{ReadOnly: true, Idempotent: true}, Parameters: mustJSON(keyOnly), Call: k.recall},
		{Name: ToolForget, Description: "Deletes a note you remembered (or one of the app's notes, when your instructions say it no longer holds).",
			Annotations: domain.ToolAnnotations{Idempotent: true}, Parameters: mustJSON(keyOnly), Call: k.forget},
	}
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// refusal is an error as the model reads it: a domain error's reason.
func refusal(err error) error {
	if de := domain.As(err); de != nil && (domain.HasCode(err, "req.invalid") || domain.HasCode(err, "auth")) {
		return fmt.Errorf("%s", de.Reason)
	}
	return err
}

func (k actorCap) remember(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	op, err := decodeOp(args)
	if err != nil {
		return nil, refusal(err)
	}
	op.Key = NormalizeKey(op.Key)
	op.Text = strings.TrimSpace(op.Text)
	_, declared := k.d.Declared(op.Key)
	if op.Key == "" {
		return nil, fmt.Errorf("key is required: a short name for what you keep")
	}
	if why := hygiene(op.Key, op.Text, declared); why != "" {
		return nil, fmt.Errorf("%s", why)
	}
	var said struct {
		Conversation string `json:"_conversation"`
	}
	_ = json.Unmarshal(args, &said)
	if !declared && EchoesConversation(op.Text, said.Conversation) {
		return nil, fmt.Errorf("never remember your own conversation; remember a fact, decision or identifier")
	}
	r, err := k.m.Write(ctx, k.v, k.d, call.CallID, op)
	if err != nil {
		return nil, refusal(err)
	}
	out := map[string]any{"remembered": true, "key": r.Key, "scope": r.Scope, "version": r.Version}
	if r.Unchanged {
		out["unchanged"] = true // the note held this already: nothing was stored
	} else {
		noteFact(call, OpRemember, r)
	}
	return json.Marshal(out)
}

func (k actorCap) recall(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	op, err := decodeOp(args)
	if err != nil {
		return nil, refusal(err)
	}
	key := NormalizeKey(op.Key)
	n, ok, err := k.m.Read(ctx, k.v, k.d, key, "")
	if err != nil {
		return nil, refusal(err)
	}
	if !ok {
		// not a failure to retry: the key is not written (yet), and the
		// answer says what is (found by the first live RPG run, 2026-10-04:
		// a model retried recall of notes that did not exist yet)
		ns, err := k.m.List(ctx, k.v, k.d, "", "")
		if err != nil {
			return nil, err
		}
		keys := make([]string, 0, len(ns))
		for _, n := range ns {
			keys = append(keys, n.Key)
		}
		out := map[string]any{"key": key, "found": false, "keys": keys}
		if len(keys) == 0 {
			out["note"] = "there is no note " + key + " yet, and you have no notes: nothing to recall; carry on without it"
		} else {
			out["note"] = "there is no note " + key + " yet (not an error: do not retry it); the notes that exist: " + strings.Join(keys, ", ")
		}
		return json.Marshal(out)
	}
	return json.Marshal(n.Text)
}

func (k actorCap) forget(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	op, err := decodeOp(args)
	if err != nil {
		return nil, refusal(err)
	}
	op.Key = NormalizeKey(op.Key)
	r, err := k.m.Delete(ctx, k.v, k.d, call.CallID, op)
	if err != nil {
		return nil, refusal(err)
	}
	if r.Deleted {
		noteFact(call, OpForget, r)
	}
	return json.Marshal(map[string]any{"key": r.Key, "deleted": r.Deleted})
}

// FactNote is the fact a write or a delete of a note records on the call
// that made it, a ledger event committed with the step: {key, op, scope},
// never the note's text (what a step remembered is read off the step's
// own rows, never by reading the module's store).
const FactNote = "memory.note"

// The ops of a FactNote.
const (
	OpRemember = "remember"
	OpForget   = "forget"
)

// noteFact records r as a FactNote on the call: a tool's through its
// handle, a method's through its emit (nil both: nothing to record on).
func noteFact(call module.CallInfo, op string, r Result) {
	body, err := json.Marshal(map[string]string{"key": r.Key, "op": op, "scope": r.Scope})
	if err != nil {
		return
	}
	switch {
	case call.Handle != nil:
		_ = call.Handle.RecordEvent(FactNote, body)
	case call.Emit != nil:
		_ = call.Emit(FactNote, body)
	}
}

// IndexHeader opens the working-memory index in an agent's window.
const IndexHeader = "Working memory: recall(key) brings a note back into your context; remember(key, text) keeps one; forget(key) drops one."

// Context is the agent's window text: the declared notes it sees in full,
// a part per scope, widest first; then the index of every other note it
// sees (key and description).
func (k actorCap) Context(ctx context.Context) (string, error) {
	ns, err := k.m.List(ctx, k.v, k.d, "", "")
	if err != nil {
		return "", err
	}
	return Render(ns, k.d), nil
}

// Header opens one scope's part of the pushed notes.
func Header(s Scope) string {
	switch s {
	case Scope{AcrossApp, AmongAll}:
		return "Notes (app):"
	case Scope{AcrossPartition, AmongAll}:
		return "Notes (partition):"
	case Scope{AcrossSession, AmongAll}:
		return "Notes (session):"
	case Scope{AcrossSession, AmongSubtree}:
		return "Notes (shared with your parent and siblings):"
	case Scope{AcrossSession, AmongActor}:
		return "Notes (yours):"
	}
	return "Notes (" + string(s.Across) + ", " + string(s.Among) + "):"
}

// Render is the window text for the notes an actor sees (widest first):
// the pushed ones in full, then the index.
func Render(ns []Note, d Decl) string {
	var sb strings.Builder
	var index []Note
	var cur Scope
	for _, n := range ns {
		if !d.Pushed(n) {
			index = append(index, n)
			continue
		}
		if sc := n.Scope(); sb.Len() == 0 || sc != cur {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(Header(sc))
			cur = sc
		}
		sb.WriteString("\n- ")
		sb.WriteString(n.Key)
		sb.WriteString(": ")
		sb.WriteString(n.Text)
	}
	if len(index) == 0 {
		return sb.String()
	}
	if sb.Len() > 0 {
		sb.WriteString("\n\n")
	}
	sb.WriteString(IndexHeader)
	for i := len(index) - 1; i >= 0; i-- { // narrowest (the agent's own) first
		n := index[i]
		sb.WriteString("\n- ")
		sb.WriteString(n.Key)
		if n.Scope() != WorkingMemory {
			sb.WriteString(" (" + n.Scope().String() + ")")
		}
		sb.WriteString(" — ")
		sb.WriteString(describe(n))
	}
	return sb.String()
}

// describe is a note's index line: its description, else the start of its
// text.
func describe(n Note) string {
	if n.Description != "" {
		return n.Description
	}
	t := strings.Join(strings.Fields(n.Text), " ")
	if len(t) > 80 {
		t = t[:80] + "…"
	}
	return t
}
