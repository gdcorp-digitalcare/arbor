package arbor_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/credentials/awsfed"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/tooltest"
	"github.com/loaapp/arbor/usecase"
)

// credGateway is a Chat Completions endpoint on loopback that records each
// request's authorization; it streams when asked to.
type credGateway struct {
	*httptest.Server
	mu   sync.Mutex
	auth []string
}

func newCredGateway(t *testing.T) *credGateway {
	g := &credGateway{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.auth = append(g.auth, r.Header.Get("Authorization"))
		g.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"content":"ok"}}]}`+"\n\n"+
				`data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *credGateway) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.auth...)
}

// hostport is the gateway's host:port, as a hosts entry spells it.
func (g *credGateway) hostport() string { return strings.TrimPrefix(g.URL, "http://") }

// credHelper writes a command into dir that prints one token valid an hour,
// and returns its path. A script, run by bash.
func credHelper(t *testing.T, dir, name, token string) string {
	t.Helper()
	bash := tooltest.Path(t, "bash")
	exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	path := filepath.Join(dir, name)
	body := fmt.Sprintf("#!%s\nprintf '{\"token\":\"%s\",\"expires_at\":\"%s\"}'\n", bash, token, exp)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o755))
	return path
}

// sourcesFile writes the node's credential sources file: one exec source
// "gw" running cmd, to hostport, for apps.
func sourcesFile(t *testing.T, path, cmd, hostport string, apps ...string) {
	t.Helper()
	quoted := make([]string, len(apps))
	for i, a := range apps {
		quoted[i] = `"` + a + `"`
	}
	text := fmt.Sprintf("sources:\n  gw:\n    kind: exec\n    hosts: [\"%s\"]\n    apps: [%s]\n    command: [\"%s\"]\n", hostport, strings.Join(quoted, ", "), cmd)
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func credCfg(execDir, sources string, logs io.Writer) arbor.Config {
	cfg := arbor.Config{InMemory: true, Secret: "test-secret", NodeID: "node-cred", LeaseTTL: 5 * time.Second, Behavior: "script",
		Model: "m", ModelAPI: "chat", ModelBaseURL: "http://scripted.invalid", CredentialExecDir: execDir, CredentialSources: sources}
	if logs != nil {
		cfg.LogWriter = logs
	}
	return cfg
}

func credNode(t *testing.T, execDir, sources string, logs io.Writer) *arbor.App {
	return arbortest.BootApp(t, credCfg(execDir, sources, logs))
}

func operator() context.Context {
	return domain.WithIdentity(context.Background(), domain.ServiceIdentity("ci"))
}

// envDoc is the care app's environment document: a model role that sends the
// credential in its header.
func envDoc(base string) domain.AppSettings {
	s := settings
	s.Models = map[string]domain.ModelConfig{"front": {Model: "m", API: "chat", BaseURL: base,
		Headers: map[string]string{"Authorization": "Bearer ${credential:gw}"}}}
	return s
}

func putEnv(a *arbor.App, s domain.AppSettings) error {
	_, err := a.PutAppSettings.Do(operator(), usecase.PutSettingsOf(catalog.SettingsEnvironment, s))
	return err
}

func askModel(a *arbor.App, app string, c domain.ModelConfig) error {
	p, err := a.Engine.Models.ForIn(context.Background(), domain.SecretContext{App: app}, c)
	if err != nil {
		return err
	}
	_, _, err = model.Collect(p.Generate(context.Background(), model.Request{Model: "m", Items: []domain.Item{domain.UserText("hi")}}))
	return err
}

func detailCodes(err error) string {
	var out []string
	if e := domain.As(err); e != nil {
		for _, d := range e.Details {
			out = append(out, d.Field+":"+d.Code)
		}
	}
	return strings.Join(out, " ")
}

// The operator's file defines an exec source under the node's allowed
// directory; the app's model header names it; the gateway sees the token the
// command printed, and the cache serves the second call.
func TestAModelHeaderCarriesTheTokenAnExecSourceMints(t *testing.T) {
	dir := t.TempDir()
	g := newCredGateway(t)
	file := filepath.Join(t.TempDir(), "sources.yaml")
	sourcesFile(t, file, credHelper(t, dir, "mint", "tok-ROOT-31"), g.hostport(), "care")
	a := credNode(t, dir, file, nil)
	s := envDoc(g.URL)
	require.NoError(t, putEnv(a, s))
	require.NoError(t, askModel(a, "care", s.Models["front"]))
	require.NoError(t, askModel(a, "care", s.Models["front"]))
	assert.Equal(t, []string{"Bearer tok-ROOT-31", "Bearer tok-ROOT-31"}, g.seen())
}

// An app's settings, written by anyone with settings:write (a coding agent's
// draft included), cannot declare a source: where the node's identity goes
// and what the node runs are the operator's file's.
func TestAnAppSettingCannotDeclareASource(t *testing.T) {
	g := newCredGateway(t)
	a := credNode(t, t.TempDir(), "", nil)
	doc := fmt.Sprintf(`{"name":"care","role":{"user":["customer"]},"credential":{"x":{"kind":"client_credentials","hosts":["%s"],"apps":["care"],"audience":"a"}},
		"model":{"front":{"model":"m","api":"chat","base_url":%q,"headers":{"Authorization":"Bearer ${credential:x}"}}}}`, g.hostport(), g.URL)
	_, err := a.PutAppSettings.Do(operator(), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsEnvironment, Doc: []byte(doc)})
	require.Error(t, err, "the key is not one of the configuration's")
	// and a header naming a source the node does not define is refused too
	err = putEnv(a, envDoc(g.URL))
	require.Error(t, err)
	assert.Contains(t, detailCodes(err), "credential_source")
}

