package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The ingress verification's tests (docs/2026-10-23-report-ingress-verification.md): one
// per assumption of docs/2026-10-23-design-ingress.md §4 (and the findings past it,
// A15 on), kept as the regression, restated over exposure
// (docs/2026-11-06-design-exposure.md): where a session was opened through a
// gateway, it is opened at a root, exposed for the outside.

// A7, docs/2026-10-23-design-ingress.md §4, restated: a session carries the ingress
// that opened it and talks to the root it was opened at, and nothing names
// a gateway (D6). Opened at a once and b twice on r4 (where both are
// exposed), each session's entry is that root, and it is stamped
// arbor.ingress, never arbor.gateway; the stats group by ingress, never by
// gateway.
func TestASessionIsStampedWithItsIngressAndNeverAGateway(t *testing.T) {
	e := newDuo(t, false)
	for _, root := range []string{"a", "b", "b"} {
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Root: root})
		require.NoError(t, err)
		assert.Equal(t, root, rootNamed(t, e, res.Session.EntryAgent), "the entry is the root it was opened at")
		assert.Equal(t, catalog.IngressLatest, res.Session.Labels[domain.LabelIngress])
		_, stamped := res.Session.Labels["arbor.gateway"]
		assert.False(t, stamped, "a session is stamped with no gateway")
	}
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo"})
	require.NoError(t, err)
	assert.Equal(t, "a", rootNamed(t, e, res.Session.EntryAgent), "naming no root: the first exposed")

	stats := usecase.AppStats{Coord: e.coord, Spend: e.cat, Metrics: &fakeMetrics{}, Clock: e.clock}
	_, err = stats.Do(context.Background(), usecase.StatsQuery{App: "duo", By: "gateway", Window: "all"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "no stats by gateway: %v", err)
}

// A8, docs/2026-10-23-design-ingress.md §4 (the root half): a successor reopens at
// its predecessor's root, and is given up when that root is no longer
// exposed. A session opened at b on r4 ends naming a successor: the
// successor talks to b's root. A second one ends after a release making b
// internal is published (r5): the successor's creator (a customer) may not
// open at an internal root, so it is refused auth.forbidden, which
// SuccessorGivenUp counts as final, and the owed row is settled. The
// ingress half is TestASuccessorReopensThroughItsPredecessorsIngress.
func TestASuccessorReopensAtItsPredecessorsRoot(t *testing.T) {
	e := newDuo(t, true)
	first, err := duoRoom(e, "b", "den")
	require.NoError(t, err)
	require.Equal(t, "b", rootNamed(t, e, first.Session.EntryAgent))
	endDuo(t, e, first)
	next, err := e.successors().Do(context.Background(), owedSuccessor(t, e, first.Session.ID))
	require.NoError(t, err)
	assert.Equal(t, "b", rootNamed(t, e, next.EntryAgent))

	// the root internal in the release the routing gives: given up
	second, err := duoRoom(e, "b", "loft")
	require.NoError(t, err)
	e.publishManifest(t, duoManifest([]string{"a", "b"}, true, "", "a")) // r5: v4, b internal
	endDuo(t, e, second)
	_, err = e.successors().Do(context.Background(), owedSuccessor(t, e, second.Session.ID))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.True(t, usecase.SuccessorGivenUp(err), "a refusal no retry changes")
	calls, err := e.coord.OwedLifecycleCalls(context.Background(), second.Session.ID, 0)
	require.NoError(t, err)
	assert.Empty(t, calls, "given up: the partition is free")
}

