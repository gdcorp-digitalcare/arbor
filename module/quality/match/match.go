// Package match is an eval's matcher (docs/2026-11-08-design-eval-v2.md §4): a
// predicate over a ledger that yields the moments an eval grades, as
// slices of positions. It is a small expression tree over a closed
// vocabulary (when an actor ran, a tool was called, a message arrived at a
// root, a cap fired, the session closed, a label was set), composed with
// and, or and not, with once and a scope (the window graded, the context a
// judge reads), interpreted in Go over a ledger read as a stream of entries
// (domain.LedgerEntry, as Ledger.LedgerSince and an archive file yield
// them), never mapped to SQL.
//
// One matcher has two readers that agree: Stream, fed an entry at a time
// (a monitor knows a match the moment its slice completes), and Match, the
// whole ledger at once. Transcript renders a slice's context for a judge,
// the window marked. It imports domain only.
package match

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// CodeInvalid is a matcher that is none of the shapes.
const CodeInvalid = "req.invalid.matcher"

// Matcher is an eval's matcher in its JSON shape: when (the condition),
// once (only the first match in a session), the window (what is graded)
// and the context (what a judge reads around it).
type Matcher struct {
	When    Condition `json:"when"`
	Once    bool      `json:"once,omitempty"`
	Window  *Window   `json:"window,omitempty"`
	Context *Context  `json:"context,omitempty"`
}

// Condition is one node of the tree: exactly one of its fields is set.
// The leaves are the vocabulary; And, Or and Not compose them. A Not is
// an operand of an And past its first, never alone and never in an Or:
// its meaning is "the first operand's slice, where this did not happen".
type Condition struct {
	ActorRan       *ActorRan       `json:"actor_ran,omitempty"`
	ToolCalled     *ToolCalled     `json:"tool_called,omitempty"`
	MessageArrived *MessageArrived `json:"message_arrived,omitempty"`
	CapFired       *CapFired       `json:"cap_fired,omitempty"`
	SessionClosed  *SessionClosed  `json:"session_closed,omitempty"`
	LabelSet       *LabelSet       `json:"label_set,omitempty"`
	And            []Condition     `json:"and,omitempty"`
	Or             []Condition     `json:"or,omitempty"`
	Not            *Condition      `json:"not,omitempty"`
}

// ActorRan is a turn of an actor of the definition (its agent name): the
// turn is the slice.
type ActorRan struct {
	Definition string `json:"definition"`
}

// ToolCalled is a call of the tool by name: the slice runs from the step
// that recorded the call to the end of the step that recorded its result.
type ToolCalled struct {
	Name string `json:"name"`
}

// MessageArrived is a message of the kind arriving at a root of the
// definition: the turn that consumed it is the slice.
type MessageArrived struct {
	Kind string `json:"kind"`
	Root string `json:"root"`
}

// CapFired is a cap reached (the kernel's cap_reached entry): the step
// whose commit reached it is the slice.
type CapFired struct{}

// SessionClosed is the session's close: the whole ledger is the slice.
type SessionClosed struct{}

// LabelSet is a session label set to a value by a step (its arbor.labels
// note, domain.LabelsOf): that step is the slice.
type LabelSet struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// The window's widenings (Window.Extend).
const (
	// ExtendSubtree widens the window over the condition's actor's
	// subtree, until its parent's next step (a root's: to the close).
	ExtendSubtree = "subtree"
	// ExtendSteps widens it over the next Steps steps of the session.
	ExtendSteps = "steps"
	// ExtendClose widens it to the session's close.
	ExtendClose = "close"
)

// Window is the part graded: the condition's natural slice (nil, or
// Extend ""), or widened as Extend says.
type Window struct {
	Extend string `json:"extend,omitempty"`
	Steps  int    `json:"steps,omitempty"`
}

// Context is what a judge reads around the window: everything before the
// window's end by default, narrowed to the last Turns turns before the
// window (0: every one), and to the window's actors' turns (Actor).
type Context struct {
	Turns int  `json:"turns,omitempty"`
	Actor bool `json:"actor,omitempty"`
}

