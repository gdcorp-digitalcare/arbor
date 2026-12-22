// Package check is an eval's checks (docs/2026-10-21-design-eval.md §7): assertions
// over the four slots a step commits (consumed, recorded, sent, state) and
// the meter, and whether the actor recovered from a fault (the chaos
// checks, docs/2026-10-21-design-eval.md §10), read in the canonical form compare reads
// (domain.CanonicalSteps), scoped to an actor by its place in the forest
// (domain.ForestPlaces) and to the steps past the point. A check is a
// value inside a case, stored as JSON (Parse reads it); Evaluate judges a
// list of them against a replay's reading (SideOf) and, for a state hash,
// the baseline's, and answers a verdict per check: pass, fail or na, with
// the step it was judged on. It imports domain only.
package check

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// CodeInvalid is a check that is none of the shapes.
const CodeInvalid = "req.invalid.check"

// The slots a check reads.
const (
	SlotConsumed = "consumed"
	SlotRecorded = "recorded"
	SlotSent     = "sent"
	SlotState    = "state"
	SlotMeter    = "meter"
	// SlotRecovered reads the actor's faults past the point, the kernel's
	// records of them (a turn_crashed, a park), and whether a final step
	// came after the last (docs/2026-10-21-design-eval.md §10 "Chaos").
	SlotRecovered = "recovered"
)

// slotNames is the slots, as a refusal lists them.
const slotNames = "consumed, recorded, sent, state, meter or recovered"

// HashBaseline is the one hash a state check compares with: the
// baseline's.
const HashBaseline = "baseline"

// The derived meter counters: a check's counter is one of these or any
// counter a step's meter holds (domain.CounterCostMicros, CounterSteps, …).
const (
	CounterCalls  = "calls"  // model and tool calls
	CounterTokens = "tokens" // tokens in and out
)

// Check is one check, in its JSON shape: the slot, the fields of that
// slot, and the common ones (Actor, the forest place or the name of the
// actor it reads, default the entry root; Name, the verdict's label; Not,
// inverted). A pattern (Text, Match) is a substring, or a regular
// expression between slashes ("/refund(ed)?/").
type Check struct {
	Slot  string `json:"slot"`
	Name  string `json:"name,omitempty"`
	Actor string `json:"actor,omitempty"`
	Not   bool   `json:"not,omitempty"`

	// consumed: a message of this kind, from this place (a forest place,
	// an actor's name or definition, or "client"); sent: of this kind
	Kind string `json:"kind,omitempty"`
	From string `json:"from,omitempty"`

	// recorded: a call of this name whose arguments hold Args (a subset of
	// their canonical value), or a reply whose text matches Text
	Call string          `json:"call,omitempty"`
	Args json.RawMessage `json:"args,omitempty"`
	Text string          `json:"text,omitempty"`

	// sent: for this audience ("all", a role's name, "role:<r>",
	// "participant", or an actor for a message) and matching this; Once:
	// no two such entries alike (kind, audience, payload): nothing was
	// sent twice
	To    string `json:"to,omitempty"`
	Match string `json:"match,omitempty"`
	Once  bool   `json:"once,omitempty"`

	// recovered: no field of its own (Not: the actor never faulted)

	// state: this path ($.a.b[0]) holds Equals (JSON-equal; null is a
	// value), or the state's hash equals the baseline's (Hash "baseline")
	Path   string          `json:"path,omitempty"`
	Equals json.RawMessage `json:"equals,omitempty"`
	Hash   string          `json:"hash,omitempty"`

	// meter: this counter, summed over the actor and its descendants' steps
	// past the point, at most Max
	Counter string `json:"counter,omitempty"`
	Max     *int64 `json:"max,omitempty"`
}

