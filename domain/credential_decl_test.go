package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestSplitReferencesKnowsTheCredentialForm(t *testing.T) {
	cases := []struct {
		in   string
		want []domain.TemplatePart
	}{
		{"Bearer ${credential:gw}", []domain.TemplatePart{{Text: "Bearer "}, {Text: "${credential:gw}", Credential: "gw"}}},
		{"${credential:gw}", []domain.TemplatePart{{Text: "${credential:gw}", Credential: "gw"}}},
		{"${HOME}-${credential:a_b-1}!", []domain.TemplatePart{{Ref: true, Text: "${HOME}"}, {Text: "-"}, {Text: "${credential:a_b-1}", Credential: "a_b-1"}, {Text: "!"}}},
		// not the form: a name with a space, a capital, a placeholder, empty, no closing brace
		{"${credential:Bad}", []domain.TemplatePart{{Text: "${credential:Bad}"}}},
		{"${credential:a b}", []domain.TemplatePart{{Text: "${credential:a b}"}}},
		{"${credential:}", []domain.TemplatePart{{Text: "${credential:}"}}},
		{"${credential:gw", []domain.TemplatePart{{Text: "${credential:gw"}}},
		// a secret reference is one reference whole, whatever it holds
		{"secret:x${credential:gw}", []domain.TemplatePart{{Ref: true, Text: "secret:x${credential:gw}"}}},
	}
	for _, c := range cases {
		got := domain.SplitReferences(c.in)
		assert.Equal(t, c.want, got, c.in)
		var joined strings.Builder
		for _, p := range got {
			joined.WriteString(p.Text)
		}
		assert.Equal(t, c.in, joined.String(), "joining the texts gives the value back")
	}
}

// ${credential:x} is never handed to the resolver the environment's own
// ${NAME} goes to, and the resolved parts keep it for the request path.
func TestACredentialReferenceNeverReachesTheResolver(t *testing.T) {
	var asked []string
	resolve := func(ref string) (string, error) { asked = append(asked, ref); return "R(" + ref + ")", nil }
	got, err := domain.ResolveTemplate("a ${credential:gw} ${HOME} {app}", domain.SecretContext{App: "support"}, resolve)
	require.NoError(t, err)
	assert.Equal(t, []string{"${HOME}"}, asked)
	assert.Equal(t, "a ${credential:gw} R(${HOME}) support", got, "left as written, for the request path")

	parts, err := domain.ResolveTemplateParts("Bearer ${credential:gw}/{app}", domain.SecretContext{App: "support"}, resolve)
	require.NoError(t, err)
	assert.Equal(t, []domain.TemplatePart{{Text: "Bearer "}, {Text: "${credential:gw}", Credential: "gw"}, {Text: "/support"}}, parts)
}

func TestCredentialReferencesAreNotEnvironmentReferences(t *testing.T) {
	p, err := domain.NewEnvRefPolicy("", "")
	require.NoError(t, err)
	assert.Empty(t, domain.EnvRefDetails(p, "model.fast.headers.authorization", "Bearer ${credential:gw}"))
}

func TestACredentialNameTakesNoPlaceholder(t *testing.T) {
	for _, v := range []string{"${credential:{app}}", "${credential:x{partition}}", "${credential:}", "${credential:A}"} {
		ds := domain.HeaderPlaceholderDetails("model", map[string]string{"authorization": v})
		require.NotEmpty(t, ds, v)
		assert.Equal(t, "model.headers.authorization", ds[0].Field)
	}
	assert.Empty(t, domain.HeaderPlaceholderDetails("model", map[string]string{"authorization": "Bearer ${credential:gw}", "x": "{app}"}))
}

func validExec() domain.CredentialDecl {
	return domain.CredentialDecl{Kind: domain.CredentialKindExec, Hosts: []string{"gw.example.com"}, Apps: []string{"support"}, Command: []string{"/opt/creds/mint", "--gw"}}
}

