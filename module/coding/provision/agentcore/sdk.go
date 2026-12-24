package agentcore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcore"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcore/types"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/loaapp/arbor/domain"
)

// This file is the one place of the node that talks to AWS for the backend:
// the SDK's own client, nothing hand-written. The credentials are the SDK's
// default chain on the node (environment, shared profile, SSO, an instance or
// container role); none is stored on a row or logged.

// endpointHeader is the response header that carries a session's endpoint URL. The SDK's output of
// the command API (InvokeAgentRuntimeCommand) has no field for it: in service/bedrockagentcore v1.65.1
// only InvokeAgentRuntime's output models it (SessionEndpointUrl). The measurement of 2026-12-18
// (run r12180304, us-east-1) found it on the command API's response and not on a plain invocation's, so
// a middleware of the SDK's own call reads it from the raw response. If a later SDK models it on the
// command's output, or a live check shows the plain invocation returns it (StartByInvoke below), this is
// the one place that changes.
const endpointHeader = "X-Amzn-Bedrock-AgentCore-Runtime-Session-Endpoint-Url"

// commandTimeoutSeconds bounds the trivial command that begins a session.
const commandTimeoutSeconds = 30

// StartMode is how a session is begun, the one switch of the SDK client.
type StartMode int

const (
	// StartByCommand begins a session with the command API, which runs `true` in it as root and answers
	// with the session endpoint URL in a header the SDK does not model. It is what was measured to work. The
	// node's role needs bedrock-agentcore:InvokeAgentRuntimeCommand for it.
	StartByCommand StartMode = iota
	// StartByInvoke begins a session with a plain invocation and reads the modelled output field
	// SessionEndpointUrl. It lets the node's role drop the command permission, but was not shown to
	// return the field: the measurement's plain invocations met an unplaced daemon (a wrapped 503) and no
	// header. One live check decides it; until then StartByCommand is the default.
	StartByInvoke
)

type sdkClient struct {
	api  *bedrockagentcore.Client
	mode StartMode
	// startFor and stopFor bound a call of the service as a whole, its stream included (0: the defaults below). A call that the
	// service holds open without an answer (seen live, 2026-12-19: the command API's stream open for ten minutes) must not hold
	// the pass that makes every other host move.
	startFor, stopFor time.Duration
	// creds is the config's credential provider, asked before a call that the SDK would otherwise deadlock on: an event-stream
	// operation (the command API) of service/bedrockagentcore v1.65.1 never returns when its request fails before an answer (a
	// credential the SDK cannot refresh, for one), since its caller waits on a channel the failure never fills. nil: not asked.
	creds aws.CredentialsProvider
}

const (
	// defaultStartFor is the bound of a session's start: the command's own 30 seconds, a cold start (about 5 to 11 s measured) and room.
	defaultStartFor = 90 * time.Second
	defaultStopFor  = 60 * time.Second
)

func within(ctx context.Context, set, def time.Duration) (context.Context, context.CancelFunc) {
	if set <= 0 {
		set = def
	}
	return context.WithTimeout(ctx, set)
}

// Connect is the Client over the SDK, and the Signer of the requests to the
// sessions it begins, in the region, with the SDK's default credential chain
// (environment, shared profile, SSO, a container or instance role). Nothing is
// asked of AWS until the first call.
func Connect(ctx context.Context, region string, clock domain.Clock) (Client, *Signer, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, nil, fmt.Errorf("agentcore: the AWS configuration could not be loaded: %w", err)
	}
	return NewSDK(cfg), NewSigner(cfg.Credentials, region, clock), nil
}

// NewSDK is the Client over a configured SDK, beginning sessions by the command API.
func NewSDK(cfg aws.Config) Client { return NewSDKWith(cfg, StartByCommand) }

// NewSDKWith is NewSDK with the way sessions are begun.
func NewSDKWith(cfg aws.Config, mode StartMode) Client {
	return &sdkClient{api: bedrockagentcore.NewFromConfig(cfg), mode: mode, creds: cfg.Credentials}
}

