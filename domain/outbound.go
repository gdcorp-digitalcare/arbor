package domain

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// The outbound target (docs/2026-10-04-design-resource.md §5): an exposed root's
// outbox, as its stream carries it, pushed to a receiver outside (a
// webhook today; a queue or a stream later), at least once, idempotent on
// the entry. The deployment declares it on the ingress
// (catalog.Ingress.Outbound): a session opened through that ingress pins
// it, by the root actor it follows (the session's entry root), as the
// outbound module's declaration (uses.outbound, OutboundDecl), so the
// kernel owes the module the session's lifecycle calls; the module
// delivers from a cursor of its own store, never the kernel's.

// OutboundModule is the outbound module's name: the key its declaration
// is pinned under (SessionParams.Uses). A bundle never declares it: the
// target is the environment's.
const OutboundModule = "outbound"

// Outbound target kinds. Only the webhook is built; the others are
// accepted by validation and refused at use (CodeOutboundKind).
const (
	OutboundWebhook = "webhook"
	OutboundSQS     = "sqs"
	OutboundKinesis = "kinesis"
	OutboundKafka   = "kafka"
)

// OutboundKinds lists the kinds a declaration may name.
func OutboundKinds() []string {
	return []string{OutboundWebhook, OutboundSQS, OutboundKinesis, OutboundKafka}
}

// How a webhook carries its credential (OutboundTarget.Auth): an HMAC
// signature of the body (the default), or a bearer token.
const (
	OutboundAuthSignature = "signature"
	OutboundAuthBearer    = "bearer"
)

// Error codes of the outbound target.
const (
	// CodeOutboundKind is a target of a kind this node does not deliver
	// (sqs, kinesis, kafka): declared, not built.
	CodeOutboundKind = "unavailable.outbound_kind"
)

// The headers a webhook request carries that settings may not set.
const (
	HeaderIdempotencyKey = "Idempotency-Key"
	HeaderArborSignature = "X-Arbor-Signature"
)