func TestCredentialDeclValidation(t *testing.T) {
	ok := validExec()
	require.NoError(t, ok.Validate("sources.gw"))
	ten := domain.Duration(10 * time.Second)
	ok.Timeout, ok.MaxOutput, ok.Env = &ten, 1024, []string{"GW_TOKEN"}
	ok.Hosts = []string{"gw.example.com:8443", "[::1]:9000", "127.0.0.1"}
	require.NoError(t, ok.Validate("sources.gw"))
	cc := domain.CredentialDecl{Kind: domain.CredentialKindClientCredentials, Hosts: []string{"gw.example.com"}, Apps: []string{"support"}, Audience: "gateway", Scope: "models:call", PerApp: true}
	require.NoError(t, cc.Validate("sources.cc"))

	big := domain.Duration(61 * time.Second)
	bad := map[string]func(d *domain.CredentialDecl){
		"sources.gw.kind":       func(d *domain.CredentialDecl) { d.Kind = "" },
		"sources.gw.hosts":      func(d *domain.CredentialDecl) { d.Hosts = nil },
		"sources.gw.hosts[0]":   func(d *domain.CredentialDecl) { d.Hosts = []string{"https://gw.example.com"} },
		"sources.gw.apps":       func(d *domain.CredentialDecl) { d.Apps = nil },
		"sources.gw.apps[0]":    func(d *domain.CredentialDecl) { d.Apps = []string{"*"} },
		"sources.gw.command":    func(d *domain.CredentialDecl) { d.Command = nil },
		"sources.gw.timeout":    func(d *domain.CredentialDecl) { d.Timeout = &big },
		"sources.gw.max_output": func(d *domain.CredentialDecl) { d.MaxOutput = 64*1024 + 1 },
		"sources.gw.env[0]":     func(d *domain.CredentialDecl) { d.Env = []string{"A=B"} },
		"sources.gw.audience":   func(d *domain.CredentialDecl) { d.Audience = "x" },
	}
	for field, mut := range bad {
		d := validExec()
		mut(&d)
		err := d.Validate("sources.gw")
		require.Error(t, err, field)
		assert.Contains(t, detailFields(err), field)
	}
	for _, h := range []string{"gw.example.com:0", "gw.example.com:99999", "gw.example.com:x", "a b", "gw.example.com/x"} {
		d := validExec()
		d.Hosts = []string{h}
		require.Error(t, d.Validate("sources.gw"), h)
	}
	for field, d := range map[string]domain.CredentialDecl{
		"relative":    {Kind: domain.CredentialKindExec, Hosts: []string{"h"}, Apps: []string{"support"}, Command: []string{"relative/mint"}},
		"cc audience": {Kind: domain.CredentialKindClientCredentials, Hosts: []string{"h"}, Apps: []string{"support"}},
		"cc command":  {Kind: domain.CredentialKindClientCredentials, Hosts: []string{"h"}, Apps: []string{"support"}, Audience: "a", Command: []string{"/x"}},
	} {
		require.Error(t, d.Validate("sources.gw"), field)
	}
	assert.True(t, domain.ValidCredentialName("gw"))
	assert.False(t, domain.ValidCredentialName("Gw"))
	require.Error(t, domain.ValidateCredentialSources(map[string]domain.CredentialDecl{"Bad": validExec()}))
	require.NoError(t, domain.ValidateCredentialSources(map[string]domain.CredentialDecl{"gw": validExec()}))
}

func TestACredentialDeclSaysWhereItMayBeSent(t *testing.T) {
	d := validExec()
	d.Hosts = []string{"GW.example.com", "gw.example.com:8443", "127.0.0.1:9100", "localhost"}
	allow := func(scheme, host, port string) bool { _, ok := d.AllowsRequest(scheme, host, port); return ok }
	assert.True(t, allow("https", "gw.example.com", ""))
	assert.True(t, allow("https", "GW.EXAMPLE.COM", "443"))
	assert.True(t, allow("https", "gw.example.com", "8443"))
	assert.False(t, allow("https", "gw.example.com", "9443"), "the port is matched too")
	assert.False(t, allow("https", "evil.example.com", ""))
	assert.False(t, allow("https", "", ""))
	assert.False(t, allow("http", "gw.example.com", ""), "http is refused for a host that is not loopback")
	assert.False(t, allow("http", "gw.example.com", "8443"))
	assert.True(t, allow("http", "127.0.0.1", "9100"), "http to loopback, its port listed")
	assert.False(t, allow("http", "127.0.0.1", "9101"))
	assert.False(t, allow("http", "localhost", ""), "localhost is listed at 443, not 80")
	assert.False(t, allow("ftp", "127.0.0.1", "9100"))
	assert.True(t, d.AllowsApp("support"))
	assert.False(t, d.AllowsApp("billing"))
	assert.False(t, d.AllowsApp(""))
	d.Apps = []string{"*"}
	assert.False(t, d.AllowsApp("support"), "* is not a name")
}