// haveCredentials asks the credential provider for what the next call will sign with (the SDK's cache answers it at once
// when it has them), and turns a failure into the error of the call: final for a credential that is not there or has expired
// (an SSO session that ended: aws sso login), retryable for a brief failure of the service they come from.
func (c *sdkClient) haveCredentials(ctx context.Context) error {
	if c.creds == nil {
		return nil
	}
	if _, err := c.creds.Retrieve(ctx); err != nil {
		if credentialFailureIsTransient(err) {
			return fmt.Errorf("%w: %w", ErrCredentialsBriefly, err)
		}
		return fmt.Errorf("%w: %w", ErrCredentials, err)
	}
	return nil
}

// StartSession implements Client. It returns the session endpoint URL as the service said it, or
// ErrNoEndpoint when the answer carried none: a URL is never made up.
func (c *sdkClient) StartSession(ctx context.Context, runtimeARN, sessionID string) (string, error) {
	ctx, cancel := within(ctx, c.startFor, defaultStartFor)
	defer cancel()
	if err := c.haveCredentials(ctx); err != nil {
		return "", err
	}
	if c.mode == StartByInvoke {
		return c.startByInvoke(ctx, runtimeARN, sessionID)
	}
	return c.startByCommand(ctx, runtimeARN, sessionID)
}

// startByInvoke begins the session with a plain invocation and reads the output's modelled field.
func (c *sdkClient) startByInvoke(ctx context.Context, runtimeARN, sessionID string) (string, error) {
	out, err := c.api.InvokeAgentRuntime(ctx, &bedrockagentcore.InvokeAgentRuntimeInput{
		AgentRuntimeArn:  aws.String(runtimeARN),
		RuntimeSessionId: aws.String(sessionID),
		ContentType:      aws.String("application/json"),
		Payload:          []byte(`{"jsonrpc":"2.0","method":"ping","id":1}`),
	})
	if err != nil {
		return "", mapError(err)
	}
	if out.Response != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(out.Response, 1<<16))
		_ = out.Response.Close()
	}
	if aws.ToString(out.SessionEndpointUrl) == "" {
		return "", ErrNoEndpoint
	}
	return aws.ToString(out.SessionEndpointUrl), nil
}

// startByCommand begins the session with a trivial command; its answer's header says where the session
// endpoint is.
func (c *sdkClient) startByCommand(ctx context.Context, runtimeARN, sessionID string) (string, error) {
	var header string
	// the call runs beside this one: an event-stream operation of this SDK version waits on a channel its own failures may never
	// fill, and ignores the context while it does, so the bound is kept here, not left to the SDK
	type result struct {
		out *bedrockagentcore.InvokeAgentRuntimeCommandOutput
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := c.api.InvokeAgentRuntimeCommand(ctx, &bedrockagentcore.InvokeAgentRuntimeCommandInput{
			AgentRuntimeArn:  aws.String(runtimeARN),
			RuntimeSessionId: aws.String(sessionID),
			ContentType:      aws.String("application/json"),
			Body: &types.InvokeAgentRuntimeCommandRequestBody{
				Command: aws.String("true"), // an argv, not a shell: the command API runs what it is given
				Timeout: aws.Int32(commandTimeoutSeconds),
			},
		}, func(o *bedrockagentcore.Options) { o.APIOptions = append(o.APIOptions, captureEndpoint(&header)) })
		done <- result{out, err}
	}()
	var out *bedrockagentcore.InvokeAgentRuntimeCommandOutput
	select {
	case r := <-done:
		if r.err != nil {
			return "", mapError(r.err)
		}
		out = r.out
	case <-ctx.Done():
		// the SDK's call may still return a stream after this gave up on it: it is closed there, so that nothing is held open
		go func() {
			if r := <-done; r.err == nil && r.out != nil {
				_ = r.out.GetStream().Close()
			}
		}()
		return "", fmt.Errorf("the service did not answer the command that begins a session: %w", ctx.Err())
	}
	stream := out.GetStream()
	defer stream.Close()
	exited := false
	for ev := range stream.Events() {
		chunk, ok := ev.(*types.InvokeAgentRuntimeCommandStreamOutputMemberChunk)
		if !ok || chunk.Value.ContentStop == nil {
			continue
		}
		exited = true
		if stop := chunk.Value.ContentStop; stop.Status != types.CommandExecutionStatusCompleted || aws.ToInt32(stop.ExitCode) != 0 {
			return "", fmt.Errorf("%w: it ended %s with exit code %d", ErrCommand, stop.Status, aws.ToInt32(stop.ExitCode))
		}
		// the command is done and the header is read: the rest of the stream is not waited for
		break
	}
	if err := stream.Err(); err != nil && !exited {
		return "", mapError(err)
	}
	if !exited {
		return "", fmt.Errorf("%w: the stream ended before the command did", ErrCommand)
	}
	if header == "" {
		return "", ErrNoEndpoint
	}
	return header, nil
}

