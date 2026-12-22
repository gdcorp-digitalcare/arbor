package artifacts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/textindex"
)

// For is the module as one actor sees it: its tools (an agent's model),
// its methods (a behavior's code: ctx.use('artifacts') and the SDK's
// ctx.artifacts) and its window text (the pinned documents and the index
// of names). An actor whose definition lists no kinds and no reference
// search gets no tools and no text.
func (m *Module) For(a module.ActorScope, d module.Declared) module.Capability {
	cfg, listed := ConfigOf(a.Modules)
	docs, hasDocs := docsOf(a.Modules)
	return &capability{m: m, scope: a, decl: DeclOf(d), cfg: cfg, listed: listed, docs: docs, hasDocs: hasDocs}
}

type capability struct {
	m       *Module
	scope   module.ActorScope
	decl    Decl
	cfg     Config
	listed  bool
	docs    docsConfig
	hasDocs bool
}

// access is the actor's Access in its session.
func (k *capability) access() Access {
	s := k.scope.Session
	return Access{Scope: domain.ModuleScope{App: s.App, Partition: s.Partition, Session: s.ID}, Decl: k.decl,
		Caller: Caller{Actor: &ActorCaller{ID: k.scope.Actor, Session: s.ID, Definition: k.scope.Definition, Parent: k.scope.Parent, Config: k.cfg}}}
}

// library is the reference files the actor may search and read (nil: it
// opted out, or the release ships none).
func (k *capability) library(ctx context.Context) (*textindex.Library, error) {
	if !k.hasDocs {
		return nil, nil
	}
	ses, err := k.m.kernel.GetSession(ctx, k.scope.Session.ID)
	if err != nil {
		return nil, err
	}
	ix, err := k.m.docsOf(ctx, ses)
	if err != nil || ix == nil {
		return nil, err
	}
	return &textindex.Library{Index: ix, Paths: k.docs.Paths}, nil
}

// ---- methods ----------------------------------------------------------------------------------

// methodArgs is every method's arguments (the SDK's ctx.artifacts and
// ctx.use('artifacts').call(...)).
type methodArgs struct {
	Kind      string          `json:"kind"`
	Name      string          `json:"name"`
	Version   int             `json:"version"`
	Prefix    string          `json:"prefix"`
	Content   json.RawMessage `json:"content"`
	Patch     json.RawMessage `json:"patch"`
	IfVersion *int            `json:"ifVersion"`
	Owner     string          `json:"owner"`
	Query     string          `json:"query"`
	Kinds     []string        `json:"kinds"`
	Limit     int             `json:"limit"`
}