type rules map[string][]string

func (r rules) CredentialApps(name string) ([]string, bool) { a, ok := r[name]; return a, ok }

func settingsWith(model domain.ModelConfig) domain.AppSettings {
	s := domain.AppSettings{App: "support", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}
	s.Models = map[string]domain.ModelConfig{"fast": model}
	return s
}

func TestACredentialReferenceIsWrittenOnlyInAModelHeader(t *testing.T) {
	hdr := func(v string) domain.ModelConfig {
		return domain.ModelConfig{Model: "m", API: "chat", Headers: map[string]string{"authorization": v}}
	}
	w := domain.KernelSettings().WithCredentialRules(rules{"gw": {"support"}})
	require.NoError(t, domain.ValidateSettingsShape(settingsWith(hdr("Bearer ${credential:gw}"))))
	assert.Empty(t, w.CredentialRefDetails(settingsWith(hdr("Bearer ${credential:gw}"))))

	m := hdr("x")
	m.APIKey = "${credential:gw}"
	err := domain.ValidateSettingsShape(settingsWith(m))
	require.Error(t, err)
	assert.Contains(t, detailFields(err), "model.fast.api_key")
	m = hdr("x")
	m.BaseURL = "https://${credential:gw}.example.com"
	err = domain.ValidateSettingsShape(settingsWith(m))
	require.Error(t, err)
	assert.Contains(t, detailFields(err), "model.fast.base_url")
	s := settingsWith(hdr("x"))
	s.Vars = map[string]string{"X": "${credential:gw}"}
	err = domain.ValidateSettingsShape(s)
	require.Error(t, err)
	assert.Contains(t, detailFields(err), "var.X")
	s = settingsWith(hdr("x"))
	s.Model = &domain.ModelConfig{Model: "m", API: "chat", Headers: map[string]string{"a": "${credential:gw}"}}
	s.Actors = map[string]domain.ActorTuning{"w": {Model: &domain.ModelConfig{Headers: map[string]string{"a": "${credential:gw}"}}}}
	require.NoError(t, domain.ValidateSettingsShape(s))
}

func TestAHeaderNamesASourceTheNodeDefinesAndAdmitsTheApp(t *testing.T) {
	hdr := domain.ModelConfig{Model: "m", API: "chat", Headers: map[string]string{"authorization": "Bearer ${credential:gw}"}}
	s := settingsWith(hdr)

	none := domain.KernelSettings()
	ds := none.CredentialRefDetails(s)
	require.NotEmpty(t, ds, "a walk with no sources defines none")
	assert.Equal(t, "model.fast.headers.authorization", ds[0].Field)
	assert.Equal(t, "credential_source", ds[0].Code)

	other := domain.KernelSettings().WithCredentialRules(rules{"gw": {"billing"}})
	ds = other.CredentialRefDetails(s)
	require.NotEmpty(t, ds)
	assert.Equal(t, "credential_apps", ds[0].Code)

	ok := domain.KernelSettings().WithCredentialRules(rules{"gw": {"support"}})
	assert.Empty(t, ok.CredentialRefDetails(s))

	// a document alone has no app: the apps rule waits for the merged settings
	doc := s
	doc.App = ""
	assert.Empty(t, other.CredentialRefDetails(doc))
	assert.NotEmpty(t, none.CredentialRefDetails(doc))
}

