package artifacts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/textindex"
)

// The agent's tools (model.md §9 "Artifacts", §6 "Reference files and
// search"). An agent whose definition lists kinds gets artifact_list,
// artifact_pin and artifact_unpin, and for the kinds it writes
// artifact_write, artifact_patch and artifact_delete; with something to
// pull it gets read (an artifact by kind/name[@version], or a reference
// file by path) and with something searchable search. A read's content is
// the model's for the turn that read it; the journal keeps a placeholder.
// A pin keeps an artifact in the window at its latest version; the pinned
// set is the agent's state (state.artifacts), changed by the call that
// pins and committed with it.

// Tool names.
const (
	ToolList   = "artifact_list"
	ToolWrite  = "artifact_write"
	ToolPatch  = "artifact_patch"
	ToolDelete = "artifact_delete"
	ToolPin    = "artifact_pin"
	ToolUnpin  = "artifact_unpin"
	ToolSearch = "search"
	ToolRead   = "read"
)

// PlaceholderPreview is how much of a read artifact the journal's
// placeholder previews.
const PlaceholderPreview = 256

func schema(props map[string]any, required ...string) json.RawMessage {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	raw, _ := json.Marshal(s)
	return raw
}

func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		raw, _ = json.Marshal(map[string]string{"error": err.Error()})
	}
	return raw
}

// Tools is the agent's tools; none for an actor that lists no kinds and
// searches no reference files.
func (k *capability) Tools() []module.Tool {
	var tools []module.Tool
	if k.listed {
		tools = append(tools, k.artifactTools()...)
	}
	if k.listed || k.hasDocs {
		tools = append(tools, k.readTool())
		if t, ok := k.searchTool(); ok {
			tools = append(tools, t)
		}
	}
	return tools
}

