package agentcore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcore"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcore/types"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/loaapp/arbor/domain"
)

// The SDK's output of the command API has no field for the session endpoint header, so a
// middleware of the SDK's own call reads it from the raw response. This runs that middleware
// over a response made by hand: no AWS call is made.
func TestTheSessionEndpointHeaderIsReadFromTheRawResponse(t *testing.T) {
	var got string
	stack := middleware.NewStack("t", smithyhttp.NewStackRequest)
	if err := captureEndpoint(&got)(stack); err != nil {
		t.Fatal(err)
	}
	resp := &smithyhttp.Response{Response: &http.Response{Header: http.Header{}}}
	resp.Header.Set(endpointHeader, "https://abc123.sessions.example/ignored/path")
	next := middleware.DeserializeHandlerFunc(func(ctx context.Context, in middleware.DeserializeInput) (middleware.DeserializeOutput, middleware.Metadata, error) {
		return middleware.DeserializeOutput{RawResponse: resp}, middleware.Metadata{}, nil
	})
	m, ok := stack.Deserialize.Get("CaptureSessionEndpointURL")
	if !ok {
		t.Fatal("the middleware was not added to the stack")
	}
	if _, _, err := m.HandleDeserialize(context.Background(), middleware.DeserializeInput{}, next); err != nil {
		t.Fatal(err)
	}
	if got != "https://abc123.sessions.example/ignored/path" {
		t.Fatalf("captured %q, want the header's value", got)
	}
}

func TestSDKErrorsAreMappedToThePackagesOwn(t *testing.T) {
	wrap := func(e error) error { return fmt.Errorf("operation error: %w", e) }
	cases := []struct {
		in   error
		want error
	}{
		{wrap(&types.ThrottlingException{}), ErrThrottled},
		{wrap(&types.ThrottledException{}), ErrThrottled},
		{wrap(&types.ServiceQuotaExceededException{}), ErrThrottled},
		{wrap(&types.AccessDeniedException{}), ErrAccessDenied},
		{wrap(&types.UnauthorizedException{}), ErrAccessDenied},
		{wrap(&types.ResourceNotFoundException{}), ErrRuntimeNotReady},
		{wrap(&types.RetryableConflictException{}), ErrBusy},
		{wrap(&types.ConflictException{}), ErrBusy},
		{wrap(&types.ValidationException{}), ErrCommand},
		{wrap(&types.InvalidInputException{}), ErrCommand},
	}
	for _, c := range cases {
		if got := mapError(c.in); !errors.Is(got, c.want) {
			t.Errorf("mapError(%T) = %v, want %v", errors.Unwrap(c.in), got, c.want)
		}
	}
	plain := errors.New("connection reset by peer")
	if got := mapError(plain); got != plain {
		t.Errorf("an error that is none of those is passed on as it is, got %v", got)
	}
}

// fakeService is the HTTP service under the real SDK client: it answers a request of the command API with an
// event stream that ends the command, and a request of the plain invocation with a JSON body, with the session
// endpoint header where it is told to put one. It records what the SDK sent.
type fakeService struct {
	mu     sync.Mutex
	header string // the session endpoint header's value; "" for none
	exit   int
	// holdOpen leaves the command's stream open after its last event, as a service that does not end it; stall never answers
	// at all until the request's context ends.
	holdOpen, stall bool
	requests        []*http.Request
	bodies          []string
}

// openEnded gives its bytes and then waits for the request's context: a response that never ends.
type openEnded struct {
	r   io.Reader
	ctx context.Context
}

func (o *openEnded) Read(p []byte) (int, error) {
	if n, err := o.r.Read(p); n > 0 || err == nil {
		return n, nil
	}
	<-o.ctx.Done()
	return 0, o.ctx.Err()
}

func (o *openEnded) Close() error { return nil }

