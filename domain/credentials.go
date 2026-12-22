package domain

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// The credential seam (docs/2026-11-10-design-connections.md §5, §6, §7): what an
// egress point (arbor:http's endpoint naming a connection, the MCP tool
// source's server bound to one)
// asks for the token of a declared connection on behalf of the actor that
// makes the call. The connections module answers it (the root wires it);
// the egress adds the credential outside the sandbox and the ledger and
// records whom it acted for, never the token.
//
// The holders are walked in the declaration's order (ConnectionDecl.As):
// participant only when the actor's principal is a participant, partition
// only when the session has one, app always. The first holder with a live
// token wins. When none has one, the answer is a hold for the first holder
// the declaration allows the actor (a ConnectionHold: whom it waits on and
// the authorize URL); when the declaration allows the actor none (an actor
// acting for the app asking for a participant-only connection), the call
// is refused before anything leaves (CodeConnectionPrincipal).

// CallerOfRecord is the actor a credentialed call is made for: its app,
// its session and that session's partition, its id and its principal (the
// row's, never inferred from who spoke), the principal participant's
// subject (Session.PrincipalSubject; "" for the app), and the tool call the
// credentialed call is made in ("" outside a tool handler), which a hold
// is.
type CallerOfRecord struct {
	App       string
	Partition string
	Session   string
	Agent     string
	Principal ActorPrincipal
	Subject   string
	CallID    string
}

// CallerOfRecordOf is the caller of record of actor a of session s, the
// call callID ("" for none).
func CallerOfRecordOf(s Session, a Agent, callID string) CallerOfRecord {
	return CallerOfRecord{App: s.App, Partition: s.Partition, Session: s.ID, Agent: a.ID, Principal: a.Principal.Normal(),
		Subject: s.PrincipalSubject(a.Principal), CallID: callID}
}

// Holders is the holders of decl that may serve who, in the declaration's
// order: a participant's only to an actor acting for a participant, a
// partition's only in a session placed in one, the app's always.
func (who CallerOfRecord) Holders(decl ConnectionDecl) []ConnectionHolder {
	var out []ConnectionHolder
	for _, h := range decl.Holders() {
		switch h {
		case HolderParticipant:
			if who.Principal.Bound() && who.Subject != "" {
				out = append(out, h)
			}
		case HolderPartition:
			if who.Partition != "" {
				out = append(out, h)
			}
		case HolderApp:
			out = append(out, h)
		}
	}
	return out
}

// CodeConnectionPrincipal is a call naming a connection none of whose
// holders may serve the calling actor: a participant's connection from an
// actor acting for the app, a partition's outside a partition. Refused
// before anything leaves; the refusal is the call's recorded result.
const CodeConnectionPrincipal = "auth.forbidden.connection_principal"

// ConnectionPrincipalRefusal is that refusal, in the words the model
// reads.
func ConnectionPrincipalRefusal(name string, who CallerOfRecord, decl ConnectionDecl) error {
	reason := fmt.Sprintf("connection %s is held by %v, and none of them may serve this actor", name, decl.Holders())
	switch {
	case decl.HeldBy(HolderParticipant) && !who.Principal.Bound():
		reason = fmt.Sprintf("connection %s is a participant's: this actor acts for the app, not a participant; send the work to the participant's actor", name)
	case decl.HeldBy(HolderPartition) && who.Partition == "":
		reason = fmt.Sprintf("connection %s is a partition's: this session is in no partition", name)
	}
	return New(CodeConnectionPrincipal, reason).WithRetryable(false)
}

// CodeConnectionNeeded is a call that needs a connection its holder has
// not authorized (or whose authorization expired): in a tool handler the
// call holds for the holder (ConnectionNeeded); in a receive or a hook,
// which have no call to hold, the call fails with it, the connection and
// its authorize URL beside the code.
const CodeConnectionNeeded = "unavailable.connection_needed"

// ConnectionCredential is a live token of a connection for one call: whose it is
// (Holder) and whom it acts for downstream (ActedFor: the participant's
// subject for a participant's token; "" for the app's or a partition's).
// Access is the bearer, read only where the request is sent. It prints
// as a placeholder, so a log line or an error that names one carries no
// token.
type ConnectionCredential struct {
	Connection string
	Holder     ConnectionHolder
	ActedFor   string
	// Key is the holder's key: the participant's subject, the partition,
	// "" for the app (the egress keys what it keeps per holder by it).
	Key    string
	Access string
}

const credentialShown = "[connection credential]"

func (ConnectionCredential) String() string       { return credentialShown }
func (ConnectionCredential) GoString() string     { return credentialShown }
func (ConnectionCredential) LogValue() slog.Value { return slog.StringValue(credentialShown) }

// Authorization is the header value the credential rides in: a bearer
// (RFC 6750).
func (c ConnectionCredential) Authorization() string { return "Bearer " + c.Access }

// HolderID is the holder as one string (its kind and key), what an egress
// keys a per-holder resource by (an MCP session): never a token.
func (c ConnectionCredential) HolderID() string { return string(c.Holder) + ":" + c.Key }

// ConnectionHold is a credentialed call held for an authorization: the
// connection, the authorize URL the holder opens (the flow's start,
// minted already), the holder and whom the hold is addressed to (the
// participant, the partition's role, or the operators for the app's).
// The callback answers it; the call then runs again with the token.
type ConnectionHold struct {
	Connection string           `json:"connection"`
	URL        string           `json:"url"`
	Holder     ConnectionHolder `json:"holder"`
	To         CallAddressee    `json:"to"`
}

// Error implements error: a hold that escapes reads plainly, never the URL
// (it carries the flow's state).
func (h *ConnectionHold) Error() string {
	return fmt.Sprintf("connection %s is not connected for %s: the call waits for them to connect it", h.Connection, h.To.Describe())
}

// ConnectionStatus is how a connection stands for an actor: the holder the
// order picks (the first with a live token, else the first that may serve
// it), and that holder's status. Never a token.
type ConnectionStatus struct {
	Name      string           `json:"name"`
	Holder    ConnectionHolder `json:"holder"`
	Connected bool             `json:"connected"`
	Expired   bool             `json:"expired,omitempty"`
	Scopes    []string         `json:"scopes,omitempty"`
	ExpiresAt *time.Time       `json:"expires_at,omitempty"`
}

// Credentials is the seam (the connections module's, wired by the root).
type Credentials interface {
	// For is the token of connection name (declared as decl) for who: the
	// first of who.Holders(decl) with a live token. With none, a hold for
	// the first holder (the authorize URL minted), and no error; with no
	// holder at all, CodeConnectionPrincipal. A failure to read or refresh
	// a token that exists is its error (retryable when it is).
	For(ctx context.Context, who CallerOfRecord, name string, decl ConnectionDecl) (ConnectionCredential, *ConnectionHold, error)
	// Live is For without the hold: the first holder's live token, ok
	// false when none has one, and nothing minted (what a listing asks,
	// which holds nothing).
	Live(ctx context.Context, who CallerOfRecord, name string, decl ConnectionDecl) (cred ConnectionCredential, ok bool, err error)
	// Expire marks cred's connection expired: the downstream refused it (a
	// 401), so the next use holds again.
	Expire(ctx context.Context, who CallerOfRecord, cred ConnectionCredential) error
	// Status is how connection name stands for who.
	Status(ctx context.Context, who CallerOfRecord, name string, decl ConnectionDecl) (ConnectionStatus, error)
}