// extendOf is the window's widening ("" none).
func (m Matcher) extendOf() Window {
	if m.Window == nil {
		return Window{}
	}
	return *m.Window
}

// contextOf is the context's narrowing (the zero Context none).
func (m Matcher) contextOf() Context {
	if m.Context == nil {
		return Context{}
	}
	return *m.Context
}

// Parse reads a matcher, refusing anything that is none of the shapes
// with req.invalid.matcher and a detail per field ("when.and[1].not").
func Parse(raw json.RawMessage) (Matcher, error) {
	var m Matcher
	var ds []domain.Detail
	fields, ok := object(raw)
	if !ok {
		return Matcher{}, invalid([]domain.Detail{domain.FieldDetail("", "format", "a matcher is a JSON object {when, once?, window?, context?}")})
	}
	for name, v := range fields {
		switch name {
		case "when":
			var wds []domain.Detail
			m.When, wds = parseCondition(v, "when", top)
			ds = append(ds, wds...)
		case "once":
			if err := json.Unmarshal(v, &m.Once); err != nil {
				ds = append(ds, domain.FieldDetail("once", "format", "true or false"))
			}
		case "window":
			w, wds := parseWindow(v)
			m.Window, ds = &w, append(ds, wds...)
		case "context":
			c, cds := parseContext(v)
			m.Context, ds = &c, append(ds, cds...)
		default:
			ds = append(ds, domain.FieldDetail(name, "unknown", fmt.Sprintf("%q is no field of a matcher: when, once, window, context", name)))
		}
	}
	if _, has := fields["when"]; !has {
		ds = append(ds, domain.FieldDetail("when", "required", "the condition: "+vocabulary))
	}
	if len(ds) > 0 {
		return Matcher{}, invalid(ds)
	}
	return m, nil
}

// MustParse is Parse for a matcher known good (tests, fixtures).
func MustParse(raw string) Matcher {
	m, err := Parse(json.RawMessage(raw))
	if err != nil {
		panic(err)
	}
	return m
}

const vocabulary = "actor_ran, tool_called, message_arrived, cap_fired, session_closed, label_set, and, or, not"

func invalid(ds []domain.Detail) error {
	e := domain.New(CodeInvalid, "invalid matcher: "+ds[0].Message)
	e.Details = ds
	return e
}

// object reads a JSON object's fields (false for anything else).
func object(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, false
	}
	return fields, true
}

// where a condition stands in the tree: what it may be
type place int

const (
	top     place = iota // the matcher's when
	first                // an and's first operand, an or's operand
	operand              // an and's later operand: may be a not
)