func (f *fakeService) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	if f.stall {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	f.bodies = append(f.bodies, string(body))
	h := http.Header{}
	if f.header != "" {
		h.Set(endpointHeader, f.header)
	}
	h.Set("X-Amzn-Bedrock-AgentCore-Runtime-Session-Id", "sess")
	var out []byte
	switch {
	case strings.HasSuffix(req.URL.Path, "/commands"):
		h.Set("Content-Type", "application/vnd.amazon.eventstream")
		var buf bytes.Buffer
		enc := eventstream.NewEncoder()
		for _, payload := range []string{`{"contentStart":{}}`, fmt.Sprintf(`{"contentStop":{"exitCode":%d,"status":"COMPLETED"}}`, f.exit)} {
			msg := eventstream.Message{
				Headers: eventstream.Headers{
					{Name: ":event-type", Value: eventstream.StringValue("chunk")},
					{Name: ":content-type", Value: eventstream.StringValue("application/json")},
					{Name: ":message-type", Value: eventstream.StringValue("event")},
				},
				Payload: []byte(payload),
			}
			if err := enc.Encode(&buf, msg); err != nil {
				return nil, err
			}
		}
		out = buf.Bytes()
	default:
		h.Set("Content-Type", "application/json")
		out = []byte(`{"jsonrpc":"2.0","error":{"code":-32010,"message":"Received error (401) from runtime."},"id":1}`)
	}
	var rc io.ReadCloser = io.NopCloser(bytes.NewReader(out))
	if f.holdOpen {
		rc = &openEnded{r: bytes.NewReader(out), ctx: req.Context()}
	}
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: h, Body: rc, Request: req, ContentLength: int64(len(out)), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}, nil
}

func realClient(f *fakeService, mode StartMode) *sdkClient {
	api := bedrockagentcore.New(bedrockagentcore.Options{
		Region:      "us-east-1",
		HTTPClient:  &http.Client{Transport: f},
		Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLEEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", ""),
		Retryer:     aws.NopRetryer{},
	})
	return &sdkClient{api: api, mode: mode}
}

const testRuntimeARN = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/small-AbCdEf"

// The real SDK client, over a fake service: the SDK builds, signs, sends and parses the command API, and the one
// header it does not model is read from the raw response.
func TestTheRealSDKClientReadsTheSessionEndpointHeaderOfTheCommandAPI(t *testing.T) {
	f := &fakeService{header: "https://abc123.runtime.bedrock-agentcore.us-east-1.on.aws"}
	got, err := realClient(f, StartByCommand).StartSession(context.Background(), testRuntimeARN, "ac-aaaaaa-small-0123456789abcdef0123456789abcdef")
	if err != nil || got != f.header {
		t.Fatalf("StartSession = %q, %v, want the header as the service said it", got, err)
	}
	if len(f.requests) != 1 || !strings.HasSuffix(f.requests[0].URL.Path, "/commands") {
		t.Fatalf("requests %v: want one to the command API", f.requests)
	}
	req := f.requests[0]
	if !strings.HasPrefix(req.Header.Get("Authorization"), "AWS4-HMAC-SHA256") || req.Header.Get("X-Amzn-Bedrock-AgentCore-Runtime-Session-Id") != "ac-aaaaaa-small-0123456789abcdef0123456789abcdef" {
		t.Fatalf("the SDK sent %v: signed, and naming the session", req.Header)
	}
	if !strings.Contains(f.bodies[0], `"command":"true"`) {
		t.Fatalf("the command was %s: a command that does nothing", f.bodies[0])
	}
}

// An answer without the header, or with one that is empty, is a failure to be tried again, never a made-up address; a
// command that fails is another.
func TestAnAnswerWithoutTheSessionEndpointHeaderFailsAsStated(t *testing.T) {
	f := &fakeService{}
	got, err := realClient(f, StartByCommand).StartSession(context.Background(), testRuntimeARN, "ac-aaaaaa-small-0123456789abcdef0123456789abcdef")
	if !errors.Is(err, ErrNoEndpoint) || got != "" {
		t.Fatalf("StartSession without the header = %q, %v, want ErrNoEndpoint and no address", got, err)
	}
	f = &fakeService{header: "https://abc123.runtime.bedrock-agentcore.us-east-1.on.aws", exit: 3}
	if _, err := realClient(f, StartByCommand).StartSession(context.Background(), testRuntimeARN, "ac-aaaaaa-small-0123456789abcdef0123456789abcdef"); !errors.Is(err, ErrCommand) {
		t.Fatalf("a command that exits 3 = %v, want ErrCommand", err)
	}
}