// A header names a source the node defines and whose apps list the app: at
// the write, and again at use after the file changes.
func TestAnAppOutsideTheSourcesAppsIsRefusedAtTheWriteAndAtUse(t *testing.T) {
	dir := t.TempDir()
	g := newCredGateway(t)
	file := filepath.Join(t.TempDir(), "sources.yaml")
	cmd := credHelper(t, dir, "mint", "tok-apps")
	sourcesFile(t, file, cmd, g.hostport(), "billing")
	a := credNode(t, dir, file, nil)
	s := envDoc(g.URL)
	err := putEnv(a, s)
	require.Error(t, err)
	assert.Contains(t, detailCodes(err), "credential_apps", "refused at the write")

	sourcesFile(t, file, cmd, g.hostport(), "care")
	require.NoError(t, a.CredentialSources.Reload(context.Background()))
	require.NoError(t, putEnv(a, s))
	require.NoError(t, askModel(a, "care", s.Models["front"]))

	sourcesFile(t, file, cmd, g.hostport(), "billing") // the operator takes the app out
	require.NoError(t, a.CredentialSources.Reload(context.Background()))
	err = askModel(a, "care", s.Models["front"])
	require.Error(t, err, "refused at use, the stored setting notwithstanding")
	assert.True(t, domain.HasCode(err, domain.CodeCredentialApp), "%v", err)
	assert.Len(t, g.seen(), 1, "the gateway saw no second request")
}

func TestTheExecKindNeedsTheNodesDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "sources.yaml")
	sourcesFile(t, file, credHelper(t, dir, "mint", "tok-x"), "127.0.0.1:9", "care")
	_, err := arbor.Build(context.Background(), credCfg("", file, nil))
	require.Error(t, err, "a file naming exec refuses the boot of a node without --credential-exec-dir")
	assert.Contains(t, detailCodes(err), "exec_disabled")
}

// A bad file refuses the boot; a bad reload keeps the sources there and says
// which keys were wrong, never a value.
func TestABadFileRefusesTheBootAndABadReloadKeepsTheSources(t *testing.T) {
	dir := t.TempDir()
	g := newCredGateway(t)
	file := filepath.Join(t.TempDir(), "sources.yaml")
	require.NoError(t, os.WriteFile(file, []byte("sources:\n  gw: {kind: exec, hosts: [x], apps: ['*'], command: [/x]}\n"), 0o600))
	_, err := arbor.Build(context.Background(), credCfg(dir, file, nil))
	require.Error(t, err, "'*' is not an app")
	require.NoError(t, os.WriteFile(file, []byte("sources: [not, a, map]\n"), 0o600))
	_, err = arbor.Build(context.Background(), credCfg(dir, file, nil))
	require.Error(t, err)

	var logs syncBuffer
	sourcesFile(t, file, credHelper(t, dir, "mint", "tok-keep"), g.hostport(), "care")
	a := credNode(t, dir, file, &logs)
	s := envDoc(g.URL)
	require.NoError(t, putEnv(a, s))
	require.NoError(t, askModel(a, "care", s.Models["front"]))

	require.NoError(t, os.WriteFile(file, []byte("sources:\n  gw:\n    kind: exec\n    hosts: [\"tok LEAK/77\"]\n    apps: [care]\n    command: [\"/tok-LEAK-78\"]\n"), 0o600))
	err = a.CredentialSources.Reload(context.Background())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "LEAK")
	require.NoError(t, askModel(a, "care", s.Models["front"]), "the previous set stays")
	assert.Contains(t, logs.String(), "the previous sources stay")
	assert.NotContains(t, logs.String(), "LEAK", "the log names keys, never values")
}