// A7, docs/2026-10-23-design-ingress.md §4 (the ingress half): a session carries the
// ingress that opened it, and stats group by it. Through latest once,
// through prod (fixed on r4) twice, and once on the explicit open: each
// session through an ingress is stamped arbor.ingress with it, the
// explicit one with none, and AppStats by ingress counts latest: 1, prod:
// 2, (none): 1; an ended session's spend row carries its ingress too.
func TestASessionCarriesTheIngressThatOpenedItAndStatsGroupByIt(t *testing.T) {
	e := newDuo(t, false)
	e.duoIngress(t, "prod", fixedOn(4))
	for _, in := range []string{"", "prod", "prod"} {
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: in, Root: "b"})
		require.NoError(t, err)
		want := in
		if want == "" {
			want = catalog.IngressLatest
		}
		assert.Equal(t, want, res.Session.Labels[domain.LabelIngress])
	}
	explicit, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Revision: 4, Root: "a"})
	require.NoError(t, err)
	_, stamped := explicit.Session.Labels[domain.LabelIngress]
	assert.False(t, stamped, "the explicit open has no ingress")
	_, err = e.cat.RecordSpend(context.Background(), catalog.SpendRecord{Session: "ended-1", App: "duo", Revision: 4, Ingress: "prod",
		Opened: e.clock.Now(), ModelMicros: 7})
	require.NoError(t, err)

	stats := usecase.AppStats{Coord: e.coord, Spend: e.cat, Metrics: &fakeMetrics{}, Clock: e.clock}
	res, err := stats.Do(context.Background(), usecase.StatsQuery{App: "duo", By: usecase.StatsByIngress, Window: "all"})
	require.NoError(t, err)
	byKey := rowsByKey(res)
	assert.Equal(t, 1, byKey[catalog.IngressLatest].Sessions.Opened)
	assert.Equal(t, 3, byKey["prod"].Sessions.Opened, "two running, one recorded")
	assert.Equal(t, 1, byKey["prod"].Sessions.Closed)
	assert.Equal(t, int64(7), byKey["prod"].Spend.ModelMicros)
	assert.Equal(t, 1, byKey[usecase.StatsNoIngress].Sessions.Opened)
}

// A8, docs/2026-10-23-design-ingress.md §4 (the ingress half) and §3.7: a successor
// reopens through its predecessor's ingress at its root, taking the
// revision the ingress gives now, and is given up when the ingress is gone
// or private to its creator; a predecessor of the explicit open continues
// on its own revision.
func TestASuccessorReopensThroughItsPredecessorsIngress(t *testing.T) {
	t.Run("through the ingress, on the revision it gives now", func(t *testing.T) {
		e := newDuo(t, true)
		e.duoIngress(t, "prod", fixedOn(3))
		first, err := duoRoomThrough(e, "prod", "a", "den")
		require.NoError(t, err)
		require.Equal(t, 3, first.Session.Revision)
		e.duoIngress(t, "prod", fixedOn(4))
		endDuo(t, e, first)
		next, err := e.successors().Do(context.Background(), owedSuccessor(t, e, first.Session.ID))
		require.NoError(t, err)
		assert.Equal(t, 4, next.Revision, "the ingress gives r4 now")
		assert.Equal(t, "prod", next.Labels[domain.LabelIngress])
		assert.Equal(t, "a", rootNamed(t, e, next.EntryAgent))
	})
	t.Run("given up when the ingress is gone", func(t *testing.T) {
		e := newDuo(t, true)
		e.duoIngress(t, "prod", fixedOn(4))
		first, err := duoRoomThrough(e, "prod", "b", "den")
		require.NoError(t, err)
		_, err = e.cat.DeleteIngress(context.Background(), "duo", "prod", "emp-1", e.clock.Now())
		require.NoError(t, err)
		endDuo(t, e, first)
		_, err = e.successors().Do(context.Background(), owedSuccessor(t, e, first.Session.ID))
		require.True(t, domain.HasCode(err, "not_found.ingress"), "%v", err)
		assert.True(t, usecase.SuccessorGivenUp(err))
		calls, err := e.coord.OwedLifecycleCalls(context.Background(), first.Session.ID, 0)
		require.NoError(t, err)
		assert.Empty(t, calls, "given up: the partition is free")
	})
	t.Run("given up when the ingress is private to its creator", func(t *testing.T) {
		e := newDuo(t, false)
		e.duoIngress(t, "prod", fixedOn(4))
		first, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: "prod", Root: "a"})
		require.NoError(t, err)
		e.ingress(t, catalog.Ingress{App: "duo", Name: "prod", Target: fixedOn(4)}) // private now
		endDuo(t, e, first)
		_, err = e.successors().Do(context.Background(), owedSuccessor(t, e, first.Session.ID))
		require.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		assert.True(t, usecase.SuccessorGivenUp(err))
	})
	t.Run("the explicit open continues on its revision", func(t *testing.T) {
		e := newDuo(t, true)
		first, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Revision: 3, Root: "a", Params: json.RawMessage(`{"room": "den"}`)})
		require.NoError(t, err)
		endDuo(t, e, first)
		next, err := e.successors().Do(context.Background(), owedSuccessor(t, e, first.Session.ID))
		require.NoError(t, err)
		assert.Equal(t, 3, next.Revision, "not latest's r4")
		assert.Equal(t, "a", rootNamed(t, e, next.EntryAgent))
		_, stamped := next.Labels[domain.LabelIngress]
		assert.False(t, stamped)
	})
}

