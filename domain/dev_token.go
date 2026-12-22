package domain

import (
	"regexp"
	"strings"
)

// DevTokenRequest is what a development node's operator asks for to act as
// a participant (POST /v1/dev/tokens, field report 2026-10-28 finding 10):
// a token for Subject in Audience, holding the participant's scopes
// (DevTokenScopes). A --dev node's alone: one person in one browser can then
// be several participants of a session, each with an identity of its own.
type DevTokenRequest struct {
	// Subject is whose token it is; empty takes one made of Name
	// (dev-<slug>).
	Subject string
	// Audience is the participant's audience; never a reserved one.
	Audience Audience
	// Name is a display name: the token carries it (Identity.Name, shown
	// by GET /v1/me), and it names the subject when there is no Subject.
	Name string
}

// DevSubjectPrefix starts the subject a development token takes from a name.
const DevSubjectPrefix = "dev-"

var (
	devSubjectFormat = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)
	slugRun          = regexp.MustCompile(`[^a-z0-9]+`)
)

// DevSubjectOf is the subject a development token takes from a display
// name: dev-<the name lower-cased, every run of other characters a dash>,
// or "" when the name has no letter or digit.
func DevSubjectOf(name string) string {
	slug := strings.Trim(slugRun.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if slug == "" {
		return ""
	}
	if max := 64 - len(DevSubjectPrefix); len(slug) > max {
		slug = strings.TrimRight(slug[:max], "-")
	}
	return DevSubjectPrefix + slug
}

// DevTokenScopes are a development token's own scopes: a participant's
// (create, read and write sessions), no admin scope. The node's audience
// map may add to them when the token is verified, as for any token.
func DevTokenScopes() []string {
	return []string{ScopeSessionsCreate, ScopeSessionsRead, ScopeSessionsWrite}
}

// Normalize trims the request, takes the subject from the name when it has
// none, and checks it: a subject of letters, digits, '.', '_', '@' and '-'
// (so never a session token's session:<id>), at most 64 bytes; a
// well-formed audience no one reserved (anonymous, service, authenticated).
func (r DevTokenRequest) Normalize() (DevTokenRequest, error) {
	r.Subject, r.Name = strings.TrimSpace(r.Subject), strings.TrimSpace(r.Name)
	if r.Subject == "" {
		r.Subject = DevSubjectOf(r.Name)
	}
	var details []Detail
	switch {
	case r.Subject == "":
		details = append(details, FieldDetail("subject", "required", "a subject, or a name to make one of (dev-<name>)"))
	case !devSubjectFormat.MatchString(r.Subject):
		details = append(details, FieldDetail("subject", "format", "letters, digits, '.', '_', '@' and '-', starting with a letter or digit, at most 64 bytes"))
	}
	switch {
	case r.Audience == "":
		details = append(details, FieldDetail("audience", "required", "the participant's audience"))
	case AudienceDetail("audience", r.Audience) != nil:
		details = append(details, *AudienceDetail("audience", r.Audience))
	case r.Audience.Reserved():
		details = append(details, FieldDetail("audience", "reserved", string(r.Audience)+" is reserved: name the participant's own audience"))
	}
	if len(details) > 0 {
		return DevTokenRequest{}, Invalid("not a development token", details...)
	}
	return r, nil
}
