package console

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// The source tools (docs/2026-10-07-design-drafter.md §7.3): an app's code as an
// author writes it, for an agent on the module. Sources go to builds
// (write_sources is the editor's Save: a build, never a release); release
// tags the newest build as code only; nothing here publishes a revision.
const (
	ToolListApps     = "list_apps"
	ToolReadSources  = "read_sources"
	ToolWriteSources = "write_sources"
	ToolCheckBuild   = "check_build"
	ToolRelease      = "release"
	ToolReadExample  = "read_example"
	ToolReadGuide    = "read_guide"
)

// DefaultEntry is the entry file write_sources builds from when the call
// names none.
const DefaultEntry = "app.ts"

// diagnosticsText is how every build answer's diagnostics are told to a
// model.
const diagnosticsText = "diagnostics: [{file, line, col, code, message, severity, fix?}], where line and col are 1-based (0 when unknown), code is the lint rule (e.g. \"prompts/missing-file\"), tsc's \"TS<n>\" or the build stage, message says what to change, severity is error (blocks the build) or warning, and fix, when present, is the text to write at that position instead"

// sourceTools is the source tools, after the configuration's.
func (m *Module) sourceTools() []module.Tool {
	return []module.Tool{
		{Name: ToolListApps, Annotations: readOnly(),
			Description: "Lists every app on this node that has code: its name, its newest code release (0 when none), the revision the \"latest\" label names (0 when none), and saved_only when it has builds but no release yet. Use it to check a new app's name is free. Returns {apps: [{app, latest_release, latest_revision, saved_only}]}.",
			Parameters:  schema(map[string]any{}),
			Call:        m.listApps},
		{Name: ToolReadSources, Annotations: readOnly(),
			Description: "Reads an app's newest build's source files: what write_sources last built successfully, or what the operator last saved in the editor. Read it before you write, since the operator may have edited the code. A write that failed is not stored, so this answers the last one that built. Returns {entry, files: {path: text}, digest, created_at}; not_found.build when the app has no build yet.",
			Parameters:  schema(map[string]any{"app": appProp()}, "app"),
			Call:        m.readSources},
		{Name: ToolWriteSources, Annotations: domain.ToolAnnotations{Idempotent: true},
			Description: "Builds an app from source files, as the editor's Save does: a build, never a release, and nothing is published. files is the whole set (path → text: app.ts, prompts/<id>.md, README.md, docs/…), replacing what the app had, so send every file, changed or not; read_sources first. entry is the file the bundle starts from (default app.ts). A build that passes is stored as the app's newest build; one that fails is not stored, and its diagnostics say what to change: fix them and write again. Writing the same files again is the same build. Returns {digest, ok, " + diagnosticsText + "}.",
			Parameters: schema(map[string]any{
				"app":   appProp(),
				"files": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Every source file of the app: relative path → its full text."},
				"entry": map[string]any{"type": "string", "description": "The entry file among files (default app.ts)."},
			}, "app", "files"),
			Call: m.writeSources},
		{Name: ToolCheckBuild, Annotations: readOnly(),
			Description: "Builds an app's newest build again and reports what the build says of it now: the lint, the typecheck and the manifest. Use it to confirm a build is clean before release. Returns {digest, ok, " + diagnosticsText + "}; not_found.build when the app has no build yet.",
			Parameters:  schema(map[string]any{"app": appProp()}, "app"),
			Call:        m.checkBuild},
		{Name: ToolRelease, Annotations: domain.ToolAnnotations{Idempotent: true},
			Description: "Tags an app's newest build as a code release, for the build step only, and only when the operator says to. The release's version is the one given, else the sources' package.json version, else a dev build (0.1.0-dev.N). A release is code alone: nothing is published, and a person publishes a revision of it (the release with a configuration) from the review. Refused, with the diagnostics, when the newest build does not build clean; conflict.version_taken when the version is released with another build (bump it); conflict.contract_changed when the contract changed within the version's line (the details name the lowest version to use and what changed). Releasing a build under the version that already tags it answers that release. Returns {release, digest}.",
			Parameters: schema(map[string]any{
				"app":     appProp(),
				"version": map[string]any{"type": "string", "description": "The release's semver version (\"1.2.0\"); omit it for package.json's, else a dev build."},
				"note":    map[string]any{"type": "string", "description": "What this release changes, in a line."},
			}, "app"),
			Call: m.release},
		{Name: ToolReadExample, Annotations: readOnly(),
			Description: "Reads one of Arbor's example apps: its README (what it shows and how) and its source files. The examples are working apps, each showing a feature: read the one closest to what you are writing before you write it. Omit name to list them. Returns {name, readme, files: {path: text}}, or {examples: [{name, summary}]} without a name.",
			Parameters: schema(map[string]any{
				"name": map[string]any{"type": "string", "description": "The example's name, as the list gives it (e.g. \"10-prompts\", \"care-ts\"); omit it for the list."},
			}),
			Call: m.readExample},
		{Name: ToolReadGuide, Annotations: readOnly(),
			Description: "Reads the scripting guide, the reference for writing an app in TypeScript with @arbor/sdk (agents, actors, bundle, prompts, hooks, modules, tools, linting), one section at a time. Omit section to list the headings, then read the section you need; never guess an API. Returns {sections: [...]} without a section, else {section, markdown}.",
			Parameters: schema(map[string]any{
				"section": map[string]any{"type": "string", "description": "A heading as the list gives it (e.g. \"Prompts\", \"Bundle\"), or a loose name (\"participants\", \"model roles\"); omit it for the list."},
			}),
			Call: m.readGuide},
	}
}