// A11, docs/2026-10-23-design-ingress.md §4 (the privileged half): only an operator
// or a service opens a session on an explicit revision. An employee and a
// service open r2 at a; a customer naming the same is auth.forbidden.
func TestOnlyAnOperatorOrAServiceOpensOnAnExplicitRevision(t *testing.T) {
	e := newDuo(t, false)
	for _, id := range []domain.Identity{employee, service} {
		res, err := e.create.Do(as(id), usecase.CreateSessionCmd{App: "duo", Revision: 2, Root: "a"})
		require.NoError(t, err)
		assert.Equal(t, 2, res.Session.Revision)
		assert.Equal(t, "a", rootNamed(t, e, res.Session.EntryAgent))
	}
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Revision: 2, Root: "a"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

// An ingress that pushes outside (docs/2026-11-06-design-exposure.md D5): a session
// opened through it pins its target as the outbound module's declaration,
// keyed by the ingress, following the root the session talks to; a node
// without the outbound module refuses the open (unavailable.capability)
// rather than open a session nothing would push.
func TestAnIngressWithAnOutboundTargetPinsItKeyedByTheIngress(t *testing.T) {
	e := newDuo(t, false)
	target := &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://example.com/hook"}
	e.ingress(t, catalog.Ingress{App: "duo", Name: "phone", Public: true, Target: fixedOn(4), Outbound: target})
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: "phone", Root: "b"})
	assert.True(t, domain.HasCode(err, catalog.CodeCapabilityAbsent), "no outbound module here: %v", err)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Root: "b"})
	require.NoError(t, err)
	pin := domain.PinOutbound("phone", target, "b", res.Roots)
	require.NotNil(t, pin)
	require.Len(t, pin.Targets, 1)
	assert.Equal(t, domain.OutboundPin{Ingress: "phone", Agent: "b", Actor: res.Roots["b"], Target: *target}, pin.Targets[0], "the cursor's key is the ingress")
}

// An exposed root carries the http module, the stamp the store reads to
// make its stream (docs/2026-11-06-design-exposure.md D3); an internal root carries
// neither. On r4 both a and b are exposed; on r3 b is internal: its row
// has no http module and the store made no stream for it, whatever the
// bundle's own modules said.
func TestOnlyAnExposedRootCarriesTheHTTPModuleAndAStream(t *testing.T) {
	e := newDuo(t, false)
	streams := func(t *testing.T, session string) map[string]bool {
		t.Helper()
		bs, err := e.coord.ListBindings(context.Background(), session)
		require.NoError(t, err)
		out := map[string]bool{}
		for _, b := range bs {
			if b.IsStream() {
				out[b.Target.Stream] = true
			}
		}
		return out
	}
	r4, err := e.create.Do(as(service), usecase.CreateSessionCmd{App: "duo", Revision: 4})
	require.NoError(t, err)
	for _, root := range []string{"a", "b"} {
		assert.True(t, domain.IsExposed(mustAgent(t, e, r4.Roots[root])), "r4 exposes %s", root)
	}
	assert.Equal(t, map[string]bool{r4.Roots["a"]: true, r4.Roots["b"]: true}, streams(t, r4.Session.ID))

	r3, err := e.create.Do(as(service), usecase.CreateSessionCmd{App: "duo", Revision: 3})
	require.NoError(t, err)
	assert.True(t, domain.IsExposed(mustAgent(t, e, r3.Roots["a"])))
	assert.False(t, domain.IsExposed(mustAgent(t, e, r3.Roots["b"])), "r3's b is internal")
	assert.Equal(t, map[string]bool{r3.Roots["a"]: true}, streams(t, r3.Session.ID), "an internal root has no stream")
}

