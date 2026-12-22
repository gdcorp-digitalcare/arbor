package console

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonmerge"
	"github.com/loaapp/arbor/module"
)

// Patch is what stage takes: each part optional. Configuration is a JSON
// merge patch (RFC 7386) over the draft's configuration; Labels and
// Ingresses set or, with null, drop one entry each (an entry is replaced
// whole);
// Release and Note replace the draft's.
type Patch struct {
	Configuration json.RawMessage            `json:"configuration,omitempty"`
	Labels        map[string]json.RawMessage `json:"labels,omitempty"`
	Ingresses     map[string]json.RawMessage `json:"ingresses,omitempty"`
	Release       *version                   `json:"release,omitempty"`
	Note          *string                    `json:"note,omitempty"`
}

// empty reports a patch that changes nothing.
func (p Patch) empty() bool {
	return p.Configuration == nil && p.Labels == nil && p.Ingresses == nil && p.Release == nil && p.Note == nil
}

// Apply is the draft (the draft wire) with the patch applied.
func (p Patch) Apply(draft json.RawMessage) (json.RawMessage, error) {
	d := map[string]json.RawMessage{}
	if err := json.Unmarshal(draft, &d); err != nil {
		return nil, domain.Internal("decode the draft", err)
	}
	if len(p.Configuration) > 0 {
		if c := bytes.TrimSpace(p.Configuration); len(c) == 0 || c[0] != '{' {
			return nil, domain.Invalid("patch.configuration is a merge patch: an object of the fields that change",
				domain.FieldDetail("patch.configuration", "format.object", "send only what changes, as an object; null deletes a field"))
		}
		merged, err := jsonmerge.Apply(d["settings"], p.Configuration)
		if err != nil {
			return nil, domain.Invalid("patch.configuration is not a merge patch", domain.FieldDetail("patch.configuration", "format", err.Error()))
		}
		d["settings"] = withoutNulls(merged) // an absent field is omitted, never null
	}
	var err error
	if d["labels"], err = entries(d["labels"], p.Labels); err != nil {
		return nil, err
	}
	if d["ingresses"], err = entries(d["ingresses"], p.Ingresses); err != nil {
		return nil, err
	}
	if p.Release != nil {
		d["release"], _ = json.Marshal(string(*p.Release))
	}
	if p.Note != nil {
		d["note"], _ = json.Marshal(*p.Note)
	}
	out, err := json.Marshal(d)
	if err != nil {
		return nil, domain.Internal("encode the draft", err)
	}
	return out, nil
}

// entries is a map of the draft (labels, ingresses) with patch's entries set,
// a null one removed.
func entries(cur json.RawMessage, patch map[string]json.RawMessage) (json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	if len(cur) > 0 && string(cur) != "null" {
		if err := json.Unmarshal(cur, &m); err != nil {
			return nil, domain.Internal("decode the draft", err)
		}
	}
	for k, v := range patch {
		if v == nil || string(bytes.TrimSpace(v)) == "null" {
			delete(m, k)
			continue
		}
		m[k] = v
	}
	return json.Marshal(m)
}

// stage applies a patch to the app's draft (started on the live
// configuration when none is staged), stores it, and answers the draft as
// stored with the review's changes.
func (m *Module) stage(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	// The documented shape is {app, patch: {...}}. A model writes the note
	// beside the patch as often as inside it, and sometimes the parts
	// themselves at the top level; both are read. Anything else is refused.
	var in struct {
		App           string                     `json:"app"`
		Patch         *Patch                     `json:"patch"`
		Configuration json.RawMessage            `json:"configuration,omitempty"`
		Labels        map[string]json.RawMessage `json:"labels,omitempty"`
		Ingresses     map[string]json.RawMessage `json:"ingresses,omitempty"`
		Release       *version                   `json:"release,omitempty"`
		Note          *string                    `json:"note,omitempty"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	top := Patch{Configuration: in.Configuration, Labels: in.Labels, Ingresses: in.Ingresses, Release: in.Release, Note: in.Note}
	if in.Patch == nil && !top.empty() {
		in.Patch = &top
	} else if in.Patch != nil && in.Patch.Note == nil && top.Note != nil {
		in.Patch.Note = top.Note
	}
	if err := requireApp(in.App); err != nil {
		return nil, err
	}
	if in.Patch == nil {
		return nil, domain.Invalid("patch is required", domain.FieldDetail("patch", "required", "say what changes: configuration, labels, ingresses, release or note"))
	}
	if m.d.Drafts == nil {
		return nil, unavailable("drafts")
	}
	ctx = as(ctx, call)
	draft, _, err := m.d.Drafts.Draft(ctx, in.App)
	if err != nil {
		return nil, err
	}
	next, err := in.Patch.Apply(draft)
	if err != nil {
		return nil, err
	}
	stored, err := m.d.Drafts.Stage(ctx, in.App, next)
	if err != nil {
		return nil, err
	}
	review, err := m.d.Drafts.Review(ctx, in.App)
	if err != nil {
		return nil, err
	}
	var r struct {
		Changes json.RawMessage `json:"changes"`
	}
	if err := json.Unmarshal(review, &r); err != nil {
		return nil, domain.Internal("decode the review", err)
	}
	if len(r.Changes) == 0 || string(r.Changes) == "null" {
		r.Changes = json.RawMessage(`[]`)
	}
	return result(map[string]json.RawMessage{"draft": stored, "changes": r.Changes})
}
