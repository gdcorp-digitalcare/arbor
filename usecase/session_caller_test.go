package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The one-caller rule (docs/2026-10-04-design-access.md §5): every session use case
// takes the caller the edge resolved against the session it acts on, and
// acts on that session alone. A caller resolved against another session,
// or against no session (an app's), is refused before anything changes,
// whoever calls in process; resolving one (usecase.Callers.Session) is
// where a token bound to another partition is refused.
func TestSessionUseCasesActOnTheSessionTheirCallerWasResolvedAgainst(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	s, _ := e.closedCare(t)
	other := e.createCare(t, customer)
	callers := usecase.Callers{Coord: e.coord}
	elsewhere, err := callers.Session(as(employee), other.Session.ID)
	require.NoError(t, err)
	app := domain.AppCaller(employee, "care")
	refused := func(what string, err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, domain.CodeInternal), "%s: %v", what, err)
	}

	_, err = e.archive.Do(ctx, elsewhere, s.ID)
	refused("an archive by another session's caller", err)
	_, err = e.purge.Do(ctx, elsewhere, s.ID)
	refused("a purge by another session's caller", err)
	_, _, err = usecase.ArchiveFile{Coord: e.coord, Codec: archive.Codec{}, Clock: e.clock}.Do(ctx, elsewhere, s.ID, 0)
	refused("an archive file by another session's caller", err)
	got, err := e.coord.GetSession(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, got.Status, "nothing changed")

	_, err = usecase.ReadOutbound{}.Do(ctx, app)
	refused("an outbound read by an app's caller", err)
	_, err = usecase.UnparkAgent{Coord: e.coord, Clock: e.clock, IDs: e.ids}.Do(ctx, app, usecase.UnparkAgentCmd{AgentID: other.Roots["one"]})
	refused("an unpark by an app's caller", err)
	_, err = usecase.SetCaps{Coord: e.coord, Clock: e.clock, IDs: e.ids}.Do(ctx, app, usecase.SetCapsCmd{Caps: []domain.Cap{}})
	refused("a caps change by an app's caller", err)

	bound := employee
	bound.Partition = "acme"
	_, err = callers.Session(as(bound), s.ID)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a token bound elsewhere resolves no caller at the session: %v", err)
}