// A10, docs/2026-10-23-design-ingress.md §4 (its clause "a public one admits a caller
// the app's role map puts in a role", restated: the gate is the actor's,
// D1): r5 runs a release whose root b admits the role staff only (its
// gate), which the role map gives employees only; a's gate is the
// principal role, user, which it gives customers too. An employee opens
// at b and joins as staff; a customer is refused auth.forbidden naming the
// gate's roles; at a the customer opens as user. b's exposure admits whom
// its gate's roles admit.
func TestARootsGateAdmitsWhomItsRolesAdmit(t *testing.T) {
	e := newDuo(t, false)
	m := duoManifest([]string{"a", "b"}, false, `{"user": {"max": 1, "principal": true}, "staff": {"max": 3}}`, "a", "b")
	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(m), &raw))
	raw["agents"].(map[string]any)["b"] = map[string]any{"modules": map[string]any{}, "participants": []string{"staff"}}
	gated, err := json.Marshal(raw)
	require.NoError(t, err)
	e.publishManifest(t, string(gated)) // r5
	s := duoSettings()
	s.Roles["staff"] = []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}
	_, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, "duo") // r6

	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Root: "b"})
	require.NoError(t, err, "b's gate takes staff, which the role map gives employees")
	require.Equal(t, 6, res.Session.Revision)
	require.NotEmpty(t, res.Session.Participants)
	assert.Equal(t, "staff", res.Session.Participants[0].Role, "the creator takes the role the root's gate admits")
	var h domain.HTTPConfig
	require.NoError(t, json.Unmarshal(mustAgent(t, e, res.Roots["b"]).Modules[domain.ModuleHTTP], &h))
	assert.Equal(t, []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}, h.Admits, "b's exposure admits whom its gate's roles admit")

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Root: "b"})
	require.Error(t, err, "b's gate takes no role the customer holds")
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "role", domain.As(err).Details[0].Field)
	assert.Equal(t, "staff", domain.As(err).Details[0].Value)

	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Root: "a"})
	require.NoError(t, err)
	assert.Equal(t, "user", res.Session.Participants[0].Role)
}

// A9, docs/2026-10-23-design-ingress.md §3.7 (the ingress half): a schedule cannot be
// armed through an ingress that does not exist or reaches no revision with
// its root. tock's r2 runs v1 (root front only), r3 runs v2 (roots front
// and back, back internal, schedule tick posting to back); the ingress old
// is fixed on r2. A draft over r3 arming tick through old is blocked
// (schedules.tick.ingress not_reached), through nope too (not_found), and
// the publish refuses it; through latest it publishes, and the schedule
// fires through latest, reaching the internal root (a schedule is Arbor's
// own).
func TestAScheduleIsNotArmedThroughAnIngressThatCannotReachIt(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, `{"app": "tock", "roots": ["front"], "session": {"exposed": ["front"]}, "agents": {"front": {"modules": {}}}}`)
	settings := domain.AppSettings{App: "tock", Roles: map[string][]domain.Admit{"user": duoAdmits()}}
	_, err := e.putSettings.Do(as(service), envDoc(settings))
	require.NoError(t, err)
	e.revise(t, "tock") // r2: v1 with the role map
	e.publishManifest(t, `{"app": "tock", "roots": ["front", "back"], "session": {"exposed": ["front"]},
	  "schedules": {"tick": {"text": "tick", "root": "back"}}, "agents": {"front": {"modules": {}}, "back": {"modules": {}}}}`) // r3: v2
	e.ingress(t, catalog.Ingress{App: "tock", Name: "old", Public: true, Target: fixedOn(2)})
	d := draftsOf(e)
	ctx := as(employee)
	live, err := e.cat.GetAppSettings(context.Background(), "tock")
	require.NoError(t, err)
	stage := func(ingress string) usecase.DraftReview {
		t.Helper()
		s := settings
		s.Schedules = map[string]domain.ScheduleSettings{"tick": {Spec: "@daily", Ingress: ingress}}
		_, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "tock", BaseSettings: live.Version, BaseRevision: 3, Settings: s})
		require.NoError(t, err)
		r, err := d.review.Do(ctx, "tock")
		require.NoError(t, err)
		return r
	}
	for ingress, code := range map[string]string{"old": "not_reached", "nope": "not_found"} {
		r := stage(ingress)
		assert.Equal(t, code, detailCodes(r.Blocks)["schedule.tick.ingress"], "through %s", ingress)
		_, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "tock"})
		assert.True(t, domain.HasCode(err, catalog.CodeInvalidDraft), "%v", err)
	}
	r := stage("")
	assert.Empty(t, r.Blocks)
	_, err = d.publish.Do(ctx, usecase.PublishDraftCmd{App: "tock"})
	require.NoError(t, err)
	tick := scheduleNamed(t, e, "tock", "tick")
	require.True(t, tick.Armed, tick.Reason)
	assert.Equal(t, catalog.IngressLatest, tick.Ingress)
	res, err := e.fireSchedule().Do(context.Background(), tick, time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC), "")
	require.NoError(t, err)
	assert.Equal(t, "back", rootNamed(t, e, res.AgentID), "the internal root, reached by Arbor's own")
	assert.Equal(t, catalog.IngressLatest, res.Session.Labels[domain.LabelIngress])
}