// Label is the verdict's name when the check gives none.
func (c Check) Label() string {
	var l string
	switch c.Slot {
	case SlotConsumed:
		l = strings.TrimSpace("consumed " + c.Kind + fromLabel(c.From))
	case SlotRecorded:
		if c.Call != "" {
			l = "recorded " + c.Call
		} else {
			l = "recorded text " + c.Text
		}
	case SlotSent:
		l = strings.TrimSpace("sent " + c.Kind)
		if c.To != "" {
			l += " to " + c.To
		}
		if c.Match != "" {
			l += " matching " + c.Match
		}
		if c.Once {
			l += " once"
		}
	case SlotRecovered:
		l = "recovered"
		if c.Not {
			l = "never faulted"
		}
		if c.Actor != "" {
			l += " of " + c.Actor
		}
		return l
	case SlotState:
		if c.Hash != "" {
			l = "state hash " + c.Hash
		} else {
			l = "state " + c.Path
		}
	case SlotMeter:
		l = "meter " + c.Counter
		if c.Max != nil {
			l += " <= " + strconv.FormatInt(*c.Max, 10)
		}
	default:
		l = c.Slot
	}
	if c.Actor != "" {
		l += " of " + c.Actor
	}
	if c.Not {
		l = "not " + l
	}
	return l
}

func fromLabel(from string) string {
	if from == "" {
		return ""
	}
	return " from " + from
}

// the fields each slot may set beside the common ones
var slotFields = map[string]map[string]bool{
	SlotConsumed:  {"kind": true, "from": true},
	SlotRecorded:  {"call": true, "args": true, "text": true},
	SlotSent:      {"kind": true, "to": true, "match": true, "once": true},
	SlotState:     {"path": true, "equals": true, "hash": true},
	SlotMeter:     {"counter": true, "max": true},
	SlotRecovered: {},
}

var counterRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Parse reads one check, refusing anything that is none of the shapes
// with req.invalid.check and a detail per field.
func Parse(raw json.RawMessage) (Check, error) {
	c, details := parse(raw, "")
	if len(details) > 0 {
		return Check{}, invalid(details)
	}
	return c, nil
}

// ParseList reads a JSON array of checks; a detail names its check
// ("checks[1].counter").
func ParseList(raw json.RawMessage) ([]Check, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, invalid([]domain.Detail{domain.FieldDetail("checks", "format", "a list of checks")})
	}
	out := make([]Check, 0, len(items))
	var details []domain.Detail
	for i, it := range items {
		c, ds := parse(it, fmt.Sprintf("checks[%d].", i))
		details = append(details, ds...)
		out = append(out, c)
	}
	if len(details) > 0 {
		return nil, invalid(details)
	}
	return out, nil
}

func invalid(details []domain.Detail) error {
	e := domain.New(CodeInvalid, "invalid check: "+details[0].Message)
	e.Details = details
	return e
}

