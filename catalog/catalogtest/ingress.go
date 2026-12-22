package catalogtest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Ingresses (docs/2026-10-23-design-ingress.md §3.2, §5): an app's named bindings to
// the outside world, one per (app, name), beside the revisions, each move
// logged; latest is the store's own, written with the app's first
// revision on every path that mints one, and never deleted.

func prodIngress() catalog.Ingress {
	return catalog.Ingress{App: "care", Name: "prod",
		Target: catalog.IngressTarget{Kind: catalog.IngressSplit,
			Split: []catalog.IngressShare{{Revision: 13, Weight: 10}, {Label: "stable", Weight: 90}}},
		Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example/care", Credential: "secret:care-hook",
			Headers: map[string]string{"X-Tenant": "acme"}, Types: []string{"reply"}},
		Public: true, Note: "ramp r13", UpdatedBy: "op-1", UpdatedAt: T0}
}

// ingressRows is app's ingresses and the length of each one's log, as one
// comparable text.
func ingressRows(t *testing.T, s catalog.Store, app string) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder
	ins, err := s.ListIngresses(ctx, app)
	require.NoError(t, err)
	for _, in := range ins {
		log, err := s.IngressLog(ctx, app, in.Name)
		require.NoError(t, err)
		target := in.Target.Kind + ":"
		switch in.Target.Kind {
		case catalog.IngressLabel:
			target += in.Target.Label
		case catalog.IngressRevision:
			target += catalog.RevisionName(in.Target.Revision)
		default:
			for _, sh := range in.Target.Split {
				target += fmt.Sprintf("%s=%d,", catalog.IngressRef{Revision: sh.Revision, Label: sh.Label}, sh.Weight)
			}
		}
		fmt.Fprintf(&b, "ingress %s %s kind=%s outbound=%t public=%t log=%d\n", in.Name, target, in.Kind, in.Outbound != nil, in.Public, len(log))
	}
	return b.String()
}

// testIngresses: an ingress never put is not_found.ingress; a put one
// reads back normalized (its kind written in, http); putting again
// replaces it whole; ingresses are per app and per name; what is stored is
// the store's own.
func testIngresses(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.GetIngress(ctx, "care", "prod")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "%v", err)

	require.NoError(t, s.PutIngress(ctx, prodIngress()))
	got, err := s.GetIngress(ctx, "care", "prod")
	require.NoError(t, err)
	assert.Equal(t, prodIngress().Normalized(), got)
	assert.Equal(t, catalog.IngressHTTP, got.Kind, "the kind written in")
	require.NotNil(t, got.Outbound)
	assert.Equal(t, "secret:care-hook", got.Outbound.Credential, "the outbound target as put")

	fixed := catalog.Ingress{App: "care", Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 12},
		UpdatedBy: "op-2", UpdatedAt: T0.Add(time.Minute)}
	require.NoError(t, s.PutIngress(ctx, fixed), "an ingress is replaced whole")
	got, err = s.GetIngress(ctx, "care", "prod")
	require.NoError(t, err)
	assert.Equal(t, fixed.Normalized(), got)
	assert.Nil(t, got.Outbound, "an ingress that pushes nothing reads back without a target")
	assert.Empty(t, got.Target.Split)
	assert.False(t, got.Public)

	_, err = s.GetIngress(ctx, "care", "dev")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "ingresses are per name: %v", err)
	_, err = s.GetIngress(ctx, "sales", "prod")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "ingresses are per app: %v", err)

	mine := prodIngress()
	mine.Name = "dev"
	require.NoError(t, s.PutIngress(ctx, mine))
	mine.Target.Split[0].Weight = 99
	mine.Outbound.Headers["X-Tenant"] = "x"
	got, err = s.GetIngress(ctx, "care", "dev")
	require.NoError(t, err)
	assert.Equal(t, 10, got.Target.Split[0].Weight, "a caller's later edit of what it put never reaches the store")
	assert.Equal(t, "acme", got.Outbound.Headers["X-Tenant"])
	got.Target.Split[0].Weight = 98
	again, err := s.GetIngress(ctx, "care", "dev")
	require.NoError(t, err)
	assert.Equal(t, 10, again.Target.Split[0].Weight, "nor of what it read")
}

