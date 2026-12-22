package coding

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/loaapp/arbor/module/coding/provision"
)

// Daemon is a Workspace daemon's caller (the workspace module's workspace/1
// over MCP) as the module takes it: one named tool called with its arguments
// and the call's own _meta, a result with its structured part and its text
// apart. It is the module's own interface, defined here since a resource
// module imports only domain and module: the root implements it over
// tools/mcp (Deps.Dial). Safe for concurrent use.
//
// A failure before an answer is an error (domain.Error: unavailable for a
// host that is down, not ready or lost the connection, retryable; a host
// that refused the token, not); a daemon's refusal is an answer, a result
// with IsError whose Structured holds its six parts (workspace-1 §3.6).
// Nothing in an error, a result or a log of either holds the host's token or
// a credential carried in meta.
type Daemon interface {
	Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (DaemonResult, error)
	Close() error
}

// DaemonResult is a tool's answer. A text-form tool answers Text and no
// Structured; the others both, the same JSON.
type DaemonResult struct {
	Structured json.RawMessage
	Text       string
	IsError    bool
	// Meta is the result's _meta (run.loa.workspace/repeated, ...).
	Meta map[string]json.RawMessage
}

// DaemonAddress is where a daemon is and how to be let in.
type DaemonAddress struct {
	// Endpoint is the daemon's MCP URL; Token its token, sent as Authorization:
	// Bearer, or as the whole value of TokenHeader when that is set (behind
	// a platform that signs Authorization itself).
	Endpoint    string
	Token       string
	TokenHeader string
	// Signer is how requests to the daemon are signed: the node looks the
	// signer up by this kind and puts every request through it (SignNone: none).
	// A kind the node has no signer for is a refusal, never an unsigned request.
	Signer provision.SignerKind
	// Provisioned says the endpoint is the loopback address a provisioner of
	// this node published for a host it started. Only then may the node reach
	// a loopback address (and over http); every other endpoint goes through
	// the node's address guard, which refuses a private or loopback address
	// unless the operator allowed it. It is the module's to say, from the
	// provisioner that placed the host (a host whose Access is Remote is never
	// one), never inferred from the URL.
	Provisioned bool
}

// String prints the address without its token.
func (a DaemonAddress) String() string {
	return "DaemonAddress{endpoint=" + a.Endpoint + " token=[redacted]}"
}

// GoString is String for %#v.
func (a DaemonAddress) GoString() string { return a.String() }

// MarshalJSON writes the address without its token.
func (a DaemonAddress) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Endpoint    string `json:"endpoint"`
		Token       string `json:"token"`
		TokenHeader string `json:"token_header,omitempty"`
		Signer      string `json:"signer,omitempty"`
		Provisioned bool   `json:"provisioned"`
	}{a.Endpoint, "[redacted]", a.TokenHeader, string(a.Signer), a.Provisioned})
}

// LogValue is the address in a structured log, without its token.
func (a DaemonAddress) LogValue() slog.Value { return slog.StringValue(a.String()) }
