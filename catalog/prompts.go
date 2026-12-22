package catalog

// The prompt store's records (model.md §6 "Prompts"): the versions, tags
// and listings the catalog keeps. They moved here from domain (docs/2026-10-04-design-catalog.md 5d):
// the pinned definition carries the resolved text (domain.PinnedPrompt),
// and nothing of the kernel reads a prompt record.

import (
	"github.com/loaapp/arbor/domain"

	"fmt"
	"strings"
	"time"
)

// Prompt is one version of a prompt in the store.
type Prompt struct {
	App       string
	ID        string
	Version   int
	Text      string
	By        string // "operator:<subject>", or what a source says
	CreatedAt time.Time
}

// PromptTag names one version of a prompt: a movable label ("stable",
// "canary"). Latest is the store's own, never set by hand.
type PromptTag struct {
	App     string
	ID      string
	Tag     string
	Version int
}

// PromptSummary is one prompt of an app's listing: its latest version, its
// tags (latest among them), and when its latest version was written.
type PromptSummary struct {
	ID        string
	Latest    int
	Tags      map[string]int
	UpdatedAt time.Time
}

// CodePromptTagNotFound is not_found.prompt_tag.
const CodePromptTagNotFound = "not_found.prompt_tag"

// ValidatePrompt checks a prompt about to be stored: app, a valid id, text
// that is not blank and at most MaxPromptBytes.
func ValidatePrompt(p Prompt) error {
	var details []domain.Detail
	if strings.TrimSpace(p.App) == "" {
		details = append(details, domain.FieldDetail("app", "required", "app is required"))
	}
	if !domain.ValidPromptID(p.ID) {
		details = append(details, domain.FieldDetail("id", "format", "a prompt id is a lower-case letter then up to 63 of a-z, 0-9, '_' or '-'"))
	}
	if strings.TrimSpace(p.Text) == "" {
		details = append(details, domain.FieldDetail("text", "required", "a prompt needs its text"))
	}
	if len(p.Text) > domain.MaxPromptBytes {
		details = append(details, domain.FieldDetail("text", "range.size", fmt.Sprintf("at most %d bytes; got %d", domain.MaxPromptBytes, len(p.Text))))
	}
	if len(details) > 0 {
		return domain.Invalid("invalid prompt", details...)
	}
	return nil
}

// ValidatePromptTag checks a tag write's shape: app, a valid id and tag, a
// positive version. Whether the tag is reserved or the version exists is the
// store's.
func ValidatePromptTag(t PromptTag) error {
	var details []domain.Detail
	if strings.TrimSpace(t.App) == "" {
		details = append(details, domain.FieldDetail("app", "required", "app is required"))
	}
	if !domain.ValidPromptID(t.ID) {
		details = append(details, domain.FieldDetail("id", "format", "a prompt id is a lower-case letter then up to 63 of a-z, 0-9, '_' or '-'"))
	}
	if !domain.ValidPromptTag(t.Tag) {
		details = append(details, domain.FieldDetail("tag", "format", "a tag is a lower-case letter then up to 31 of a-z, 0-9, '_' or '-', and not v<N>"))
	}
	if t.Version < 1 {
		details = append(details, domain.FieldDetail("version", "range", "a version is 1 or more"))
	}
	if len(details) > 0 {
		return domain.Invalid("invalid prompt tag", details...)
	}
	return nil
}

// ErrPromptTagReserved is the store's answer to a hand-written latest.
func ErrPromptTagReserved(tag string) error {
	return domain.New(domain.CodeDuplicate, fmt.Sprintf("tag %q is maintained by the store and cannot be set by hand", tag))
}

// PromptNotFound is not_found.prompt for an id (and the version or ref
// asked for, when there is one).
func PromptNotFound(app, id, ref string) error {
	what := app + "/" + id
	if ref != "" {
		what += "@" + ref
	}
	return domain.New(domain.CodePromptNotFound, fmt.Sprintf("prompt %s not found", what))
}

// PromptTagNotFound is not_found.prompt_tag.
func PromptTagNotFound(app, id, tag string) error {
	return domain.New(CodePromptTagNotFound, fmt.Sprintf("prompt %s/%s has no tag %q", app, id, tag))
}