// testIngressRefusals: a malformed ingress is req.invalid.ingress with its
// fields; latest moved off its label, off http or given an outbound
// target is conflict.ingress_system; neither writes anything. latest made private is
// a put like any other.
func testIngressRefusals(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	bad := prodIngress()
	bad.Target.Split[0].Weight = 20
	bad.Kind = "sms"
	bad.Outbound.Credential = "a-literal-key"
	err := s.PutIngress(ctx, bad)
	require.True(t, domain.HasCode(err, catalog.CodeInvalidIngress), "%v", err)
	assert.Equal(t, []string{"target.split", "kind", "outbound.credential"}, detailFields(err))
	assert.False(t, domain.IsRetryable(err))

	moved := catalog.LatestIngress("care", "op-1", T0)
	moved.Target = catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 3}
	err = s.PutIngress(ctx, moved)
	require.True(t, domain.HasCode(err, catalog.CodeIngressSystem), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	pushing := catalog.LatestIngress("care", "op-1", T0)
	pushing.Outbound = &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example/x"}
	err = s.PutIngress(ctx, pushing)
	require.True(t, domain.HasCode(err, catalog.CodeIngressSystem), "latest pushes nothing: %v", err)
	assert.Equal(t, []string{"outbound"}, detailFields(err))
	assert.Empty(t, ingressRows(t, s, "care"), "refused: nothing written")

	private := catalog.LatestIngress("care", "op-1", T0)
	private.Public = false
	require.NoError(t, s.PutIngress(ctx, private))
	got, err := s.GetIngress(ctx, "care", catalog.IngressLatest)
	require.NoError(t, err)
	assert.False(t, got.Public)
}

// testListIngresses: ingresses list by app then name, filter by app, and
// an app with none is an empty list.
func testListIngresses(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	ins, err := s.ListIngresses(ctx, "care")
	require.NoError(t, err)
	assert.NotNil(t, ins)
	assert.Empty(t, ins)

	for _, k := range []struct{ app, name string }{{"care", "prod"}, {"sales", "prod"}, {"care", "dev"}} {
		in := prodIngress()
		in.App, in.Name = k.app, k.name
		require.NoError(t, s.PutIngress(ctx, in))
	}
	ins, err = s.ListIngresses(ctx, "")
	require.NoError(t, err)
	require.Len(t, ins, 3)
	assert.Equal(t, []string{"care/dev", "care/prod", "sales/prod"},
		[]string{ins[0].App + "/" + ins[0].Name, ins[1].App + "/" + ins[1].Name, ins[2].App + "/" + ins[2].Name}, "ordered by app, then name")
	want := prodIngress().Normalized()
	want.Name = "dev"
	assert.Equal(t, want, ins[0], "listed whole")
	ins, err = s.ListIngresses(ctx, "care")
	require.NoError(t, err)
	assert.Len(t, ins, 2)
}

// testDeleteIngress: deleting removes the one ingress and reports whether
// it was set; latest is refused whether it is set or not.
func testDeleteIngress(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutIngress(ctx, prodIngress()))
	dev := prodIngress()
	dev.Name = "dev"
	require.NoError(t, s.PutIngress(ctx, dev))

	deleted, err := s.DeleteIngress(ctx, "care", "prod", "op-2", T0.Add(time.Hour))
	require.NoError(t, err)
	assert.True(t, deleted)
	_, err = s.GetIngress(ctx, "care", "prod")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "%v", err)
	deleted, err = s.DeleteIngress(ctx, "care", "prod", "op-2", T0.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, deleted, "an ingress not set is no error")
	_, err = s.GetIngress(ctx, "care", "dev")
	assert.NoError(t, err, "the other ingress stays")

	_, err = s.DeleteIngress(ctx, "care", catalog.IngressLatest, "op-2", T0)
	assert.True(t, domain.HasCode(err, catalog.CodeIngressSystem), "latest, unset, is still the system's: %v", err)
	Publish(t, s, "care", raw(`{"app":"care"}`), []byte("js"))
	_, err = s.DeleteIngress(ctx, "care", catalog.IngressLatest, "op-2", T0)
	require.True(t, domain.HasCode(err, catalog.CodeIngressSystem), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	_, err = s.GetIngress(ctx, "care", catalog.IngressLatest)
	assert.NoError(t, err, "latest stays")
}

