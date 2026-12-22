package usecase

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Prompts as an operator sees them (model.md §6 "Prompts"): the store
// source's versions and tags per app, edited in the UI like settings.
// Sessions pin a prompt at creation (CreateSession), so an edit reaches new
// sessions only; PromptUsage says how many running sessions pinned each
// version. Coarse scopes (admin:read, settings:write) are the edge's.

func requireApp(app string) error {
	if strings.TrimSpace(app) == "" {
		return domain.Invalid("app is required", domain.FieldDetail("app", "required", "app is required"))
	}
	return nil
}

// ListPrompts lists an app's prompts, ordered by id.
type ListPrompts struct {
	Prompts catalog.Prompts
}

// Do runs the query.
func (u ListPrompts) Do(ctx context.Context, app string) ([]catalog.PromptSummary, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	return u.Prompts.ListPrompts(ctx, app)
}

// PromptDetail is one prompt: its summary and every version, newest first.
type PromptDetail struct {
	catalog.PromptSummary
	Versions []catalog.Prompt
}

// GetPrompt reads one prompt's history (not_found.prompt when it has none).
type GetPrompt struct {
	Prompts catalog.Prompts
}

// Do runs the query.
func (u GetPrompt) Do(ctx context.Context, app, id string) (PromptDetail, error) {
	if err := requireApp(app); err != nil {
		return PromptDetail{}, err
	}
	versions, err := u.Prompts.ListPromptVersions(ctx, app, id)
	if err != nil {
		return PromptDetail{}, err
	}
	sum, err := promptSummary(ctx, u.Prompts, app, id)
	if err != nil {
		return PromptDetail{}, err
	}
	return PromptDetail{PromptSummary: sum, Versions: versions}, nil
}

// promptSummary is one prompt's row of the app's listing.
func promptSummary(ctx context.Context, prompts catalog.Prompts, app, id string) (catalog.PromptSummary, error) {
	all, err := prompts.ListPrompts(ctx, app)
	if err != nil {
		return catalog.PromptSummary{}, err
	}
	for _, s := range all {
		if s.ID == id {
			return s, nil
		}
	}
	return catalog.PromptSummary{}, catalog.PromptNotFound(app, id, "")
}

// PutPrompt writes a new version of a prompt as "operator:<subject>", or
// reuses the latest when the text is identical.
type PutPrompt struct {
	Prompts catalog.Prompts
	Clock   domain.Clock
}

// PutPromptCmd is one write.
type PutPromptCmd struct {
	App, ID, Text string
}

// PutPromptResult is the version written, or the latest one reused.
type PutPromptResult struct {
	Prompt catalog.Prompt
	Reused bool
}

// Do runs the command.
func (u PutPrompt) Do(ctx context.Context, cmd PutPromptCmd) (PutPromptResult, error) {
	// a prompt may be written before the app's first release: it names the app
	if err := domain.CheckAppName(cmd.App); err != nil {
		return PutPromptResult{}, err
	}
	id := domain.IdentityFrom(ctx)
	p := catalog.Prompt{App: cmd.App, ID: cmd.ID, Text: cmd.Text, By: "operator:" + id.Subject, CreatedAt: u.Clock.Now()}
	if err := catalog.ValidatePrompt(p); err != nil {
		return PutPromptResult{}, err
	}
	stored, reused, err := u.Prompts.PutPrompt(ctx, p)
	if err != nil {
		return PutPromptResult{}, err
	}
	return PutPromptResult{Prompt: stored, Reused: reused}, nil
}

// TagPrompt points a tag at a version (moving it when set) or removes it,
// and answers the prompt's summary as it now stands. Removing a tag that is
// not set is not an error; latest is the store's (conflict.duplicate).
type TagPrompt struct {
	Prompts catalog.Prompts
}

// TagPromptCmd is one tag edit; Version is ignored on Delete.
type TagPromptCmd struct {
	App, ID, Tag string
	Version      int
	Delete       bool
}

// Do runs the command.
func (u TagPrompt) Do(ctx context.Context, cmd TagPromptCmd) (catalog.PromptSummary, error) {
	t := catalog.PromptTag{App: cmd.App, ID: cmd.ID, Tag: cmd.Tag, Version: cmd.Version}
	if cmd.Delete {
		t.Version = 1 // the shape check wants one; a removal names none
	}
	if err := catalog.ValidatePromptTag(t); err != nil {
		return catalog.PromptSummary{}, err
	}
	if cmd.Delete {
		if _, err := u.Prompts.UntagPrompt(ctx, cmd.App, cmd.ID, cmd.Tag); err != nil {
			return catalog.PromptSummary{}, err
		}
	} else if err := u.Prompts.TagPrompt(ctx, t); err != nil {
		return catalog.PromptSummary{}, err
	}
	return promptSummary(ctx, u.Prompts, cmd.App, cmd.ID)
}

// SessionFinder is what PromptUsage reads (domain.Sessions is one).
type SessionFinder interface {
	FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error)
}

// promptUsageScan bounds the one pass over an app's running sessions.
const promptUsageScan = 10000

// PromptUsage counts an app's running sessions by the store version of one
// prompt they pinned: a pin whose pointer (PinnedPrompt.From) names the
// store's id, under any declaration's key, a session once per version; one
// pass over FindSessions, fine at prototype scale. File and inline pins are
// not the store's versions and are not counted.
type PromptUsage struct {
	Sessions SessionFinder
}

// Do runs the query: version → running sessions pinned to it.
func (u PromptUsage) Do(ctx context.Context, app, id string) (map[int]int, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	sessions, err := u.Sessions.FindSessions(ctx, domain.SessionFilter{App: app, Status: domain.SessionRunning, Limit: promptUsageScan})
	if err != nil {
		return nil, err
	}
	out := map[int]int{}
	for _, s := range sessions {
		var p struct {
			Prompts map[string]domain.PinnedPrompt `json:"prompts"`
		}
		if len(s.Params) == 0 || json.Unmarshal(s.Params, &p) != nil {
			continue
		}
		seen := map[int]bool{}
		for _, pin := range p.Prompts {
			if d, ok := domain.ParsePromptPointer(pin.From); ok && d.Source == domain.PromptFromStore && d.ID == id && !seen[pin.Version] {
				seen[pin.Version] = true
				out[pin.Version]++
			}
		}
	}
	return out, nil
}
