package console

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Tool names (docs/2026-10-07-design-drafter.md §4.1).
const (
	ToolReadSheet         = "read_sheet"
	ToolReadConfiguration = "read_configuration"
	ToolReadReference     = "read_reference"
	ToolListPrompts       = "list_prompts"
	ToolReadPrompt        = "read_prompt"
	ToolListRevisions     = "list_revisions"
	ToolReadRevision      = "read_revision"
	ToolReadStats         = "read_stats"
	ToolListProviders     = "list_providers"
	ToolListModels        = "list_models"
	ToolStage             = "stage"
	ToolReview            = "review"
	ToolDiscard           = "discard"
)

// CodeUnavailable answers a tool whose interface the node did not wire.
const CodeUnavailable = "unavailable.console"

// readOnly marks a read: a repeat changes nothing.
func readOnly() domain.ToolAnnotations {
	return domain.ToolAnnotations{ReadOnly: true, Idempotent: true}
}

// appProp is every tool's app argument.
func appProp() map[string]any {
	return map[string]any{"type": "string", "description": "The app's name, as in the console (e.g. \"storefront\")."}
}

func schema(props map[string]any, required ...string) json.RawMessage {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	raw, _ := json.Marshal(s)
	return raw
}

// Tools is every tool, the same for every actor: the configuration's, then
// the sources' (sources.go). None publishes.
func (k capability) Tools() []module.Tool {
	m := k.m
	return append([]module.Tool{
		{Name: ToolReadSheet, Annotations: readOnly(),
			Description: "Reads an app's capability sheet as Markdown: what the app is for (its README), its actors and what each does, who may use it, what a session takes, the prompts it reads, what it needs from the configuration (and whether each need is met), and the configuration that is set, in prose. Read it first when you are asked to change an app you have not looked at yet. Returns {markdown}.",
			Parameters: schema(map[string]any{
				"app":     appProp(),
				"release": map[string]any{"type": "string", "description": "A code release's version (\"1.2.0\"); omit it for the release the newest revision runs (an app with no release yet: its newest build, with the draft)."},
			}, "app"),
			Call: m.readSheet},
		{Name: ToolReadConfiguration, Annotations: readOnly(),
			Description: "Reads an app's configuration document as JSON: the draft's when a draft is staged, else the live one. Returns {configuration, draft, staged_paths}: draft says whether a draft is staged, staged_paths the configuration fields (flat keys like \"prompt.style\") the draft changes from the live configuration. Read it before you stage anything: stage patches this document. Credentials read as \"[redacted]\"; leave them as they are.",
			Parameters:  schema(map[string]any{"app": appProp()}, "app"),
			Call:        m.readConfiguration},
		{Name: ToolReadReference, Annotations: readOnly(),
			Description: "Reads the configuration reference as Markdown: every field the configuration document can set, with its type, description, example and default. Read the section you need before setting a field you are unsure of; never guess a field's name or shape. Returns {markdown}.",
			Parameters: schema(map[string]any{
				"section": map[string]any{"type": "string", "description": "A section's key (e.g. \"role\", \"app.budget\", \"model\"); omit it for the whole reference."},
			}),
			Call: m.readReference},
		{Name: ToolListPrompts, Annotations: readOnly(),
			Description: "Lists an app's store prompts: each id with its latest version, its tags (a tag such as \"stable\" names one version) and when it last changed. Returns {prompts: [{id, latest, tags, updated_at}]}. A configuration overrides a prompt the app reads with \"prompt\": {\"<id>\": \"store:<id>@<version or tag>\"}.",
			Parameters:  schema(map[string]any{"app": appProp()}, "app"),
			Call:        m.listPrompts},
		{Name: ToolReadPrompt, Annotations: readOnly(),
			Description: "Reads one store prompt's text at a version. Returns {id, version, text, tags}.",
			Parameters: schema(map[string]any{
				"app": appProp(),
				"id":  map[string]any{"type": "string", "description": "The prompt's id, from list_prompts."},
				"ref": map[string]any{"type": "string", "description": "\"v<N>\" for a version, a tag such as \"stable\", or omit it for the latest."},
			}, "app", "id"),
			Call: m.readPrompt},
		{Name: ToolListRevisions, Annotations: readOnly(),
			Description: "Lists an app's revisions, newest first: a revision is a code release published with a configuration. Each has its number, the code release it runs, the configuration version it snapshots, the labels on it (such as \"latest\" and \"stable\"), the publisher's note and when it was published. Returns {revisions: [{number, release, settings_version, labels, note, published_at}]}.",
			Parameters:  schema(map[string]any{"app": appProp()}, "app"),
			Call:        m.listRevisions},
		{Name: ToolReadRevision, Annotations: readOnly(),
			Description: "Reads one revision's view: its configuration snapshot, the code release it runs with a summary of what that release declares, the prompts as it pins them, its labels, how many sessions run it, and the revision before it. Returns the revision view as JSON.",
			Parameters: schema(map[string]any{
				"app": appProp(),
				"r":   map[string]any{"type": "integer", "minimum": 1, "description": "The revision's number (12 for r12)."},
			}, "app", "r"),
			Call: m.readRevision},
		{Name: ToolReadStats, Annotations: readOnly(),
			Description: "Reads an app's stats over a window, grouped by revision, by ingress, by actor (the definition's name) or by model (provider/model): sessions opened, running and ended (revision and ingress), turns, steps, errors (parks, crashes, model failures, guardrail denials), spend in micros of the currency unit (1,000,000 = 1 unit) with each row's share of the total, and for actor and model the calls and tokens (these two come from the nodes' metrics, a day at most: metric_window says which). Read it before you move traffic, a budget or a cap. Returns {window, by, source, rows: [...]}.",
			Parameters: schema(map[string]any{
				"app":    appProp(),
				"by":     map[string]any{"type": "string", "enum": []string{"revision", "ingress", "actor", "model"}, "description": "How the rows are grouped (default revision)."},
				"window": map[string]any{"type": "string", "enum": []string{"1h", "24h", "7d", "all"}, "description": "How far back (default 24h)."},
			}, "app"),
			Call: m.readStats},
		{Name: ToolListProviders, Annotations: readOnly(),
			Description: "Lists the fleet's model providers: the endpoints an app's model roles run on (a vendor's API, or an AI gateway in front of one), set up by an operator. Each has its name, the API it speaks, the operator's note, listing (\"unavailable\" when its endpoint cannot list its models) and how many models it offers and lists. An app names one in models.<role>.provider. Read it before you propose models; never ask the person for a model id. Returns {providers: [{name, api, note, listing, models_offered, models_listed}]}: an empty list when the node has none.",
			Parameters:  schema(map[string]any{}),
			Call:        m.listProviders},
		{Name: ToolListModels, Annotations: readOnly(),
			Description: "Lists a provider's models: the ones the operator offers to apps, or every listed one with all. Each has its id (what models.<role>.model takes, beside models.<role>.provider, the provider's name), whether it is offered, its price in dollars per million tokens ({input, output}; null when nothing prices it), the operator's note and its default reasoning level (\"\" for the provider's own). Propose from the offered models; never ask the person for a model id. Returns {models: [{id, offered, price, note, reasoning}]}.",
			Parameters: schema(map[string]any{
				"provider": map[string]any{"type": "string", "description": "The provider's name, from list_providers (e.g. \"cf\")."},
				"all":      map[string]any{"type": "boolean", "description": "Every model the provider lists, offered or not (default: the offered ones only)."},
			}, "provider"),
			Call: m.listModels},
		{Name: ToolStage, Annotations: domain.ToolAnnotations{Idempotent: true},
			Description: "Stages a change to an app in its draft. Nothing is published: a person reviews the draft and publishes it. patch.configuration is a JSON merge patch (RFC 7386) over the draft's configuration document as read_configuration shows it: an object merges key by key, null deletes a key, anything else (a list included) replaces; send only what changes, never the whole document. patch.labels moves labels when the draft is published ({\"stable\": 4} puts stable on r4, -1 removes the label, null drops a staged move); patch.ingresses sets an ingress whole by its name, the address new sessions are opened through: its target (a label, a revision, or a split of weights summing to 100), its kind (http), the outbound target it pushes to and whether it is public (null drops a staged change; latest always follows the label latest); patch.release chooses the code release to publish; patch.note is the note the revision records. Starts a draft on the live configuration when none is staged. Returns {draft, changes}: the draft as stored and the review's changes. Then call review to see what blocks the publish, and tell the person what you staged.",
			Parameters: schema(map[string]any{
				"app": appProp(),
				"patch": map[string]any{"type": "object", "additionalProperties": false, "description": "What to change; every part is optional.",
					"properties": map[string]any{
						"configuration": map[string]any{"type": "object", "description": "A JSON merge patch over the configuration document."},
						"labels":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": []string{"integer", "null"}}, "description": "Label → revision number to put it on at publish (-1 removes it; null drops a staged move)."},
						"ingresses":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": []string{"object", "null"}}, "description": "Ingress name → the ingress whole ({target: {kind: \"label\", label} | {kind: \"revision\", revision} | {kind: \"split\", split: [{revision | label, weight}]}, kind: \"http\", outbound?: {kind: \"webhook\", url, credential: \"secret:<ref>\"}, public, note}); null drops a staged change."},
						"release":       map[string]any{"type": "string", "description": "The code release to publish, by its version (\"1.2.0\"; \"\": the release the newest revision runs)."},
						"note":          map[string]any{"type": "string", "description": "The note the published revision records: what changed and why, in a line."},
					}},
			}, "app", "patch"),
			Call: m.stage},
		{Name: ToolReview, Annotations: readOnly(),
			Description: "Reviews an app's draft: the changes by kind (configuration fields by JSON path, the code release, labels, ingresses), what blocks the publish (each with the field it names and why), and the warnings the revision would record. Returns {app, changes, blocks, warnings, release}. Call it after you stage; a block is yours to fix or to explain.",
			Parameters:  schema(map[string]any{"app": appProp()}, "app"),
			Call:        m.review},
		{Name: ToolDiscard, Annotations: domain.ToolAnnotations{Idempotent: true},
			Description: "Discards an app's draft: everything staged in it is thrown away, by you or by anyone else. Only when the person asks for it. Returns {}.",
			Parameters:  schema(map[string]any{"app": appProp()}, "app"),
			Call:        m.discard},
	}, m.sourceTools()...)
}

// ---- the calls ----------------------------------------------------------------------

// as is ctx carrying the call's identity: what the interfaces decide by.
func as(ctx context.Context, call module.CallInfo) context.Context {
	return domain.WithIdentity(ctx, call.Identity)
}

func unavailable(what string) error {
	return domain.New(CodeUnavailable, "this node does not serve "+what+" to the console module")
}

func result(v any) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, domain.Internal("encode the result", err)
	}
	return raw, nil
}