// testIngressLog: every put that changes what an ingress says appends one
// row (before, after, by, at; seq from 1); a put of the same thing, by
// anyone at any time, appends none; a delete appends one with no after;
// the log outlives the delete and a re-creation continues it; logs are per
// ingress.
func testIngressLog(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	log, err := s.IngressLog(ctx, "care", "prod")
	require.NoError(t, err)
	assert.NotNil(t, log)
	assert.Empty(t, log, "an ingress never written has an empty log")

	first := prodIngress()
	require.NoError(t, s.PutIngress(ctx, first))
	same := prodIngress()
	same.Kind = catalog.IngressHTTP
	same.UpdatedBy, same.UpdatedAt = "op-9", T0.Add(time.Minute)
	require.NoError(t, s.PutIngress(ctx, same), "the same thing")
	moved := prodIngress()
	moved.Target = catalog.IngressTarget{Kind: catalog.IngressLabel, Label: "stable"}
	moved.UpdatedBy, moved.UpdatedAt = "op-2", T0.Add(2*time.Minute)
	require.NoError(t, s.PutIngress(ctx, moved))
	_, err = s.DeleteIngress(ctx, "care", "prod", "op-3", T0.Add(3*time.Minute))
	require.NoError(t, err)
	again := prodIngress()
	again.UpdatedAt = T0.Add(4 * time.Minute)
	require.NoError(t, s.PutIngress(ctx, again))
	other := prodIngress()
	other.Name = "dev"
	require.NoError(t, s.PutIngress(ctx, other))

	log, err = s.IngressLog(ctx, "care", "prod")
	require.NoError(t, err)
	f, m, a := first.Normalized(), moved.Normalized(), again.Normalized()
	assert.Equal(t, []catalog.IngressMove{
		{App: "care", Name: "prod", Seq: 1, After: &f, By: "op-1", At: T0},
		{App: "care", Name: "prod", Seq: 2, Before: &f, After: &m, By: "op-2", At: T0.Add(2 * time.Minute)},
		{App: "care", Name: "prod", Seq: 3, Before: &m, By: "op-3", At: T0.Add(3 * time.Minute)},
		{App: "care", Name: "prod", Seq: 4, After: &a, By: "op-1", At: T0.Add(4 * time.Minute)},
	}, log, "oldest first; the same put is no row")
	dev, err := s.IngressLog(ctx, "care", "dev")
	require.NoError(t, err)
	assert.Len(t, dev, 1, "logs are per ingress")
	none, err := s.IngressLog(ctx, "sales", "prod")
	require.NoError(t, err)
	assert.Empty(t, none, "and per app")
}

