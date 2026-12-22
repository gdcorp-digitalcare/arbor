package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// putCare stores settings for care as the service identity.
// putCare puts settings and publishes them as a revision of the release
// latest runs (env.revise): sessions take a revision's settings, never the
// live record (model.md §6).
func (e *env) putCare(t *testing.T, s domain.AppSettings) usecase.PutAppSettingsResult {
	t.Helper()
	stored, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, stored.App)
	return stored
}

// pinnedBesideSources is a session's params without the plan's sources
// (domain.PlanSources), which it checks: the digest of the settings
// document the session's revision snapshots, no base model and no
// provider (these sessions' plans read neither).
func (e *env) pinnedBesideSources(t *testing.T, ses domain.Session) string {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(ses.Params, &fields))
	var src domain.PlanSources
	require.NoError(t, json.Unmarshal(fields["sources"], &src))
	rev, err := e.cat.GetRevision(context.Background(), ses.App, ses.Revision)
	require.NoError(t, err)
	settings := rev.Settings
	if !rev.HasSettings() {
		m, err := domain.ManifestOf(ses)
		require.NoError(t, err)
		settings = catalog.DefaultSettings(ses.App, m)
	}
	assert.Equal(t, domain.PlanSources{Settings: domain.SettingsDigest(settings)}, src, "the plan's sources: the document's digest")
	delete(fields, "sources")
	out, err := json.Marshal(fields)
	require.NoError(t, err)
	return string(out)
}

func httpModule(t *testing.T, a domain.Agent) (domain.HTTPConfig, bool) {
	t.Helper()
	cfg, ok, err := domain.ModuleConfig[domain.HTTPConfig](a.Modules, domain.ModuleHTTP)
	require.NoError(t, err)
	return cfg, ok
}

func TestCreateSession_FromSettings(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	s := careSettings()
	s.Vars["EXTRA"] = "not declared by the bundle"
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{
		App:    "care",
		Params: json.RawMessage(`{"customer_id": "c-42", "vip": true, "attempts": 2}`),
		Labels: map[string]string{"correlation_id": "abc"},
	})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	ses := res.Session
	oneID, twoID := res.Roots["one"], res.Roots["two"]

	// The session pins the settings' declared vars, the caller's inputs, and
	// the settings' lifetime per agent, and which audiences may self-join
	// which participant role (the exposed root's gate, the implicit principal
	// role).
	assert.JSONEq(t, `{
	  "vars": {"FRONT_PROMPT": "Be brief.", "TONE": "warm"},
	  "inputs": {"customer_id": "c-42", "vip": true, "attempts": 2},
	  "lifetimes": {"one": {"max": "2h0m0s"}, "two": {"max": "2h0m0s"}},
	  "roles": {"user": ["anonymous", "customer"]},
	  "anonymous": true
	}`, e.pinnedBesideSources(t, ses))
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(ses.Params, &params))
	assert.Equal(t, map[string]string{"FRONT_PROMPT": "Be brief.", "TONE": "warm"}, params.Vars, "undeclared vars are not pinned")
	assert.Equal(t, map[string]string{"correlation_id": "abc", domain.LabelIngress: "latest"}, ses.Labels, "the caller's, and the ingress it came through")

	// The exposed root carries the http module; the internal root does not.
	one, err := e.coord.GetAgent(context.Background(), oneID)
	require.NoError(t, err)
	cfg, ok := httpModule(t, one)
	require.True(t, ok, "the exposed root")
	assert.Equal(t, domain.HTTPConfig{Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}}, cfg)
	assert.True(t, domain.IsExposed(one))
	two, err := e.coord.GetAgent(context.Background(), twoID)
	require.NoError(t, err)
	assert.False(t, domain.IsExposed(two), "internal: no http module")
	w, ok, err := domain.ModuleConfig[domain.WiretapConfig](two.Modules, domain.ModuleWiretap)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, oneID, w.Source, "bundle wiring still resolved")

	// Grants: the creator's session-wide defaults and voice on the entry
	// root; then, for an app with no participants section, the same for the
	// implicit role the creator joined as (p1), its voice on each exposed
	// root whose gate admits it (docs/2026-11-06-design-exposure.md D1).
	assert.Equal(t, []domain.Grant{
		{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"},
			Actions: []domain.Action{domain.ActionRead, domain.ActionTerminate}},
		{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"},
			Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: oneID},
		{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "user"},
			Actions: []domain.Action{domain.ActionRead, domain.ActionTerminate}},
		{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "user"},
			Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: oneID},
	}, ses.Grants)
	assert.Equal(t, []domain.Participant{{ID: "p1", Role: "user", Subject: "cust-1", Audience: domain.AudienceCustomer, JoinedAt: T0}}, ses.Participants)
	assert.True(t, holds(ses, customer).Reaches(domain.ActionPost, domain.AgentByID(oneID)))
	assert.False(t, holds(ses, customer).Reaches(domain.ActionPost, domain.AgentByID(twoID)), "two is internal: no grant reaches it")
	assert.True(t, holds(ses, customer).Reaches(domain.ActionRead, domain.AgentByID("")))
	assert.False(t, holds(ses, employee).Reaches(domain.ActionTail, domain.AgentByID(oneID)), "no audience grant: the configuration's grants are gone")
	assert.False(t, holds(ses, employee).Reaches(domain.ActionRead, domain.AgentByID("")))
	assert.Empty(t, res.Token)

	// The app-wide lifetime beats the bundle's lifetime module and is
	// stamped on the rows so the runtime reads the same policy.
	assert.Equal(t, T0.Add(2*time.Hour), one.MaxLifetimeAt)
	assert.Equal(t, T0.Add(2*time.Hour), two.MaxLifetimeAt)
	life, err := domain.LifetimeOf(two)
	require.NoError(t, err)
	assert.Equal(t, domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour), OnCrash: domain.CrashRetry, MaxRetries: 3, RetryWakes: 5}, life)

	// Boot messages as ever.
	for _, id := range res.Roots {
		require.Len(t, e.dueFor(t, id), 1)
	}
}

