package usecase

import (
	"context"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The secret plane's records (docs/configuration-model.md §7): the admin's
// put, rotation, read, listing and delete of a secret at a scope
// (PUT|GET|DELETE /v1/admin/secrets/{scope}/{name}, POST …/rotate,
// GET /v1/admin/secrets?scope=; `arbor admin secret`). A read answers the
// record without its value, always: only the node's resolver opens one.

// SecretRecords is the plane as the use cases reach it (the root adapts
// secrets.Plane): the records by scope and name, written by a subject.
type SecretRecords interface {
	Put(ctx context.Context, scope domain.ScopeKey, name, value, by string) (domain.SecretRecord, error)
	Rotate(ctx context.Context, scope domain.ScopeKey, name, value, by string) (domain.SecretRecord, error)
	Get(ctx context.Context, scope domain.ScopeKey, name string) (domain.SecretRecord, error)
	List(ctx context.Context, scope domain.ScopeKey, under bool) ([]domain.SecretRecord, error)
	Delete(ctx context.Context, scope domain.ScopeKey, name string) (bool, error)
}

// SecretCmd names a secret and, for a write, its value.
type SecretCmd struct {
	Scope, Name string
	Value       string
}

func (c SecretCmd) scope() (domain.ScopeKey, error) {
	return domain.ParseScopeKey(strings.TrimSpace(c.Scope))
}

// PutSecret creates a secret or replaces its value with the next version.
type PutSecret struct{ Records SecretRecords }

// Do runs the command as the identity in ctx.
func (u PutSecret) Do(ctx context.Context, cmd SecretCmd) (domain.SecretRecord, error) {
	scope, err := cmd.scope()
	if err != nil {
		return domain.SecretRecord{}, err
	}
	return u.Records.Put(ctx, scope, cmd.Name, cmd.Value, domain.IdentityFrom(ctx).Subject)
}

// RotateSecret writes a secret's next version and keeps the one it
// replaces readable for the node's grace window.
type RotateSecret struct{ Records SecretRecords }

// Do runs the command as the identity in ctx.
func (u RotateSecret) Do(ctx context.Context, cmd SecretCmd) (domain.SecretRecord, error) {
	scope, err := cmd.scope()
	if err != nil {
		return domain.SecretRecord{}, err
	}
	return u.Records.Rotate(ctx, scope, cmd.Name, cmd.Value, domain.IdentityFrom(ctx).Subject)
}

// GetSecret is one secret's record, without its value.
type GetSecret struct{ Records SecretRecords }

// Do runs the query.
func (u GetSecret) Do(ctx context.Context, cmd SecretCmd) (domain.SecretRecord, error) {
	scope, err := cmd.scope()
	if err != nil {
		return domain.SecretRecord{}, err
	}
	return u.Records.Get(ctx, scope, cmd.Name)
}

// ListSecrets is the secrets at a scope ("" every one), and with under
// every scope's below it, without values.
type ListSecrets struct{ Records SecretRecords }

// Do runs the query.
func (u ListSecrets) Do(ctx context.Context, scope string, under bool) ([]domain.SecretRecord, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return u.Records.List(ctx, domain.EnvScope(), true)
	}
	k, err := domain.ParseScopeKey(scope)
	if err != nil {
		return nil, err
	}
	return u.Records.List(ctx, k, under)
}

// DeleteSecret removes a secret; not_found.secret when there is none.
type DeleteSecret struct{ Records SecretRecords }

// Do runs the command.
func (u DeleteSecret) Do(ctx context.Context, cmd SecretCmd) error {
	scope, err := cmd.scope()
	if err != nil {
		return err
	}
	ok, err := u.Records.Delete(ctx, scope, cmd.Name)
	if err != nil {
		return err
	}
	if !ok {
		return &domain.Error{Code: domain.CodeSecretNotFound, Reason: "secret " + cmd.Name + " not found at " + string(scope)}
	}
	return nil
}