func (k *capability) artifactTools() []module.Tool {
	kinds := slices.Clone(k.cfg.Kinds)
	kindSchema := map[string]any{"type": "string", "enum": kinds}
	max := k.cfg.Pins()
	tools := []module.Tool{
		{Name: ToolList, Description: "Lists the named artifacts (documents) you can read: kind, name, latest version, size, newest first. read(\"kind/name\") brings one into this turn.",
			Parameters: schema(map[string]any{
				"kind":   kindSchema,
				"prefix": map[string]any{"type": "string", "description": "only names starting with this"},
			}),
			Annotations: domain.ToolAnnotations{ReadOnly: true, Idempotent: true},
			Call: func(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
				var in struct{ Kind, Prefix string }
				_ = json.Unmarshal(args, &in)
				list, err := k.m.List(ctx, k.access(), ListQuery{Kind: in.Kind, Prefix: in.Prefix})
				if err != nil {
					return nil, toolError(err)
				}
				type item struct {
					Ref     string `json:"ref"`
					Version int    `json:"version"`
					Bytes   int64  `json:"bytes"`
					By      string `json:"by"`
					At      string `json:"updated_at"`
				}
				out := []item{}
				for _, v := range list {
					out = append(out, item{Ref: v.Kind + "/" + v.Name, Version: v.Version, Bytes: v.Bytes, By: v.CreatedBy, At: v.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00")})
				}
				return mustJSON(map[string]any{"artifacts": out}), nil
			}},
		{Name: ToolPin, Description: fmt.Sprintf("Keeps an artifact in your context at its latest version, from your next step until you unpin it. Pin one only when you will need it on every turn for a while (a character's sheet during a fight); to look at one now, read it. At most %d are pinned at once, each at most %d bytes.", max, MaxPinBytes),
			Parameters:  schema(map[string]any{"kind": kindSchema, "name": map[string]any{"type": "string"}}, "kind", "name"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
				var in struct{ Kind, Name string }
				_ = json.Unmarshal(args, &in)
				if c.UpdateState == nil {
					return nil, errNoState
				}
				p := Pin{Kind: in.Kind, Name: in.Name}
				fullErr := func(full []Pin) error {
					names := []string{}
					for _, f := range full {
						names = append(names, f.String())
					}
					return fmt.Errorf("at most %d artifacts are pinned at once (pinned: %s); artifact_unpin one first", max, strings.Join(names, ", "))
				}
				if cur := StateOf(c.State).Pinned; len(cur) >= max && !slices.Contains(cur, p) {
					return nil, fullErr(cur) // the bound first: nothing to read for a pin that cannot be kept
				}
				v, data, err := k.m.Get(ctx, k.access(), Path{Kind: in.Kind, Name: in.Name}, "", true)
				if err != nil {
					return nil, toolError(err)
				}
				if len(data) > MaxPinBytes {
					return nil, fmt.Errorf("%s is %d bytes, more than a pin holds (%d): read it when you need it instead", v.Path(), len(data), MaxPinBytes)
				}
				already := false
				err = c.UpdateState(func(cur json.RawMessage) (json.RawMessage, error) {
					st := StateOf(cur)
					if slices.Contains(st.Pinned, p) {
						already = true
						return nil, errUnchanged
					}
					if len(st.Pinned) >= max {
						return nil, fullErr(st.Pinned)
					}
					st.Pinned = append(st.Pinned, p)
					return json.Marshal(st)
				})
				if err != nil && !errors.Is(err, errUnchanged) {
					return nil, err
				}
				return mustJSON(map[string]any{"kind": in.Kind, "name": in.Name, "pinned": true, "already": already, "version": v.Version}), nil
			}},
		{Name: ToolUnpin, Description: "Takes a pinned artifact out of your context.",
			Parameters:  schema(map[string]any{"kind": kindSchema, "name": map[string]any{"type": "string"}}, "kind", "name"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(_ context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
				var in struct{ Kind, Name string }
				_ = json.Unmarshal(args, &in)
				if c.UpdateState == nil {
					return nil, errNoState
				}
				p := Pin{Kind: in.Kind, Name: in.Name}
				unpinned := false
				err := c.UpdateState(func(cur json.RawMessage) (json.RawMessage, error) {
					st := StateOf(cur)
					i := slices.Index(st.Pinned, p)
					if i < 0 {
						return nil, errUnchanged
					}
					unpinned = true
					st.Pinned = slices.Delete(st.Pinned, i, i+1)
					return json.Marshal(st)
				})
				if err != nil && !errors.Is(err, errUnchanged) {
					return nil, err
				}
				return mustJSON(map[string]any{"kind": in.Kind, "name": in.Name, "unpinned": unpinned}), nil
			}},
	}
	if len(k.cfg.Write) == 0 {
		return tools
	}
	writeSchema := map[string]any{"type": "string", "enum": slices.Clone(k.cfg.Write)}
	ifVersion := map[string]any{"type": "integer", "minimum": 0, "description": "optional: the version you last read; the write is refused if someone wrote since (0: the name must be new)"}
	write := func(ctx context.Context, c module.CallInfo, w Write) (json.RawMessage, error) {
		w.CallID = c.CallID
		res, err := k.write(ctx, c, w)
		if err != nil {
			return nil, toolError(err)
		}
		out := map[string]any{"ref": res.Version.Path(), "kind": w.Kind, "name": w.Name, "version": res.Version.Version}
		if res.Unchanged {
			// a no-op stored nothing (found by the first live artifact
			// run, 2026-10-04): the model hears so, and has nothing to redo
			out["unchanged"] = true
			out["note"] = w.Kind + "/" + w.Name + " is already so: nothing was written"
			return mustJSON(out), nil
		}
		if w.Delete {
			out["deleted"] = true
		} else {
			out["bytes"] = res.Version.Bytes
		}
		if len(res.Changed) > 0 {
			changed := map[string]any{}
			for f, v := range res.Changed {
				changed[f] = v
			}
			if res.MoreChanged > 0 {
				changed["…"] = fmt.Sprintf("and %d more", res.MoreChanged)
			}
			out["changed"] = changed
		}
		return mustJSON(out), nil
	}
	return append(tools,
		module.Tool{Name: ToolWrite, Description: "Writes a named artifact whole, as its next version (a structured kind takes a JSON object its schema allows; a text kind takes text). Use artifact_patch to change a few fields of a structured one.",
			Parameters: schema(map[string]any{
				"kind":       writeSchema,
				"name":       map[string]any{"type": "string", "description": "letters, digits, _, - and ."},
				"content":    map[string]any{"description": "the whole content: a JSON object for a structured kind, text otherwise"},
				"if_version": ifVersion,
				"owner":      map[string]any{"type": "string", "description": "for a new artifact: the participant id (p1, p2 …) who owns it"},
			}, "kind", "name", "content"),
			Call: func(ctx context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Kind, Name, Owner string
					Content           json.RawMessage
					IfVersion         *int `json:"if_version"`
				}
				if err := json.Unmarshal(args, &in); err != nil {
					return nil, fmt.Errorf("arguments: %w", err)
				}
				content, err := contentFor(k.decl, in.Kind, in.Content)
				if err != nil {
					return nil, toolError(err)
				}
				return write(ctx, c, Write{Kind: in.Kind, Name: in.Name, Content: content, IfVersion: in.IfVersion, Owner: in.Owner})
			}},
		module.Tool{Name: ToolPatch, Description: "Changes some fields of a structured artifact with a JSON merge patch of absolute values, not deltas: to take 5 from an hp of 12, patch {\"hp\": 7}; every other field stays as it is; null removes a field; an array is replaced whole. The result says what changed; do not apply it again. if_version is optional.",
			Parameters: schema(map[string]any{
				"kind":       writeSchema,
				"name":       map[string]any{"type": "string"},
				"patch":      map[string]any{"type": "object", "description": "a JSON merge patch (RFC 7386)"},
				"if_version": ifVersion,
			}, "kind", "name", "patch"),
			Call: func(ctx context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Kind, Name string
					Patch      json.RawMessage
					IfVersion  *int `json:"if_version"`
				}
				if err := json.Unmarshal(args, &in); err != nil {
					return nil, fmt.Errorf("arguments: %w", err)
				}
				return write(ctx, c, Write{Kind: in.Kind, Name: in.Name, Patch: in.Patch, IfVersion: in.IfVersion})
			}},
		module.Tool{Name: ToolDelete, Description: "Deletes a named artifact. Its history is kept; writing the name again revives it.",
			Parameters: schema(map[string]any{"kind": writeSchema, "name": map[string]any{"type": "string"}, "if_version": ifVersion}, "kind", "name"),
			// Idempotent, not destructive: a resumed call answers what it
			// deleted (the call id); the history is kept either way.
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Kind, Name string
					IfVersion  *int `json:"if_version"`
				}
				_ = json.Unmarshal(args, &in)
				return write(ctx, c, Write{Kind: in.Kind, Name: in.Name, Delete: true, IfVersion: in.IfVersion})
			}},
	)
}