// testLatestWithTheFirstRevision: the first revision an app gets, on any
// path that mints one, brings latest (following the label latest, of kind
// http, public, stamped with the revision's author and time, one log
// row); later revisions leave it as it is, private included.
func testLatestWithTheFirstRevision(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	check := func(app string, rev catalog.Revision) {
		t.Helper()
		got, err := s.GetIngress(ctx, app, catalog.IngressLatest)
		require.NoError(t, err, app)
		assert.Equal(t, catalog.LatestIngress(app, rev.CreatedBy, rev.CreatedAt), got, app)
		log, err := s.IngressLog(ctx, app, catalog.IngressLatest)
		require.NoError(t, err)
		want := got
		assert.Equal(t, []catalog.IngressMove{{App: app, Name: catalog.IngressLatest, Seq: 1, After: &want, By: rev.CreatedBy, At: rev.CreatedAt}}, log, app)
	}

	// Revisions.CreateRevision (the Publish fixture)
	rev := Publish(t, s, "fixture", raw(`{"app":"fixture"}`), []byte("js"))
	check("fixture", rev)

	// PublishBuild
	p := publishOf("built", "d1", "1.0.0", domain.AppSettings{}, catalog.LabelLatest)
	p.Build.CreatedBy, p.Build.CreatedAt = "op-b", T0.Add(time.Minute)
	pub, err := s.PublishBuild(ctx, p)
	require.NoError(t, err)
	check("built", pub.Revision)
	assert.Equal(t, "op-b", pub.Revision.CreatedBy)

	// ReviseRelease, on an app whose release has no revision yet
	_, _, err = s.PutBuild(ctx, appBuild("revised", "d1"))
	require.NoError(t, err)
	_, err = s.CreateRelease(ctx, catalog.Release{App: "revised", Version: "1.0.0", Digest: "d1", CreatedAt: T0})
	require.NoError(t, err)
	assert.Empty(t, ingressRows(t, s, "revised"), "a release alone brings no ingress")
	rp, err := s.ReviseRelease(ctx, reviseOf("revised", "1.0.0", domain.AppSettings{}, catalog.LabelLatest))
	require.NoError(t, err)
	check("revised", rp.Revision)

	// PublishDraft, the app's first revision
	_, _, err = s.PutBuild(ctx, appBuild("drafted", "d1"))
	require.NoError(t, err)
	_, err = s.CreateRelease(ctx, catalog.Release{App: "drafted", Version: "1.0.0", Digest: "d1", CreatedAt: T0})
	require.NoError(t, err)
	_, err = s.PutDraft(ctx, draftOf("drafted", 0, 0, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}}))
	require.NoError(t, err)
	dr, err := s.PublishDraft(ctx, publishCmd(t, s, "drafted", "1.0.0"))
	require.NoError(t, err)
	check("drafted", dr)

	// later revisions leave it alone, private included
	private := catalog.LatestIngress("built", "op-p", T0.Add(time.Hour))
	private.Public = false
	require.NoError(t, s.PutIngress(ctx, private))
	_, err = s.PublishBuild(ctx, publishOf("built", "d2", "2.0.0", domain.AppSettings{}, catalog.LabelLatest))
	require.NoError(t, err)
	_, err = s.ReviseRelease(ctx, reviseOf("built", "1.0.0", domain.AppSettings{}, catalog.LabelLatest))
	require.NoError(t, err)
	got, err := s.GetIngress(ctx, "built", catalog.IngressLatest)
	require.NoError(t, err)
	assert.Equal(t, private, got, "the operator's latest stands")
	log, err := s.IngressLog(ctx, "built", catalog.IngressLatest)
	require.NoError(t, err)
	assert.Len(t, log, 2, "the creation and the operator's move")
	Publish(t, s, "fixture", raw(`{"app":"fixture","v":2}`), []byte("js"))
	check("fixture", rev)
}