func TestCreateSession_SettingsAnonymousCreatorGetsToken(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	e.putCare(t, careSettings())

	res, err := e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	assert.Equal(t, "tok-"+res.Session.ID, res.Token)
	holder := domain.Identity{Subject: domain.SessionTokenSubject(res.Session.ID), Audience: domain.AudienceAnonymous}
	assert.True(t, holds(res.Session, holder).Reaches(domain.ActionPost, domain.AgentByID(res.Roots["one"])))
	assert.True(t, holds(res.Session, holder).Reaches(domain.ActionTerminate, domain.AgentByID("")))
	assert.False(t, holds(res.Session, domain.Anonymous()).Reaches(domain.ActionPost, domain.AgentByID(res.Roots["one"])))
}

func TestCreateSession_SettingsRoleMapAdmits(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	s := careSettings()
	s.Roles = map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}
	e.putCare(t, s)

	inputs := json.RawMessage(`{"customer_id": "c-1"}`)
	_, err := e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care", Params: inputs})
	assert.Equal(t, domain.CodeUnauthenticated, domain.CodeOf(err), "anonymous on a customers-only app")
	assert.Empty(t, e.tokens.minted)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care", Params: inputs})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "an identity the role map does not admit")
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: inputs})
	assert.NoError(t, err)
}

func TestCreateSession_LifetimePrecedence(t *testing.T) {
	inputs := json.RawMessage(`{"customer_id": "c-1"}`)
	lifetimeOf := func(t *testing.T, e *env, id string) (time.Time, domain.LifetimeConfig) {
		t.Helper()
		a, err := e.coord.GetAgent(context.Background(), id)
		require.NoError(t, err)
		life, err := domain.LifetimeOf(a)
		require.NoError(t, err)
		return a.MaxLifetimeAt, life
	}

	// Per-agent tuning beats the app-wide setting.
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	s := careSettings()
	s.Actors = map[string]domain.ActorTuning{"two": {Lifetime: &domain.LifetimeConfig{Max: domain.Duration(30 * time.Minute), OnCrash: domain.CrashPark}}}
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: inputs})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	at, life := lifetimeOf(t, e, res.Roots["one"])
	assert.Equal(t, T0.Add(2*time.Hour), at, "one: app-wide")
	assert.Equal(t, domain.CrashRetry, life.OnCrash)
	at, life = lifetimeOf(t, e, res.Roots["two"])
	assert.Equal(t, T0.Add(30*time.Minute), at, "two: per-agent")
	assert.Equal(t, domain.CrashPark, life.OnCrash)
	assert.Equal(t, 3, life.MaxRetries, "unset fields take the defaults")

	// No settings lifetime at all: the bundle's module, else the default.
	e = newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	s = careSettings()
	s.Lifetime = nil
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: inputs})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	at, _ = lifetimeOf(t, e, res.Roots["one"])
	assert.Equal(t, T0.Add(6*time.Hour), at, "one: platform default")
	at, _ = lifetimeOf(t, e, res.Roots["two"])
	assert.Equal(t, T0.Add(10*time.Minute), at, "two: the bundle's lifetime module")
}

