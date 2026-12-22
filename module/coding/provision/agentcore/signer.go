package agentcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
)

// signingService is the service name a request to a session endpoint is
// signed for.
const signingService = "bedrock-agentcore"

// payloadHashHeader is the header a session endpoint reads the body's hash
// from. A request that carries it is signed over its value, so the hash is set
// before the signature is made.
const payloadHashHeader = "X-Amz-Content-Sha256"

// Signer signs a request to a session endpoint with SigV4, for the service
// bedrock-agentcore in the runtime's region, with the node's credentials from
// the SDK's default chain. It is a provision.Signer: the node's transport calls
// it on the exact request it is about to send (provision.SignedTransport hands
// it one whose body can be read again), so the signature covers the method, the
// path and query, the body's hash and every header on the request at that
// moment, the daemon's token header included. The token header is signed on
// purpose: a signature that leaves it out would let anything that could alter a
// request in flight swap the daemon's token without invalidating it, and
// signing it costs nothing, since the header is on the request before the
// signature is made. The credentials are read for each request from the SDK's
// provider (which caches and refreshes them), never kept here, never put on a
// row and never logged.
type Signer struct {
	creds  aws.CredentialsProvider
	region string
	clock  domain.Clock
	v4     *v4.Signer

	mu   sync.Mutex
	rule func(*url.URL) error
}

// SetHostRule is the rule every request's host must pass at the moment it is signed: the provisioner's own
// (Provisioner.HostRule), the same function that judged the address when the host was made. A row from an
// older build, an edited database or a bug can carry any address; the signature and the tokens that ride with
// it go only where this rule says an AgentCore session is. Until a rule is set the signer signs nothing.
func (s *Signer) SetHostRule(rule func(*url.URL) error) {
	s.mu.Lock()
	s.rule = rule
	s.mu.Unlock()
}

// NewSigner is the signer over the credential provider, for the region.
func NewSigner(creds aws.CredentialsProvider, region string, clock domain.Clock) *Signer {
	return &Signer{creds: creds, region: region, clock: clock, v4: v4.NewSigner()}
}

// Sign implements provision.Signer.
func (s *Signer) Sign(ctx context.Context, req *http.Request) error {
	// first of all, before the body is read or a credential is asked for: where the request is going
	s.mu.Lock()
	rule := s.rule
	s.mu.Unlock()
	if rule == nil {
		return domain.New(provision.CodeUnavailable, "the AgentCore signer has no rule for where it may sign, so the request to the workspace's host was not signed and was not sent").WithRetryable(false)
	}
	if req.Host != "" && !strings.EqualFold(req.Host, req.URL.Host) {
		return domain.New(provision.CodeUnavailable, "the request's Host is not its URL's, so it was not signed and was not sent").WithRetryable(false)
	}
	if err := rule(req.URL); err != nil {
		return domain.New(provision.CodeUnavailable, "the workspace's host is not an AgentCore session address ("+domain.As(err).Reason+"), so the request was not signed and was not sent: nothing of the node's AWS signature, the daemon's token or a repository credential goes there").WithRetryable(false).WithCause(err)
	}
	hash, err := payloadHash(req)
	if err != nil {
		return provision.Unavailable("the request's body could not be read to sign it", err)
	}
	req.Header.Set(payloadHashHeader, hash)
	creds, err := s.creds.Retrieve(ctx)
	if err != nil {
		retry := credentialFailureIsTransient(err)
		why := "the node's AWS credentials could not be loaded, or have expired, or may not be used"
		if retry {
			why = "the node's AWS credentials could not be read just now (a brief failure of the service they come from)"
		}
		return domain.New(provision.CodeUnavailable, why+", so the request to the workspace's host was not signed and was not sent").WithRetryable(retry).WithCause(err)
	}
	if err := s.v4.SignHTTP(ctx, creds, req, hash, signingService, s.region, s.clock.Now()); err != nil {
		return domain.Internal("the request to the workspace's host could not be signed", err)
	}
	return nil
}

// payloadHash is the SHA-256 of the request's body, in hex. The body is read
// from a copy (GetBody) and left readable.
func payloadHash(req *http.Request) (string, error) {
	h := sha256.New()
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return "", io.ErrNoProgress // SignedTransport always makes the body readable again: a request that is not is a bug
		}
		rc, err := req.GetBody()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		if _, err := io.Copy(h, rc); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var _ provision.Signer = (*Signer)(nil)

// credentialFailureIsTransient says a failure to read the credentials is one that a retry can
// mend: the network, a service that asked for time or that failed (a brief STS or SSO blip, throttling),
// or a call whose context ended. No credentials configured, an expired SSO session, a role that
// may not be assumed or access denied are final: the operator's to put right.
func credentialFailureIsTransient(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		code := strings.ToLower(api.ErrorCode())
		for _, final := range []string{"expired", "accessdenied", "invalidclienttoken", "unrecognizedclient", "invalidtoken", "invalididentitytoken", "notauthorized", "unauthorized", "authorizationpending", "invalidgrant", "invalidclient"} {
			if strings.Contains(code, final) {
				return false
			}
		}
		for _, soft := range []string{"throttl", "requestlimit", "toomanyrequests", "serviceunavailable", "internalfailure", "internalerror", "internalserver", "requesttimeout", "slowdown"} {
			if strings.Contains(code, soft) {
				return true
			}
		}
	}
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) {
		if c := re.HTTPStatusCode(); c == http.StatusTooManyRequests || c == http.StatusRequestTimeout || c >= 500 {
			return true
		}
		return false
	}
	var ne net.Error
	return errors.As(err, &ne)
}