// errUnchanged ends an UpdateState that changes nothing.
var errUnchanged = errors.New("unchanged")

// readTool is read: a reference file's section by path, a named artifact
// by kind/name[@version], or one of the session's stored artifacts by its
// ref (art_…: what a user message's payload.artifacts names, model.md §2.2).
// An artifact's content is the model's this turn; the journal keeps a
// placeholder.
func (k *capability) readTool() module.Tool {
	return module.Tool{Name: ToolRead,
		Description: "Reads one thing whole into this turn: a named artifact by \"kind/name\" (or \"kind/name@3\" for an earlier version), a shipped reference file by its path (\"docs/rules/combat.md\") with an optional section (the heading path or its last part), or a file attached to a message by its ref (\"art_…\"). Use the refs search, the artifact index and the messages give you.",
		Parameters: schema(map[string]any{
			"ref":     map[string]any{"type": "string", "description": "kind/name[@version], a docs/… path, or an attached file's art_… ref"},
			"section": map[string]any{"type": "string", "description": "a reference file's section heading"},
		}, "ref"),
		Annotations: domain.ToolAnnotations{ReadOnly: true, Idempotent: true},
		Call: func(ctx context.Context, c module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			var in struct{ Ref, Section string }
			_ = json.Unmarshal(args, &in)
			ref := strings.TrimSpace(in.Ref)
			if strings.HasPrefix(ref, sessionBlobPrefix) {
				return k.readBlob(ctx, c, ref)
			}
			if strings.HasPrefix(ref, domain.DocsDir+"/") {
				lib, err := k.library(ctx)
				if err != nil {
					return nil, toolError(err)
				}
				if lib != nil {
					out, err := lib.Read(ref, in.Section)
					if err != nil {
						return nil, errors.New(strings.TrimSuffix(err.Error(), ": "+textindex.ErrNotFound.Error()))
					}
					return mustJSON(out), nil
				}
			}
			if !k.listed {
				return nil, fmt.Errorf("no reference file %q", ref)
			}
			p, err := ParsePath(ref)
			if err != nil {
				return nil, k.badRef(ref, err)
			}
			v, data, err := k.m.Get(ctx, k.access(), p, "", true)
			if err != nil {
				return nil, toolError(err)
			}
			if v.Deleted {
				return nil, fmt.Errorf("%s is a deletion: read an earlier version", v.Path())
			}
			out := map[string]any{"ref": v.Path(), "kind": v.Kind, "name": v.Name, "version": v.Version, "mime": v.Mime, "content": contentValue(v, data)}
			if c.Journal != nil {
				c.Journal(mustJSON(Placeholder(v, data)))
			}
			return mustJSON(out), nil
		}}
}