func TestCreateSession_InputsValidated(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	e.putCare(t, careSettings())

	codesOf := func(err error) []string {
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
		var got []string
		for _, d := range domain.As(err).Details {
			got = append(got, d.Field+":"+d.Code)
		}
		return got
	}

	// Every violation together, keys in order, missing required last.
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{
	  "vip": "maybe", "attempts": 1234, "tenant": "acme", "nested": {"a": 1}, "customer_id": 7
	}`)})
	assert.Equal(t, []string{
		"inputs.attempts:max_length",
		"inputs.customer_id:pattern",
		"inputs.nested:format.scalar",
		"inputs.tenant:unknown_input",
		"inputs.vip:format.boolean",
	}, codesOf(err))
	assert.Empty(t, e.tokens.minted)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	assert.Equal(t, []string{"inputs.customer_id:required"}, codesOf(err), "no inputs at all")
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": null}`)})
	assert.Equal(t, []string{"inputs.customer_id:empty_value"}, codesOf(err), "null is not a value")

	// Scalars of the matching JSON type pass: strings, booleans, integers.
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-9", "vip": false, "attempts": 12}`)})
	require.NoError(t, err)
	assert.JSONEq(t, `{"vars": {"FRONT_PROMPT": "Be brief.", "TONE": "warm"}, "inputs": {"customer_id": "c-9", "vip": false, "attempts": 12}, "lifetimes": {"one": {"max": "2h0m0s"}, "two": {"max": "2h0m0s"}}, "roles": {"user": ["anonymous", "customer"]}, "anonymous": true}`, e.pinnedBesideSources(t, res.Session))

	// Strings spelled the wire way pass too, as labels do.
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-9", "vip": "true", "attempts": "12"}`)})
	assert.NoError(t, err)

	// Labels are still checked alongside.
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-9"}`), Labels: map[string]string{"channel": "fax"}})
	assert.Equal(t, []string{"labels.channel:enum"}, codesOf(err))
}

func TestCreateSession_SettingsWinOverV1Manifest(t *testing.T) {
	// A v1 manifest (audiences, grants, http on "one" at /chat) with a
	// settings record: settings decide who is admitted (the role map), and
	// the manifest's http module and grants are dropped: "one" is exposed
	// by the session declaration, "two" is not, so it is internal.
	e := newEnv(t)
	e.publishCare(t)
	s := careSettings()
	s.Roles = map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}
	s.Vars = nil
	e.putCare(t, s)

	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "the manifest admits customers; settings do not")

	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	one, err := e.coord.GetAgent(context.Background(), res.Roots["one"])
	require.NoError(t, err)
	cfg, ok := httpModule(t, one)
	require.True(t, ok)
	assert.Equal(t, domain.HTTPConfig{Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}}, cfg, "the bundle's http module is dropped: the exposure is the session declaration's")
	two, err := e.coord.GetAgent(context.Background(), res.Roots["two"])
	require.NoError(t, err)
	assert.False(t, domain.IsExposed(two), "two is internal: exposure is the session declaration's")
	assert.True(t, holds(res.Session, employee).Reaches(domain.ActionPost, domain.AgentByID(res.Roots["one"])))
	other := domain.Identity{Subject: "emp-2", Audience: domain.AudienceEmployee}
	assert.False(t, holds(res.Session, other).Reaches(domain.ActionPost, domain.AgentByID(res.Roots["one"])), "the manifest's grants are ignored")
	assert.JSONEq(t, `{"vars": {}, "inputs": {}, "lifetimes": {"one": {"max": "2h0m0s"}, "two": {"max": "2h0m0s"}}, "roles": {"user": ["employee"]}}`, e.pinnedBesideSources(t, res.Session), "v1 bundles declare no vars or inputs")
}

// A v2 bundle with no settings record runs on the defaults: employees
// only, and the bundle's requirements still hold. A customer is turned
// away before the bundle is looked at; an employee learns what settings
// the bundle needs (here: a required var), refused before any row is
// written, as catalog.CheckCrashRisk's code names (not a state conflict:
// the defaults have simply never carried this var).
func TestCreateSession_NoSettingsAndNoV1Audiences(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))
	assert.Empty(t, e.tokens.minted)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	assert.Equal(t, domain.CodeInvalidSettings, domain.CodeOf(err), "the defaults carry no vars; the bundle requires one")
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "var.FRONT_PROMPT", domain.As(err).Details[0].Field, "the details name what to put")
	assert.Contains(t, domain.As(err).Details[0].Message, "one", "names the agent that reads it")
}