// A publish's ingress warnings (docs/2026-10-23-design-ingress.md §5): an ingress the
// draft writes that pushes to a private or loopback address (refused at
// use unless the node allows it) is recorded, not refused.
func TestAPublishWarnsOfAnIngressPushingToAPrivateAddress(t *testing.T) {
	e := newDuo(t, false)
	d := draftsOf(e)
	ctx := as(employee)
	live, err := e.cat.GetAppSettings(context.Background(), "duo")
	require.NoError(t, err)
	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "duo", BaseSettings: live.Version, BaseRevision: 4, Settings: duoSettings(),
		Ingresses: map[string]*catalog.Ingress{"phone": {Public: true, Target: fixedOn(4),
			Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "http://127.0.0.1:9000/hook"}}}})
	require.NoError(t, err)
	r, err := d.review.Do(ctx, "duo")
	require.NoError(t, err)
	assert.Empty(t, r.Blocks)
	assert.Equal(t, "private_host", detailCodes(r.Warnings)["ingresses.phone.outbound.url"])
	_, err = d.publish.Do(ctx, usecase.PublishDraftCmd{App: "duo"})
	require.NoError(t, err)
}

// A1, docs/2026-10-23-design-ingress.md §4, restated: a session is never opened at a
// root its revision does not expose. The ingress prod is fixed on r3,
// which runs the release with root b internal. A customer opening through
// prod at b is refused (b is internal on every revision prod yields:
// auth.forbidden, naming the root); through latest (r4) at b the session
// runs r4 and talks to b's root. A root no revision has is
// conflict.ingress_root naming the ingress and the root.
func TestASessionIsNeverOpenedAtARootItsRevisionDoesNotExpose(t *testing.T) {
	e := newDuo(t, false)
	e.duoIngress(t, "prod", fixedOn(3))
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: "prod", Root: "b"})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "b is internal on r3: %v", err)
	assert.Equal(t, "root", domain.As(err).Details[0].Field)
	assert.Equal(t, "b", domain.As(err).Details[0].Value)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Root: "b"})
	require.NoError(t, err)
	assert.True(t, duoExposes(t, e, res.Session.Revision, "b"), "opened at b on r%d, which does not expose b", res.Session.Revision)
	assert.Equal(t, "b", rootNamed(t, e, res.Session.EntryAgent), "a session opened at b talks to b's root")

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: "prod", Root: "c"})
	require.True(t, domain.HasCode(err, usecase.CodeIngressRoot), "no revision of prod has c: %v", err)
	fields := map[string]string{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = d.Value
	}
	assert.Equal(t, map[string]string{"ingress": "prod", "root": "c"}, fields)
}

// A2, docs/2026-10-23-design-ingress.md §4, restated: a post to a partition's running
// session names its root, and is delivered to that root or refused when
// the session's revision lacks it. Partition mode one. First, a session
// opened at a on r4 (which exposes a and b) is running in room den; a
// post to den naming b reaches root b, for a service and for the creator
// (who opened at a: its role, the implicit one, is what b's gate admits
// too). Second, a session opened through the ingress old (fixed on
// r3) at a is running in room attic; a post to attic naming c, a root r3
// does not have, is refused conflict.partition_root, and naming b, which
// r3 has internal, auth.forbidden.
func TestAPartitionPostReachesTheRootItNamesOrIsRefused(t *testing.T) {
	t.Run("delivered to the root named", func(t *testing.T) {
		e := newDuo(t, true)
		first, err := duoRoom(e, "a", "den")
		require.NoError(t, err)
		require.Equal(t, 4, first.Session.Revision)
		require.Equal(t, "a", rootNamed(t, e, first.Session.EntryAgent))
		res, err := e.partitionPost().Do(as(service), usecase.PostToPartitionCmd{App: "duo", Partition: "den", Root: "b", Payload: json.RawMessage(`{"text": "for b"}`)})
		require.NoError(t, err)
		require.False(t, res.Opened, "the running session is the partition's address")
		require.Equal(t, first.Session.ID, res.Session.ID)
		assert.Equal(t, "b", rootNamed(t, e, res.AgentID), "a post naming b goes to b's root, not the entry's")
		// the creator's role reaches b too: b's gate admits it
		res, err = e.partitionPost().Do(as(employee), usecase.PostToPartitionCmd{App: "duo", Partition: "den", Root: "b", Payload: json.RawMessage(`{"text": "for b"}`)})
		require.NoError(t, err)
		assert.Equal(t, "b", rootNamed(t, e, res.AgentID))
		// a stranger holds no role in the session
		_, err = e.partitionPost().Do(as(customer), usecase.PostToPartitionCmd{App: "duo", Partition: "den", Root: "b", Payload: json.RawMessage(`{"text": "for b"}`)})
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		res, err = e.partitionPost().Do(as(employee), usecase.PostToPartitionCmd{App: "duo", Partition: "den", Root: "a", Payload: json.RawMessage(`{"text": "for a"}`)})
		require.NoError(t, err)
		assert.Equal(t, "a", rootNamed(t, e, res.AgentID))
		_, err = e.partitionPost().Do(as(service), usecase.PostToPartitionCmd{App: "duo", Partition: "den", Payload: json.RawMessage(`{"text": "?"}`)})
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a partition post names its root: %v", err)
	})
	t.Run("refused on a revision lacking the root", func(t *testing.T) {
		e := newDuo(t, true)
		e.duoIngress(t, "old", fixedOn(3))
		first, err := duoRoomThrough(e, "old", "a", "attic")
		require.NoError(t, err)
		require.Equal(t, 3, first.Session.Revision)
		_, err = e.partitionPost().Do(as(service), usecase.PostToPartitionCmd{App: "duo", Partition: "attic", Ingress: "old", Root: "c", Payload: json.RawMessage(`{"text": "for c"}`)})
		require.True(t, domain.HasCode(err, usecase.CodePartitionRoot), "%v", err)
		fields := map[string]string{}
		for _, d := range domain.As(err).Details {
			fields[d.Field] = d.Value
		}
		assert.Equal(t, map[string]string{"revision": "r3", "root": "c"}, fields)
		_, err = e.partitionPost().Do(as(customer), usecase.PostToPartitionCmd{App: "duo", Partition: "attic", Ingress: "old", Root: "b", Payload: json.RawMessage(`{"text": "for b"}`)})
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "b is internal on r3: %v", err)
	})
}