// sessionBlobPrefix starts a session artifact's ref (domain.ArtifactRef).
const sessionBlobPrefix = "art_"

// readBlob reads one of the session's stored artifacts by ref (the
// session's own blobs, never another session's): a text blob's content is
// the model's this turn, a binary one is described (mime, size,
// description); the journal keeps a placeholder.
func (k *capability) readBlob(ctx context.Context, c module.CallInfo, ref string) (json.RawMessage, error) {
	if k.m.blobs == nil {
		return nil, fmt.Errorf("no file %q: this node keeps no artifacts", ref)
	}
	art, data, err := k.m.blobs.Get(ctx, c.Session.ID, ref)
	if err != nil {
		if domain.HasCode(err, "not_found") {
			return nil, fmt.Errorf("no file %q in this session", ref)
		}
		return nil, toolError(err)
	}
	out := map[string]any{"ref": ref, "mime": art.Mime, "bytes": art.Bytes}
	if art.Description != "" {
		out["description"] = art.Description
	}
	if textual(art.Mime) {
		if strings.HasPrefix(art.Mime, "application/json") && json.Valid(data) {
			out["content"] = json.RawMessage(data)
		} else {
			out["content"] = string(data)
		}
	} else {
		out["note"] = "binary content is not shown"
	}
	if c.Journal != nil {
		c.Journal(mustJSON(map[string]any{"kind": "blob", "ref": ref, "mime": art.Mime, "bytes": art.Bytes, "preview": Preview(data, PlaceholderPreview)}))
	}
	return mustJSON(out), nil
}

// textual is a mime whose bytes a model reads as text.
func textual(mime string) bool {
	mime = strings.ToLower(mime)
	return strings.HasPrefix(mime, "text/") || strings.HasPrefix(mime, "application/json") ||
		strings.HasSuffix(strings.SplitN(mime, ";", 2)[0], "+json") || strings.HasSuffix(strings.SplitN(mime, ";", 2)[0], "+xml") ||
		strings.HasPrefix(mime, "application/xml") || strings.HasPrefix(mime, "application/yaml")
}

// badRef is what a model hears for a read ref that is not kind/name: what
// read takes, the kinds this agent may read, and, when the agent also has
// working-memory notes (its definition lists the memory module), that a note
// is read with recall (found by the first live RPG run, 2026-10-04: a model
// tried read("world") and read("secrets") four times).
func (k *capability) badRef(ref string, cause error) error {
	var b strings.Builder
	if strings.Contains(ref, "/") {
		fmt.Fprintf(&b, "%q is not a document ref (%v): read takes kind/name or kind/name@version", ref, cause)
	} else {
		fmt.Fprintf(&b, "%q is not a document: read takes kind/name (or kind/name@version)", ref)
	}
	if len(k.cfg.Kinds) > 0 {
		b.WriteString("; the kinds you can read: " + strings.Join(k.cfg.Kinds, ", ") + " (artifact_list shows their names)")
	}
	if _, ok := k.scope.Modules["memory"]; ok {
		b.WriteString(". For a note, use recall(key), not read")
	}
	return errors.New(b.String())
}