// decodeArgs decodes args into v (an object; unknown fields refused).
func decodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		// The reason carries the decoder's words: a model reads the reason, not
		// the details, and "unknown field" is what it needs to fix the call.
		return domain.Invalid("malformed arguments: "+err.Error(), domain.FieldDetail("args", "format", err.Error()))
	}
	return nil
}

func requireApp(app string) error {
	if strings.TrimSpace(app) == "" {
		return domain.Invalid("app is required", domain.FieldDetail("app", "required", "name the app"))
	}
	return nil
}

type appArgs struct {
	App string `json:"app"`
}

func (a *appArgs) decode(args json.RawMessage) error {
	if err := decodeArgs(args, a); err != nil {
		return err
	}
	return requireApp(a.App)
}

// version is a release's semver version ("1.2.0"); a model may also write
// it with a leading "v". "" is none.
type version string

func (v *version) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a release is a version string such as \"1.2.0\", not %s", b)
	}
	s = strings.TrimSpace(s)
	if t := strings.TrimPrefix(s, "v"); t != s && domain.IsValidVersion(t) {
		s = t
	}
	if s != "" && !domain.IsValidVersion(s) {
		return fmt.Errorf("a release is a semver version such as \"1.2.0\", not %q", s)
	}
	*v = version(s)
	return nil
}

