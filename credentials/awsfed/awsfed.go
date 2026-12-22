// Package awsfed is the credential source of AWS IAM outbound identity
// federation (docs/2026-12-20-design-credential-sources.md, kind
// aws_web_identity): sts:GetWebIdentityToken makes AWS STS issue a JWT for
// the node's own AWS identity, which a gateway that trusts the account's
// issuer accepts as a bearer token.
//
// The node signs the request with its default AWS credential chain, so its
// own role is the identity; the token cannot outlive that role's session.
// The call goes to a Regional STS endpoint, never the global one. The SDK's
// retries are off (one attempt): credentials.Source backs off by the clock.
//
// The token is a bearer secret. Nothing here puts it, or what AWS said beyond
// the error code, in a log line or an error text. It imports domain,
// credentials and the AWS SDK, and nothing else of ours.
package awsfed

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"

	"github.com/loaapp/arbor/credentials"
	"github.com/loaapp/arbor/domain"
)

// The limits of a request (API_GetWebIdentityToken) and the defaults.
const (
	AlgES384 = "ES384"
	AlgRS256 = "RS256"

	DefaultDuration = 15 * time.Minute
	MinDuration     = 60 * time.Second
	MaxDuration     = 3600 * time.Second

	MaxAudiences      = 10
	MaxAudienceLength = 1000

	// MaxTokenLength is what a source accepts of a token (credentials.ValidateToken);
	// STS may issue up to 20,000 bytes, and a longer one is refused, never cut.
	MaxTokenLength = 8192
)

// Loader answers the AWS configuration a node signs with. It is called when
// the first token is asked for, never at boot, and again after a failure.
type Loader func(ctx context.Context) (aws.Config, error)

// Config is one aws_web_identity source.
type Config struct {
	// Audience is the aud claim: 1 to 10 strings of 1 to 1000 characters.
	Audience []string
	// SigningAlgorithm is ES384 (the default) or RS256.
	SigningAlgorithm string
	// Duration is the token's life: 0 is DefaultDuration; any other is
	// clamped to 60s..3600s.
	Duration time.Duration
	// Region is the Regional STS endpoint's; "" is the AWS configuration's.
	// Neither may be empty, and the global endpoint is refused.
	Region string
	// AWS is the AWS configuration; nil loads the node's default chain
	// (config.LoadDefaultConfig).
	AWS Loader
	// BaseEndpoint replaces the STS endpoint's URL, for a test's stand-in.
	// The node never sets it; the global endpoint is refused here too.
	BaseEndpoint string
	Logger       *slog.Logger
}

// Source mints tokens through sts:GetWebIdentityToken; Fetch is its
// credentials.Fetch.
type Source struct {
	cfg Config
	log *slog.Logger

	mu     sync.Mutex
	client *sts.Client
}

var regionRE = regexp.MustCompile(`^[a-z]{2,5}(-[a-z]+)+-[0-9]{1,2}$`)

// ValidRegion reports whether s is the shape of an AWS Region name
// ("us-east-1"); the global endpoint's "aws-global" is not one.
func ValidRegion(s string) bool { return regionRE.MatchString(s) }

func invalid(field, msg string) error {
	return domain.New("req.invalid.params", "aws_web_identity: "+msg).WithDetails(domain.FieldDetail(field, "invalid", msg))
}

// New checks cfg and is the source it describes. It calls nothing.
func New(cfg Config) (*Source, error) {
	if n := len(cfg.Audience); n < 1 || n > MaxAudiences {
		return nil, invalid("audience", "1 to 10 audiences")
	}
	for _, a := range cfg.Audience {
		if len(a) < 1 || len(a) > MaxAudienceLength {
			return nil, invalid("audience", "each audience is 1 to 1000 characters")
		}
	}
	switch cfg.SigningAlgorithm {
	case "":
		cfg.SigningAlgorithm = AlgES384
	case AlgES384, AlgRS256:
	default:
		return nil, invalid("signing_algorithm", "ES384 or RS256")
	}
	switch {
	case cfg.Duration == 0:
		cfg.Duration = DefaultDuration
	case cfg.Duration < MinDuration:
		cfg.Duration = MinDuration
	case cfg.Duration > MaxDuration:
		cfg.Duration = MaxDuration
	}
	if cfg.Region != "" && !ValidRegion(cfg.Region) {
		return nil, invalid("region", "a Region such as us-east-1 (the global endpoint is not allowed)")
	}
	if cfg.BaseEndpoint != "" {
		u, err := url.Parse(cfg.BaseEndpoint)
		if err != nil || u.Host == "" {
			return nil, invalid("endpoint", "a URL")
		}
		if h := strings.ToLower(u.Hostname()); h == "sts.amazonaws.com" || h == "sts.amazonaws.com.cn" {
			return nil, invalid("endpoint", "the global STS endpoint does not issue web identity tokens; use a Regional one")
		}
	}
	if cfg.AWS == nil {
		cfg.AWS = func(ctx context.Context) (aws.Config, error) { return config.LoadDefaultConfig(ctx) }
	}
	cfg.Audience = append([]string(nil), cfg.Audience...)
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Source{cfg: cfg, log: log}, nil
}

func unavailable(code string) error {
	return domain.New(domain.CodeCredentialSource, "the credential source could not reach AWS STS").WithRetryable(true).
		WithDetails(domain.Detail{Code: code, Message: "sts:GetWebIdentityToken failed"})
}

func refused(code, reason string) error {
	return domain.New(domain.CodeCredentialRefused, reason).
		WithDetails(domain.Detail{Code: code, Message: reason})
}

