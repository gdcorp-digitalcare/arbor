package coordtest

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The session listing's filters and its aggregate (SessionFilter's Revision,
// Outcome, Text, CreatedFrom, NeedsMe, States and Now; Sessions.TallySessions):
// one world of sessions in every derived state, read through every filter
// alone and combined, and counted by every part of the tally. Each scenario
// states what it expects by name; the sweep also reads every filter against
// domain.SessionFilter's own rule (MatchesSession, MatchesStates) over the
// rows the store lists, so the store's statement and the rule agree.

var tallyScenarios = map[string]func(*testing.T, SessionsStore){
	"FindSessionsByDerivedState":          testFindByDerivedState,
	"FindSessionsStateLapsesWithTheNow":   testFindStateLapses,
	"FindSessionsNeedsMe":                 testFindNeedsMe,
	"FindSessionsPagesUnderStates":        testFindPagesUnderStates,
	"FindSessionsByText":                  testFindByText,
	"FindSessionsByRevisionOutcomeAndAge": testFindByRevisionOutcomeAge,
	"FindSessionsStatusAll":               testFindStatusAll,
	"FindSessionsFiltersAgreeWithTheRule": testFindFiltersAgree,
	"FindSessionsNeedsANowForDerived":     testFindNeedsNow,
	"TallySessionsCounts":                 testTallyCounts,
	"TallySessionsBuckets":                testTallyBuckets,
	"TallySessionsFacets":                 testTallyFacets,
	"TallySessionsByRevision":             testTallyByRevision,
	"TallySessionsHonoursTheFilter":       testTallyHonoursFilter,
	"TallySessionsRefusals":               testTallyRefusals,
	"TallySessionsAsksForNothing":         testTallyAsksForNothing,
	"TallySessionsOldest":                 testTallyOldest,
	"TallySessionsPartitionsCutByBytes":   testTallyPartitionsCutByBytes,
	"TallySessionsFromIsInMicroseconds":   testTallyFromInMicroseconds,
	"SessionFilterRefusesUnstorableText":  testFilterRefusesUnstorableText,
}

// tallyWorld is the world the scenarios read: app care's sessions, one in
// each derived state, and one of app sales.
type tallyWorld struct {
	// at is a time the running session's lease is live at; late is one past
	// its lapse.
	at, late time.Time
	// id is each session's id by name; state is its chip at at; created is
	// its creation.
	id      map[string]string
	state   map[string]string
	created map[string]time.Time
	// names lists care's sessions, newest first.
	names []string
}

func (w tallyWorld) ids(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = w.id[n]
	}
	return out
}

// named is the name of a session by its id.
func (w tallyWorld) named(ids []string) []string {
	by := map[string]string{}
	for n, id := range w.id {
		by[id] = n
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = by[id]
	}
	return out
}

