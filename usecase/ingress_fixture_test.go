package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The ingress verification's fixture (docs/2026-10-23-design-ingress.md §4,
// docs/2026-10-23-report-ingress-verification.md), restated over exposure
// (docs/2026-11-06-design-exposure.md): "Same app, two roots, each reached from
// outside, pointing to different versions; one version might not have the
// other root exposed."
//
// The session declaration exposes the roots (D3), so a revision reaches
// root b from outside when its release exposes it. duo has four
// revisions:
//
//	r1  v1 (root a)        exposes a          no settings (DefaultSettings)
//	r2  v1 (root a)        exposes a          the role map
//	r3  v2 (roots a, b)    exposes a          (the release added root b, internal)
//	r4  v3 (roots a, b)    exposes a and b    (latest)
//
// so r2 and r3 do not expose b and r4 alone does. Every root's gate is the
// one role, user, which the role map gives customers, employees and the
// platform. partitioned puts the app under a partition "room" (mode one,
// taken from the input: the operators below name it).

// duoManifest is duo's manifest with roots and the roots exposed;
// participants is the session declaration's roles' JSON ("" for none: the
// one role is then the implicit user, the principal).
func duoManifest(roots []string, partitioned bool, participants string, exposed ...string) string {
	agents := make([]string, 0, len(roots))
	quoted := make([]string, 0, len(roots))
	for _, r := range roots {
		agents = append(agents, `"`+r+`": {"modules": {}}`)
		quoted = append(quoted, `"`+r+`"`)
	}
	session := map[string]any{"exposed": exposed}
	inputs := ""
	if partitioned {
		inputs = `"inputs": {"room": "string"},`
		session["partition"] = map[string]any{"by": "room", "mode": "one"}
	}
	if participants != "" {
		session["roles"] = json.RawMessage(participants)
	}
	decl, err := json.Marshal(session)
	if err != nil {
		panic(err)
	}
	return `{"app": "duo", "roots": [` + strings.Join(quoted, ", ") + `], "session": ` + string(decl) + `, ` + inputs +
		` "agents": {` + strings.Join(agents, ", ") + `}}`
}

var duoAudiences = []domain.Audience{domain.AudienceCustomer, domain.AudienceEmployee, domain.AudienceService}

func duoAdmits() []domain.Admit {
	out := make([]domain.Admit, 0, len(duoAudiences))
	for _, a := range duoAudiences {
		out = append(out, domain.AdmitAudience(a))
	}
	return out
}

// duoSettings is duo's configuration: the role map (user: customers,
// employees, the platform).
func duoSettings() domain.AppSettings {
	return domain.AppSettings{App: "duo", Roles: map[string][]domain.Admit{"user": duoAdmits()}}
}

// newDuo builds the four revisions above; latest is r4.
func newDuo(t *testing.T, partitioned bool) *env {
	t.Helper()
	ctx := context.Background()
	e := newEnv(t)
	e.publishManifest(t, duoManifest([]string{"a"}, partitioned, "", "a")) // r1
	_, err := e.putSettings.Do(as(service), envDoc(duoSettings()))
	require.NoError(t, err)
	e.revise(t, "duo")                                                               // r2
	e.publishManifest(t, duoManifest([]string{"a", "b"}, partitioned, "", "a"))      // r3
	e.publishManifest(t, duoManifest([]string{"a", "b"}, partitioned, "", "a", "b")) // r4

	l, err := e.cat.GetLabel(ctx, "duo", catalog.LabelLatest)
	require.NoError(t, err)
	require.Equal(t, 4, l.Revision, "latest is r4")
	for n, want := range map[int]bool{2: false, 3: false, 4: true} {
		require.Equal(t, want, duoExposes(t, e, n, "b"), "r%d exposes root b: %v", n, want)
	}
	r3, err := e.cat.GetRevision(ctx, "duo", 3)
	require.NoError(t, err)
	r2, err := e.cat.GetRevision(ctx, "duo", 2)
	require.NoError(t, err)
	require.NotEqual(t, r2.ReleaseVersion, r3.ReleaseVersion, "r3 runs the release that added root b")
	return e
}

// duoExposes reports whether revision n of duo exposes the root named
// (its release's session declaration lists it).
func duoExposes(t *testing.T, e *env, n int, root string) bool {
	t.Helper()
	m, _ := revisionShape(t, e, "duo", n)
	return m.IsExposedRoot(root)
}

// revisionShape is revision n's manifest and the settings it runs.
func revisionShape(t *testing.T, e *env, app string, n int) (domain.Manifest, domain.AppSettings) {
	t.Helper()
	ctx := context.Background()
	rev, err := e.cat.GetRevision(ctx, app, n)
	require.NoError(t, err)
	rel, err := e.cat.GetRelease(ctx, app, rev.ReleaseVersion)
	require.NoError(t, err)
	b, err := e.cat.GetBuild(ctx, app, rel.Digest)
	require.NoError(t, err)
	m, err := domain.ParseManifest(b.Manifest)
	require.NoError(t, err)
	if !rev.HasSettings() {
		return m, catalog.DefaultSettings(app, m)
	}
	return m, rev.Settings
}

// duoIngress puts duo's public ingress name on target.
func (e *env) duoIngress(t *testing.T, name string, target catalog.IngressTarget) {
	t.Helper()
	e.ingress(t, catalog.Ingress{App: "duo", Name: name, Public: true, Target: target})
}

// fixedOn is the target of revision n.
func fixedOn(n int) catalog.IngressTarget {
	return catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: n}
}

// rootNamed is the name of the root agent id is (its definition's).
func rootNamed(t *testing.T, e *env, id string) string {
	t.Helper()
	if id == "" {
		return ""
	}
	return mustAgent(t, e, id).Template()
}

// duoRoom opens duo (partitioned) in room as employee through latest at
// root.
func duoRoom(e *env, root, room string) (usecase.CreateSessionResult, error) {
	return duoRoomThrough(e, "", root, room)
}

// duoRoomThrough opens duo (partitioned) in room as employee through
// ingress at root.
func duoRoomThrough(e *env, ingress, root, room string) (usecase.CreateSessionResult, error) {
	return e.create.Do(as(employee), usecase.CreateSessionCmd{App: "duo", Ingress: ingress, Root: root, Params: json.RawMessage(`{"room": "` + room + `"}`)})
}

// endDuo ends a duo session the way its entry root ends it naming a
// successor (endWith), the other root killed first so the entry's close
// is the session's.
func endDuo(t *testing.T, e *env, res usecase.CreateSessionResult) {
	t.Helper()
	for _, id := range res.Roots {
		if id != res.Session.EntryAgent {
			_, err := e.coord.KillSubtree(context.Background(), id, e.clock.Now())
			require.NoError(t, err)
		}
	}
	endWith(t, e, res.Session.ID, `{"status":"succeeded","successor":{}}`)
}
