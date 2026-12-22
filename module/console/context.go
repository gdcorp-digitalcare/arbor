package console

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// The context face (docs/2026-10-07-design-drafter.md §7.1): an actor whose own state
// names an app under the module's key (state.console.app, which an
// agent working on one app sets when it boots) has that app as it stands in
// its window at every model call: the capability sheet so far (the newest
// build, else its release, with the draft) and the configuration (the
// draft's, else the live one). So an agent knows what it and the agents
// before it built and staged without reading it first. Their notes are
// the memory module's to show. Everything is read as the turn's identity
// (domain.IdentityFrom), as the tools are, and bounded: a long sheet section
// is cut with a pointer to read_sheet.

// Bounds of the window text, in bytes (about four to a token).
const (
	contextSectionMax = 1500 // one sheet section
	contextSheetMax   = 7000 // the whole sheet
	contextConfigMax  = 3000 // the configuration document
)

// AppState is what the module reads of an actor's state under its key:
// the app it is writing.
type AppState struct {
	App string `json:"app"`
}

// Context is the window text for the app the actor's state names; "" when
// it names none.
func (k capability) Context(ctx context.Context) (string, error) {
	var st AppState
	if s := bytes.TrimSpace(k.scope.State); len(s) == 0 || s[0] != '{' || json.Unmarshal(s, &st) != nil {
		return "", nil
	}
	app := strings.TrimSpace(st.App)
	if app == "" {
		return "", nil
	}
	m := k.m
	var b strings.Builder
	b.WriteString("The app being written: " + app + ". What it has so far, as of this model call (it is kept current for you: do not read it again to know it):\n")

	b.WriteString("\n### Its capability sheet (the newest build, with the draft)\n\n")
	switch {
	case m.d.Sheets == nil:
		b.WriteString("(this node does not serve the sheet)\n")
	default:
		md, err := m.d.Sheets.Sheet(ctx, app, "")
		switch {
		case err == nil:
			b.WriteString(boundSheet(md))
		case domain.HasCode(err, "not_found"):
			b.WriteString("(no build yet: write_sources builds the app, and its sheet shows here from then on)\n")
		default:
			b.WriteString("(the sheet could not be read: " + reasonOf(err) + ")\n")
		}
	}

	b.WriteString("\n### Its configuration")
	switch {
	case m.d.Drafts == nil:
		b.WriteString("\n\n(this node does not serve the configuration)\n")
	default:
		doc, staged, err := m.configuration(ctx, app)
		if err != nil {
			b.WriteString("\n\n(the configuration could not be read: " + reasonOf(err) + ")\n")
			break
		}
		if staged {
			b.WriteString(" (the draft: staged, not published)\n\n")
		} else {
			b.WriteString(" (the live one: no draft is staged yet)\n\n")
		}
		raw, _ := json.Marshal(doc)
		text := string(raw)
		if len(text) > contextConfigMax {
			text = cut(text, contextConfigMax) + " … (cut: read_configuration for the whole document)"
		}
		b.WriteString("```json\n" + text + "\n```\n")
	}
	return b.String(), nil
}

// configuration is the app's configuration document (the draft's when one
// is staged, else the live one) and whether it is the draft's.
func (m *Module) configuration(ctx context.Context, app string) (map[string]json.RawMessage, bool, error) {
	draft, staged, err := m.d.Drafts.Draft(ctx, app)
	if err != nil {
		return nil, false, err
	}
	var config json.RawMessage
	if staged {
		var d struct {
			Settings json.RawMessage `json:"settings"`
		}
		if err := json.Unmarshal(draft, &d); err != nil {
			return nil, false, domain.Internal("decode the draft", err)
		}
		config = d.Settings
	} else if config, err = m.d.Drafts.Live(ctx, app); err != nil {
		return nil, false, err
	}
	doc, err := document(config)
	return doc, staged, err
}

// boundSheet is a sheet's Markdown with each "## " section cut to
// contextSectionMax and the whole to contextSheetMax.
func boundSheet(md string) string {
	parts := strings.SplitAfter(md, "\n## ")
	var b strings.Builder
	for i, p := range parts {
		body := p
		head := ""
		if i < len(parts)-1 {
			body, head = strings.TrimSuffix(p, "## "), "## "
		}
		if len(body) > contextSectionMax {
			body = cut(body, contextSectionMax) + "\n… (this section is cut here: read_sheet for the whole of it)\n\n"
		}
		if b.Len()+len(body) > contextSheetMax {
			b.WriteString("\n… (the rest of the sheet is cut: read_sheet for the whole of it)\n")
			return b.String()
		}
		b.WriteString(body)
		b.WriteString(head)
	}
	out := b.String()
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return out
}

// cut is s cut to at most n bytes: at a line's end when there is one in
// the second half, else at a rune's start.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	if i := strings.LastIndexByte(s, '\n'); i > n/2 {
		return s[:i]
	}
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// withoutNulls is v with every null object field dropped, at any depth: an
// absent field is omitted, never null (a merge patch's null inside a list
// it replaces, a record's empty list).
func withoutNulls(v json.RawMessage) json.RawMessage {
	var x any
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.UseNumber()
	if err := dec.Decode(&x); err != nil {
		return v
	}
	out, err := json.Marshal(dropNulls(x))
	if err != nil {
		return v
	}
	return out
}

func dropNulls(x any) any {
	switch t := x.(type) {
	case map[string]any:
		for k, v := range t {
			if v == nil {
				delete(t, k)
				continue
			}
			t[k] = dropNulls(v)
		}
	case []any:
		for i, v := range t {
			t[i] = dropNulls(v)
		}
	}
	return x
}

// reasonOf is an error's plain-language reason.
func reasonOf(err error) string {
	if de := domain.As(err); de != nil && de.Reason != "" {
		return de.Reason
	}
	return err.Error()
}
