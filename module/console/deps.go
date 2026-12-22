package console

import (
	"context"
	"encoding/json"
)

// What the module reaches. Each is a few methods over JSON in the edge's
// wire shapes (snake_case), called with a context carrying the call's
// identity (domain.WithIdentity): the implementation decides access from it
// as the HTTP edge does, and refuses with domain.Identity.Refusal. None of
// them publishes: a draft is published by a person, from the review.

// Sheets reads the generated pages of docs/2026-10-07-design-drafter.md §2.
type Sheets interface {
	// Sheet is an app's capability sheet as Markdown for a code release
	// ("": the release the newest revision runs).
	Sheet(ctx context.Context, app string, release string) (string, error)
	// Reference is the configuration reference as Markdown: one section by
	// its key, or every section ("").
	Reference(ctx context.Context, section string) (string, error)
}

// Drafts reads an app's configuration and its draft, and stages, reviews
// and discards the draft.
type Drafts interface {
	// Live is the app's live configuration (the settings record,
	// redacted); an app with none answers {"app": app}.
	Live(ctx context.Context, app string) (json.RawMessage, error)
	// Draft is the app's draft as the draft wire ({app, base_settings,
	// base_revision, settings, release, labels, ingresses, note, updated_by,
	// updated_at}, settings redacted) and whether one is stored. When none
	// is, it is the draft a stage would start: on the live configuration
	// and the newest revision, with nothing changed.
	Draft(ctx context.Context, app string) (json.RawMessage, bool, error)
	// Stage stores the draft whole (the draft wire's base_settings,
	// base_revision, settings, release, labels, ingresses and note; a
	// credential sent back as "[redacted]" keeps its value) and returns it
	// as stored.
	Stage(ctx context.Context, app string, draft json.RawMessage) (json.RawMessage, error)
	// Review is the draft's review ({app, changes, blocks, warnings,
	// release}).
	Review(ctx context.Context, app string) (json.RawMessage, error)
	// Discard deletes the draft; discarding none is no error.
	Discard(ctx context.Context, app string) error
}

// Prompts reads an app's store prompts.
type Prompts interface {
	// List is {prompts: [{id, latest, tags, updated_at}]}.
	List(ctx context.Context, app string) (json.RawMessage, error)
	// Read is one version of a prompt, {id, version, text, tags}: ref is
	// "" or "latest" (the newest), "v<N>", or a tag.
	Read(ctx context.Context, app, id, ref string) (json.RawMessage, error)
}

// Revisions reads an app's revisions.
type Revisions interface {
	// List is {revisions: [{number, release, settings_version, labels,
	// note, published_at}]}, newest first.
	List(ctx context.Context, app string) (json.RawMessage, error)
	// Read is one revision's view (GET …/revisions/{r}'s shape).
	Read(ctx context.Context, app string, number int) (json.RawMessage, error)
}

// Sources reads and writes an app's code (docs/2026-10-07-design-drafter.md §7.3): its
// sources as builds, the newest build's check, a release of it, and what an
// author reads to write one (the examples, the scripting guide). A write is
// a build, the editor's Save: it never releases, and nothing here
// publishes. A diagnostic is {file, line, col, code, message, severity,
// fix?} (line and col 1-based, 0 when unknown; code the lint rule, tsc's
// "TS<n>" or the stage; message what to change; fix the text to write at
// the position instead, when known).
type Sources interface {
	// Apps is {apps: [{app, latest_release, latest_revision, saved_only}]}:
	// every app with a build, saved_only when it has no release yet.
	Apps(ctx context.Context) (json.RawMessage, error)
	// Read is the newest build's sources, {entry, files: {path: text},
	// digest, created_at}; not_found.build when the app has none.
	Read(ctx context.Context, app string) (json.RawMessage, error)
	// Write builds files (the whole set; entry among them) as the app's
	// newest build and answers {digest, ok, diagnostics}: a build that
	// fails is ok false with its diagnostics, and is not stored.
	Write(ctx context.Context, app, entry string, files map[string]string) (json.RawMessage, error)
	// Check builds the newest build's sources again and answers {digest,
	// ok, diagnostics}; not_found.build when the app has none.
	Check(ctx context.Context, app string) (json.RawMessage, error)
	// Release tags the newest build as a release, {release, digest}: under
	// version, else the sources' package.json version, else as a dev build
	// (usecase.BuildCmd). It refuses (req.invalid, the diagnostics in the
	// reason) when the build is not clean, and passes the version rules'
	// refusals on. A release is code only: a person publishes a revision of
	// it from the review.
	Release(ctx context.Context, app, version, note string) (json.RawMessage, error)
	// Example is one example app, {name, readme, files: {path: text}}, by
	// its directory's name; "" lists them, {examples: [{name, summary}]}.
	Example(ctx context.Context, name string) (json.RawMessage, error)
	// Guide is the scripting guide: one section, {section, markdown}, by
	// its heading; "" lists the headings, {sections: [...]}.
	Guide(ctx context.Context, section string) (json.RawMessage, error)
}

// Stats reads an app's stats.
type Stats interface {
	// Stats is GET …/stats's shape: by "revision" or "ingress", over a
	// window ("1h", "24h", "7d", "all"; "" is 24h).
	Stats(ctx context.Context, app, by, window string) (json.RawMessage, error)
}

// Providers reads the fleet's model providers (docs/2026-10-08-design-providers.md
// §4), so an agent proposes a provider and a model it serves, with its
// price, instead of asking a person for a model id.
type Providers interface {
	// Providers is {providers: [{name, api, note, listing, models_offered,
	// models_listed}]}, by name: listing is "" or "unavailable" (the
	// endpoint cannot list its models), the counts the provider's offered
	// and listed models.
	Providers(ctx context.Context) (json.RawMessage, error)
	// Models is a provider's models, {models: [{id, offered, price, note,
	// reasoning}]}: the offered ones only unless all. price is {input,
	// output} in dollars per million tokens (the price sheet's when it
	// names the id, else the one typed on the provider), null when neither
	// prices it. not_found.provider when there is none.
	Models(ctx context.Context, provider string, all bool) (json.RawMessage, error)
}
