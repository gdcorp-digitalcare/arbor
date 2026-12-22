package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Describe is what a definition says of itself to the people and programs
// that meet it (the SDK's agent(...).describe(...), also on an actor): a
// one-line summary, a longer description, tags and example requests. It
// is protocol-neutral and the kernel never reads it: every edge wants it
// (an Agent2Agent card's skill, the generated client package's
// documentation, the console's actor view). Optional; an edge falls back
// to the definition's name.
type Describe struct {
	Summary     string   `json:"summary,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Examples    []string `json:"examples,omitempty"`
}

// The bounds of a describe: what an edge can show without truncating.
const (
	MaxDescribeSummary     = 200
	MaxDescribeDescription = 8000
	MaxDescribeTag         = 64
	MaxDescribeExample     = 2000
	MaxDescribeItems       = 32
)

// MaxAnnotationsBytes bounds all the annotations of one exposed root, their
// keys and values as JSON: the manifest is pinned on every session.
const MaxAnnotationsBytes = 16 << 10

// AnnotationKeyPattern is an annotation's key: namespaced by the consumer
// that reads it, <consumer>.<key> (a2a.skills, a2a.provider), so two edges
// never read each other's.
const AnnotationKeyPattern = `^[a-z][a-z0-9-]*(\.[a-z][a-z0-9_-]*)+$`

var annotationKeyRE = regexp.MustCompile(AnnotationKeyPattern)

// describeDetails checks a definition's describe: a summary on one line,
// every field within its bound, no empty tag or example.
func describeDetails(field string, d *Describe) []Detail {
	if d == nil {
		return nil
	}
	var out []Detail
	if strings.ContainsAny(d.Summary, "\r\n") {
		out = append(out, FieldDetail(field+".summary", "format.line", "a summary is one line"))
	}
	if n := len([]rune(d.Summary)); n > MaxDescribeSummary {
		out = append(out, FieldDetail(field+".summary", "max_length", fmt.Sprintf("a summary is at most %d characters (it is %d)", MaxDescribeSummary, n)))
	}
	if n := len([]rune(d.Description)); n > MaxDescribeDescription {
		out = append(out, FieldDetail(field+".description", "max_length", fmt.Sprintf("a description is at most %d characters (it is %d)", MaxDescribeDescription, n)))
	}
	list := func(name string, items []string, max int) {
		if len(items) > MaxDescribeItems {
			out = append(out, FieldDetail(field+"."+name, "max_items", fmt.Sprintf("at most %d %s", MaxDescribeItems, name)))
		}
		for i, s := range items {
			at := fmt.Sprintf("%s.%s[%d]", field, name, i)
			switch {
			case strings.TrimSpace(s) == "":
				out = append(out, FieldDetail(at, "required", "an entry is not empty"))
			case len([]rune(s)) > max:
				out = append(out, FieldDetail(at, "max_length", fmt.Sprintf("an entry is at most %d characters", max)))
			}
		}
	}
	list("tags", d.Tags, MaxDescribeTag)
	list("examples", d.Examples, MaxDescribeExample)
	return out
}

// annotationsDetails checks an exposed root's annotations (field is the
// entry's, "session.exposed[i]"): every key namespaced
// (AnnotationKeyPattern), every value JSON, and all of them together within
// MaxAnnotationsBytes.
func annotationsDetails(field string, ann map[string]json.RawMessage) []Detail {
	if len(ann) == 0 {
		return nil
	}
	keys := make([]string, 0, len(ann))
	for k := range ann {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []Detail
	size := 0
	for _, k := range keys {
		v := bytes.TrimSpace(ann[k])
		size += len(k) + len(v)
		if !annotationKeyRE.MatchString(k) {
			out = append(out, FieldDetail(field+".annotations."+k, "format.annotation_key",
				fmt.Sprintf("%q: an annotation's key is <consumer>.<key> (a2a.skills), lower-case", k)))
		}
		if len(v) == 0 || string(v) == "null" {
			out = append(out, FieldDetail(field+".annotations."+k, "required", "an annotation has a value"))
		} else if !json.Valid(v) {
			out = append(out, FieldDetail(field+".annotations."+k, "format.json", "an annotation's value is JSON"))
		}
	}
	if size > MaxAnnotationsBytes {
		out = append(out, FieldDetail(field+".annotations", "max_bytes", fmt.Sprintf("a root's annotations are at most %d bytes together (they are %d)", MaxAnnotationsBytes, size)))
	}
	return out
}