// Placeholder is what the journal keeps of a read artifact (§9): which
// version, its size, a preview and the content's ref.
func Placeholder(v Version, data []byte) map[string]any {
	return map[string]any{"kind": "artifact", "artifact": v.Path(), "bytes": len(data), "preview": Preview(data, PlaceholderPreview), "ref": v.Ref}
}

// searchTool is search over the reference files (when the agent opted in)
// and the searchable kinds it lists. The description and the `in` enum
// name only what is searchable; a search that finds nothing says so, and
// names a listed kind it was asked for that is not searchable (found by
// the first live artifact run, 2026-10-04: a model searched character
// sheets by name). ok is false with nothing searchable.
func (k *capability) searchTool() (module.Tool, bool) {
	searchable := []string{}
	if k.listed {
		searchable = SearchKinds(k.access())
	}
	if !k.hasDocs && len(searchable) == 0 {
		return module.Tool{}, false
	}
	sources := []string{}
	if k.hasDocs {
		sources = append(sources, DocsSource)
	}
	sources = append(sources, searchable...)
	var unsearchable []string
	if k.listed {
		for _, kn := range k.cfg.Kinds {
			if !slices.Contains(searchable, kn) {
				unsearchable = append(unsearchable, kn)
			}
		}
	}
	desc := "Searches by words and returns the best-matching sections: source, ref, section, a snippet and a score. Read one whole with read(ref, {section}). Searchable here: " + strings.Join(sources, ", ") + "."
	if k.hasDocs {
		desc = strings.Replace(desc, "Searchable here: docs", "Searchable here: docs (the shipped reference files)", 1)
	}
	if len(unsearchable) > 0 {
		desc += " Other kinds (" + strings.Join(unsearchable, ", ") + ") are not searchable: read them by name."
	}
	return module.Tool{Name: ToolSearch,
		Description: desc,
		Parameters: schema(map[string]any{
			"query": map[string]any{"type": "string", "description": "words to look for"},
			"in":    map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": sources}, "description": "only these sources"},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": textindex.MaxLimit},
		}, "query"),
		Annotations: domain.ToolAnnotations{ReadOnly: true, Idempotent: true},
		Call: func(ctx context.Context, _ module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				Query string   `json:"query"`
				In    []string `json:"in"`
				Limit int      `json:"limit"`
			}
			_ = json.Unmarshal(args, &in)
			if strings.TrimSpace(in.Query) == "" || len(textindex.Tokens(in.Query)) == 0 {
				return nil, errors.New("query is required: words describing what you are looking for")
			}
			var refused []string
			for _, kn := range in.In {
				if slices.Contains(unsearchable, kn) {
					refused = append(refused, kn)
				}
			}
			asked := in.In
			if len(in.In) > 0 && len(refused) == len(in.In) {
				asked = []string{"\x00none"} // only unsearchable kinds asked: nothing to search
			}
			results, err := k.search(ctx, in.Query, asked, in.Limit)
			if err != nil {
				return nil, toolError(err)
			}
			out := map[string]any{"query": in.Query, "results": results}
			switch {
			case len(results) > 0:
			case len(refused) == 1:
				out["note"] = "nothing searchable matches; " + refused[0] + " is not a searchable kind: read it by name"
			case len(refused) > 1:
				out["note"] = "nothing searchable matches; " + strings.Join(refused, ", ") + " are not searchable kinds: read them by name"
			case len(unsearchable) > 0:
				out["note"] = "nothing searchable matches (searchable here: " + strings.Join(sources, ", ") + "); read other kinds by name"
			default:
				out["note"] = "nothing searchable matches"
			}
			return mustJSON(out), nil
		}}, true
}