// stsClient is the STS client, built on first use from the AWS configuration.
func (s *Source) stsClient(ctx context.Context) (*sts.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return s.client, nil
	}
	awscfg, err := s.cfg.AWS(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "aws_web_identity: the AWS configuration could not be loaded")
		return nil, unavailable("aws_config")
	}
	region := s.cfg.Region
	if region == "" {
		region = awscfg.Region
	}
	if region == "" {
		return nil, refused("region_required", "the aws_web_identity source needs a Region: set region on the source, or give the node's AWS configuration one (AWS_REGION): sts:GetWebIdentityToken is not served by the global endpoint")
	}
	if !ValidRegion(region) {
		return nil, refused("region_invalid", "the Region is not a Regional STS endpoint's (the global endpoint does not issue web identity tokens)")
	}
	s.client = sts.NewFromConfig(awscfg, func(o *sts.Options) {
		o.Region = region
		o.RetryMaxAttempts = 1
		if s.cfg.BaseEndpoint != "" {
			o.BaseEndpoint = aws.String(s.cfg.BaseEndpoint)
		}
	})
	return s.client, nil
}

// Fetch asks STS for a token; it is the credentials.Fetch of the source.
func (s *Source) Fetch(ctx context.Context, _ domain.SecretContext) (domain.AccessToken, error) {
	client, err := s.stsClient(ctx)
	if err != nil {
		return domain.AccessToken{}, err
	}
	out, err := client.GetWebIdentityToken(ctx, &sts.GetWebIdentityTokenInput{
		Audience:         s.cfg.Audience,
		SigningAlgorithm: aws.String(s.cfg.SigningAlgorithm),
		DurationSeconds:  aws.Int32(int32(s.cfg.Duration / time.Second)),
	})
	if err != nil {
		return domain.AccessToken{}, s.mapError(ctx, err)
	}
	if out == nil || out.WebIdentityToken == nil || out.Expiration == nil {
		s.log.WarnContext(ctx, "aws_web_identity: STS answered without a token or an expiry")
		return domain.AccessToken{}, unavailable("empty_answer")
	}
	tok := *out.WebIdentityToken
	if len(tok) > MaxTokenLength {
		s.log.WarnContext(ctx, fmt.Sprintf("aws_web_identity: STS issued a token of %d characters; a credential source accepts at most %d", len(tok), MaxTokenLength))
		return domain.AccessToken{}, domain.New(domain.CodeCredentialSource, "the web identity token is longer than 8192 characters").
			WithDetails(domain.Detail{Code: "token_too_long", Message: "STS issued a token longer than a credential source accepts"})
	}
	return domain.AccessToken{Value: tok, ExpiresAt: out.Expiration.UTC()}, nil
}

// mapError turns a failed call into a domain error that carries the AWS error
// code and nothing else of what AWS said.
func (s *Source) mapError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return unavailable("context")
	}
	var api smithy.APIError
	if !errors.As(err, &api) {
		s.log.WarnContext(ctx, "aws_web_identity: the call to STS failed before an answer")
		return unavailable("transport")
	}
	code := strings.TrimSuffix(api.ErrorCode(), "Exception")
	status := 0
	var re *awshttp.ResponseError
	if errors.As(err, &re) {
		status = re.HTTPStatusCode()
	}
	s.log.WarnContext(ctx, "aws_web_identity: STS refused the call", slog.String("aws_code", sanitizeCode(code)), slog.Int("status", status))
	switch code {
	case "OutboundWebIdentityFederationDisabled":
		return refused("outbound_federation_disabled", "AWS outbound identity federation is not enabled for the account: enable it (aws iam enable-outbound-web-identity-federation) and retry")
	case "AccessDenied", "AccessDeniedException", "UnauthorizedOperation", "NotAuthorized":
		return refused("access_denied", "the node's AWS identity is not allowed sts:GetWebIdentityToken (grant that action, with a sts:IdentityTokenAudience condition for the audience)")
	case "SessionDurationEscalation":
		return refused("session_duration_escalation", "the token would outlive the node's AWS session: lower duration on the source")
	case "JWTPayloadSizeExceeded":
		return refused("jwt_payload_size_exceeded", "the token's claims are too large for STS to issue")
	}
	if status == http.StatusTooManyRequests || status >= 500 || isThrottle(code) || isTransient(code) {
		return unavailable(sanitizeCode(code))
	}
	if status >= 400 && status < 500 && api.ErrorFault() != smithy.FaultServer {
		return refused("aws_"+strings.ToLower(sanitizeCode(code)), "AWS STS refused the request ("+sanitizeCode(code)+")")
	}
	return unavailable(sanitizeCode(code))
}

func isThrottle(code string) bool {
	switch code {
	case "Throttling", "ThrottlingException", "ThrottledException", "RequestLimitExceeded", "TooManyRequestsException", "RequestThrottled", "SlowDown", "ProvisionedThroughputExceededException":
		return true
	}
	return false
}

func isTransient(code string) bool {
	switch code {
	case "ServiceUnavailable", "InternalFailure", "InternalError", "RequestTimeout", "RequestTimeoutException", "IDPCommunicationError":
		return true
	}
	return false
}

var codeRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// sanitizeCode keeps an AWS error code only if it looks like one: it is
// logged and put in an error's details.
func sanitizeCode(c string) string {
	if codeRE.MatchString(c) {
		return c
	}
	return "unknown"
}

var _ credentials.Fetch = (*Source)(nil).Fetch