// number is an integer a model may also write as "12", "r12" or "v3".
type number int

func (n *number) UnmarshalJSON(b []byte) error {
	var i int
	if err := json.Unmarshal(b, &i); err == nil {
		*n = number(i)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a number is expected, not %s", b)
	}
	s = strings.TrimLeft(strings.TrimSpace(s), "rv")
	i, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("a number is expected, not %q", s)
	}
	*n = number(i)
	return nil
}

func (m *Module) readSheet(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		App     string  `json:"app"`
		Release version `json:"release"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if err := requireApp(in.App); err != nil {
		return nil, err
	}
	if m.d.Sheets == nil {
		return nil, unavailable("the capability sheet")
	}
	md, err := m.d.Sheets.Sheet(as(ctx, call), in.App, string(in.Release))
	if err != nil {
		return nil, err
	}
	return result(map[string]string{"markdown": md})
}

func (m *Module) readReference(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Section string `json:"section"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if m.d.Sheets == nil {
		return nil, unavailable("the configuration reference")
	}
	md, err := m.d.Sheets.Reference(as(ctx, call), in.Section)
	if err != nil {
		return nil, err
	}
	return result(map[string]string{"markdown": md})
}

func (m *Module) readConfiguration(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in appArgs
	if err := in.decode(args); err != nil {
		return nil, err
	}
	if m.d.Drafts == nil {
		return nil, unavailable("drafts")
	}
	ctx = as(ctx, call)
	doc, staged, err := m.configuration(ctx, in.App)
	if err != nil {
		return nil, err
	}
	paths := []string{}
	if staged {
		review, err := m.d.Drafts.Review(ctx, in.App)
		if err != nil {
			return nil, err
		}
		if paths, err = configurationPaths(review); err != nil {
			return nil, err
		}
	}
	return result(map[string]any{"configuration": doc, "draft": staged, "staged_paths": paths})
}

