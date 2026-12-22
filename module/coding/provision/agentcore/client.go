package agentcore

import (
	"context"
	"errors"
)

// Client is every call the provisioner makes of Amazon Bedrock AgentCore
// Runtime, behind two methods, so that the package's one importer of the AWS
// SDK (sdk.go) is the only code that talks to AWS and Fake models its failures
// for every test. A session of a runtime has no create call: it begins with
// the first request that names its id, and the command API's answer carries
// the URL of the session's endpoint.
type Client interface {
	// StartSession makes the session sessionID of the runtime exist and
	// returns the session endpoint URL exactly as the service said it (the
	// provisioner judges it before it is stored: checkEndpoint), by running a
	// trivial command in it. A session that has ended, or was
	// stopped, is made again by the same call, with the same URL and a fresh
	// machine (the daemon on it has to be placed again): the caller never
	// learns which happened.
	StartSession(ctx context.Context, runtimeARN, sessionID string) (endpointURL string, err error)
	// StopSession ends the session. A session that does not exist or has ended is
	// not an error.
	StopSession(ctx context.Context, runtimeARN, sessionID string) error
}

// The failures a Client reports, which the provisioner turns into domain
// errors. The SDK's own errors are mapped to these in sdk.go; a Client's
// other errors are taken as a call that could not be carried.
var (
	// ErrThrottled: the service asked the caller to slow down.
	ErrThrottled = errors.New("agentcore: the request was throttled")
	// ErrAccessDenied: the node's credentials may not make the call.
	ErrAccessDenied = errors.New("agentcore: access denied")
	// ErrCredentials: the node's AWS credentials could not be loaded or have expired (an SSO session that ended): the operator's to
	// put right (aws sso login), never retried. ErrCredentialsBriefly: the service they come from failed for a moment.
	ErrCredentials        = errors.New("agentcore: the AWS credentials could not be loaded or have expired")
	ErrCredentialsBriefly = errors.New("agentcore: the AWS credentials could not be read just now")
	// ErrRuntimeNotReady: the runtime is not in the READY state (being created or
	// updated), or does not exist.
	ErrRuntimeNotReady = errors.New("agentcore: the runtime is not ready")
	// ErrCommand: the command API answered, and the command did not run or did
	// not exit zero.
	ErrCommand = errors.New("agentcore: the command did not run")
	// ErrBusy: another operation on the session is in progress (it is being made
	// or ended); the call can be made again.
	ErrBusy = errors.New("agentcore: another operation on the session is in progress")
	// ErrNoEndpoint: the session started and the answer carried no session endpoint
	// URL, or one that is not a URL (the runtime has no allowedPorts for the daemon's
	// port, or the header was lost). A call that can be made again: the provisioner
	// reports it retryable, up to the caller's own deadline.
	ErrNoEndpoint = errors.New("agentcore: the session has no endpoint URL")
	// ErrEndpointRefused: the session's endpoint is not an AgentCore address of the
	// runtimes' region (endpoint.go). It is never retried: the value was the service's
	// to give, and a wrong one is not made right by asking again.
	ErrEndpointRefused = errors.New("agentcore: the session endpoint is not one the node will send a request to")
)
