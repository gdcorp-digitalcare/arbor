package arbor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Exposure end to end (docs/2026-11-06-design-exposure.md D3): lobby is exposed, coach
// is internal. Each replies to a user message with its name; the schedule
// nudge posts to coach.
const exposureApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const lobby = actor('lobby').wake('chat').receive((ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'lobby: ' + m.body.text });
  }
});

const coach = actor('coach').wake('chat').receive((ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'coach: ' + m.body.text });
  }
});

export default bundle({
  app: 'exposure',
  roots: [lobby, coach],
  session: { exposed: [lobby] },
  schedules: { nudge: { text: 'nudge', description: 'a nudge to the coach', root: coach } },
});
`

// exposureNode publishes the app on a node the options build, with the role
// map putting customers, employees and the platform in the one role.
func exposureNode(t *testing.T, opts ...arbortest.Option) (*arbortest.Node, string) {
	t.Helper()
	n := arbortest.New(t, opts...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(exposureApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{
		domain.AudienceCustomer, domain.AudienceEmployee, domain.AudienceService})}})
	return n, app
}

// replyOf waits for the root named's reply in the session, read as as.
func replyOf(t *testing.T, n *arbortest.Node, sid, agent string) []string {
	t.Helper()
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, agent)) > 0 })
	return arbortest.Replies(r, agent)
}

// A participant posts to the exposed root and is refused on the internal
// one (auth.forbidden), never tails it nor sees it in the session read or
// the outbox read; the store made a stream for the exposed root alone.
// Arbor's own machinery (the harness's service identity, Internal) reaches
// the internal root, and its reply stays out of the participant's reads.
func TestAParticipantReachesTheExposedRootAlone(t *testing.T) {
	n, app := exposureNode(t)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	opened := n.OpenAs(cust, app, nil)
	sid, lobby := opened.Session.ID, opened.Roots["lobby"]
	require.Equal(t, lobby, opened.Session.EntryAgent, "naming no root: the first exposed")
	// the open's answer names the exposed root alone: an internal root's
	// id is not handed to the outside, as the session read hides its row
	assert.Equal(t, map[string]string{"lobby": lobby}, opened.Roots, "the participant's open answers the exposed root alone")
	coach := n.Roots(sid)["coach"]
	require.NotEmpty(t, coach)

	n.Say(sid, "lobby", "hi", cust)
	assert.Equal(t, []string{"lobby: hi"}, replyOf(t, n, sid, lobby))

	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/roots/coach/messages", cust.Token, map[string]any{"payload": map[string]any{"text": "psst"}})
	require.Equal(t, http.StatusForbidden, code, "%s", raw)
	assert.Equal(t, domain.CodeForbidden, arbortest.JSONMap(t, raw)["code"])
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+coach+"/messages", cust.Token, map[string]any{"payload": map[string]any{"text": "psst"}})
	require.Equal(t, http.StatusForbidden, code, "by id too: %s", raw)

	// Arbor's own machinery reaches it
	n.Say(sid, "coach", "a word", arbortest.Caller{Identity: arbortest.Service})
	assert.Equal(t, []string{"coach: a word"}, replyOf(t, n, sid, coach))

	// the participant's reads hold the exposed root alone
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid, cust.Token, nil)
	require.Equal(t, http.StatusOK, code, "%s", raw)
	var read struct {
		Agents []struct {
			ID string `json:"id"`
		} `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(raw, &read))
	require.Len(t, read.Agents, 1, "%s", raw)
	assert.Equal(t, lobby, read.Agents[0].ID)
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid+"/outbox", cust.Token, nil)
	require.Equal(t, http.StatusOK, code, "%s", raw)
	assert.Contains(t, string(raw), "lobby: hi")
	assert.NotContains(t, string(raw), "coach: a word", "the internal root's outbox is not the outside's")
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+coach+"/events", cust.Token, nil)
	require.Equal(t, http.StatusForbidden, code, "no tail of an internal actor: %s", raw)

	// the stream is the exposed root's alone
	bindings, err := n.App.Stores.Coord.ListBindings(n.Ctx, sid)
	require.NoError(t, err)
	var streams []string
	for _, b := range bindings {
		if b.IsStream() {
			streams = append(streams, b.Target.Stream)
		}
	}
	assert.Equal(t, []string{lobby}, streams, "a stream for the exposed root only")
}