func (m *Module) listPrompts(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in appArgs
	if err := in.decode(args); err != nil {
		return nil, err
	}
	if m.d.Prompts == nil {
		return nil, unavailable("prompts")
	}
	return m.d.Prompts.List(as(ctx, call), in.App)
}

func (m *Module) readPrompt(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		App string `json:"app"`
		ID  string `json:"id"`
		Ref string `json:"ref"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if err := requireApp(in.App); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.ID) == "" {
		return nil, domain.Invalid("id is required", domain.FieldDetail("id", "required", "name the prompt (list_prompts lists them)"))
	}
	if m.d.Prompts == nil {
		return nil, unavailable("prompts")
	}
	return m.d.Prompts.Read(as(ctx, call), in.App, in.ID, in.Ref)
}

func (m *Module) listRevisions(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in appArgs
	if err := in.decode(args); err != nil {
		return nil, err
	}
	if m.d.Revisions == nil {
		return nil, unavailable("revisions")
	}
	return m.d.Revisions.List(as(ctx, call), in.App)
}

func (m *Module) readRevision(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		App string `json:"app"`
		R   number `json:"r"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if err := requireApp(in.App); err != nil {
		return nil, err
	}
	if in.R <= 0 {
		return nil, domain.Invalid("r is a revision number", domain.FieldDetail("r", "required", "name the revision (12 for r12)"))
	}
	if m.d.Revisions == nil {
		return nil, unavailable("revisions")
	}
	return m.d.Revisions.Read(as(ctx, call), in.App, int(in.R))
}

func (m *Module) readStats(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		App    string `json:"app"`
		By     string `json:"by"`
		Window string `json:"window"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if err := requireApp(in.App); err != nil {
		return nil, err
	}
	if in.By == "" {
		in.By = "revision"
	}
	if in.By != "revision" && in.By != "ingress" {
		return nil, domain.Invalid("by is revision or ingress", domain.FieldDetail("by", "enum", in.By))
	}
	if m.d.Stats == nil {
		return nil, unavailable("stats")
	}
	return m.d.Stats.Stats(as(ctx, call), in.App, in.By, in.Window)
}

func (m *Module) listProviders(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct{}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if m.d.Providers == nil {
		return nil, unavailable("model providers")
	}
	return m.d.Providers.Providers(as(ctx, call))
}

func (m *Module) listModels(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Provider string `json:"provider"`
		All      bool   `json:"all"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Provider) == "" {
		return nil, domain.Invalid("provider is required", domain.FieldDetail("provider", "required", "name the provider (list_providers lists them)"))
	}
	if m.d.Providers == nil {
		return nil, unavailable("model providers")
	}
	return m.d.Providers.Models(as(ctx, call), strings.TrimSpace(in.Provider), in.All)
}

func (m *Module) review(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in appArgs
	if err := in.decode(args); err != nil {
		return nil, err
	}
	if m.d.Drafts == nil {
		return nil, unavailable("drafts")
	}
	return m.d.Drafts.Review(as(ctx, call), in.App)
}

func (m *Module) discard(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in appArgs
	if err := in.decode(args); err != nil {
		return nil, err
	}
	if m.d.Drafts == nil {
		return nil, unavailable("drafts")
	}
	if err := m.d.Drafts.Discard(as(ctx, call), in.App); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}

// configurationPaths is the configuration fields a review's changes name.
func configurationPaths(review json.RawMessage) ([]string, error) {
	var r struct {
		Changes []struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(review, &r); err != nil {
		return nil, domain.Internal("decode the review", err)
	}
	paths := []string{}
	for _, c := range r.Changes {
		if c.Kind == "configuration" {
			paths = append(paths, c.Path)
		}
	}
	return paths, nil
}

// document is a configuration record as the document an agent reads and
// patches: the record's bookkeeping (version, updated_at) left out, and no
// null field (an absent list is omitted).
func document(config json.RawMessage) (map[string]json.RawMessage, error) {
	doc := map[string]json.RawMessage{}
	if len(config) > 0 && string(config) != "null" {
		if err := json.Unmarshal(withoutNulls(config), &doc); err != nil {
			return nil, domain.Internal("decode the configuration", err)
		}
	}
	delete(doc, "version")
	delete(doc, "updated_at")
	return doc, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
