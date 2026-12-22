package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/domain"
)

// The lifecycle calls owed to the resource modules (domain.LifecycleCall):
// written by the procedures of the changes that owe them (_owe_lifecycle),
// listed and acknowledged here.

// OwedLifecycleCalls implements domain.Sessions through owed_lifecycle_calls.
func (s *CoordinationStore) OwedLifecycleCalls(ctx context.Context, sessionID string, limit int) ([]domain.LifecycleCall, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, session_id, app, partition, revision, module_name, call_name, from_session, at_pos, actors, as_of, successor, export::text, attempted_at
		FROM owed_lifecycle_calls($1, $2)`, sessionID, limit)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.LifecycleCall, error) {
		var c domain.LifecycleCall
		var actors, successor []byte
		var export *string
		var asOf, attempted *time.Time
		if err := r.Scan(&c.ID, &c.Session, &c.App, &c.Partition, &c.Revision, &c.Module, &c.Call, &c.From, &c.At, &actors, &asOf, &successor, &export, &attempted); err != nil {
			return c, err
		}
		if attempted != nil {
			at := attempted.UTC()
			c.AttemptedAt = &at
		}
		if export != nil && *export != "" {
			c.Export = json.RawMessage(*export)
		}
		if len(successor) > 0 {
			c.Successor = json.RawMessage(successor)
		}
		if asOf != nil {
			c.AsOf = asOf.UTC()
		}
		if actors != nil {
			if err := json.Unmarshal(actors, &c.Actors); err != nil {
				return c, err
			}
			c.Actors = domain.CloneActorMap(c.Actors)
		}
		return c, nil
	})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	if out == nil {
		out = []domain.LifecycleCall{}
	}
	return out, nil
}

// DeferLifecycleCall implements domain.Sessions through defer_lifecycle_call.
func (s *CoordinationStore) DeferLifecycleCall(ctx context.Context, sessionID string, id int64, at time.Time) error {
	return s.retry(ctx, "defer lifecycle call", func() error {
		_, err := s.pool.Exec(ctx, `SELECT defer_lifecycle_call($1, $2, $3)`, sessionID, id, at.UTC())
		return mapErr(ctx, err)
	})
}

// AckLifecycleCall implements domain.Sessions through ack_lifecycle_call.
func (s *CoordinationStore) AckLifecycleCall(ctx context.Context, sessionID string, id int64) error {
	return s.retry(ctx, "ack lifecycle call", func() error {
		_, err := s.pool.Exec(ctx, `SELECT ack_lifecycle_call($1, $2)`, sessionID, id)
		return mapErr(ctx, err)
	})
}