// A, then B, then A again: each answers with its own token, and the third call
// does not meet the source closed when A was replaced.
func TestAReloadFromAToBAndBackToAServesEachItsOwnToken(t *testing.T) {
	dir := t.TempDir()
	g := newCredGateway(t)
	cmdA := credHelper(t, dir, "mint-a", "tok-A")
	cmdB := credHelper(t, dir, "mint-b", "tok-B")
	file := filepath.Join(t.TempDir(), "sources.yaml")
	sourcesFile(t, file, cmdA, g.hostport(), "care")
	a := credNode(t, dir, file, nil)
	s := envDoc(g.URL)
	require.NoError(t, putEnv(a, s))
	ctx := context.Background()
	for _, cmd := range []string{cmdA, cmdB, cmdA, cmdA} {
		sourcesFile(t, file, cmd, g.hostport(), "care")
		require.NoError(t, a.CredentialSources.Reload(ctx))
		require.NoError(t, askModel(a, "care", s.Models["front"]))
	}
	assert.Equal(t, []string{"Bearer tok-A", "Bearer tok-B", "Bearer tok-A", "Bearer tok-A"}, g.seen())
}

func TestAClientCredentialsSourceNeedsTheNodesIssuer(t *testing.T) {
	g := newCredGateway(t)
	file := filepath.Join(t.TempDir(), "sources.yaml")
	require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf("sources:\n  gw:\n    kind: client_credentials\n    hosts: [\"%s\"]\n    apps: [care]\n    audience: gateway\n", g.hostport())), 0o600))
	a := credNode(t, "", file, nil)
	s := envDoc(g.URL)
	require.NoError(t, putEnv(a, s))
	err := askModel(a, "care", s.Models["front"])
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeTokenSource), "%v", err)
	assert.Empty(t, g.seen())
}

func TestTheNodesOwnModelHeadersTakeNoCredentialReference(t *testing.T) {
	cfg := credCfg("", "", nil)
	cfg.Behavior = "echo"
	cfg.ModelHeaders = map[string]string{"Authorization": "Bearer ${credential:gw}"}
	_, err := arbor.Build(context.Background(), cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--model-header")
}

// recordingSink keeps every exchange the node records, as JSON.
type recordingSink struct {
	mu   sync.Mutex
	text []string
}

func (s *recordingSink) Record(_ context.Context, x *domain.Exchange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.text = append(s.text, fmt.Sprintf("%+v %s %s", *x, x.Request, x.Response))
	return nil
}

// A whole turn through the node, the model answering from a gateway that
// needs the credential: the gateway sees the planted token, and it is in no
// exchange the recorder is handed, no span attribute, no log record, no log
// line and no error text.
func TestAPlantedTokenIsInNoExchangeSpanOrLog(t *testing.T) {
	const planted = "tok-PLANTED-9f3a"
	dir := t.TempDir()
	g := newCredGateway(t)
	file := filepath.Join(t.TempDir(), "sources.yaml")
	sourcesFile(t, file, credHelper(t, dir, "mint", planted), g.hostport(), "seed-labels")
	var logs syncBuffer
	sink := &recordingSink{}
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) {
		c.CredentialExecDir, c.CredentialSources, c.LogWriter = dir, file, &logs
	}), arbortest.WithArborOptions(arbor.WithExchangeSink(sink)),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("unused") }))
	app := n.PublishDir("examples/seed/03-labels")
	s, err := arbor.ReadSettingsFile("examples/seed/03-labels/settings.yaml")
	require.NoError(t, err)
	s.Model = &domain.ModelConfig{Model: "m", API: "chat", BaseURL: g.URL, Headers: map[string]string{"Authorization": "Bearer ${credential:gw}"}}
	n.PutSettings(s)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	n.Say(ses.Session.ID, "front", "hi", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, ses.Roots["front"])) == 1 })

	require.NotEmpty(t, g.seen())
	assert.Equal(t, "Bearer "+planted, g.seen()[0], "the gateway got the token")
	sink.mu.Lock()
	require.NotEmpty(t, sink.text, "the real exchange recorder saw the call")
	for _, x := range sink.text {
		assert.NotContains(t, x, planted)
	}
	sink.mu.Unlock()
	spans := n.App.Telemetry.Store().Spans(telemetry.Query{})
	require.NotEmpty(t, spans)
	for _, sp := range spans {
		assert.NotContains(t, fmt.Sprintf("%+v", sp), planted)
	}
	for _, l := range n.App.Telemetry.Store().Logs(telemetry.Query{}) {
		assert.NotContains(t, fmt.Sprintf("%+v", l), planted)
	}
	assert.NotContains(t, logs.String(), planted)
}

// stsStandIn is an STS endpoint on loopback that answers GetWebIdentityToken
// with a JWT-shaped token valid an hour, recording the request's form.
type stsStandIn struct {
	*httptest.Server
	mu    sync.Mutex
	forms []url.Values
	auth  []string
	token string
}