// OutboundTarget is where an exposed root's outbox goes beyond the stream
// clients read (an ingress's outbound). URL and Credential may each be a
// literal or a reference ("secret:<ref>", "${NAME}"), resolved at use; a
// literal credential is redacted on every read. Types are the entry kinds
// pushed (empty: every kind the stream carries); Timeout bounds one
// request (the module's default when nil).
type OutboundTarget struct {
	Kind       string            `json:"kind"`
	URL        string            `json:"url,omitempty"`
	Credential string            `json:"credential,omitempty"`
	Auth       string            `json:"auth,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	Types      []string          `json:"types,omitempty"`
	Timeout    *Duration         `json:"timeout,omitempty"`
}

// Wants says the target pushes an entry of kind.
func (t OutboundTarget) Wants(kind string) bool {
	return len(t.Types) == 0 || slices.Contains(t.Types, kind)
}

// AuthOf is the target's auth: Auth, or the signature by default.
func (t OutboundTarget) AuthOf() string {
	if t.Auth == "" {
		return OutboundAuthSignature
	}
	return t.Auth
}

// Built says the node delivers targets of this kind.
func (t OutboundTarget) Built() bool { return t.Kind == OutboundWebhook }

// Clone is a deep copy of t.
func (t OutboundTarget) Clone() OutboundTarget {
	out := t
	out.Types = slices.Clone(t.Types)
	if t.Headers != nil {
		out.Headers = make(map[string]string, len(t.Headers))
		for k, v := range t.Headers {
			out.Headers[k] = v
		}
	}
	if t.Timeout != nil {
		d := *t.Timeout
		out.Timeout = &d
	}
	return out
}

// outboundDetails checks a target's shape under field: a known kind; a
// webhook's URL (https, or http to a literal loopback; a reference is
// checked at use); the auth; the headers (none the transport owns, none
// the request sets itself); the types; the timeout.
func outboundDetails(field string, t OutboundTarget) []Detail {
	var out []Detail
	switch {
	case t.Kind == "":
		out = append(out, FieldDetail(field+".kind", "required", "an outbound target has a kind: "+strings.Join(OutboundKinds(), ", ")))
	case !slices.Contains(OutboundKinds(), t.Kind):
		out = append(out, FieldDetail(field+".kind", "enum", fmt.Sprintf("unknown outbound kind %q; want one of %s", t.Kind, strings.Join(OutboundKinds(), ", "))))
	}
	if t.Kind == OutboundWebhook {
		switch {
		case t.URL == "":
			out = append(out, FieldDetail(field+".url", "required", "a webhook has a URL"))
		case !IsSecretRef(t.URL):
			if d := webhookURLDetail(field+".url", t.URL); d != nil {
				out = append(out, *d)
			}
		}
	}
	switch t.Auth {
	case "", OutboundAuthSignature:
	case OutboundAuthBearer:
		if t.Credential == "" {
			out = append(out, FieldDetail(field+".credential", "required", "auth bearer carries the credential: give one"))
		}
	default:
		out = append(out, FieldDetail(field+".auth", "enum", fmt.Sprintf("unknown auth %q; want signature or bearer", t.Auth)))
	}
	for _, k := range sortedKeys(t.Headers) {
		if !headerTokenRE.MatchString(k) || RefusedHTTPHeader(k) || outboundOwnHeader(k) {
			out = append(out, FieldDetail(field+".headers."+k, "format.header", fmt.Sprintf("%q is not a header settings may set on a webhook", k)))
		}
	}
	out = append(out, NodeSecretRefDetails(field+".url", t.URL)...)
	out = append(out, NodeSecretRefDetails(field+".credential", t.Credential)...)
	for _, k := range sortedKeys(t.Headers) {
		out = append(out, NodeSecretRefDetails(field+".headers."+k, t.Headers[k])...)
	}
	for i, typ := range t.Types {
		if strings.TrimSpace(typ) == "" {
			out = append(out, FieldDetail(fmt.Sprintf("%s.types[%d]", field, i), "required", "a type is an entry kind"))
		}
	}
	if t.Timeout != nil && t.Timeout.D() <= 0 {
		out = append(out, FieldDetail(field+".timeout", "range", "a timeout is a positive duration"))
	}
	return out
}

// webhookURLDetail checks a webhook's URL: https, or http to a literal
// loopback (development; the node's address guard still refuses it unless
// the operator allows it); a host; no user info (the credential belongs
// in credential) and no fragment. A query is the receiver's business.
func webhookURLDetail(field, raw string) *Detail {
	u, err := url.Parse(raw)
	bad := func(msg string) *Detail { d := FieldDetail(field, "format.url", msg); return &d }
	switch {
	case err != nil:
		return bad(fmt.Sprintf("%q is not a URL: %v", raw, err))
	case u.Scheme != "https" && !(u.Scheme == "http" && IsLoopbackHost(u.Hostname())):
		return bad(fmt.Sprintf("%q: a webhook is https:// (http:// only to a literal loopback, for development)", raw))
	case u.Hostname() == "":
		return bad(fmt.Sprintf("%q has no host", raw))
	case u.User != nil:
		return bad(fmt.Sprintf("%q carries user info; the credential belongs in credential", raw))
	case u.Fragment != "":
		return bad(fmt.Sprintf("%q has a fragment", raw))
	}
	return nil
}

// outboundOwnHeader says the webhook request sets header k itself.
func outboundOwnHeader(k string) bool {
	for _, own := range []string{"Content-Type", "Authorization", HeaderIdempotencyKey, HeaderArborSignature, "Traceparent", "Tracestate"} {
		if strings.EqualFold(k, own) {
			return true
		}
	}
	return false
}

// OutboundPin is an ingress's outbound target as a session pins it: the
// ingress's name, the exposed root it follows (by name) and that root's
// actor id in the session (whose stream the module follows:
// OutboxStreamKey(session, Actor)), and the target, references kept.
type OutboundPin struct {
	Ingress string         `json:"ingress"`
	Agent   string         `json:"agent"`
	Actor   string         `json:"actor"`
	Target  OutboundTarget `json:"target"`
}

// OutboundDecl is the outbound module's declaration as a session pins it
// (uses.outbound): one pin per ingress with a target (a session is opened
// through one ingress, so it pins at most one).
type OutboundDecl struct {
	Targets []OutboundPin `json:"targets"`
}

// Validate checks a pinned declaration: every pin names its ingress, agent
// and actor, once per ingress, and its target is well formed.
func (d OutboundDecl) Validate() error {
	var details []Detail
	seen := map[string]bool{}
	for i, p := range d.Targets {
		f := fmt.Sprintf("targets[%d]", i)
		if p.Ingress == "" || p.Agent == "" || p.Actor == "" {
			details = append(details, FieldDetail(f, "required", "a pinned target names its ingress, its agent and the root's actor"))
		}
		if seen[p.Ingress] {
			details = append(details, FieldDetail(f+".ingress", "duplicate", fmt.Sprintf("ingress %q is pinned twice", p.Ingress)))
		}
		seen[p.Ingress] = true
		details = append(details, outboundDetails(f+".target", p.Target)...)
	}
	if len(details) > 0 {
		return Invalid("the outbound declaration is not well formed", details...)
	}
	return nil
}

// PinOutbound is an ingress's outbound target as a session opened through
// it pins it: the target t of ingress, following root (the session's entry
// root, exposed and a singleton: rootIDs maps its name to its actor id).
// Nil when there is no target, or the root has no row (an instanced root:
// the target follows a singleton only).
func PinOutbound(ingress string, t *OutboundTarget, root string, rootIDs map[string]string) *OutboundDecl {
	if t == nil || ingress == "" {
		return nil
	}
	actor, ok := rootIDs[root]
	if !ok {
		return nil
	}
	return &OutboundDecl{Targets: []OutboundPin{{Ingress: ingress, Agent: root, Actor: actor, Target: t.Clone()}}}
}

// OutboundTargetDetails is the validation of a target at field (an
// ingress's outbound): its kind, its URL, its auth, its headers.
func OutboundTargetDetails(field string, t OutboundTarget) []Detail { return outboundDetails(field, t) }

// OutboundIdempotencyKey is the key a receiver dedupes an entry on: the
// session, the ingress and the entry's position.
func OutboundIdempotencyKey(session, ingress string, pos int64) string {
	return session + ":" + ingress + ":" + strconv.FormatInt(pos, 10)
}

// redactOutbound is a target as a reader sees it: a literal credential and
// header values as Redacted, references verbatim.
func redactOutbound(t OutboundTarget) OutboundTarget {
	t = t.Clone()
	t.Credential, t.Headers = redactHTTPCredential(t.Credential), redactHTTPHeaders(t.Headers)
	return t
}