func parse(raw json.RawMessage, prefix string) (Check, []domain.Detail) {
	fd := func(field, code, msg string) domain.Detail { return domain.FieldDetail(prefix+field, code, msg) }
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return Check{}, []domain.Detail{fd("", "format", "a check is a JSON object")}
	}
	var c Check
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			name = strings.Trim(name, `"`)
			return Check{}, []domain.Detail{fd(name, "unknown", fmt.Sprintf("%q is no field of a check", name))}
		}
		return Check{}, []domain.Detail{fd("", "format", "a check's fields: "+err.Error())}
	}
	if c.Slot == "" {
		return c, []domain.Detail{fd("slot", "required", "a check names its slot: "+slotNames)}
	}
	allowed, ok := slotFields[c.Slot]
	if !ok {
		return c, []domain.Detail{fd("slot", "enum", fmt.Sprintf("%q is no slot: %s", c.Slot, slotNames))}
	}
	var details []domain.Detail
	for name := range fields {
		switch name {
		case "slot", "name", "actor", "not":
		default:
			if !allowed[name] {
				details = append(details, fd(name, "not_allowed", fmt.Sprintf("a %s check has no %q", c.Slot, name)))
			}
		}
	}
	pattern := func(field, p string) {
		if _, err := compile(p); err != nil {
			details = append(details, fd(field, "format", "not a regular expression: "+err.Error()))
		}
	}
	_, hasEquals := fields["equals"]
	switch c.Slot {
	case SlotConsumed:
		if c.Kind == "" && c.From == "" {
			details = append(details, fd("kind", "required", "a consumed check names a kind, a sender or both"))
		}
	case SlotRecorded:
		switch {
		case c.Call == "" && c.Text == "":
			details = append(details, fd("call", "required", "a recorded check names a call or a text"))
		case c.Call != "" && c.Text != "":
			details = append(details, fd("text", "exclusive", "a recorded check names a call or a text, not both"))
		case c.Text != "":
			pattern("text", c.Text)
		}
		if _, has := fields["args"]; has && c.Call == "" {
			details = append(details, fd("args", "not_allowed", "arguments go with a call"))
		} else if len(c.Args) > 0 {
			var obj map[string]any
			if json.Unmarshal(c.Args, &obj) != nil || obj == nil {
				details = append(details, fd("args", "format", "a call's arguments are an object"))
			}
		}
	case SlotSent:
		if c.Kind == "" && c.To == "" && c.Match == "" && !c.Once {
			details = append(details, fd("kind", "required", "a sent check names a kind, an audience, a match or any of them"))
		}
		if c.Match != "" {
			pattern("match", c.Match)
		}
	case SlotState:
		switch {
		case c.Hash != "" && (c.Path != "" || hasEquals):
			details = append(details, fd("hash", "exclusive", "a state check is a path and a value, or the baseline's hash"))
		case c.Hash != "":
			if c.Hash != HashBaseline {
				details = append(details, fd("hash", "enum", `the hash a state is compared with is "baseline"`))
			}
		case c.Path == "":
			details = append(details, fd("path", "required", "a state check names a path ($.a.b[0]) or the baseline's hash"))
		default:
			if _, err := parsePath(c.Path); err != nil {
				details = append(details, fd("path", "format", err.Error()))
			}
			if !hasEquals {
				details = append(details, fd("equals", "required", "the value the path holds"))
			}
		}
	case SlotMeter:
		if c.Counter == "" {
			details = append(details, fd("counter", "required", "the counter: cost_micros, calls, tokens, steps or any meter counter"))
		} else if !counterRE.MatchString(c.Counter) {
			details = append(details, fd("counter", "format", "a counter is lower snake case"))
		}
		if c.Max == nil {
			details = append(details, fd("max", "required", "the cap the counter is held under"))
		} else if *c.Max < 0 {
			details = append(details, fd("max", "range.min", "a cap is >= 0"))
		}
	}
	return c, details
}

// pattern is a check's text pattern: a substring, or a regular expression
// between slashes.
type pattern struct {
	sub string
	re  *regexp.Regexp
}

func compile(p string) (pattern, error) {
	if len(p) >= 2 && strings.HasPrefix(p, "/") && strings.HasSuffix(p, "/") {
		re, err := regexp.Compile(p[1 : len(p)-1])
		return pattern{re: re}, err
	}
	return pattern{sub: p}, nil
}

func (p pattern) match(s string) bool {
	if p.re != nil {
		return p.re.MatchString(s)
	}
	return strings.Contains(s, p.sub)
}

// pathPart is one step of a state path: a key, or an index.
type pathPart struct {
	key   string
	index int
	isIdx bool
}

var pathKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*`)

// parsePath reads the JSONPath subset a state check names: $ then .key or
// [n], any number of times.
func parsePath(p string) ([]pathPart, error) {
	rest, ok := strings.CutPrefix(p, "$")
	if !ok {
		return nil, fmt.Errorf("a path starts at $ (%q)", p)
	}
	var out []pathPart
	for rest != "" {
		switch rest[0] {
		case '.':
			k := pathKeyRE.FindString(rest[1:])
			if k == "" {
				return nil, fmt.Errorf("a key after . in %q", p)
			}
			out = append(out, pathPart{key: k})
			rest = rest[1+len(k):]
		case '[':
			end := strings.IndexByte(rest, ']')
			n, err := strconv.Atoi(rest[1:max(end, 1)])
			if end < 0 || err != nil || n < 0 {
				return nil, fmt.Errorf("an index is [n] with n >= 0 in %q", p)
			}
			out = append(out, pathPart{index: n, isIdx: true})
			rest = rest[end+1:]
		default:
			return nil, fmt.Errorf("a path is $ then .key or [n] (%q)", p)
		}
	}
	return out, nil
}

// at is the value at path in v, and whether it is there.
func at(v any, path []pathPart) (any, bool) {
	for _, p := range path {
		if p.isIdx {
			a, ok := v.([]any)
			if !ok || p.index >= len(a) {
				return nil, false
			}
			v = a[p.index]
			continue
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[p.key]; !ok {
			return nil, false
		}
	}
	return v, true
}