func TestCredentialKeysAreNotSettings(t *testing.T) {
	_, ok := domain.KernelSettings().KeyPolicy("credential.gw.hosts")
	assert.False(t, ok, "a credential source is the node's, never a key of an app's configuration")
}

func validAWS() domain.CredentialDecl {
	return domain.CredentialDecl{Kind: domain.CredentialKindAWSWebIdentity, Hosts: []string{"gw.example.com"}, Apps: []string{"support"},
		Audiences: []string{"https://gw.example.com"}}
}

func TestAnAWSWebIdentityDeclarationIsChecked(t *testing.T) {
	require.NoError(t, validAWS().Validate("sources.gw"))
	full := validAWS()
	d := domain.Duration(90 * time.Second)
	full.SigningAlgorithm, full.Duration, full.Region = "RS256", &d, "eu-west-1"
	require.NoError(t, full.Validate("sources.gw"))
	ten := make([]string, 10)
	eleven := make([]string, 11)
	for i := range eleven {
		eleven[i] = "a"
		if i < 10 {
			ten[i] = "a"
		}
	}
	short, long := domain.Duration(59*time.Second), domain.Duration(time.Hour+time.Second)
	atMin, atMax := domain.Duration(60*time.Second), domain.Duration(time.Hour)
	for field, mut := range map[string]func(*domain.CredentialDecl){
		"audiences":         func(d *domain.CredentialDecl) { d.Audiences = nil },
		"audiences[0]":      func(d *domain.CredentialDecl) { d.Audiences = []string{""} },
		"audiences[1]":      func(d *domain.CredentialDecl) { d.Audiences = []string{"a", strings.Repeat("a", 1001)} },
		"signing_algorithm": func(d *domain.CredentialDecl) { d.SigningAlgorithm = "HS256" },
		"duration":          func(d *domain.CredentialDecl) { d.Duration = &short },
		"region":            func(d *domain.CredentialDecl) { d.Region = "aws-global" },
		"command":           func(d *domain.CredentialDecl) { d.Command = []string{"/x"} },
		"audience":          func(d *domain.CredentialDecl) { d.Audience = "a" },
		"hosts":             func(d *domain.CredentialDecl) { d.Hosts = nil },
		"apps":              func(d *domain.CredentialDecl) { d.Apps = nil },
	} {
		d := validAWS()
		mut(&d)
		err := d.Validate("sources.gw")
		require.Error(t, err, field)
		assert.Contains(t, detailFields(err), "sources.gw."+field)
	}
	long2 := validAWS()
	long2.Duration = &long
	require.Error(t, long2.Validate("sources.gw"))
	for _, ok := range []func(*domain.CredentialDecl){
		func(d *domain.CredentialDecl) { d.Audiences = ten },
		func(d *domain.CredentialDecl) { d.Audiences = []string{strings.Repeat("a", 1000)} },
		func(d *domain.CredentialDecl) { d.Duration = &atMin },
		func(d *domain.CredentialDecl) { d.Duration = &atMax },
		func(d *domain.CredentialDecl) { d.SigningAlgorithm = "ES384" },
	} {
		d := validAWS()
		ok(&d)
		require.NoError(t, d.Validate("sources.gw"))
	}
	d11 := validAWS()
	d11.Audiences = eleven
	require.Error(t, d11.Validate("sources.gw"))
	// the aws fields belong to the aws kind alone
	for name, d := range map[string]domain.CredentialDecl{
		"exec":   {Kind: domain.CredentialKindExec, Hosts: []string{"h"}, Apps: []string{"support"}, Command: []string{"/x"}, Audiences: []string{"a"}},
		"exec 2": {Kind: domain.CredentialKindExec, Hosts: []string{"h"}, Apps: []string{"support"}, Command: []string{"/x"}, Region: "us-east-1"},
		"cc":     {Kind: domain.CredentialKindClientCredentials, Hosts: []string{"h"}, Apps: []string{"support"}, Audience: "a", SigningAlgorithm: "ES384"},
	} {
		require.Error(t, d.Validate("sources.gw"), name)
	}
}