// An application's backend (a service arriving through the API) is outside:
// it posts to the exposed root and is refused on the internal one.
func TestAnAppsBackendDoesNotReachAnInternalRoot(t *testing.T) {
	n, app := exposureNode(t)
	backend := n.Identity("backend", domain.AudienceService)
	sid := n.Open(app, nil).Session.ID
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/roots/lobby/messages", backend.Token, map[string]any{"payload": map[string]any{"text": "hi"}})
	require.Equal(t, http.StatusAccepted, code, "%s", raw)
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/roots/coach/messages", backend.Token, map[string]any{"payload": map[string]any{"text": "hi"}})
	require.Equal(t, http.StatusForbidden, code, "%s", raw)
}

// On a development node an operator posts anywhere, the internal root
// included; off one it is refused.
func TestAnOperatorOnADevelopmentNodePostsToAnInternalRoot(t *testing.T) {
	for _, dev := range []bool{true, false} {
		n, app := exposureNode(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = dev }))
		sid := n.Open(app, nil).Session.ID
		ops := n.Identity("ops", domain.AudienceEmployee)
		code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/roots/coach/messages", ops.Token, map[string]any{"payload": map[string]any{"text": "testing"}})
		if dev {
			require.Equal(t, http.StatusAccepted, code, "%s", raw)
			assert.Equal(t, []string{"coach: testing"}, replyOf(t, n, sid, arbortest.JSONMap(t, raw)["agent_id"].(string)))
			continue
		}
		require.Equal(t, http.StatusForbidden, code, "%s", raw)
	}
}

// The evals host opens a replay at the internal root, and a schedule naming
// it fires there: both are Arbor's own (an Internal service identity). A
// service from outside opening at it is refused, naming the root.
func TestArborsOwnMachineryReachesAnInternalRoot(t *testing.T) {
	start := time.Date(2026, 11, 2, 6, 59, 0, 0, time.UTC)
	n, app := exposureNode(t, arbortest.WithStart(start))
	ctx := context.Background()

	replay, err := n.App.CreateSession.Do(domain.WithIdentity(ctx, arbor.QualityIdentity()), usecase.CreateSessionCmd{App: app, Root: "coach", Kind: domain.SessionReplay})
	require.NoError(t, err, "the quality host opens at the internal root")
	assert.Equal(t, replay.Roots["coach"], replay.Session.EntryAgent)

	backend := domain.Identity{Subject: "backend", Audience: domain.AudienceService, Scopes: domain.CoarseScopes()}
	_, err = n.App.CreateSession.Do(domain.WithIdentity(ctx, backend), usecase.CreateSessionCmd{App: app, Root: "coach"})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "an outside service opens at no internal root: %v", err)
	assert.Equal(t, "root", domain.As(err).Details[0].Field)

	s := domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceCustomer})},
		Schedules: map[string]domain.ScheduleSettings{"nudge": {Spec: "0 7 * * *"}}}
	n.PutSettings(s)
	sched := n.App.Schedules
	sched.Pass(ctx)
	n.Clock.Set(start.Add(time.Minute))
	sched.Pass(ctx)
	read, err := n.App.ReadSchedules.Do(ctx, app)
	require.NoError(t, err)
	require.Len(t, read.Schedules, 1)
	nudge := read.Schedules[0]
	assert.Equal(t, "coach", nudge.Root)
	require.NotNil(t, nudge.LastRun)
	require.Equal(t, domain.ScheduleFired, nudge.LastRun.Outcome, nudge.LastRun.Error)
	got, err := n.App.Stores.Coord.GetSession(ctx, nudge.LastRun.Session)
	require.NoError(t, err)
	entry, err := n.App.Stores.Coord.GetAgent(ctx, got.EntryAgent)
	require.NoError(t, err)
	assert.Equal(t, "coach", entry.Template(), "the schedule's session talks to the internal root")
	n.Kick()
	assert.Equal(t, []string{"coach: nudge"}, replyOf(t, n, got.ID, got.EntryAgent))
}