// parseCondition reads one node at path.
func parseCondition(raw json.RawMessage, path string, at place) (Condition, []domain.Detail) {
	fd := func(field, code, msg string) domain.Detail { return domain.FieldDetail(field, code, msg) }
	fields, ok := object(raw)
	if !ok || len(fields) != 1 {
		return Condition{}, []domain.Detail{fd(path, "format", "a condition is an object of one of: "+vocabulary)}
	}
	var name string
	var body json.RawMessage
	for k, v := range fields {
		name, body = k, v
	}
	var c Condition
	var ds []domain.Detail
	sub := path + "." + name
	switch name {
	case "actor_ran":
		var v ActorRan
		ds = strict(body, sub, &v)
		if v.Definition = strings.TrimSpace(v.Definition); len(ds) == 0 && v.Definition == "" {
			ds = append(ds, fd(sub+".definition", "required", "the definition (an agent's name) whose turns match"))
		}
		c.ActorRan = &v
	case "tool_called":
		var v ToolCalled
		ds = strict(body, sub, &v)
		if v.Name = strings.TrimSpace(v.Name); len(ds) == 0 && v.Name == "" {
			ds = append(ds, fd(sub+".name", "required", "the tool whose calls match"))
		}
		c.ToolCalled = &v
	case "message_arrived":
		var v MessageArrived
		ds = strict(body, sub, &v)
		v.Kind, v.Root = strings.TrimSpace(v.Kind), strings.TrimSpace(v.Root)
		if len(ds) == 0 && v.Kind == "" {
			ds = append(ds, fd(sub+".kind", "required", "the message kind (user_msg, client_event, …)"))
		}
		if len(ds) == 0 && v.Root == "" {
			ds = append(ds, fd(sub+".root", "required", "the root (its definition) the message arrives at"))
		}
		c.MessageArrived = &v
	case "cap_fired":
		var v CapFired
		ds = strict(body, sub, &v)
		c.CapFired = &v
	case "session_closed":
		var v SessionClosed
		ds = strict(body, sub, &v)
		c.SessionClosed = &v
	case "label_set":
		var v LabelSet
		ds = strict(body, sub, &v)
		v.Key = strings.TrimSpace(v.Key)
		if len(ds) == 0 && v.Key == "" {
			ds = append(ds, fd(sub+".key", "required", "the label's key"))
		}
		var has map[string]json.RawMessage
		_ = json.Unmarshal(body, &has)
		if _, ok := has["value"]; len(ds) == 0 && !ok {
			ds = append(ds, fd(sub+".value", "required", "the value the label is set to"))
		}
		c.LabelSet = &v
	case "and", "or":
		var items []json.RawMessage
		if err := json.Unmarshal(body, &items); err != nil {
			return Condition{}, []domain.Detail{fd(sub, "format", "a list of conditions")}
		}
		if len(items) < 2 {
			ds = append(ds, fd(sub, "min_items", "an "+name+" composes two conditions or more"))
		}
		var out []Condition
		for i, it := range items {
			p := first
			if name == "and" && i > 0 {
				p = operand
			}
			x, xds := parseCondition(it, fmt.Sprintf("%s[%d]", sub, i), p)
			ds = append(ds, xds...)
			out = append(out, x)
		}
		if name == "and" {
			c.And = out
		} else {
			c.Or = out
		}
	case "not":
		if at != operand {
			return Condition{}, []domain.Detail{fd(path, "not", "a not is an operand of an and past its first: the first operand's slice, where this did not happen")}
		}
		x, xds := parseCondition(body, sub, first)
		ds = xds
		c.Not = &x
	default:
		return Condition{}, []domain.Detail{fd(path, "enum", fmt.Sprintf("%q is no condition: %s", name, vocabulary))}
	}
	return c, ds
}

// strict decodes body into v, a field v does not have refused at path.
func strict(body json.RawMessage, path string, v any) []domain.Detail {
	if _, ok := object(body); !ok {
		return []domain.Detail{domain.FieldDetail(path, "format", "an object")}
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			name = strings.Trim(name, `"`)
			return []domain.Detail{domain.FieldDetail(path+"."+name, "unknown", fmt.Sprintf("%q is no field here", name))}
		}
		return []domain.Detail{domain.FieldDetail(path, "format", err.Error())}
	}
	return nil
}

func parseWindow(raw json.RawMessage) (Window, []domain.Detail) {
	var w Window
	if ds := strict(raw, "window", &w); len(ds) > 0 {
		return w, ds
	}
	var ds []domain.Detail
	switch w.Extend {
	case "", ExtendSubtree, ExtendClose:
		if w.Steps != 0 {
			ds = append(ds, domain.FieldDetail("window.steps", "forbidden", `a count of steps goes with extend "steps"`))
		}
	case ExtendSteps:
		if w.Steps < 1 {
			ds = append(ds, domain.FieldDetail("window.steps", "range.min", "the steps past the slice the window takes, 1 or more"))
		}
	default:
		ds = append(ds, domain.FieldDetail("window.extend", "enum", "subtree | steps | close"))
	}
	return w, ds
}

func parseContext(raw json.RawMessage) (Context, []domain.Detail) {
	var c Context
	if ds := strict(raw, "context", &c); len(ds) > 0 {
		return c, ds
	}
	if c.Turns < 0 {
		return c, []domain.Detail{domain.FieldDetail("context.turns", "range.min", "the last N turns before the window, 0 for every one")}
	}
	return c, nil
}