func newSTSStandIn(t *testing.T, token string) *stsStandIn {
	s := &stsStandIn{token: token}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		s.mu.Lock()
		s.forms = append(s.forms, form)
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/xml")
		_, _ = fmt.Fprintf(w, `<GetWebIdentityTokenResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetWebIdentityTokenResult><WebIdentityToken>%s</WebIdentityToken><Expiration>%s</Expiration></GetWebIdentityTokenResult><ResponseMetadata><RequestId>r</RequestId></ResponseMetadata></GetWebIdentityTokenResponse>`,
			s.token, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *stsStandIn) requests() ([]url.Values, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]url.Values(nil), s.forms...), append([]string(nil), s.auth...)
}

func awsSourcesFile(t *testing.T, path, hostport, extra string) {
	t.Helper()
	text := fmt.Sprintf("sources:\n  gw:\n    kind: aws_web_identity\n    hosts: [\"%s\"]\n    apps: [care]\n    audiences: [\"https://gw.example.com\"]\n%s", hostport, extra)
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func staticAWSConfig(region string) awsfed.Loader {
	return func(context.Context) (aws.Config, error) {
		return aws.Config{Region: region, Credentials: awscreds.NewStaticCredentialsProvider("AKIDEXAMPLE", "SECRETEXAMPLE", "")}, nil
	}
}

// The node's file defines an aws_web_identity source; the app's model header
// names it; the gateway receives the JWT STS issued, the request to STS is
// GetWebIdentityToken for the file's audiences, and the cache serves the
// second call.
func TestAModelHeaderCarriesTheJWTSTSIssues(t *testing.T) {
	g := newCredGateway(t)
	sts := newSTSStandIn(t, "eyJhbGciOiJFUzM4NCJ9.eyJhdWQiOiJ4In0.c2ln-PLANTED-JWT")
	file := filepath.Join(t.TempDir(), "sources.yaml")
	awsSourcesFile(t, file, g.hostport(), "    signing_algorithm: RS256\n    duration: 20m\n")
	var logs syncBuffer
	a := arbortest.BootApp(t, credCfg("", file, &logs), arbor.WithAWSFederation(staticAWSConfig("us-east-1"), sts.URL))
	s := envDoc(g.URL)
	require.NoError(t, putEnv(a, s))
	require.NoError(t, askModel(a, "care", s.Models["front"]))
	require.NoError(t, askModel(a, "care", s.Models["front"]))
	assert.Equal(t, []string{"Bearer eyJhbGciOiJFUzM4NCJ9.eyJhdWQiOiJ4In0.c2ln-PLANTED-JWT", "Bearer eyJhbGciOiJFUzM4NCJ9.eyJhdWQiOiJ4In0.c2ln-PLANTED-JWT"}, g.seen())
	forms, auth := sts.requests()
	require.Len(t, forms, 1, "the second call is served from the cache")
	assert.Equal(t, "GetWebIdentityToken", forms[0].Get("Action"))
	assert.Equal(t, "https://gw.example.com", forms[0].Get("Audience.member.1"))
	assert.Equal(t, "RS256", forms[0].Get("SigningAlgorithm"))
	assert.Equal(t, "1200", forms[0].Get("DurationSeconds"))
	assert.Contains(t, auth[0], "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/")
	assert.NotContains(t, logs.String(), "PLANTED-JWT")
}

// The kind is the operator's file's like the others: a bad declaration
// refuses the boot, naming the key.
func TestAnAWSSourceWithoutAudiencesRefusesTheBoot(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sources.yaml")
	require.NoError(t, os.WriteFile(file, []byte("sources:\n  gw:\n    kind: aws_web_identity\n    hosts: [\"gw.example.com\"]\n    apps: [care]\n"), 0o600))
	_, err := arbor.Build(context.Background(), credCfg("", file, nil))
	require.Error(t, err)
	assert.Contains(t, detailCodes(err), "sources.gw.audiences:range")
}

// A node with no AWS credentials boots; the source fails when a token is
// first asked for, as unavailable.credential_source, and says nothing of the
// AWS configuration.
func TestAnAWSSourceOnANodeWithoutCredentialsFailsAtUse(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "aws")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_REGION", "AWS_DEFAULT_REGION"} {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_CONFIG_FILE", empty)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", empty)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	g := newCredGateway(t)
	file := filepath.Join(t.TempDir(), "sources.yaml")
	awsSourcesFile(t, file, g.hostport(), "    region: us-east-1\n")
	a := arbortest.BootApp(t, credCfg("", file, nil))
	s := envDoc(g.URL)
	require.NoError(t, putEnv(a, s))
	err := askModel(a, "care", s.Models["front"])
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
	assert.Empty(t, g.seen(), "no request reached the gateway")
}