// A3, docs/2026-10-23-design-ingress.md §4: the creator of a session opened at root r
// holds post and tail on r's root. A customer opens duo at b on r4; what
// the creator holds there is the session's default (creatorEntry).
func TestTheCreatorHoldsPostAndTailOnTheRootItOpenedAt(t *testing.T) {
	e := newDuo(t, false)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Root: "b"})
	require.NoError(t, err)
	require.Equal(t, 4, res.Session.Revision)
	require.Equal(t, "b", rootNamed(t, e, res.Session.EntryAgent))
	s, err := e.coord.GetSession(context.Background(), res.Session.ID)
	require.NoError(t, err)
	b := mustAgent(t, e, res.Roots["b"])
	c := holds(s, customer)
	assert.True(t, c.Reaches(domain.ActionPost, b), "the creator may post to b's root")
	assert.True(t, c.Reaches(domain.ActionTail, b), "the creator may tail b's root")
}

// A4, restated: an exposed root's signals are its entry's
// (docs/2026-11-06-design-exposure.md D3, the outbox's settings): r5 runs a release
// exposing a with retractions hidden. Whatever root a session opens at,
// root a's http module carries a's entry's events.
func TestAnExposedRootCarriesItsEntrysSignals(t *testing.T) {
	e := newDuo(t, false)
	m := duoManifest([]string{"a", "b"}, false, "", "b")
	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(m), &raw))
	raw["session"].(map[string]any)["exposed"] = []any{map[string]any{"root": "a", "events": map[string]any{"retract": false}}, "b"}
	withEvents, err := json.Marshal(raw)
	require.NoError(t, err)
	e.publishManifest(t, string(withEvents)) // r5
	for _, root := range []string{"a", "b"} {
		res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Root: root})
		require.NoError(t, err)
		require.Equal(t, 5, res.Session.Revision)
		var h domain.HTTPConfig
		require.NoError(t, json.Unmarshal(mustAgent(t, e, res.Roots["a"]).Modules[domain.ModuleHTTP], &h))
		assert.False(t, h.ExposesRetract(), "opened at %s: root a's signals are its entry's", root)
	}
}

