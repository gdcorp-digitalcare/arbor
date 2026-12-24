package awsfed_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/credentials"
	"github.com/loaapp/arbor/credentials/awsfed"
	"github.com/loaapp/arbor/credentials/credentialstest"
	"github.com/loaapp/arbor/domain"
)

// fakeSTS is an STS endpoint in process, speaking the query protocol: it
// records each request's form and answers GetWebIdentityToken from what a
// test set.
type fakeSTS struct {
	*httptest.Server
	clock *credentialstest.ManualClock

	mu       sync.Mutex
	reqs     []fakeReq
	token    string // "": a different one for each request
	life     time.Duration
	failNext *fakeFail
	down     bool
	issued   bool
	hold     chan struct{}
	started  chan struct{}
}

type fakeReq struct {
	Form url.Values
	Auth string
}

type fakeFail struct {
	status  int
	code    string
	message string
}

func newFakeSTS(t *testing.T, clock *credentialstest.ManualClock) *fakeSTS {
	f := &fakeSTS{clock: clock, life: 15 * time.Minute}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeSTS) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	f.mu.Lock()
	f.reqs = append(f.reqs, fakeReq{Form: form, Auth: r.Header.Get("Authorization")})
	n := len(f.reqs)
	hold, started := f.hold, f.started
	fail := f.failNext
	f.failNext = nil
	if f.down && fail == nil {
		fail = &fakeFail{status: 503, code: "ServiceUnavailable", message: "down"}
	}
	token, life, issued := f.token, f.life, f.issued
	if f.issued {
		f.issued, f.token, f.life = false, "", 15*time.Minute // an issued token serves one request
	}
	f.mu.Unlock()
	if token == "" && !issued {
		token = fmt.Sprintf("hdr.payload.sig%d", n)
	}
	if hold != nil {
		select {
		case <-started:
		default:
			close(started)
		}
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	w.Header().Set("Content-Type", "text/xml")
	if fail != nil {
		w.WriteHeader(fail.status)
		_, _ = fmt.Fprintf(w, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>req-1</RequestId></ErrorResponse>`, fail.code, xmlText(fail.message))
		return
	}
	exp := f.clock.Now().Add(life).UTC().Format(time.RFC3339)
	_, _ = fmt.Fprintf(w, `<GetWebIdentityTokenResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetWebIdentityTokenResult><WebIdentityToken>%s</WebIdentityToken><Expiration>%s</Expiration></GetWebIdentityTokenResult><ResponseMetadata><RequestId>req-1</RequestId></ResponseMetadata></GetWebIdentityTokenResponse>`, xmlText(token), exp)
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (f *fakeSTS) requests() []fakeReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeReq(nil), f.reqs...)
}

func (f *fakeSTS) set(token string, life time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token, f.life, f.issued = token, life, true
}

func (f *fakeSTS) fail(status int, code, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext = &fakeFail{status, code, message}
}

func (f *fakeSTS) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func staticAWS(region string) awsfed.Loader {
	return func(context.Context) (aws.Config, error) {
		return aws.Config{Region: region, Credentials: awscreds.NewStaticCredentialsProvider("AKIDEXAMPLE", "SECRETEXAMPLE", "")}, nil
	}
}

func newSource(t *testing.T, f *fakeSTS, mod func(*awsfed.Config)) *awsfed.Source {
	t.Helper()
	cfg := awsfed.Config{Audience: []string{"https://gw.example.com"}, AWS: staticAWS("us-east-1"), BaseEndpoint: f.URL}
	if mod != nil {
		mod(&cfg)
	}
	s, err := awsfed.New(cfg)
	require.NoError(t, err)
	return s
}

func TestTheRequestIsGetWebIdentityTokenSignedWithTheNodesCredentials(t *testing.T) {
	clock := credentialstest.NewManualClock()
	f := newFakeSTS(t, clock)
	f.set("aaa.bbb.ccc", 10*time.Minute)
	s := newSource(t, f, func(c *awsfed.Config) {
		c.Audience = []string{"https://gw.example.com", "second"}
		c.SigningAlgorithm = "RS256"
		c.Duration = 20 * time.Minute
	})
	tok, err := s.Fetch(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	assert.Equal(t, "aaa.bbb.ccc", tok.Value)
	assert.Equal(t, clock.Now().Add(10*time.Minute), tok.ExpiresAt)

	reqs := f.requests()
	require.Len(t, reqs, 1)
	form := reqs[0].Form
	assert.Equal(t, "GetWebIdentityToken", form.Get("Action"))
	assert.Equal(t, "https://gw.example.com", form.Get("Audience.member.1"))
	assert.Equal(t, "second", form.Get("Audience.member.2"))
	assert.Empty(t, form.Get("Audience.member.3"))
	assert.Equal(t, "RS256", form.Get("SigningAlgorithm"))
	assert.Equal(t, "1200", form.Get("DurationSeconds"))
	for _, unused := range []string{"Tags.member.1.Key", "SubjectMode", "Scope", "TokenType"} {
		assert.Empty(t, form.Get(unused), unused)
	}
	assert.Regexp(t, `^AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/\d{8}/us-east-1/sts/aws4_request, SignedHeaders=.*Signature=[0-9a-f]{64}$`, reqs[0].Auth, "SigV4 with the node's key, for the Regional STS")
}

func TestTheDefaultsAreES384AndFifteenMinutes(t *testing.T) {
	f := newFakeSTS(t, credentialstest.NewManualClock())
	_, err := newSource(t, f, nil).Fetch(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	form := f.requests()[0].Form
	assert.Equal(t, "ES384", form.Get("SigningAlgorithm"))
	assert.Equal(t, "900", form.Get("DurationSeconds"))
}

func TestTheDurationIsClamped(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Second:      "60",
		59 * time.Second: "60",
		60 * time.Second: "60",
		time.Hour:        "3600",
		2 * time.Hour:    "3600",
		3 * time.Minute:  "180",
	} {
		f := newFakeSTS(t, credentialstest.NewManualClock())
		_, err := newSource(t, f, func(c *awsfed.Config) { c.Duration = d }).Fetch(context.Background(), domain.SecretContext{})
		require.NoError(t, err)
		assert.Equal(t, want, f.requests()[0].Form.Get("DurationSeconds"), d.String())
	}
}

func TestAShortLifeStillPassesTheSourcesValidation(t *testing.T) {
	clock := credentialstest.NewManualClock()
	f := newFakeSTS(t, clock)
	f.set("a.b.c", 60*time.Second)
	src := credentials.New(credentials.Config{Name: "aws", Clock: clock, Fetch: newSource(t, f, func(c *awsfed.Config) { c.Duration = 60 * time.Second }).Fetch})
	defer src.Close()
	tok, err := src.Credential(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	assert.Equal(t, "a.b.c", tok.Value)
}

func TestAudienceBoundsAndAlgorithmAreChecked(t *testing.T) {
	ten := make([]string, 10)
	eleven := make([]string, 11)
	for i := range eleven {
		eleven[i] = "a"
		if i < 10 {
			ten[i] = "a"
		}
	}
	for name, tc := range map[string]struct {
		mod func(*awsfed.Config)
		ok  bool
	}{
		"none":         {func(c *awsfed.Config) { c.Audience = nil }, false},
		"one empty":    {func(c *awsfed.Config) { c.Audience = []string{""} }, false},
		"too long":     {func(c *awsfed.Config) { c.Audience = []string{strings.Repeat("a", 1001)} }, false},
		"the longest":  {func(c *awsfed.Config) { c.Audience = []string{strings.Repeat("a", 1000)} }, true},
		"ten":          {func(c *awsfed.Config) { c.Audience = ten }, true},
		"eleven":       {func(c *awsfed.Config) { c.Audience = eleven }, false},
		"bad alg":      {func(c *awsfed.Config) { c.SigningAlgorithm = "HS256" }, false},
		"RS256":        {func(c *awsfed.Config) { c.SigningAlgorithm = "RS256" }, true},
		"bad region":   {func(c *awsfed.Config) { c.Region = "Mars" }, false},
		"global alias": {func(c *awsfed.Config) { c.Region = "aws-global" }, false},
		"a region":     {func(c *awsfed.Config) { c.Region = "eu-west-3" }, true},
		"global url":   {func(c *awsfed.Config) { c.BaseEndpoint = "https://sts.amazonaws.com" }, false},
		"global url 2": {func(c *awsfed.Config) { c.BaseEndpoint = "https://STS.amazonaws.com/" }, false},
	} {
		cfg := awsfed.Config{Audience: []string{"a"}, AWS: staticAWS("us-east-1")}
		tc.mod(&cfg)
		_, err := awsfed.New(cfg)
		if tc.ok {
			assert.NoError(t, err, name)
		} else {
			assert.Error(t, err, name)
		}
	}
}

func TestARegionIsRequiredAndTheGlobalEndpointIsNeverUsed(t *testing.T) {
	f := newFakeSTS(t, credentialstest.NewManualClock())
	t.Run("none anywhere", func(t *testing.T) {
		s := newSource(t, f, func(c *awsfed.Config) { c.AWS = staticAWS("") })
		_, err := s.Fetch(context.Background(), domain.SecretContext{})
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeCredentialRefused), "%v", err)
		assert.Contains(t, err.Error(), "Region")
		assert.Empty(t, f.requests(), "no request is made without a Region")
	})
	t.Run("the node's configuration names the global endpoint", func(t *testing.T) {
		s := newSource(t, f, func(c *awsfed.Config) { c.AWS = staticAWS("aws-global") })
		_, err := s.Fetch(context.Background(), domain.SecretContext{})
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeCredentialRefused), "%v", err)
		assert.Empty(t, f.requests())
	})
	t.Run("the source's region wins and signs the request", func(t *testing.T) {
		s := newSource(t, f, func(c *awsfed.Config) { c.AWS = staticAWS(""); c.Region = "eu-west-1" })
		_, err := s.Fetch(context.Background(), domain.SecretContext{})
		require.NoError(t, err)
		assert.Contains(t, f.requests()[0].Auth, "/eu-west-1/sts/aws4_request")
	})
}

func TestTheAWSConfigurationIsLoadedOnFirstUseNotAtNew(t *testing.T) {
	f := newFakeSTS(t, credentialstest.NewManualClock())
	calls := 0
	fail := errors.New("no credentials: SECRET-PATH-/home/x/.aws")
	var logs bytes.Buffer
	s, err := awsfed.New(awsfed.Config{Audience: []string{"a"}, BaseEndpoint: f.URL,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		AWS: func(ctx context.Context) (aws.Config, error) {
			calls++
			if fail != nil {
				return aws.Config{}, fail
			}
			return staticAWS("us-east-1")(ctx)
		}})
	require.NoError(t, err)
	assert.Zero(t, calls, "New loads nothing")
	_, err = s.Fetch(context.Background(), domain.SecretContext{})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.NotContains(t, err.Error()+logs.String(), "SECRET-PATH", "the AWS configuration's own error does not leak")
	fail = nil
	_, err = s.Fetch(context.Background(), domain.SecretContext{})
	require.NoError(t, err, "a later call loads it again")
	_, err = s.Fetch(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	assert.Equal(t, 2, calls, "and keeps the client once built")
}

func TestEachAWSErrorIsMapped(t *testing.T) {
	for name, tc := range map[string]struct {
		status    int
		code      string
		want      string
		retryable bool
		reasonHas string
		detail    string
	}{
		"federation disabled":  {403, "OutboundWebIdentityFederationDisabled", domain.CodeCredentialRefused, false, "enable-outbound-web-identity-federation", "outbound_federation_disabled"},
		"with the exception":   {403, "OutboundWebIdentityFederationDisabledException", domain.CodeCredentialRefused, false, "enable-outbound-web-identity-federation", "outbound_federation_disabled"},
		"access denied":        {403, "AccessDenied", domain.CodeCredentialRefused, false, "sts:GetWebIdentityToken", "access_denied"},
		"session escalation":   {403, "SessionDurationEscalation", domain.CodeCredentialRefused, false, "lower duration", "session_duration_escalation"},
		"payload too large":    {400, "JWTPayloadSizeExceeded", domain.CodeCredentialRefused, false, "", "jwt_payload_size_exceeded"},
		"a validation error":   {400, "ValidationError", domain.CodeCredentialRefused, false, "", ""},
		"throttling":           {400, "Throttling", domain.CodeCredentialSource, true, "", ""},
		"throttling exception": {400, "ThrottlingException", domain.CodeCredentialSource, true, "", ""},
		"429":                  {429, "TooManyRequestsException", domain.CodeCredentialSource, true, "", ""},
		"a 500":                {500, "InternalFailure", domain.CodeCredentialSource, true, "", ""},
		"a 503":                {503, "ServiceUnavailable", domain.CodeCredentialSource, true, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeSTS(t, credentialstest.NewManualClock())
			var logs bytes.Buffer
			s := newSource(t, f, func(c *awsfed.Config) { c.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
			f.fail(tc.status, tc.code, "arn:aws:iam::123456789012:role/PLANTED-ARN is not authorized")
			_, err := s.Fetch(context.Background(), domain.SecretContext{})
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, tc.want), "%s: %v", tc.code, err)
			assert.Equal(t, tc.retryable, domain.IsRetryable(err), tc.code)
			assert.Contains(t, domain.As(err).Reason, tc.reasonHas)
			if tc.detail != "" {
				assert.Equal(t, tc.detail, domain.As(err).Details[0].Code)
			}
			assert.Len(t, f.requests(), 1, "one attempt: the source backs off, not the SDK")
			assert.NotContains(t, err.Error()+logs.String(), "PLANTED-ARN", "the raw AWS error body is never kept")
			assert.NotContains(t, err.Error(), "123456789012")
		})
	}
}

func TestANetworkFailureIsRetryable(t *testing.T) {
	f := newFakeSTS(t, credentialstest.NewManualClock())
	s := newSource(t, f, nil)
	f.Close()
	_, err := s.Fetch(context.Background(), domain.SecretContext{})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
	assert.True(t, domain.IsRetryable(err))
}

func TestATokenOverTheCapIsAClearErrorNeverCut(t *testing.T) {
	f := newFakeSTS(t, credentialstest.NewManualClock())
	f.set(strings.Repeat("a", 8193), time.Hour)
	var logs bytes.Buffer
	s := newSource(t, f, func(c *awsfed.Config) { c.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
	tok, err := s.Fetch(context.Background(), domain.SecretContext{})
	require.Error(t, err)
	assert.Empty(t, tok.Value)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialSource))
	assert.Equal(t, "token_too_long", domain.As(err).Details[0].Code)
	assert.Contains(t, logs.String(), "8193", "the operator is told the size, not the token")
	assert.NotContains(t, logs.String(), "aaaaaaaa")
}

func TestAPlantedTokenIsInNoLogOrError(t *testing.T) {
	const planted = "PLANTED.d41d8cd98f00b204.e9800998ecf8427e"
	f := newFakeSTS(t, credentialstest.NewManualClock())
	f.set(planted, time.Hour)
	var logs bytes.Buffer
	s := newSource(t, f, func(c *awsfed.Config) { c.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
	tok, err := s.Fetch(context.Background(), domain.SecretContext{})
	require.NoError(t, err)
	assert.Equal(t, planted, tok.Value)
	f.fail(500, "InternalFailure", "the token "+planted+" failed")
	_, err = s.Fetch(context.Background(), domain.SecretContext{})
	require.Error(t, err)
	assert.NotContains(t, err.Error()+logs.String(), planted)
}

// The shared contract of every credential source, over a Source on the fake.
func TestAWSFederationPassesTheContract(t *testing.T) {
	credentialstest.Run(t, func(t *testing.T, env credentialstest.Env) credentialstest.Harness {
		f := newFakeSTS(t, env.Clock)
		fetch := newSource(t, f, func(c *awsfed.Config) { c.Logger = env.Logger }).Fetch
		src := credentials.New(credentials.Config{Name: "aws", Fetch: fetch, PerApp: env.PerApp, Clock: env.Clock, Random: env.Random, Logger: env.Logger})
		t.Cleanup(src.Close)
		return credentialstest.Harness{
			Source:   src,
			Fetches:  func() int { return len(f.requests()) },
			Issue:    f.set,
			FailNext: func(err error) { f.fail(500, "InternalFailure", err.Error()) },
			Down:     f.setDown,
			Hold: func() (<-chan struct{}, func()) {
				f.mu.Lock()
				f.hold, f.started = make(chan struct{}), make(chan struct{})
				hold, started := f.hold, f.started
				f.mu.Unlock()
				var once sync.Once
				return started, func() { once.Do(func() { close(hold) }) }
			},
		}
	})
}