// The other way to begin a session, for the day a live check shows the plain invocation returns the field: the
// SDK's modelled output field is read, and its absence fails the same way.
func TestTheInvokeModeReadsTheModelledField(t *testing.T) {
	f := &fakeService{header: "https://abc123.runtime.bedrock-agentcore.us-east-1.on.aws"}
	got, err := realClient(f, StartByInvoke).StartSession(context.Background(), testRuntimeARN, "ac-aaaaaa-small-0123456789abcdef0123456789abcdef")
	if err != nil || got != f.header {
		t.Fatalf("StartSession by invoke = %q, %v", got, err)
	}
	if strings.HasSuffix(f.requests[0].URL.Path, "/commands") {
		t.Fatalf("the invoke mode made a command request: %s", f.requests[0].URL.Path)
	}
	f = &fakeService{}
	if _, err := realClient(f, StartByInvoke).StartSession(context.Background(), testRuntimeARN, "ac-aaaaaa-small-0123456789abcdef0123456789abcdef"); !errors.Is(err, ErrNoEndpoint) {
		t.Fatalf("by invoke with no field = %v, want ErrNoEndpoint", err)
	}
}

// The command's stream is not waited for past its last event, and a call the service holds open is bounded: a session's start
// that never ends must not hold the pass that makes every other host move (seen live on 2026-12-19).
func TestAStartDoesNotWaitForAStreamTheServiceKeepsOpenAndIsBounded(t *testing.T) {
	url := "https://abcdef0123456789abcdef01.runtime.bedrock-agentcore.us-east-1.on.aws"

	open := &fakeService{header: url, holdOpen: true}
	c := realClient(open, StartByCommand)
	c.startFor = 5 * time.Second
	// a regression waits for the stream to its end, which never comes: the call is bounded and fails with the deadline
	got, err := c.StartSession(context.Background(), testRuntimeARN, "sess-1-0123456789012345678901234567890123")
	if err != nil || got != url {
		t.Fatalf("StartSession = %q, %v, want the header's URL once the command's last event came", got, err)
	}

	stalled := &fakeService{header: url, stall: true}
	c = realClient(stalled, StartByCommand)
	c.startFor = 100 * time.Millisecond
	_, err = c.StartSession(context.Background(), testRuntimeARN, "sess-2-0123456789012345678901234567890123")
	if err == nil {
		t.Fatal("a service that never answers was waited for without a bound")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("StartSession = %v, want the deadline it was bounded by", err)
	}
	if got := fail("starting the session", err); !domain.IsRetryable(got) {
		t.Fatalf("the provisioner's answer to it = %v, want a retryable one: the next pass asks again", got)
	}
}

// An event-stream call of this SDK version never returns when its request fails before an answer, a credential it cannot refresh
// among the causes: the credential is asked first, and its failure is the call's answer, final when the session ended.
type failingCreds struct{ err error }

func (f failingCreds) Retrieve(context.Context) (aws.Credentials, error) {
	return aws.Credentials{}, f.err
}

func TestACredentialThatCannotBeRefreshedIsAnAnswerNotAHang(t *testing.T) {
	c := realClient(&fakeService{header: "https://x"}, StartByCommand)
	c.creds = failingCreds{err: errors.New("failed to refresh cached credentials, the SSO session has expired or is invalid")}
	done := make(chan error, 1)
	go func() {
		_, err := c.StartSession(context.Background(), testRuntimeARN, "sess-3-0123456789012345678901234567890123")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCredentials) {
			t.Fatalf("StartSession = %v, want ErrCredentials", err)
		}
		got := fail("starting the session", err)
		if domain.IsRetryable(got) || !strings.Contains(domain.As(got).Reason, "aws sso login") {
			t.Fatalf("the provisioner's answer = %v, want a final one that says what to do", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("StartSession did not return")
	}
	if err := c.StopSession(context.Background(), testRuntimeARN, "sess-3"); !errors.Is(err, ErrCredentials) {
		t.Fatalf("StopSession = %v, want ErrCredentials", err)
	}
	c.creds = failingCreds{err: context.DeadlineExceeded}
	if _, err := c.StartSession(context.Background(), testRuntimeARN, "sess-4"); !errors.Is(err, ErrCredentialsBriefly) {
		t.Fatalf("a brief failure = %v, want ErrCredentialsBriefly", err)
	}
}