// A5, docs/2026-10-23-design-ingress.md §4, restated over the ingress: a publish
// refuses an ingress whose target names a revision that does not exist or
// a label the app will not have, and a label move that would leave an
// ingress following the label with none. The review blocks either under
// ingresses.prod.target, and the publish refuses it.
func TestAPublishRefusesAnIngressOntoATargetThatIsNot(t *testing.T) {
	ctx := as(employee)
	review := func(t *testing.T, e *env, labels map[string]int, ingresses map[string]*catalog.Ingress) usecase.DraftReview {
		t.Helper()
		d := draftsOf(e)
		live, err := e.cat.GetAppSettings(context.Background(), "duo")
		require.NoError(t, err)
		_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "duo", BaseSettings: live.Version, BaseRevision: 4,
			Settings: duoSettings(), Labels: labels, Ingresses: ingresses})
		require.NoError(t, err)
		r, err := d.review.Do(ctx, "duo")
		require.NoError(t, err)
		_, err = d.publish.Do(ctx, usecase.PublishDraftCmd{App: "duo"})
		assert.True(t, domain.HasCode(err, catalog.CodeInvalidDraft), "the publish refuses what the review blocks: %v", err)
		return r
	}
	t.Run("a revision that does not exist", func(t *testing.T) {
		e := newDuo(t, false)
		r := review(t, e, nil, map[string]*catalog.Ingress{"prod": {Public: true, Target: fixedOn(9)}})
		assert.Equal(t, "not_found", detailCodes(r.Blocks)["ingresses.prod.target.revision"])
	})
	t.Run("a label removed under a following ingress", func(t *testing.T) {
		e := newDuo(t, false)
		_, err := usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(ctx, usecase.PutLabelCmd{App: "duo", Label: "stable", Revision: 4})
		require.NoError(t, err)
		e.duoIngress(t, "prod", catalog.IngressTarget{Kind: catalog.IngressLabel, Label: "stable"})
		r := review(t, e, map[string]int{"stable": catalog.LabelRemove}, map[string]*catalog.Ingress{"prod": {Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: "stable"}}})
		assert.Equal(t, "not_found", detailCodes(r.Blocks)["ingresses.prod.target.label"], "stable removed while prod follows it")
	})
}

// A6, docs/2026-10-23-design-ingress.md §4 and §3.4's table, restated: a split draws
// only among the revisions that expose the root named, weights
// renormalized. The ingress ramp splits r3 at 90, r4 at 10; only r4
// exposes b, so every draw at b gives r4, while a sees the whole split.
func TestASplitDrawsOnlyAmongTheRevisionsExposingTheRoot(t *testing.T) {
	e := newDuo(t, false)
	e.duoIngress(t, "ramp", catalog.IngressTarget{Kind: catalog.IngressSplit, Split: []catalog.IngressShare{{Revision: 3, Weight: 90}, {Revision: 4, Weight: 10}}})
	for _, draw := range []int{0, 45, 89, 90, 99} {
		e.ramp = draw
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: "ramp", Root: "b"})
		require.NoError(t, err)
		assert.Equal(t, 4, res.Session.Revision, "draw %d at b: r4 is the only revision exposing b", draw)
	}
	// a sees the whole split
	for draw, want := range map[int]int{0: 3, 89: 3, 90: 4} {
		e.ramp = draw
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: "ramp", Root: "a"})
		require.NoError(t, err)
		assert.Equal(t, want, res.Session.Revision, "draw %d at a", draw)
	}
}

// A9, docs/2026-10-23-design-ingress.md §4, restated: a schedule cannot be armed onto
// a root the bundle does not have. tock's bundle declares schedule tick
// posting to nope; it has only front. The publish refuses the manifest
// (schedules.tick.root not_root); domain.SchedulesOf would arm no such
// schedule either.
func TestAScheduleCannotPostToAnUnknownRoot(t *testing.T) {
	m := `{"app": "tock", "roots": ["front"], "session": {"exposed": ["front"]}, "agents": {"front": {"modules": {}}},
	  "schedules": {"tick": {"text": "tick", "root": "nope"}}}`
	_, err := domain.ParseManifest(json.RawMessage(m))
	require.Error(t, err)
	assert.Equal(t, "not_root", detailCodesOf(t, err)["schedules.tick.root"])
}

// A10, docs/2026-10-23-design-ingress.md §4 (the canary): an unprivileged caller
// cannot choose a revision; a private ingress only an operator or a
// service opens. The ingress prod is fixed on r4 and canary, private, on
// r2. A customer opening through canary, or naming r2 on the explicit
// open, is refused auth.forbidden; through prod the session runs r4; an
// employee through canary runs r2.
func TestAnUnprivilegedCallerCannotChooseARevision(t *testing.T) {
	e := newDuo(t, false)
	e.duoIngress(t, "prod", fixedOn(4))
	e.ingress(t, catalog.Ingress{App: "duo", Name: "canary", Target: fixedOn(2)})
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: "canary", Root: "a"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Revision: 2, Root: "a"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "duo", Ingress: "prod", Root: "a"})
	require.NoError(t, err)
	assert.Equal(t, 4, res.Session.Revision)
	res, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Ingress: "canary", Root: "a"})
	require.NoError(t, err)
	assert.Equal(t, 2, res.Session.Revision, "an operator opens the canary")
}

