// Package agentcoretest is a front door that checks a request's SigV4 signature for real, for the
// tests of the AgentCore backend: the check a session endpoint makes before it forwards a request to
// the daemon behind it. It imports the SDK's signer alone.
package agentcoretest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

// Service is the service a session endpoint's requests are signed for.
const Service = "bedrock-agentcore"

const payloadHeader = "X-Amz-Content-Sha256"

// Verify says why the request's signature is not a good one, or "" when it is: the credentials and
// scope it names are the ones given, its payload hash header is the body's hash, and the signature
// the SDK's signer makes over the request rebuilt from what arrived (the headers its Authorization lists
// as signed, nothing else) at the signing time it names is the one it carries. A request whose
// method, path, query, body or any signed header changed since it was signed does not verify.
func Verify(r *http.Request, body []byte, creds aws.Credentials, region string) string {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
		return "unsigned"
	}
	fields := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(auth, "AWS4-HMAC-SHA256 "), ",") {
		k, val, _ := strings.Cut(strings.TrimSpace(part), "=")
		fields[k] = val
	}
	scope := strings.Split(fields["Credential"], "/")
	if len(scope) != 5 || scope[0] != creds.AccessKeyID || scope[2] != region || scope[3] != Service || scope[4] != "aws4_request" {
		return "wrong credential scope " + fields["Credential"]
	}
	at, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		return "no signing time"
	}
	uri := r.RequestURI
	if uri == "" {
		uri = r.URL.RequestURI()
	}
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	rebuilt, err := http.NewRequest(r.Method, "http://"+host+uri, bytes.NewReader(body))
	if err != nil {
		return "the request cannot be rebuilt: " + err.Error()
	}
	for _, name := range strings.Split(fields["SignedHeaders"], ";") {
		if name == "host" {
			continue
		}
		for _, val := range r.Header.Values(name) {
			rebuilt.Header.Add(name, val)
		}
	}
	got := rebuilt.Header.Get(payloadHeader)
	sum := sha256.Sum256(body)
	if got == "" {
		return "no payload hash header"
	}
	if got != hex.EncodeToString(sum[:]) {
		return "the payload hash header is not the body's hash"
	}
	if err := v4.NewSigner().SignHTTP(context.Background(), creds, rebuilt, got, Service, region, at); err != nil {
		return "could not recompute: " + err.Error()
	}
	if rebuilt.Header.Get("Authorization") != auth {
		return "the signature does not match the request"
	}
	return ""
}

// SignedHeaders are the names a request's Authorization says were signed.
func SignedHeaders(r *http.Request) []string {
	_, rest, _ := strings.Cut(r.Header.Get("Authorization"), "SignedHeaders=")
	names, _, _ := strings.Cut(rest, ",")
	return strings.Split(names, ";")
}

// Front is a RoundTripper that verifies each request before it is passed to next, and answers 403 to one that
// does not verify (never forwarding it). Every verified request is counted.
type Front struct {
	Next   http.RoundTripper
	Creds  aws.Credentials
	Region string

	Verified int
	Refused  []string
}

// RoundTrip implements http.RoundTripper.
func (f *Front) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	if why := Verify(req, body, f.Creds, f.Region); why != "" {
		f.Refused = append(f.Refused, why)
		return &http.Response{StatusCode: http.StatusForbidden, Status: "403 Forbidden", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
			Header: http.Header{"X-Amzn-Bedrock-Agentcore-Runtime-Error": {"AccessDenied"}}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
	}
	f.Verified++
	out := req.Clone(req.Context())
	out.Body = io.NopCloser(bytes.NewReader(body))
	out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	return f.Next.RoundTrip(out)
}