func TestCreateSession_SettingsStaleAgainstBundle(t *testing.T) {
	// Settings were valid for v1; v2 declares a new required var. Session
	// creation refuses rather than running with an unresolved var, before
	// any row is written.
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	e.putCare(t, careSettings())
	v2 := strings.Replace(manifestV2JSON, `"TONE": {"type": "string", "enum": ["warm", "terse"], "default": "warm"}`,
		`"TONE": {"type": "string", "enum": ["warm", "terse"], "default": "warm"}, "SIGNOFF": {"type": "string", "required": true}`, 1)
	e.publishManifest(t, v2)

	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	assert.Equal(t, domain.CodeInvalidSettings, domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "var.SIGNOFF", domain.As(err).Details[0].Field)
}

// K-41: a lifetime is resolved key by key (docs/configuration-model.md §5:
// session, then actor.<name>.<path>, then the document, then the bundle's
// module): settings that give one lifetime key leave the bundle's others
// as the bundle declared them.
func TestCreateSession_ALifetimeKeyFromSettingsKeepsTheBundlesOthers(t *testing.T) {
	inputs := json.RawMessage(`{"customer_id": "c-1"}`)
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON) // "two" declares lifetime {max: 10m}
	s := careSettings()
	s.Lifetime = nil
	s.Actors = map[string]domain.ActorTuning{"two": {Lifetime: &domain.LifetimeConfig{RetryWakes: 2}}}
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: inputs})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	a, err := e.coord.GetAgent(context.Background(), res.Roots["two"])
	require.NoError(t, err)
	life, err := domain.LifetimeOf(a)
	require.NoError(t, err)
	assert.Equal(t, 2, life.RetryWakes, "the key the settings give")
	assert.Equal(t, domain.Duration(10*time.Minute), life.Max, "the bundle's max, which the settings do not give")
	assert.Equal(t, T0.Add(10*time.Minute), a.MaxLifetimeAt)
}

// K-41 (399's read): a lifetime module without a max lives the default
// max, never zero (a root past its lifetime at birth): (a) settings giving
// one key over a bundle that declares no lifetime module, (b) a bundle
// lifetime module without max and no settings.
func TestCreateSession_ALifetimeWithoutAMaxLivesTheDefault(t *testing.T) {
	inputs := json.RawMessage(`{"customer_id": "c-1"}`)
	open := func(t *testing.T, manifest string, s domain.AppSettings) (domain.Agent, domain.Agent) {
		t.Helper()
		e := newEnv(t)
		e.publishManifest(t, manifest)
		e.putCare(t, s)
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: inputs})
		require.NoError(t, err)
		res = e.everyRoot(t, res)
		one, err := e.coord.GetAgent(context.Background(), res.Roots["one"])
		require.NoError(t, err)
		two, err := e.coord.GetAgent(context.Background(), res.Roots["two"])
		require.NoError(t, err)
		return one, two
	}
	def := domain.DefaultLifetime().Max.D()

	s := careSettings()
	s.Lifetime = nil
	s.Actors = map[string]domain.ActorTuning{"one": {Lifetime: &domain.LifetimeConfig{RetryWakes: 2}}}
	one, _ := open(t, manifestV2JSON, s) // "one" declares no lifetime module
	assert.Equal(t, T0.Add(def), one.MaxLifetimeAt, "(a) one settings key, no bundle module: the default max")
	life, err := domain.LifetimeOf(one)
	require.NoError(t, err)
	assert.Equal(t, domain.Duration(def), life.Max)
	assert.Equal(t, 2, life.RetryWakes)

	s = careSettings()
	s.Lifetime = nil
	noMax := strings.Replace(manifestV2JSON, `"lifetime": {"max": "10m"}`, `"lifetime": {"maxRetries": 4}`, 1)
	require.NotEqual(t, manifestV2JSON, noMax)
	_, two := open(t, noMax, s)
	assert.Equal(t, T0.Add(def), two.MaxLifetimeAt, "(b) a bundle lifetime module without max: the default max")
	life, err = domain.LifetimeOf(two)
	require.NoError(t, err)
	assert.Equal(t, 4, life.MaxRetries)
}
