package remote

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"time"
)

// Credential is a git credential for one push: a bare token for the
// workspace's remote, good until ExpiresAt (workspace-1 §3.7, §8). It prints,
// marshals and logs without its token under every verb. It is sent only in
// the _meta of git_push, never in an argument, and nothing here keeps it
// past the call.
//
// The token is unexported: a struct that holds a Credential and is printed or
// logged by reflection (which does not call Format) prints no token either.
type Credential struct {
	remote    string
	token     string
	expiresAt time.Time
}

// NewCredential is a credential for the workspace's remote (the URL its
// workspace tool reports for the repository, which the daemon holds the
// credential to), a bare token (no user, no colon) and when it ends, as the
// caller declares; the daemon holds that to its own limit.
func NewCredential(remote, token string, expiresAt time.Time) *Credential {
	return &Credential{remote: remote, token: token, expiresAt: expiresAt}
}

func (c Credential) redacted() string {
	return fmt.Sprintf("Credential{remote=%s token=[redacted] expires=%s}", c.remote, c.expiresAt.UTC().Format(time.RFC3339))
}

// String, GoString and Format keep every verb from printing the token.
func (c Credential) String() string   { return c.redacted() }
func (c Credential) GoString() string { return c.redacted() }
func (c Credential) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, c.redacted())
}

// MarshalJSON writes everything but the token.
func (c Credential) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Remote    string    `json:"remote"`
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}{c.remote, "[redacted]", c.expiresAt})
}

// LogValue is the credential in a structured log, without its token.
func (c Credential) LogValue() slog.Value { return slog.StringValue(c.redacted()) }

// envelope is the value of the _meta key: {remote, token, operations,
// expires_at}, for the one tool it is sent with.
func (c Credential) envelope(tool string) json.RawMessage {
	return mustJSON(map[string]any{
		"remote":     c.remote,
		"token":      c.token,
		"operations": []string{tool},
		"expires_at": c.expiresAt.UTC().Format(time.RFC3339),
	})
}