// A11, restated: the root an explicit open names is read from that
// revision. An employee opening r3 naming no root talks to its first
// exposed root, a; one opening r3 at c (no such root) is refused
// not_found.root; at b (internal on r3) auth.forbidden, which the evals
// host, Arbor's own, is not.
func TestAnExplicitOpenNamesARootOfItsRevision(t *testing.T) {
	e := newDuo(t, false)
	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Revision: 3})
	require.NoError(t, err)
	assert.Equal(t, "a", rootNamed(t, e, res.Session.EntryAgent), "the first exposed root")
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Revision: 3, Root: "c"})
	assert.True(t, domain.HasCode(err, "not_found.root"), "%v", err)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Revision: 3, Root: "b"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "an operator off a development node does not reach an internal root: %v", err)
	res, err = e.create.Do(as(domain.ServiceIdentity("quality")), usecase.CreateSessionCmd{App: "duo", Revision: 3, Root: "b", Kind: domain.SessionReplay})
	require.NoError(t, err, "Arbor's own machinery reaches an internal root")
	assert.Equal(t, "b", rootNamed(t, e, res.Session.EntryAgent))
}

// A15 (a finding past §4; §3.6), restated: rpg's huddle is an instanced
// root (one per role); r2 runs a release exposing it. A session opened at
// huddle must not have the table as its entry. Its entry is that root,
// which has no row before an instance opens: "".
func TestASessionOpenedAtAnInstancedRootHasThatRootAsItsEntry(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, rpgManifest)
	_, err := e.putSettings.Do(as(service), envDoc(rpgSettings()))
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(rpgManifest), &m))
	session, _ := m["session"].(map[string]any)
	exposed, _ := session["exposed"].([]any)
	if !containsAny(exposed, "huddle") {
		session["exposed"] = append(exposed, "huddle")
	}
	withHuddle, err := json.Marshal(m)
	require.NoError(t, err)
	e.publishManifest(t, string(withHuddle)) // r2
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "rpg", Root: "huddle"})
	require.NoError(t, err)
	assert.NotEqual(t, res.Roots["table"], res.Session.EntryAgent, "opened at huddle, the session's entry is the table")
	assert.Empty(t, res.Session.EntryAgent, "an instanced root has no row yet")
}

func containsAny(list []any, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// A16 (a finding past §4, the successor's re-draw; §3.7 and A1), restated:
// a successor never continues on a revision that does not expose its
// predecessor's root to its creator. A session opened through the ingress
// prod (fixed on r4) at b ends naming a successor after prod is fixed on
// r3 (b internal). The successor is given up (auth.forbidden), or opens on
// a revision exposing b, talking to b's root.
func TestASuccessorNeverContinuesOnARevisionNotExposingItsRoot(t *testing.T) {
	e := newDuo(t, true)
	e.duoIngress(t, "prod", fixedOn(4))
	first, err := duoRoomThrough(e, "prod", "b", "den")
	require.NoError(t, err)
	e.duoIngress(t, "prod", fixedOn(3))
	endDuo(t, e, first)
	next, err := e.successors().Do(context.Background(), owedSuccessor(t, e, first.Session.ID))
	if err != nil {
		assert.True(t, usecase.SuccessorGivenUp(err), "%v", err)
		return
	}
	assert.True(t, duoExposes(t, e, next.Revision, "b"), "the successor continues at b on r%d, which does not expose b", next.Revision)
	assert.Equal(t, "b", rootNamed(t, e, next.EntryAgent))
}

// A17 (a finding past §4; §3.5 and §3.7), restated: a schedule fired into
// a partition's running session reaches the root it names. A session
// opened at a runs in room den on r4; a schedule posting to b fires into
// den, through latest.
func TestAScheduleFiredAtARootReachesThatRoot(t *testing.T) {
	e := newDuo(t, true)
	first, err := duoRoom(e, "a", "den")
	require.NoError(t, err)
	tick := domain.Schedule{App: "duo", Name: "tick", Root: "b", Partition: "den", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text": "tick"}`), Armed: true}
	res, err := e.fireSchedule().Do(context.Background(), tick, time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC), "")
	require.NoError(t, err)
	require.False(t, res.Opened, "under one it reaches the running session")
	require.Equal(t, first.Session.ID, res.Session.ID)
	assert.Equal(t, "b", rootNamed(t, e, res.AgentID), "a schedule naming b posts to b's root")
}