func (m *Module) listApps(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	if err := decodeArgs(args, &struct{}{}); err != nil {
		return nil, err
	}
	if m.d.Sources == nil {
		return nil, unavailable("apps")
	}
	return m.d.Sources.Apps(as(ctx, call))
}

func (m *Module) readSources(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in appArgs
	if err := in.decode(args); err != nil {
		return nil, err
	}
	if m.d.Sources == nil {
		return nil, unavailable("sources")
	}
	return m.d.Sources.Read(as(ctx, call), in.App)
}

// sourceFiles is write_sources' files: an object of path → text, or the
// list of {path, text} (or content) a model writes as often.
type sourceFiles map[string]string

func (f *sourceFiles) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		var list []struct {
			Path    string  `json:"path"`
			Text    *string `json:"text"`
			Content *string `json:"content"`
		}
		if err := json.Unmarshal(b, &list); err != nil {
			return err
		}
		out := sourceFiles{}
		for _, e := range list {
			text := e.Text
			if text == nil {
				text = e.Content
			}
			if strings.TrimSpace(e.Path) == "" || text == nil {
				return domain.Invalid("a file is {path, text}")
			}
			out[e.Path] = *text
		}
		*f = out
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	*f = m
	return nil
}

func (m *Module) writeSources(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		App   string      `json:"app"`
		Files sourceFiles `json:"files"`
		Entry string      `json:"entry"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if err := requireApp(in.App); err != nil {
		return nil, err
	}
	if len(in.Files) == 0 {
		return nil, domain.Invalid("files is required: every source file of the app, path → text",
			domain.FieldDetail("files", "required", "send the whole set of files, e.g. {\"app.ts\": \"...\", \"prompts/front.md\": \"...\"}"))
	}
	if strings.TrimSpace(in.Entry) == "" {
		in.Entry = DefaultEntry
	}
	if m.d.Sources == nil {
		return nil, unavailable("builds")
	}
	return m.d.Sources.Write(as(ctx, call), in.App, in.Entry, in.Files)
}

func (m *Module) checkBuild(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in appArgs
	if err := in.decode(args); err != nil {
		return nil, err
	}
	if m.d.Sources == nil {
		return nil, unavailable("builds")
	}
	return m.d.Sources.Check(as(ctx, call), in.App)
}

func (m *Module) release(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		App     string  `json:"app"`
		Version version `json:"version"`
		Note    string  `json:"note"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if err := requireApp(in.App); err != nil {
		return nil, err
	}
	if m.d.Sources == nil {
		return nil, unavailable("releases")
	}
	return m.d.Sources.Release(as(ctx, call), in.App, string(in.Version), in.Note)
}

func (m *Module) readExample(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if m.d.Sources == nil {
		return nil, unavailable("the examples")
	}
	return m.d.Sources.Example(as(ctx, call), strings.TrimSpace(in.Name))
}

func (m *Module) readGuide(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Section string `json:"section"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if m.d.Sources == nil {
		return nil, unavailable("the scripting guide")
	}
	return m.d.Sources.Guide(as(ctx, call), strings.TrimSpace(in.Section))
}