// testPublishDraftIngresses: a published draft's ingresses are written
// after its label moves, one log row each that changed, stamped with the
// publisher and the publish's time; an ingress the draft does not name
// stays; one it stages unchanged is no row; nil deletes; a refused
// publish writes none.
func testPublishDraftIngresses(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	r1 := draftApp(t, s, "care")
	kept := prodIngress()
	kept.Name = "side"
	require.NoError(t, s.PutIngress(ctx, kept))
	gone := prodIngress()
	gone.Name = "gone"
	require.NoError(t, s.PutIngress(ctx, gone))
	unchanged := prodIngress()
	unchanged.Name = "same"
	require.NoError(t, s.PutIngress(ctx, unchanged))

	d := draftOf("care", 0, r1.Number, domain.AppSettings{})
	d.Labels = map[string]int{"stable": r1.Number}
	front := catalog.Ingress{Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: "stable"}, Public: true}
	private := catalog.LatestIngress("", "", time.Time{})
	private.Public = false
	same := unchanged
	same.UpdatedBy = "someone else"
	d.Ingresses = map[string]*catalog.Ingress{"front": &front, catalog.IngressLatest: &private, "gone": nil, "same": &same}
	_, err := s.PutDraft(ctx, d)
	require.NoError(t, err)
	stored, err := s.GetDraft(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, d.Ingresses, stored.Ingresses, "the draft keeps its ingresses, nil included")

	before := draftState(t, s, "care")
	_, err = s.PublishDraft(ctx, publishCmd(t, s, "care", "9.0.0"))
	require.True(t, domain.HasCode(err, "not_found.release"), "%v", err)
	assert.Equal(t, before, draftState(t, s, "care"), "refused: no ingress written")

	_, err = s.PublishDraft(ctx, publishCmd(t, s, "care", r1.ReleaseVersion))
	require.NoError(t, err)
	at := T0.Add(time.Hour)
	got, err := s.GetIngress(ctx, "care", "front")
	require.NoError(t, err)
	want := catalog.Ingress{App: "care", Name: "front", Target: front.Target, Kind: catalog.IngressHTTP, Public: true, UpdatedBy: "op-1", UpdatedAt: at}
	assert.Equal(t, want, got, "the draft's ingress, the key its name, stamped by the publish")
	log, err := s.IngressLog(ctx, "care", "front")
	require.NoError(t, err)
	assert.Equal(t, []catalog.IngressMove{{App: "care", Name: "front", Seq: 1, After: &want, By: "op-1", At: at}}, log)

	latest, err := s.GetIngress(ctx, "care", catalog.IngressLatest)
	require.NoError(t, err)
	assert.False(t, latest.Public, "latest made private")
	log, err = s.IngressLog(ctx, "care", catalog.IngressLatest)
	require.NoError(t, err)
	require.Len(t, log, 2)
	assert.True(t, log[1].Before.Public)
	assert.False(t, log[1].After.Public)

	_, err = s.GetIngress(ctx, "care", "gone")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "nil deletes: %v", err)
	log, err = s.IngressLog(ctx, "care", "gone")
	require.NoError(t, err)
	require.Len(t, log, 2)
	assert.Nil(t, log[1].After)
	assert.Equal(t, "op-1", log[1].By)

	log, err = s.IngressLog(ctx, "care", "same")
	require.NoError(t, err)
	assert.Len(t, log, 1, "an ingress staged as it stands is no row")
	side, err := s.GetIngress(ctx, "care", "side")
	require.NoError(t, err)
	assert.Equal(t, kept.Normalized(), side, "an ingress the draft does not name stays")
	l, err := s.GetLabel(ctx, "care", "stable")
	require.NoError(t, err)
	assert.Equal(t, r1.Number, l.Revision, "beside the label moves")
}

// testPublishDraftIngressRefusals: a draft deleting latest, retargeting
// it, or staging a malformed ingress is refused (req.invalid.draft, one
// detail each under ingresses.<name>.), and writes nothing.
func testPublishDraftIngressRefusals(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	r1 := draftApp(t, s, "care")
	moved := catalog.LatestIngress("care", "", time.Time{})
	moved.Outbound = &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example/x"}
	bad := catalog.Ingress{Target: catalog.IngressTarget{Kind: catalog.IngressRevision}}
	d := draftOf("care", 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}})
	for name, tc := range map[string]struct {
		ingresses map[string]*catalog.Ingress
		fields    []string
	}{
		"delete latest":  {map[string]*catalog.Ingress{catalog.IngressLatest: nil}, []string{"ingresses.latest"}},
		"latest pushing": {map[string]*catalog.Ingress{catalog.IngressLatest: &moved}, []string{"ingresses.latest.outbound"}},
		"malformed":      {map[string]*catalog.Ingress{"prod": &bad}, []string{"ingresses.prod.target.revision"}},
	} {
		d.Ingresses = tc.ingresses
		_, err := s.PutDraft(ctx, d)
		require.NoError(t, err)
		before := draftState(t, s, "care")
		_, err = s.PublishDraft(ctx, publishCmd(t, s, "care", r1.ReleaseVersion))
		require.True(t, domain.HasCode(err, catalog.CodeInvalidDraft), "%s: %v", name, err)
		assert.Equal(t, tc.fields, detailFields(err), name)
		assert.Equal(t, before, draftState(t, s, "care"), "%s: nothing written", name)
	}
}