// captureEndpoint is an SDK API option that copies the session endpoint header of the
// call's raw response into dst.
func captureEndpoint(dst *string) func(*middleware.Stack) error {
	return func(stack *middleware.Stack) error {
		return stack.Deserialize.Add(middleware.DeserializeMiddlewareFunc("CaptureSessionEndpointURL",
			func(ctx context.Context, in middleware.DeserializeInput, next middleware.DeserializeHandler) (middleware.DeserializeOutput, middleware.Metadata, error) {
				out, md, err := next.HandleDeserialize(ctx, in)
				if resp, ok := out.RawResponse.(*smithyhttp.Response); ok && resp != nil {
					*dst = resp.Header.Get(endpointHeader)
				}
				return out, md, err
			}), middleware.After)
	}
}

// StopSession implements Client. A session that is not there is not an error.
func (c *sdkClient) StopSession(ctx context.Context, runtimeARN, sessionID string) error {
	ctx, cancel := within(ctx, c.stopFor, defaultStopFor)
	defer cancel()
	if err := c.haveCredentials(ctx); err != nil {
		return err
	}
	_, err := c.api.StopRuntimeSession(ctx, &bedrockagentcore.StopRuntimeSessionInput{
		AgentRuntimeArn:  aws.String(runtimeARN),
		RuntimeSessionId: aws.String(sessionID),
	})
	var nf *types.ResourceNotFoundException
	if errors.As(err, &nf) {
		return nil
	}
	if err != nil {
		return mapError(err)
	}
	return nil
}

// mapError turns the SDK's failures into this package's.
func mapError(err error) error {
	var (
		throttling *types.ThrottlingException
		throttled  *types.ThrottledException
		quota      *types.ServiceQuotaExceededException
		denied     *types.AccessDeniedException
		unauth     *types.UnauthorizedException
		notFound   *types.ResourceNotFoundException
		retryable  *types.RetryableConflictException
		conflict   *types.ConflictException
		invalid    *types.ValidationException
		badInput   *types.InvalidInputException
	)
	switch {
	case errors.As(err, &throttling), errors.As(err, &throttled), errors.As(err, &quota):
		return fmt.Errorf("%w: %v", ErrThrottled, err)
	case errors.As(err, &denied), errors.As(err, &unauth):
		return fmt.Errorf("%w: %v", ErrAccessDenied, err)
	case errors.As(err, &notFound):
		return fmt.Errorf("%w: %v", ErrRuntimeNotReady, err)
	case errors.As(err, &retryable), errors.As(err, &conflict):
		return fmt.Errorf("%w: %v", ErrBusy, err)
	case errors.As(err, &invalid), errors.As(err, &badInput):
		return fmt.Errorf("%w: %v", ErrCommand, err)
	}
	return err
}