// InfoJSON is one version as a behavior's code sees it (sdk ArtifactInfo).
type InfoJSON struct {
	Ref       string `json:"ref"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
	Bytes     int64  `json:"bytes"`
	Mime      string `json:"mime"`
	By        string `json:"by"`
	UpdatedAt string `json:"updatedAt"`
	Deleted   bool   `json:"deleted,omitempty"`
}

// Info is v as InfoJSON.
func Info(v Version) InfoJSON {
	return InfoJSON{Ref: v.Path(), Kind: v.Kind, Name: v.Name, Version: v.Version, Bytes: v.Bytes, Mime: v.Mime, By: v.CreatedBy,
		UpdatedAt: v.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"), Deleted: v.Deleted}
}

// writtenJSON is a write's answer (sdk ArtifactWriteInfo).
type writtenJSON struct {
	InfoJSON
	Unchanged   bool                   `json:"unchanged,omitempty"`
	Replayed    bool                   `json:"replayed,omitempty"`
	Changed     map[string]FieldChange `json:"changed,omitempty"`
	MoreChanged int                    `json:"moreChanged,omitempty"`
}

// contentValue is content as JSON: a structured version's value, else
// its text.
func contentValue(v Version, data []byte) json.RawMessage {
	if strings.HasPrefix(v.Mime, "application/json") && json.Valid(data) {
		return data
	}
	raw, _ := json.Marshal(string(data))
	return raw
}

// contentBytes is a write's content: a JSON string's text, else the JSON.
func contentBytes(raw json.RawMessage) []byte {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []byte(text)
	}
	return []byte(raw)
}

// contentFor is a write's content from the JSON value a door was given: a
// kind with a schema takes the value its schema describes (a JSON string is
// taken as that value's text); a kind without one takes text, and a number,
// an object, an array, a boolean or null is refused, saying so (found by
// the first live RPG run, 2026-10-04: a number was stored as lore).
func contentFor(decl Decl, kind string, raw json.RawMessage) ([]byte, error) {
	k, ok := decl.Kinds[kind]
	if !ok || k.Structured() {
		return contentBytes(raw), nil // an unknown kind is the write's to refuse
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, textOnly(kind, k)
	}
	return []byte(text), nil
}

func textOnly(kind string, k Kind) error {
	return &domain.Error{Code: CodeContent, Reason: kind + " takes text (" + k.ContentMime() + "): send content as a string, not a number, object or list",
		Details: []domain.Detail{domain.FieldDetail("content", "type.string", "must be a string")}}
}

func (k *capability) Methods() map[string]module.Method {
	return map[string]module.Method{
		"list":     k.methodList,
		"get":      k.methodGet,
		"versions": k.methodVersions,
		"write": func(ctx context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			return k.methodWrite(ctx, c, args, "write")
		},
		"patch": func(ctx context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			return k.methodWrite(ctx, c, args, "patch")
		},
		"delete": func(ctx context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			return k.methodWrite(ctx, c, args, "delete")
		},
		"search": k.methodSearch,
	}
}

func decodeArgs(args json.RawMessage) (methodArgs, error) {
	var in methodArgs
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &in); err != nil {
			return in, domain.Invalid("arguments: "+err.Error(), domain.FieldDetail("args", "format.json", err.Error()))
		}
	}
	return in, nil
}

func (k *capability) methodList(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	in, err := decodeArgs(args)
	if err != nil {
		return nil, err
	}
	list, err := k.m.List(ctx, k.access(), ListQuery{Kind: in.Kind, Prefix: in.Prefix})
	if err != nil {
		return nil, err
	}
	out := make([]InfoJSON, 0, len(list))
	for _, v := range list {
		out = append(out, Info(v))
	}
	return json.Marshal(map[string]any{"artifacts": out})
}

func (k *capability) methodGet(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	in, err := decodeArgs(args)
	if err != nil {
		return nil, err
	}
	v, data, err := k.m.Get(ctx, k.access(), Path{Kind: in.Kind, Name: in.Name, Version: in.Version}, "", true)
	if domain.HasCode(err, "not_found.artifact") {
		return json.RawMessage(`{"found":false}`), nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{"found": !v.Deleted, "info": Info(v)}
	if !v.Deleted {
		out["content"] = contentValue(v, data)
	}
	return json.Marshal(out)
}

func (k *capability) methodVersions(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	in, err := decodeArgs(args)
	if err != nil {
		return nil, err
	}
	all, err := k.m.Versions(ctx, k.access(), in.Kind, in.Name, "")
	if err != nil {
		return nil, err
	}
	out := make([]InfoJSON, 0, len(all))
	for _, v := range all {
		out = append(out, Info(v))
	}
	return json.Marshal(map[string]any{"versions": out})
}

func (k *capability) methodWrite(ctx context.Context, c module.CallInfo, args json.RawMessage, op string) (json.RawMessage, error) {
	in, err := decodeArgs(args)
	if err != nil {
		return nil, err
	}
	w := Write{Kind: in.Kind, Name: in.Name, IfVersion: in.IfVersion, Owner: in.Owner, CallID: c.CallID}
	switch op {
	case "patch":
		w.Patch = in.Patch
	case "delete":
		w.Delete = true
	default:
		if w.Content, err = contentFor(k.decl, in.Kind, in.Content); err != nil {
			return nil, err
		}
	}
	res, err := k.write(ctx, c, w)
	if err != nil {
		return nil, err
	}
	return json.Marshal(writtenJSON{InfoJSON: Info(res.Version), Unchanged: res.Unchanged, Replayed: res.Replayed, Changed: res.Changed, MoreChanged: res.MoreChanged})
}

// write runs a write from a step and emits what it stored (the writing
// actor's outbox, For none).
func (k *capability) write(ctx context.Context, c module.CallInfo, w Write) (Written, error) {
	res, err := k.m.Write(ctx, k.access(), w)
	if err != nil || !res.Stored() || c.Emit == nil {
		return res, err
	}
	typ, body := EventOf(res.Version, k.scope.Actor)
	if err := c.Emit(typ, body); err != nil {
		return res, fmt.Errorf("record %s: %w", res.Version.Path(), err)
	}
	return res, nil
}

func (k *capability) methodSearch(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	in, err := decodeArgs(args)
	if err != nil {
		return nil, err
	}
	hits, err := k.search(ctx, in.Query, in.Kinds, in.Limit)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"query": in.Query, "results": hits})
}

// search is Search over the kinds plus, when the actor opted in, the
// reference files ("docs" in kinds, or no kinds).
func (k *capability) search(ctx context.Context, query string, kinds []string, limit int) ([]Hit, error) {
	var hits []Hit
	lib, err := k.library(ctx)
	if err != nil {
		return nil, err
	}
	if lib != nil && (len(kinds) == 0 || slices.Contains(kinds, DocsSource)) {
		if strings.TrimSpace(query) == "" || len(textindex.Tokens(query)) == 0 {
			return nil, domain.Invalid("query is required: words describing what you are looking for", domain.FieldDetail("query", "required", "a query"))
		}
		for _, h := range lib.Search(query, textindex.MaxLimit) {
			hits = append(hits, Hit{Source: DocsSource, Ref: h.Path, Section: h.Heading, Snippet: h.Snippet, Score: h.Score})
		}
	}
	var asked []string
	searchable := SearchKinds(k.access())
	for _, kn := range kinds {
		if slices.Contains(searchable, kn) {
			asked = append(asked, kn)
		}
	}
	if len(searchable) > 0 && (len(kinds) == 0 || len(asked) > 0) {
		found, err := k.m.Search(ctx, k.access(), query, asked, textindex.MaxLimit)
		if err != nil {
			return nil, err
		}
		hits = append(hits, found...)
	}
	out := SortHits(hits, limit)
	if out == nil {
		out = []Hit{}
	}
	return out, nil
}

// ---- the window -------------------------------------------------------------------------------

// MaxIndex is how many names the window's index lists (newest first); the
// rest are counted.
const MaxIndex = 30

// IndexHeader heads the window's index of artifact names.
const IndexHeader = `Artifacts you can read with read("kind/name"), newest first:`

// Context is the pinned artifacts at their latest versions, then the
// index of the names the actor can read; "" when it lists no kinds.
func (k *capability) Context(ctx context.Context) (string, error) {
	if !k.listed {
		return "", nil
	}
	acc := k.access()
	var blocks []string
	for _, p := range StateOf(k.scope.State).Pinned {
		v, data, err := k.m.Get(ctx, acc, Path{Kind: p.Kind, Name: p.Name}, "", true)
		switch {
		case err != nil && domain.HasCode(err, "not_found"):
			blocks = append(blocks, "[artifact: "+p.String()+"]\n(no longer there: artifact_unpin it)")
		case err != nil:
			slog.WarnContext(ctx, "pinned artifact unavailable; this call runs without it", slog.String("artifact_kind", p.Kind), slog.Any("error", err))
			blocks = append(blocks, "[artifact: "+p.String()+"]\n(unavailable just now)")
		default:
			blocks = append(blocks, PinBlock(v, data))
		}
	}
	list, err := k.m.List(ctx, acc, ListQuery{})
	if err != nil {
		return strings.Join(blocks, "\n\n"), fmt.Errorf("artifact index: %w", err)
	}
	if idx := IndexText(list); idx != "" {
		blocks = append(blocks, idx)
	}
	return strings.Join(blocks, "\n\n"), nil
}

// PinBlock is one pinned artifact as the window shows it: its label at its
// version and its content (too large a version is named, not shown).
func PinBlock(v Version, data []byte) string {
	label := "[artifact: " + v.Path() + "]\n"
	if len(data) > MaxPinBytes {
		return label + fmt.Sprintf("(%d bytes: too large to keep pinned; read it instead)", len(data))
	}
	return label + strings.TrimSpace(string(data))
}

// IndexText is the window's index: the names (never contents) of what the
// actor can read, newest first, at most MaxIndex and a count of the rest;
// "" when there is nothing.
func IndexText(list []Version) string {
	if len(list) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(IndexHeader)
	for i, v := range list {
		if i == MaxIndex {
			fmt.Fprintf(&sb, "\n(and %d more: artifact_list shows them all)", len(list)-MaxIndex)
			break
		}
		fmt.Fprintf(&sb, "\n- %s/%s v%d, %d bytes", v.Kind, v.Name, v.Version, v.Bytes)
	}
	return sb.String()
}

var errNoState = errors.New("pins are kept in an agent's state: only an agent's tool call pins")
