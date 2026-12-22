package usecase

import (
	"context"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// EraseParticipant erases what the secret plane holds for one person of
// an app (DELETE /v1/admin/apps/{app}/participants/{subject}/data): their
// scope's secrets (a connection's tokens among them) and their key, after
// which nothing sealed under it, in a backup or an archive, opens again
// (docs/configuration-model.md §7, erase is key destruction). Their
// sessions and the modules' notes about them are not this use case's
// (a session is purged by its rows; the memory module has no erase by
// person yet). An operator's action, refused to a token bound to a
// partition: a person is app-wide.
type EraseParticipant struct {
	Secrets ScopeEraser // nil: the node has no secret plane
	// Modules removes what the node's modules keep about the person across
	// sessions (the connections module's statuses), after the plane; nil:
	// none do.
	Modules ParticipantModules
}

// ParticipantModules is the node's modules as a participant's erase asks
// them (module.ParticipantDeleter, over the registry).
type ParticipantModules interface {
	DeleteParticipant(ctx context.Context, app, subject string) error
}

// EraseParticipantCmd names the person.
type EraseParticipantCmd struct {
	App, Subject string
}

// EraseParticipantResult is what the secret plane destroyed.
type EraseParticipantResult struct {
	App     string
	Subject string
	Secrets domain.ScopeErased
}

// Do runs the command as the identity in ctx.
func (u EraseParticipant) Do(ctx context.Context, cmd EraseParticipantCmd) (EraseParticipantResult, error) {
	app := strings.TrimSpace(cmd.App)
	var details []domain.Detail
	if app == "" {
		details = append(details, domain.FieldDetail("app", "required", "the app whose participant to erase"))
	}
	if cmd.Subject == "" {
		details = append(details, domain.FieldDetail("subject", "required", "the participant's subject"))
	}
	if len(details) > 0 {
		return EraseParticipantResult{}, domain.Invalid("invalid erase", details...)
	}
	scope := domain.ParticipantScope(app, cmd.Subject)
	if err := scope.Check("subject"); err != nil {
		return EraseParticipantResult{}, err
	}
	if err := domain.IdentityFrom(ctx).StandsIn(""); err != nil {
		return EraseParticipantResult{}, err
	}
	if u.Secrets == nil {
		return EraseParticipantResult{}, domain.Unavailable("this node has no secret plane", nil).WithRetryable(false)
	}
	out, err := u.Secrets.Erase(ctx, scope)
	if err != nil {
		return EraseParticipantResult{}, err
	}
	if u.Modules != nil {
		if err := u.Modules.DeleteParticipant(ctx, app, cmd.Subject); err != nil {
			return EraseParticipantResult{}, err
		}
	}
	return EraseParticipantResult{App: app, Subject: cmd.Subject, Secrets: out}, nil
}
