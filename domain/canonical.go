package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Canonical renders JSON documents of two sessions so that what does not
// say what happened compares equal (model.md §2.12 "Intercepts" (recorded), "Compare"): a
// replay's match of a model request against the recorded ones, a compare's
// slots of a step. Object keys are sorted; the keys in Drop are left out at
// any depth (timestamps, ids, a stream flag); the string value of a key in
// IDKeys is an id whatever its form; every UUID in any string, and every id
// named by an IDKeys key, is replaced by its order of first appearance
// (<id1>, <id2>, ...: two sessions' ids differ, the pattern they make does
// not); every RFC 3339 timestamp in a string is <ts>. One Canonical numbers
// ids across every document it renders, so the documents of one side
// rendered by one Canonical compare with the other side's rendered by
// another in the same order.
type Canonical struct {
	drop   map[string]bool
	idKeys map[string]bool
	ids    map[string]string
	named  []string // the ids met as an IDKeys value that are no UUID, longest first
}

var (
	canonUUID = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	canonTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})?`)
)

// NewCanonical is a renderer dropping the keys drop names and treating the
// string values of idKeys as ids.
func NewCanonical(drop, idKeys []string) *Canonical {
	c := &Canonical{drop: map[string]bool{}, idKeys: map[string]bool{}, ids: map[string]string{}}
	for _, k := range drop {
		c.drop[k] = true
	}
	for _, k := range idKeys {
		c.idKeys[k] = true
	}
	return c
}

// JSON is raw rendered canonically; a document that is not JSON is
// rendered as a string.
func (c *Canonical) JSON(raw json.RawMessage) string {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return c.Render(string(raw))
	}
	return c.Render(v)
}

// Render is a decoded JSON value rendered canonically. The ids its IDKeys
// name are numbered first, in document order (keys sorted), so an id met
// inside a string before its own key is replaced the same way.
func (c *Canonical) Render(v any) string {
	c.collect(v)
	var b strings.Builder
	c.write(&b, v)
	return b.String()
}

// collect numbers the IDKeys values of v, in document order.
func (c *Canonical) collect(v any) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if c.drop[k] {
				continue
			}
			if s, ok := x[k].(string); ok && c.idKeys[k] && s != "" {
				c.namedID(s)
				continue
			}
			c.collect(x[k])
		}
	case []any:
		for _, e := range x {
			c.collect(e)
		}
	}
}

func (c *Canonical) id(s string) string {
	if n, ok := c.ids[s]; ok {
		return n
	}
	n := fmt.Sprintf("<id%d>", len(c.ids)+1)
	c.ids[s] = n
	return n
}

// namedID is the id an IDKeys value stands for; one that is no UUID is
// replaced inside other strings from then on.
func (c *Canonical) namedID(s string) string {
	if canonUUID.MatchString(s) && len(s) == 36 {
		return c.id(strings.ToLower(s))
	}
	if _, ok := c.ids[s]; !ok && len(s) > 2 {
		c.named = append(c.named, s)
		sort.SliceStable(c.named, func(i, j int) bool { return len(c.named[i]) > len(c.named[j]) })
	}
	return c.id(s)
}

// String is s with its ids and timestamps replaced.
func (c *Canonical) String(s string) string {
	s = canonUUID.ReplaceAllStringFunc(s, func(m string) string { return c.id(strings.ToLower(m)) })
	// an id met as an IDKeys value, inside another string
	for _, k := range c.named {
		if strings.Contains(s, k) {
			s = strings.ReplaceAll(s, k, c.ids[k])
		}
	}
	return canonTime.ReplaceAllString(s, "<ts>")
}

func (c *Canonical) write(b *strings.Builder, v any) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			if !c.drop[k] {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteByte(':')
			if s, ok := x[k].(string); ok && c.idKeys[k] && s != "" {
				vb, _ := json.Marshal(c.namedID(s))
				b.Write(vb)
				continue
			}
			c.write(b, x[k])
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			c.write(b, e)
		}
		b.WriteByte(']')
	case string:
		// a string that holds a JSON document (a call's arguments) is
		// rendered as one, so its key order and spacing do not count
		if t := strings.TrimSpace(x); len(t) > 1 && (t[0] == '{' || t[0] == '[') {
			var inner any
			if json.Unmarshal([]byte(t), &inner) == nil {
				b.WriteString("json:")
				c.write(b, inner)
				return
			}
		}
		sb, _ := json.Marshal(c.String(x))
		b.Write(sb)
	default:
		vb, _ := json.Marshal(x)
		b.Write(vb)
	}
}

// JSONForm is raw's canonical value (Form); nil for an empty document, a
// string for one that is not JSON.
func (c *Canonical) JSONForm(raw json.RawMessage) any {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return c.Form(string(raw))
	}
	return c.Form(v)
}

// Form is a decoded JSON value in canonical form as a value rather than a
// rendering: what Render writes, the keys in Drop left out, ids and times
// replaced, and a string that holds a JSON document decoded in its place
// (where Render writes it marked json:). It is what a check matches a
// subset of (module/quality/check). The ids are numbered as Render numbers
// them, so a value rendered and then read as a value names its ids alike.
func (c *Canonical) Form(v any) any {
	c.collect(v)
	return c.value(v)
}

func (c *Canonical) value(v any) any {
	switch x := v.(type) {
	case map[string]any:
		// in key order, as write: a UUID first met inside a string is
		// numbered where Render would number it
		out := make(map[string]any, len(x))
		keys := make([]string, 0, len(x))
		for k := range x {
			if !c.drop[k] {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			e := x[k]
			if s, ok := e.(string); ok && c.idKeys[k] && s != "" {
				out[k] = c.namedID(s)
				continue
			}
			out[k] = c.value(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = c.value(e)
		}
		return out
	case string:
		if t := strings.TrimSpace(x); len(t) > 1 && (t[0] == '{' || t[0] == '[') {
			var inner any
			if json.Unmarshal([]byte(t), &inner) == nil {
				return c.value(inner)
			}
		}
		return c.String(x)
	default:
		return x
	}
}