func buildTallyWorld(t *testing.T, s SessionsStore) tallyWorld {
	t.Helper()
	ctx := context.Background()
	w := tallyWorld{id: map[string]string{}, state: map[string]string{}, created: map[string]time.Time{}}
	w.at = T0().Add(100 * time.Hour)
	w.late = w.at.Add(2 * ttl)

	order := 0
	create := func(name, app string, tweak func(*forest)) forest {
		t.Helper()
		order++
		f := newForest(sid(app, "t-"+name))
		if app != "care" {
			f = inApp(f, app)
		}
		f.session.CreatedAt = T0().Add(time.Duration(order) * time.Hour)
		f.session.Labels = map[string]string{}
		f.session.Revision = 1
		tweak(&f)
		require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
		w.id[name], w.created[name] = f.session.ID, f.session.CreatedAt
		if app == "care" {
			w.names = append([]string{name}, w.names...)
		}
		return f
	}
	step := func(a domain.Agent, at time.Time, out domain.Step) {
		t.Helper()
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, at)
		require.NoError(t, err)
		require.True(t, ok)
		out.Recorded, out.Consumed, out.Done = raw(`[]`), seqs(c.Due), true
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: out}, at))
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	}

	// running: a turn open on a live lease at w.at, lapsed at w.late
	f := create("run", "care", func(f *forest) {
		f.session.ExternalID = "EXT-Run-1"
		f.session.Labels = map[string]string{"name": "Alpha Run", "correlation_id": "abc"}
		f.session.Revision, f.session.Partition, f.session.PartitionMode = 2, "zeta", domain.PartitionMany
	})
	_, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, w.at)
	require.NoError(t, err)
	require.True(t, ok)
	w.state["run"] = "running"

	// idle: booted, its lease released
	f = create("idle", "care", func(f *forest) {
		f.session.ExternalID = "plain"
		f.session.Labels = map[string]string{"name": "100% done_ok"}
	})
	bootAgent(t, s, f.one, T0())
	w.state["idle"] = "idle"

	// waiting: a call held on a human, in the actor's projection
	f = create("wait", "care", func(f *forest) {
		f.session.Labels = map[string]string{"name": "Wait"}
		f.session.Revision, f.session.Partition, f.session.PartitionMode = 2, "alpha", domain.PartitionMany
	})
	bootAgent(t, s, f.one, T0())
	step(f.one, T0().Add(time.Minute), domain.Step{Status: domain.AgentRunning,
		Projection: raw(`{"held":[{"call_id":"c1","tool":"ask","reason":"approval","requested_at":"2026-09-13T12:00:00Z","expires_at":"2026-09-14T12:00:00Z"}]}`)})
	w.state["wait"] = "waiting"

	// parked: a root parked
	f = create("parked", "care", func(f *forest) {
		f.session.ExternalID = "ÉCLAIR-9"
		f.session.Labels = map[string]string{"name": "Parked"}
		f.session.Partition, f.session.PartitionMode = "alpha", domain.PartitionMany
	})
	bootAgent(t, s, f.one, T0())
	step(f.one, T0().Add(time.Minute), domain.Step{Status: domain.AgentParked,
		Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"boom","reason":"crash","step":1}`)})}})
	w.state["parked"] = "parked"

	// closing: terminated, its actors not yet closed (the chip is idle)
	f = create("closing", "care", func(f *forest) {
		f.session.Labels = map[string]string{"name": "éclair"}
	})
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	_, err = s.TerminateSession(ctx, f.session.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	w.state["closing"] = "idle"

	// closed, by a kill
	f = create("closed", "care", func(f *forest) {
		f.session.Labels = map[string]string{"name": "Closed"}
		f.session.Revision = 3
	})
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	closeSession(t, s, f.session.ID, T0().Add(2*time.Hour))
	w.state["closed"] = "closed"

	// closed by a terminate and its actors' closing steps: another outcome
	f = create("ended", "care", func(f *forest) {
		f.session.Labels = map[string]string{"name": `a\b`}
		f.session.Revision = 3
	})
	one, two := bootAgent(t, s, f.one, T0()), bootAgent(t, s, f.two, T0())
	_, err = s.TerminateSession(ctx, f.session.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	for i, a := range []domain.Agent{one, two} {
		step(a, T0().Add(time.Duration(i+1)*time.Second), domain.Step{Status: domain.AgentClosed})
	}
	w.state["ended"] = "closed"

	// archived
	f = create("archived", "care", func(f *forest) {
		f.session.Labels = map[string]string{"name": "Archived"}
	})
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	closeSession(t, s, f.session.ID, T0().Add(3*time.Hour))
	require.NoError(t, s.ArchiveSession(ctx, f.session.ID, archiveOf(t, s, f.session.ID, "art_tally", T0().Add(4*time.Hour))))
	w.state["archived"] = "archived"

	// another app's
	create("sales", "sales", func(f *forest) {
		f.session.Partition, f.session.PartitionMode = "p-sales", domain.PartitionMany
	})
	return w
}

func findNames(t *testing.T, s SessionsStore, w tallyWorld, f domain.SessionFilter) []string {
	t.Helper()
	got, err := s.FindSessions(context.Background(), f)
	require.NoError(t, err)
	return w.named(sessionIDs(got))
}

// careOf is f for app care, every kind.
func careOf(f domain.SessionFilter) domain.SessionFilter {
	f.App = "care"
	return f
}

func testFindByDerivedState(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	now := w.at.Add(time.Second)
	byChip := map[string][]string{}
	for _, n := range w.names {
		byChip[w.state[n]] = append(byChip[w.state[n]], n)
	}
	for _, chip := range domain.SessionChips() {
		got := findNames(t, s, w, careOf(domain.SessionFilter{Status: domain.SessionStatusAll, States: []string{chip}, Now: now}))
		assert.Equal(t, byChip[chip], got, "state %s", chip)
	}
	assert.Equal(t, []string{"run"}, byChip["running"])
	assert.Equal(t, []string{"closing", "idle"}, byChip["idle"], "a closing session is idle to the list, newest first")
	assert.Equal(t, []string{"parked", "wait"},
		findNames(t, s, w, careOf(domain.SessionFilter{Status: domain.SessionStatusAll, States: []string{"waiting", "parked"}, Now: now})), "several chips")
	assert.Equal(t, []string{"archived", "ended", "closed"},
		findNames(t, s, w, careOf(domain.SessionFilter{Status: domain.SessionStatusAll, States: []string{"closed", "archived"}, Now: now})))
	assert.Empty(t, findNames(t, s, w, careOf(domain.SessionFilter{States: []string{"archived"}, Now: now})), "the archived are left out unless the status asks")
	assert.Equal(t, []string{"closing"}, findNames(t, s, w, careOf(domain.SessionFilter{Status: domain.SessionClosing, States: []string{"idle"}, Now: now})), "with the status")
	// each fixture's chip is the rule's: domain.SessionChip(domain.SessionStateOf(...))
	for _, n := range w.names {
		ses, err := s.GetSession(context.Background(), w.id[n])
		require.NoError(t, err)
		agents, err := s.ListAgents(context.Background(), w.id[n])
		require.NoError(t, err)
		assert.Equal(t, w.state[n], domain.SessionChip(domain.SessionStateOf(ses, agents, now)), n)
	}
}

// The same rows read at two times: a lease that has lapsed is no turn open.
func testFindStateLapses(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	running := func(now time.Time) []string {
		return findNames(t, s, w, careOf(domain.SessionFilter{States: []string{"running"}, Now: now}))
	}
	idle := func(now time.Time) []string {
		return findNames(t, s, w, careOf(domain.SessionFilter{States: []string{"idle"}, Now: now}))
	}
	assert.Equal(t, []string{"run"}, running(w.at), "the lease is live")
	assert.Equal(t, []string{"run"}, running(w.at.Add(ttl-time.Second)), "just before it lapses")
	assert.Empty(t, running(w.at.Add(ttl)), "at its expiry it is lapsed (the lease is live strictly after now)")
	assert.Empty(t, running(w.late))
	assert.NotContains(t, idle(w.at), "run")
	assert.Contains(t, idle(w.late), "run", "the same rows, a later now: idle")
	tal, err := s.TallySessions(context.Background(), careOf(domain.SessionFilter{Now: w.late}), domain.TallyQuery{Counts: true})
	require.NoError(t, err)
	for _, g := range tal.Groups {
		assert.NotEqual(t, "running", g.State, "the tally reads the same now")
	}
}

func testFindNeedsMe(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	now := w.at
	assert.Equal(t, []string{"parked", "wait"}, findNames(t, s, w, careOf(domain.SessionFilter{NeedsMe: true, Now: now})), "a held call, a parked actor")
	assert.Equal(t, []string{"parked", "wait"}, findNames(t, s, w, careOf(domain.SessionFilter{NeedsMe: true, Now: now, Status: domain.SessionStatusAll})), "the ended need no one")
	assert.Equal(t, []string{"wait"}, findNames(t, s, w, careOf(domain.SessionFilter{NeedsMe: true, Now: now, States: []string{"waiting"}})))
	assert.Equal(t, []string{"parked"}, findNames(t, s, w, careOf(domain.SessionFilter{NeedsMe: true, Now: now, Partition: "alpha", Revision: 1})))
	// agrees with the rule that names a session's needs
	for _, n := range w.names {
		ses, err := s.GetSession(context.Background(), w.id[n])
		require.NoError(t, err)
		agents, err := s.ListAgents(context.Background(), w.id[n])
		require.NoError(t, err)
		assert.Equal(t, n == "wait" || n == "parked", domain.SessionNeedsMe(ses, agents), n)
	}
}

func testFindPagesUnderStates(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	ctx := context.Background()
	f := careOf(domain.SessionFilter{Status: domain.SessionStatusAll, States: []string{"idle", "closed", "waiting"}, Now: w.at, Limit: 1})
	var paged []string
	for range 10 {
		got, err := s.FindSessions(ctx, f)
		require.NoError(t, err)
		if len(got) == 0 {
			break
		}
		require.Len(t, got, 1)
		paged = append(paged, got[0].ID)
		c := domain.CursorOf(got[0])
		f.After = &c
	}
	f.Limit, f.After = 0, nil
	all, err := s.FindSessions(ctx, f)
	require.NoError(t, err)
	assert.Equal(t, sessionIDs(all), paged, "the pages are the listing")
	assert.Equal(t, []string{"ended", "closed", "closing", "wait", "idle"}, w.named(paged), "newest first, under the states")
}

func testFindByText(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	text := func(txt string, more ...func(*domain.SessionFilter)) []string {
		f := careOf(domain.SessionFilter{Text: txt, Status: domain.SessionStatusAll})
		for _, m := range more {
			m(&f)
		}
		return findNames(t, s, w, f)
	}
	waitID := w.id["wait"]
	assert.Equal(t, []string{"wait"}, text(strings.ToUpper(waitID[:len(waitID)-2])), "an id's prefix, in any case")
	assert.Equal(t, []string{"wait"}, text(waitID))
	assert.Empty(t, text("t-wait"), "an id is matched by its prefix, not within it")
	assert.Equal(t, []string{"run"}, text("ext-run"), "an external id contains it, folded")
	assert.Equal(t, []string{"run"}, text("N-1"))
	assert.Equal(t, []string{"run"}, text("ALPHA RUN"), "a label's value")
	assert.Empty(t, text("correlation_id"), "a label's key is no value")
	assert.Equal(t, []string{"run"}, text("abc"), "a value of another label")
	// a letter outside ASCII is compared as it is, never folded
	assert.Equal(t, []string{"parked"}, text("ÉCLAIR"), "É is É")
	assert.Equal(t, []string{"parked"}, text("Éclair"), "the ASCII letters around it fold")
	assert.Equal(t, []string{"closing"}, text("éclair"), "é is é, and is not É")
	assert.Empty(t, text("ECLAIR"), "E is not É")
	// the text is a literal: the pattern's characters match themselves
	assert.Equal(t, []string{"idle"}, text("%"), "a percent sign is a percent sign")
	assert.Equal(t, []string{"idle"}, text("_"), "an underscore is an underscore")
	assert.Equal(t, []string{"idle"}, text("100%"))
	assert.Equal(t, []string{"idle"}, text("done_ok"))
	assert.Empty(t, text("d_ne"), "_ is no wildcard")
	assert.Empty(t, text("1%0"), "% is no wildcard")
	assert.Equal(t, []string{"ended"}, text(`\`), "the escape character is a character")
	assert.Equal(t, []string{"ended"}, text(`a\b`))
	assert.Empty(t, text(`\%`))
	// with the other fields
	assert.Equal(t, []string{"run"}, text("abc", func(f *domain.SessionFilter) { f.Revision = 2 }))
	assert.Empty(t, text("abc", func(f *domain.SessionFilter) { f.Revision = 1 }))
	assert.Empty(t, text("zzz-no-such"))
}

func outcomeOfName(t *testing.T, s SessionsStore, w tallyWorld, name string) string {
	t.Helper()
	ses, err := s.GetSession(context.Background(), w.id[name])
	require.NoError(t, err)
	return domain.OutcomeOfSession(ses)
}

func testFindByRevisionOutcomeAge(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	all := domain.SessionStatusAll
	assert.Equal(t, []string{"wait", "run"}, findNames(t, s, w, careOf(domain.SessionFilter{Revision: 2})))
	assert.Equal(t, []string{"ended", "closed"}, findNames(t, s, w, careOf(domain.SessionFilter{Revision: 3})))
	assert.Equal(t, []string{"closing", "parked", "idle"}, findNames(t, s, w, careOf(domain.SessionFilter{Revision: 1})), "the rest are revision 1 (the archived left out)")
	assert.Empty(t, findNames(t, s, w, careOf(domain.SessionFilter{Revision: 9})))
	assert.Equal(t, []string{"wait"}, findNames(t, s, w, careOf(domain.SessionFilter{Revision: 2, Partition: "alpha"})), "with the other fields")

	// the outcomes the closes wrote (a kill and a terminate differ)
	killed, ended, archived := outcomeOfName(t, s, w, "closed"), outcomeOfName(t, s, w, "ended"), outcomeOfName(t, s, w, "archived")
	require.NotEmpty(t, killed)
	require.NotEmpty(t, ended)
	require.NotEqual(t, killed, ended, "a kill and a terminate end differently: the filter has two outcomes to tell apart")
	assert.Equal(t, "", outcomeOfName(t, s, w, "run"), "a session not ended has none")
	for _, status := range []string{killed, ended, archived} {
		var want []string
		for _, n := range w.names {
			if outcomeOfName(t, s, w, n) == status {
				want = append(want, n)
			}
		}
		require.NotEmpty(t, want)
		assert.Equal(t, want, findNames(t, s, w, careOf(domain.SessionFilter{Outcome: status, Status: all})), "outcome %s", status)
	}
	assert.Empty(t, findNames(t, s, w, careOf(domain.SessionFilter{Outcome: "no-such-outcome", Status: all})))
	assert.Equal(t, []string{"ended"}, findNames(t, s, w, careOf(domain.SessionFilter{Outcome: ended, Revision: 3, Status: all})), "with a revision")
	assert.Empty(t, findNames(t, s, w, careOf(domain.SessionFilter{Outcome: ended, Status: domain.SessionRunning})), "a running session ended with nothing")

	// created at or after
	assert.Equal(t, []string{"ended", "closed", "closing", "parked", "wait"}, findNames(t, s, w, careOf(domain.SessionFilter{CreatedFrom: w.created["wait"]})), "from its own instant: kept")
	assert.Equal(t, []string{"ended", "closed", "closing", "parked"}, findNames(t, s, w, careOf(domain.SessionFilter{CreatedFrom: w.created["wait"].Add(time.Second)})))
	assert.Empty(t, findNames(t, s, w, careOf(domain.SessionFilter{CreatedFrom: w.created["archived"].Add(time.Hour)})))
	assert.Equal(t, []string{"closed"}, findNames(t, s, w, careOf(domain.SessionFilter{CreatedFrom: w.created["closed"], Revision: 3, Outcome: killed, Status: all})), "all of them")
}

func testFindStatusAll(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	assert.NotContains(t, findNames(t, s, w, careOf(domain.SessionFilter{})), "archived", `"" keeps every status but the archived`)
	assert.Len(t, findNames(t, s, w, careOf(domain.SessionFilter{})), 7)
	assert.Equal(t, "archived", findNames(t, s, w, careOf(domain.SessionFilter{Status: domain.SessionStatusAll}))[0], "all keeps the archived")
	assert.Len(t, findNames(t, s, w, careOf(domain.SessionFilter{Status: domain.SessionStatusAll})), 8)
	assert.Equal(t, []string{"archived"}, findNames(t, s, w, careOf(domain.SessionFilter{Status: domain.SessionArchived})))
	assert.Len(t, findNames(t, s, w, domain.SessionFilter{Status: domain.SessionStatusAll}), 9, "every app's")
}

// tallyBattery is a set of filters that read each field alone and together.
func tallyBattery(w tallyWorld) []domain.SessionFilter {
	all := domain.SessionStatusAll
	now := w.at
	return []domain.SessionFilter{
		{App: "care"},
		{App: "care", Status: all},
		{App: "care", Status: domain.SessionRunning},
		{App: "care", Status: domain.SessionClosed},
		{App: "care", Partition: "alpha"},
		{App: "care", ExternalID: "plain"},
		{App: "care", Labels: map[string]string{"correlation_id": "abc"}},
		{App: "care", Labels: map[string]string{"correlation_id": "abc", "name": "Alpha Run"}},
		{App: "care", Labels: map[string]string{"correlation_id": "abc", "name": "other"}},
		{App: "care", Revision: 2},
		{App: "care", Revision: 3, Status: all},
		{App: "care", Text: "ALPHA"},
		{App: "care", Text: "éclair"},
		{App: "care", Text: "%", Status: all},
		{App: "care", CreatedFrom: w.created["parked"]},
		{App: "care", NeedsMe: true, Now: now},
		{App: "care", NeedsMe: true, Now: now, Partition: "alpha"},
		{App: "care", States: []string{"idle"}, Now: now},
		{App: "care", States: []string{"running", "waiting"}, Now: now},
		{App: "care", States: []string{"closed", "archived"}, Now: now, Status: all},
		{App: "care", States: []string{"running"}, Now: w.late},
		{App: "care", States: []string{"idle"}, Now: w.late, Revision: 2},
		{App: "care", States: []string{"idle", "parked"}, Now: now, Text: "a", CreatedFrom: w.created["idle"], Status: domain.SessionRunning},
		{App: "care", Status: all, Limit: 3},
		{App: "care", Status: all, After: &domain.SessionCursor{CreatedAt: w.created["closed"], ID: w.id["closed"]}},
		{App: "care", Status: all, States: []string{"idle", "closed"}, Now: now, Limit: 2, After: &domain.SessionCursor{CreatedAt: w.created["ended"], ID: w.id["ended"]}},
		{Status: all},
		{Status: all, Text: "t-"},
		{App: "sales", Status: all},
		{App: "nope"},
	}
}

// referenceFind is what a listing is by the filter's own rule, over every
// session the store holds.
func referenceFind(t *testing.T, s SessionsStore, f domain.SessionFilter) []string {
	t.Helper()
	ctx := context.Background()
	everything, err := s.FindSessions(ctx, domain.SessionFilter{Status: domain.SessionStatusAll, Kind: domain.SessionKindAny, Limit: 1000})
	require.NoError(t, err)
	out := []string{}
	for _, ses := range everything {
		agents, err := s.ListAgents(ctx, ses.ID)
		require.NoError(t, err)
		if f.MatchesAfter(ses) && f.MatchesSession(ses, func() []domain.Agent { return agents }) && f.MatchesStates(ses, agents) {
			out = append(out, ses.ID)
		}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = domain.DefaultFindLimit
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func testFindFiltersAgree(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	ctx := context.Background()
	for i, f := range tallyBattery(w) {
		got, err := s.FindSessions(ctx, f)
		require.NoError(t, err, "filter %d", i)
		assert.Equal(t, referenceFind(t, s, f), sessionIDs(got), "filter %d: %+v", i, f)
	}
}

func fieldOf(err error) string {
	if e := domain.As(err); e != nil && len(e.Details) > 0 {
		return e.Details[0].Field
	}
	return ""
}

func testFindNeedsNow(t *testing.T, s SessionsStore) {
	buildTallyWorld(t, s)
	ctx := context.Background()
	for name, f := range map[string]domain.SessionFilter{
		"states":  {App: "care", States: []string{"idle"}},
		"needsme": {App: "care", NeedsMe: true},
	} {
		_, err := s.FindSessions(ctx, f)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
		assert.Equal(t, "now", fieldOf(err), name)
	}
	_, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", States: []string{"asleep"}, Now: T0()})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a state that is no chip: %v", err)
	assert.Equal(t, "states", fieldOf(err))
	_, err = s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	assert.NoError(t, err, "a plain listing reads no state")
}

func tallyOf(t *testing.T, s SessionsStore, f domain.SessionFilter, q domain.TallyQuery) domain.SessionTally {
	t.Helper()
	got, err := s.TallySessions(context.Background(), f, q)
	require.NoError(t, err)
	return got
}

func testTallyCounts(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	f := careOf(domain.SessionFilter{Status: domain.SessionStatusAll, Now: w.at})
	got := tallyOf(t, s, f, domain.TallyQuery{Counts: true})
	assert.Equal(t, 8, got.Total)
	require.NotNil(t, got.Oldest)
	assert.True(t, w.created["run"].Equal(*got.Oldest), "the oldest creation among the matches: %v", got.Oldest)
	want := []domain.SessionTallyGroup{
		{State: "running", Count: 1},
		{State: "idle", Count: 2},
		{State: "waiting", NeedsMe: true, Count: 1},
		{State: "parked", NeedsMe: true, Count: 1},
		{State: "closed", Outcome: outcomeOfName(t, s, w, "closed"), Count: 1},
		{State: "closed", Outcome: outcomeOfName(t, s, w, "ended"), Count: 1},
		{State: "archived", Outcome: outcomeOfName(t, s, w, "archived"), Count: 1},
	}
	assert.ElementsMatch(t, want, got.Groups)
	assert.Empty(t, got.Buckets)
	assert.Zero(t, got.Older)
	assert.Empty(t, got.Partitions)
	assert.Empty(t, got.Revisions)
	assert.Nil(t, got.Since)

	// the default status leaves the archived out, and the oldest is the oldest of what is counted
	f = careOf(domain.SessionFilter{Now: w.at, CreatedFrom: w.created["idle"]})
	got = tallyOf(t, s, f, domain.TallyQuery{Counts: true})
	assert.Equal(t, 6, got.Total)
	require.NotNil(t, got.Oldest)
	assert.True(t, w.created["idle"].Equal(*got.Oldest))
	none := tallyOf(t, s, careOf(domain.SessionFilter{Now: w.at, Text: "zzz-no-such"}), domain.TallyQuery{Counts: true})
	assert.Zero(t, none.Total)
	assert.Empty(t, none.Groups)
	assert.Nil(t, none.Oldest)
}

func testTallyBuckets(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	f := careOf(domain.SessionFilter{Status: domain.SessionStatusAll, Now: w.at})
	from := w.created["wait"]
	got := tallyOf(t, s, f, domain.TallyQuery{From: from, Step: 2 * time.Hour})
	assert.Equal(t, 2, got.Older, "created before the start")
	assert.Zero(t, got.Total, "counts were not asked for")
	assert.Empty(t, got.Groups)
	killed, ended, archived := outcomeOfName(t, s, w, "closed"), outcomeOfName(t, s, w, "ended"), outcomeOfName(t, s, w, "archived")
	type cell struct {
		at             time.Time
		state, outcome string
		count          int
	}
	var have []cell
	for _, b := range got.Buckets {
		have = append(have, cell{b.At.UTC(), b.State, b.Outcome, b.Count})
	}
	u := func(d time.Duration) time.Time { return from.Add(d).UTC() }
	assert.ElementsMatch(t, []cell{
		{u(0), "waiting", "", 1}, {u(0), "parked", "", 1},
		{u(2 * time.Hour), "idle", "", 1}, {u(2 * time.Hour), "closed", killed, 1},
		{u(4 * time.Hour), "closed", ended, 1}, {u(4 * time.Hour), "archived", archived, 1},
	}, have)
	for i := 1; i < len(got.Buckets); i++ {
		assert.False(t, got.Buckets[i].At.Before(got.Buckets[i-1].At), "in time order")
	}

	// before everything: nothing is older; after everything: all are
	all := tallyOf(t, s, f, domain.TallyQuery{From: w.created["run"].Add(-time.Hour), Step: 24 * time.Hour})
	assert.Zero(t, all.Older)
	n := 0
	for _, b := range all.Buckets {
		n += b.Count
	}
	assert.Equal(t, 8, n)
	later := tallyOf(t, s, f, domain.TallyQuery{From: w.created["archived"].Add(time.Hour), Step: time.Hour})
	assert.Equal(t, 8, later.Older)
	assert.Empty(t, later.Buckets)
	// a creation on the start is in the first bucket
	edge := tallyOf(t, s, f, domain.TallyQuery{From: w.created["run"], Step: time.Hour})
	require.NotEmpty(t, edge.Buckets)
	assert.True(t, w.created["run"].Equal(edge.Buckets[0].At), "%v", edge.Buckets[0].At)
	assert.Zero(t, edge.Older)
	// counts and buckets together
	both := tallyOf(t, s, f, domain.TallyQuery{Counts: true, From: from, Step: 2 * time.Hour})
	assert.Equal(t, 8, both.Total)
	assert.Equal(t, 2, both.Older)
}

// The oldest creation among the matches, asked alone (Oldest), is the
// minimum over the sessions the filter's own rule matches, and the one Counts
// reads, for every filter of the battery.
func testTallyOldest(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	ctx := context.Background()
	everything, err := s.FindSessions(ctx, domain.SessionFilter{Status: domain.SessionStatusAll, Kind: domain.SessionKindAny, Limit: 1000})
	require.NoError(t, err)
	for i, f := range tallyBattery(w) {
		f.States, f.After, f.Limit = nil, nil, 0
		if f.Now.IsZero() {
			f.Now = w.at
		}
		var want *time.Time
		for _, ses := range everything {
			agents, err := s.ListAgents(ctx, ses.ID)
			require.NoError(t, err)
			if f.MatchesSession(ses, func() []domain.Agent { return agents }) && (want == nil || ses.CreatedAt.Before(*want)) {
				c := ses.CreatedAt
				want = &c
			}
		}
		got := tallyOf(t, s, f, domain.TallyQuery{Oldest: true})
		counted := tallyOf(t, s, f, domain.TallyQuery{Counts: true})
		assert.Zero(t, got.Total, "filter %d: the oldest alone counts nothing", i)
		assert.Empty(t, got.Groups, "filter %d", i)
		if want == nil {
			assert.Nil(t, got.Oldest, "filter %d: no match, no oldest", i)
			assert.Nil(t, counted.Oldest, "filter %d", i)
			continue
		}
		require.NotNil(t, got.Oldest, "filter %d", i)
		assert.True(t, want.Equal(*got.Oldest), "filter %d: the oldest %v, want %v", i, got.Oldest, want)
		require.NotNil(t, counted.Oldest, "filter %d", i)
		assert.True(t, counted.Oldest.Equal(*got.Oldest), "filter %d: Counts and Oldest agree", i)
	}
}

func testTallyFacets(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	ctx := context.Background()
	placements := func(f domain.SessionFilter) int {
		got, err := s.FindSessions(ctx, domain.SessionFilter{App: f.App, Partition: f.Partition, Status: domain.SessionStatusAll, Kind: domain.SessionKindAny, Limit: 1000})
		require.NoError(t, err)
		seen := map[string]bool{}
		for _, ses := range got {
			seen[domain.PlacementOf(ses.ID)] = true
		}
		return len(seen)
	}
	q := domain.TallyQuery{Facets: true}
	care := tallyOf(t, s, domain.SessionFilter{App: "care"}, q)
	assert.Equal(t, []string{"alpha", "zeta"}, care.Partitions, "sorted, sessions with none left out")
	assert.False(t, care.MorePartitions)
	assert.Equal(t, placements(domain.SessionFilter{App: "care"}), care.Placements)
	assert.Positive(t, care.Placements)
	require.NotNil(t, care.Since)
	assert.True(t, w.created["run"].Equal(*care.Since), "the oldest session, the archived included: %v", care.Since)
	assert.Zero(t, care.Total, "no counts asked for")

	// every other filter is left out of it
	narrow := tallyOf(t, s, domain.SessionFilter{App: "care", Status: domain.SessionArchived, Text: "zzz", Revision: 9, NeedsMe: true, Now: w.at, Labels: map[string]string{"x": "y"}, CreatedFrom: w.created["archived"]}, q)
	assert.Equal(t, care, narrow)
	// the app, the partition and the kind are kept
	alpha := tallyOf(t, s, domain.SessionFilter{App: "care", Partition: "alpha"}, q)
	assert.Equal(t, []string{"alpha"}, alpha.Partitions)
	assert.Equal(t, placements(domain.SessionFilter{App: "care", Partition: "alpha"}), alpha.Placements)
	require.NotNil(t, alpha.Since)
	assert.True(t, w.created["wait"].Equal(*alpha.Since))
	sales := tallyOf(t, s, domain.SessionFilter{App: "sales"}, q)
	assert.Equal(t, []string{"p-sales"}, sales.Partitions)
	require.NotNil(t, sales.Since)
	assert.True(t, w.created["sales"].Equal(*sales.Since))
	replays := tallyOf(t, s, domain.SessionFilter{App: "care", Kind: domain.SessionReplay}, q)
	assert.Empty(t, replays.Partitions)
	assert.Zero(t, replays.Placements)
	assert.Nil(t, replays.Since)
	anyKind := tallyOf(t, s, domain.SessionFilter{App: "care", Kind: domain.SessionKindAny}, q)
	assert.Equal(t, care, anyKind, "there are no replays here")
	none := tallyOf(t, s, domain.SessionFilter{App: "nope"}, q)
	assert.Empty(t, none.Partitions)
	assert.Zero(t, none.Placements)
	assert.Nil(t, none.Since)
	// no app: every app's
	every := tallyOf(t, s, domain.SessionFilter{}, q)
	assert.Equal(t, []string{"alpha", "p-sales", "zeta"}, every.Partitions)
	assert.Equal(t, placements(domain.SessionFilter{}), every.Placements)
	assert.True(t, sort.StringsAreSorted(every.Partitions))
}

func testTallyByRevision(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	f := careOf(domain.SessionFilter{Status: domain.SessionStatusAll})
	got := tallyOf(t, s, f, domain.TallyQuery{ByRevision: true})
	assert.ElementsMatch(t, []domain.SessionTallyRevision{
		{Revision: 1, Status: domain.SessionRunning, Count: 2},
		{Revision: 1, Status: domain.SessionClosing, Count: 1},
		{Revision: 1, Status: domain.SessionArchived, Count: 1},
		{Revision: 2, Status: domain.SessionRunning, Count: 2},
		{Revision: 3, Status: domain.SessionClosed, Count: 2},
	}, got.Revisions)
	assert.Zero(t, got.Total)
	// over the filter
	got = tallyOf(t, s, careOf(domain.SessionFilter{Revision: 2}), domain.TallyQuery{ByRevision: true})
	assert.Equal(t, []domain.SessionTallyRevision{{Revision: 2, Status: domain.SessionRunning, Count: 2}}, got.Revisions)
	got = tallyOf(t, s, careOf(domain.SessionFilter{Status: domain.SessionClosed}), domain.TallyQuery{ByRevision: true})
	assert.Equal(t, []domain.SessionTallyRevision{{Revision: 3, Status: domain.SessionClosed, Count: 2}}, got.Revisions)
	_ = w
}

// A tally counts the rows FindSessions pages: every filter of the battery
// but its states, its cursor and its limit.
func testTallyHonoursFilter(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	ctx := context.Background()
	for i, f := range tallyBattery(w) {
		counted := f
		counted.States, counted.After, counted.Limit = nil, nil, 0
		if counted.Now.IsZero() {
			counted.Now = w.at
		}
		everyRow := counted
		everyRow.Limit = 1000
		rows, err := s.FindSessions(ctx, everyRow)
		require.NoError(t, err, "filter %d", i)
		for _, withIgnored := range []domain.SessionFilter{f, counted} {
			if withIgnored.Now.IsZero() {
				withIgnored.Now = w.at
			}
			got := tallyOf(t, s, withIgnored, domain.TallyQuery{Counts: true, ByRevision: true})
			assert.Equal(t, len(rows), got.Total, "filter %d: %+v", i, f)
			n, byGroups := 0, 0
			for _, r := range got.Revisions {
				n += r.Count
			}
			for _, g := range got.Groups {
				byGroups += g.Count
			}
			assert.Equal(t, len(rows), n, "filter %d by revision", i)
			assert.Equal(t, len(rows), byGroups, "filter %d by group", i)
			chips := map[string]int{}
			for _, g := range got.Groups {
				chips[g.State] += g.Count
			}
			want := map[string]int{}
			for _, r := range rows {
				agents, err := s.ListAgents(ctx, r.ID)
				require.NoError(t, err)
				want[domain.SessionChip(domain.SessionStateOf(r, agents, withIgnored.Now))]++
			}
			assert.Equal(t, want, chips, "filter %d: the chips counted are the rule's", i)
		}
	}
}

func testTallyRefusals(t *testing.T, s SessionsStore) {
	w := buildTallyWorld(t, s)
	ctx := context.Background()
	f := careOf(domain.SessionFilter{})
	for name, q := range map[string]domain.TallyQuery{
		"counts":  {Counts: true},
		"buckets": {From: w.at, Step: time.Hour},
	} {
		_, err := s.TallySessions(ctx, f, q)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s without now: %v", name, err)
		assert.Equal(t, "now", fieldOf(err), name)
	}
	_, err := s.TallySessions(ctx, careOf(domain.SessionFilter{NeedsMe: true}), domain.TallyQuery{ByRevision: true})
	assert.Equal(t, "now", fieldOf(err), "needs-me reads the agents as of a time, whatever the part")
	_, err = s.TallySessions(ctx, careOf(domain.SessionFilter{Now: w.at}), domain.TallyQuery{Step: time.Hour})
	assert.True(t, domain.HasCode(err, "req.invalid"), "buckets with no start: %v", err)
	assert.Equal(t, "from", fieldOf(err))
	_, err = s.TallySessions(ctx, f, domain.TallyQuery{Facets: true, ByRevision: true})
	assert.NoError(t, err, "the facets and the revisions read no state")
}

func testTallyAsksForNothing(t *testing.T, s SessionsStore) {
	buildTallyWorld(t, s)
	got := tallyOf(t, s, domain.SessionFilter{App: "care"}, domain.TallyQuery{})
	assert.Equal(t, domain.SessionTally{}, got)
}

// minimalSession creates a session of app with one root and no messages, in
// partition: what a test that wants many needs.
func minimalSession(t *testing.T, s SessionsStore, app, raw, partition string, at time.Time) domain.Session {
	t.Helper()
	ses := domain.Session{ID: sid(app, raw), Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: app, Release: "1.0.0", Partition: partition}}
	if partition != "" {
		ses.PartitionMode = domain.PartitionMany
	}
	root := domain.Agent{ID: beside(ses.ID, "a-"+raw), SessionID: ses.ID, DefinitionURN: "care:one:1", Status: domain.AgentInitializing, State: raw0(`{}`),
		MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	ses.EntryAgent = root.ID
	require.NoError(t, s.CreateSession(context.Background(), ses, []domain.Agent{root}, nil, nil))
	return ses
}

func raw0(s string) []byte { return []byte(s) }

// The partitions the facets name are ordered and cut by their bytes, as the
// in-memory store, SQLite and Go order them, whatever locale a database has: of
// 501 partitions, the cap keeps the first 500 by bytes. The 500 capital-letter
// partitions come before the one in small letters ("a" is after "B" by bytes,
// before it by most locales' dictionaries), which the cap drops.
// (501 sessions of one app; the rest of the suite makes tens.)
func testTallyPartitionsCutByBytes(t *testing.T, s SessionsStore) {
	n := domain.MaxFacetPartitions
	for i := range n {
		minimalSession(t, s, "caps", fmt.Sprintf("c%03d", i), fmt.Sprintf("B-%04d", i), T0().Add(time.Duration(i)*time.Second))
	}
	minimalSession(t, s, "caps", "low", "a-low", T0().Add(time.Hour))
	got := tallyOf(t, s, domain.SessionFilter{App: "caps"}, domain.TallyQuery{Facets: true})
	require.Len(t, got.Partitions, n)
	assert.True(t, got.MorePartitions, "there was one more")
	assert.Equal(t, "B-0000", got.Partitions[0])
	assert.Equal(t, fmt.Sprintf("B-%04d", n-1), got.Partitions[n-1], "the last kept is the last of the capitals: the small letter sorts after them by bytes")
	assert.NotContains(t, got.Partitions, "a-low")
	assert.True(t, sort.StringsAreSorted(got.Partitions))
	// asked for alone, the small-letter partition is there
	one := tallyOf(t, s, domain.SessionFilter{App: "caps", Partition: "a-low"}, domain.TallyQuery{Facets: true})
	assert.Equal(t, []string{"a-low"}, one.Partitions)
	assert.False(t, one.MorePartitions)
}

// A tally's From is read to the microsecond, the finest time Postgres keeps,
// by every store: a session created between the cut and the exact From (a
// few nanoseconds past the microsecond) is not older than it, and the first
// bucket begins at the cut.
func testTallyFromInMicroseconds(t *testing.T, s SessionsStore) {
	cut := T0().Add(time.Hour)
	from := cut.Add(500 * time.Nanosecond)
	minimalSession(t, s, "micro", "between", "", cut.Add(200*time.Nanosecond))
	minimalSession(t, s, "micro", "before", "", cut.Add(-time.Second))
	f := domain.SessionFilter{App: "micro", Now: T0().Add(2 * time.Hour)}
	got := tallyOf(t, s, f, domain.TallyQuery{From: from, Step: time.Hour})
	assert.Equal(t, 1, got.Older, "only the one a second before the cut is older")
	require.Len(t, got.Buckets, 1)
	assert.True(t, cut.Equal(got.Buckets[0].At), "the first bucket begins at the cut: %v", got.Buckets[0].At)
	assert.Equal(t, 1, got.Buckets[0].Count)
	// the exact instant and the cut read the same
	same := tallyOf(t, s, f, domain.TallyQuery{From: cut, Step: time.Hour})
	assert.Equal(t, got.Older, same.Older)
	assert.Equal(t, got.Buckets, same.Buckets)
}

// A value no store can hold (a NUL byte, bytes that are not UTF-8) is
// refused as req.invalid naming the field, by every store and every call that
// takes a filter, never reaching a statement as an internal error.
func testFilterRefusesUnstorableText(t *testing.T, s SessionsStore) {
	buildTallyWorld(t, s)
	ctx := context.Background()
	for _, v := range []string{"a\x00b", "\xff\xfe", "ok\xc3"} {
		for field, f := range map[string]domain.SessionFilter{
			"text":        {App: "care", Text: v},
			"outcome":     {App: "care", Outcome: v},
			"external_id": {App: "care", ExternalID: v},
			"partition":   {App: "care", Partition: v},
			"participant": {App: "care", Participant: v},
			"app":         {App: v},
			"labels":      {App: "care", Labels: map[string]string{"k": v}},
			"after":       {App: "care", After: &domain.SessionCursor{CreatedAt: T0(), ID: v}},
		} {
			_, err := s.FindSessions(ctx, f)
			assert.True(t, domain.HasCode(err, "req.invalid"), "find %s %q: %v", field, v, err)
			assert.Equal(t, field, fieldOf(err), "find %q", v)
			_, err = s.TallySessions(ctx, f, domain.TallyQuery{ByRevision: true})
			assert.True(t, domain.HasCode(err, "req.invalid"), "tally %s %q: %v", field, v, err)
			assert.Equal(t, field, fieldOf(err), "tally %q", v)
		}
		_, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Labels: map[string]string{v: "x"}})
		assert.Equal(t, "labels", fieldOf(err), "a label's key")
	}
	_, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Text: "héllo ✓"})
	assert.NoError(t, err, "valid UTF-8 is text")
}
