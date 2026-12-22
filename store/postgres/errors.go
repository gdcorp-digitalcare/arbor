package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

// CodeStore is the code for Postgres failures the caller cannot fix.
const CodeStore = "internal.store"

// mapErr turns a pgx error from a call made under ctx into a
// domain.Error, by the class storeerr's classifier gives it
// (pgerr.Classify): a store that cannot be reached or a call that could
// not be carried (a closed pool, a refused or dropped connection, a done
// context, class 08, 57P01, 57P02, 57P03, 53300) is unavailable and
// retryable; the server's own answer is mapped by its SQLSTATE: stored
// procedures raise P0001 with a message of the form "<domain code>:
// <reason>" and the code prefix becomes the domain code, constraint
// violations map to the codes the in-memory store uses for the same
// situation, a deadlock or serialization failure is the store's retry
// (retry), any other code is internal.store; anything else (a Scan, a
// wrong number of arguments or destinations, an encode failure) is a bug,
// internal and never retried. A domain error and pgx.ErrNoRows pass
// through, so the caller can name the entity.
func mapErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if domain.As(err) != nil {
		return err
	}
	class, pgErr := pgerr.Classify(ctx, err)
	switch class {
	case storeerr.Unavailable:
		return domain.Unavailable("postgres unavailable", err)
	case storeerr.Internal:
		return domain.Internal("postgres", err)
	}
	switch pgErr.Code {
	case "P0001": // raise_exception
		if code, reason, ok := splitDomainCode(pgErr.Message); ok {
			return &domain.Error{Code: code, Reason: reason, Retryable: retryable(code), Details: detailsOf(pgErr.Detail)}
		}
	case "23505": // unique_violation
		return domain.New(domain.CodeDuplicate, detailOrMessage(pgErr))
	case "23503": // foreign_key_violation
		return domain.New("not_found."+fkEntity(pgErr.ConstraintName), detailOrMessage(pgErr))
	case "40P01", "40001": // deadlock_detected, serialization_failure
		// The server rolled the transaction back to break a conflict with
		// another one: nothing was applied, so the call may be made again.
		return &domain.Error{Code: domain.CodeStoreRetry, Reason: "postgres: " + pgErr.Message + " (SQLSTATE " + pgErr.Code + ")",
			Retryable: true, Cause: err}
	}
	return &domain.Error{Code: CodeStore, Reason: "postgres: " + pgErr.Message, Cause: err}
}

// detailsOf is a procedure's raised DETAIL when it is a JSON array of
// domain details (a refusal that names something, _partition_admits's
// conflicting session), else none.
func detailsOf(detail string) []domain.Detail {
	if !strings.HasPrefix(detail, "[") {
		return nil
	}
	var out []domain.Detail
	if json.Unmarshal([]byte(detail), &out) != nil {
		return nil
	}
	return out
}

// splitDomainCode parses "<code>: <reason>" where code is dot-separated
// lower-case segments with at least one dot.
func splitDomainCode(msg string) (code, reason string, ok bool) {
	code, reason, found := strings.Cut(msg, ": ")
	if !found || !strings.Contains(code, ".") {
		return "", "", false
	}
	for _, r := range code {
		if !(r >= 'a' && r <= 'z' || r == '_' || r == '.') {
			return "", "", false
		}
	}
	return code, reason, true
}

// retryable mirrors the in-memory store's hints: only losing an epoch or
// lease race is worth retrying; closed agents, finished turns, step order
// and transition errors are programming or lifecycle errors.
func retryable(code string) bool {
	return code == domain.CodeStaleEpoch || code == domain.CodeLeaseHeld || code == domain.CodeInboxFull || code == domain.CodeActorMoved || code == domain.CodePartitionContinuing || code == domain.CodePartitionErasing
}

// retryAttempts is how many times the store makes a call the server aborted
// to break a conflict (domain.CodeStoreRetry) before surfacing the error.
const retryAttempts = 5

// retryBackoff is the wait before attempt n+1 (n >= 1): full jitter over a
// doubling ceiling from 4ms, so the two sides of a deadlock do not meet
// again in step.
func retryBackoff(n int) time.Duration {
	ceiling := 4 * time.Millisecond << min(n-1, 6)
	return time.Duration(rand.Int64N(int64(ceiling)) + 1)
}

// retry runs call until it succeeds, fails with anything other than
// domain.CodeStoreRetry, or has been made s.attempts times. Every call it
// wraps is one transaction (a single statement, or an explicit one the call
// begins and commits), so an aborted attempt left nothing behind. A retried
// attempt is a warning; the error that surfaces says how many were made.
func (s *CoordinationStore) retry(ctx context.Context, op string, call func() error) error {
	for attempt := 1; ; attempt++ {
		err := call()
		if err == nil || !domain.HasCode(err, domain.CodeStoreRetry) {
			return err
		}
		if attempt >= s.attempts {
			if attempt > 1 {
				de := domain.As(err)
				return &domain.Error{Code: de.Code, Reason: fmt.Sprintf("%s (gave up after %d attempts)", de.Reason, attempt),
					Retryable: true, Cause: de.Cause}
			}
			return err
		}
		s.logger().WarnContext(ctx, op+" failed; retrying", slog.Int("attempt", attempt), slog.Int("max_attempts", s.attempts), slog.Any("error", err))
		wait := s.backoff(attempt)
		if wait <= 0 {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
	}
}

func detailOrMessage(e *pgconn.PgError) string {
	if e.Detail != "" {
		return e.Detail
	}
	return e.Message
}

// fkEntity names the referenced entity from a foreign key constraint name
// (<table>_<column>_fkey with the schema's column conventions).
func fkEntity(constraint string) string {
	switch {
	case strings.HasSuffix(constraint, "_session_id_fkey"):
		return "session"
	case strings.HasSuffix(constraint, "_to_agent_fkey"),
		strings.HasSuffix(constraint, "_parent_id_fkey"),
		strings.HasSuffix(constraint, "_agent_id_fkey"),
		strings.HasSuffix(constraint, "_subscriber_id_fkey"),
		strings.HasSuffix(constraint, "_source_id_fkey"):
		return "agent"
	}
	return "reference"
}
