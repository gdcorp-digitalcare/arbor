package domain

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A credential source's declaration (docs/2026-12-20-design-credential-sources.md):
// an entry of the node's own credential sources file (--credential-sources),
// never of an app's settings: an app or a draft must not choose where the
// node's identity is sent or what the node runs. A model header names a source
// as ${credential:<name>}. The kinds' fields share one flat
// struct, as every key of the configuration is flat; a field belongs to the
// kind its comment names, and a kind refuses the fields of another.

// The kinds of credential source.
const (
	// CredentialKindExec is a command the node runs that prints the token
	// (credentials/exec). Allowed only under the node's --credential-exec-dir.
	CredentialKindExec = "exec"
	// CredentialKindClientCredentials is the node's own token at the outside
	// issuer (--identity-issuer; domain.TokenSource).
	CredentialKindClientCredentials = "client_credentials"
	// CredentialKindAWSWebIdentity is a JWT AWS STS issues for the node's own
	// AWS identity (sts:GetWebIdentityToken; credentials/awsfed).
	CredentialKindAWSWebIdentity = "aws_web_identity"
)

// CredentialExecFlag is the node flag that allows the exec kind; the file of
// sources is CredentialSourcesFlag.
const (
	CredentialExecFlag    = "--credential-exec-dir"
	CredentialSourcesFlag = "--credential-sources"
)

// The bounds of an exec declaration: those of credentials/exec.
const (
	CredentialExecMaxTimeout   = 60 * time.Second
	CredentialExecMaxMaxOutput = 64 * 1024
)

// The bounds of an aws_web_identity declaration: those of the STS action.
const (
	CredentialAWSMaxAudiences      = 10
	CredentialAWSMaxAudienceLength = 1000
	CredentialAWSMinDuration       = 60 * time.Second
	CredentialAWSMaxDuration       = time.Hour
)

// CodeCredentialApp is a request for an app a credential source's apps
// does not list: the token is never sent for it.
const CodeCredentialApp = "auth.forbidden.credential_app"

// CredentialDecl is one credential source of the node's file. Nothing in it
// is a secret and none belongs in it: the command, its arguments and the
// audience are never to hold one.
type CredentialDecl struct {
	// Kind is exec, client_credentials or aws_web_identity.
	Kind string `json:"kind,omitempty"`
	// Hosts are the hostnames (or IP addresses) the token may be sent to,
	// each optionally with a port ("gw.example.com:8443"; the default is 443):
	// required, non-empty. A request to any other host or port, or over http
	// to a host that is not loopback, is refused before it is made.
	Hosts []string `json:"hosts,omitempty"`
	// Apps are the apps that may name the source in a header: required,
	// non-empty, each a name ("*" is not one).
	Apps []string `json:"apps,omitempty"`
	// PerApp keeps a token for each app that asks.
	PerApp bool `json:"per_app,omitempty"`

	// Command is the exec kind's argv: an absolute path, then its arguments.
	Command []string `json:"command,omitempty"`
	// Env names the node's own variables the command receives, through the
	// node's --env-refs list.
	Env []string `json:"env,omitempty"`
	// Timeout is the exec kind's deadline (default 10s, at most 60s).
	Timeout *Duration `json:"timeout,omitempty"`
	// MaxOutput is the most bytes the command may print (default 16 KiB, at
	// most 64 KiB).
	MaxOutput int `json:"max_output,omitempty"`

	// Audience and Scope are the client_credentials kind's request.
	Audience string `json:"audience,omitempty"`
	Scope    string `json:"scope,omitempty"`

	// Audiences, SigningAlgorithm, Duration and Region are the
	// aws_web_identity kind's request to sts:GetWebIdentityToken: the aud
	// claim (1 to 10 strings of 1 to 1000 characters; required), ES384
	// (default) or RS256, the token's life (60s to 1h, default 15m) and the
	// Regional STS endpoint (default the node's AWS Region).
	Audiences        []string  `json:"audiences,omitempty"`
	SigningAlgorithm string    `json:"signing_algorithm,omitempty"`
	Duration         *Duration `json:"duration,omitempty"`
	Region           string    `json:"region,omitempty"`
}

var (
	credentialNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	hostnameRE       = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)
	awsRegionRE      = regexp.MustCompile(`^[a-z]{2,5}(-[a-z]+)+-[0-9]{1,2}$`)
	credEnvNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidCredentialName reports whether name is a credential source's name
// (the one a provider's is).
func ValidCredentialName(name string) bool { return credentialNameRE.MatchString(name) }

// splitCredentialHost is a hosts entry's host (lower-cased) and port: the
// default is 443.
func splitCredentialHost(h string) (host string, port int, ok bool) {
	port = 443
	switch {
	case strings.HasPrefix(h, "["):
		hh, p, err := net.SplitHostPort(h)
		if err != nil {
			return "", 0, false
		}
		h = hh
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", 0, false
		}
		port = n
	case strings.Count(h, ":") == 1:
		i := strings.LastIndex(h, ":")
		n, err := strconv.Atoi(h[i+1:])
		if err != nil || n < 1 || n > 65535 {
			return "", 0, false
		}
		h, port = h[:i], n
	}
	if len(h) == 0 || len(h) > 253 || (net.ParseIP(h) == nil && !hostnameRE.MatchString(h)) {
		return "", 0, false
	}
	return strings.ToLower(h), port, true
}

func loopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// AllowsRequest reports whether the token may be sent to scheme://host:port
// ("" port: the scheme's default), and why not when it may not: the request
// must be https unless its host is loopback, and its host and port must be
// one a hosts entry names.
func (d CredentialDecl) AllowsRequest(scheme, host, port string) (string, bool) {
	host = strings.ToLower(host)
	scheme = strings.ToLower(scheme)
	if scheme != "https" && !(scheme == "http" && loopbackHost(host)) {
		return "the token is sent over https only (http to a loopback host excepted)", false
	}
	n := 443
	if scheme == "http" {
		n = 80
	}
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil {
			return "the request's port is not a number", false
		}
		n = p
	}
	for _, e := range d.Hosts {
		if h, p, ok := splitCredentialHost(e); ok && h == host && p == n {
			return "", true
		}
	}
	return "the host and port are not among the source's hosts", false
}

// AllowsApp reports whether app may name the source: only a listed one.
func (d CredentialDecl) AllowsApp(app string) bool {
	return app != "" && slices.Contains(d.Apps, app)
}

// Validate checks the declaration written at field (credential.<name>).
func (d CredentialDecl) Validate(field string) error {
	var ds []Detail
	bad := func(sub, code, msg string) { ds = append(ds, FieldDetail(field+"."+sub, code, msg)) }
	switch d.Kind {
	case CredentialKindExec, CredentialKindClientCredentials, CredentialKindAWSWebIdentity:
	case "":
		bad("kind", "required", "kind is required: exec, client_credentials or aws_web_identity")
	default:
		bad("kind", "enum", "kind must be exec, client_credentials or aws_web_identity")
	}
	if len(d.Hosts) == 0 {
		bad("hosts", "required", "hosts is required: the hostnames the token may be sent to")
	}
	for i, h := range d.Hosts {
		if _, _, ok := splitCredentialHost(h); !ok {
			ds = append(ds, FieldDetail(fmt.Sprintf("%s.hosts[%d]", field, i), "format", "a hostname or an IP address, with an optional :port, without a scheme or a path"))
		}
	}
	if len(d.Apps) == 0 {
		bad("apps", "required", "apps is required: the apps that may name this source (\"*\" is not allowed)")
	}
	for i, a := range d.Apps {
		if !ValidAppName(a) {
			ds = append(ds, FieldDetail(fmt.Sprintf("%s.apps[%d]", field, i), "format", AppNameRule))
		}
	}
	exec := d.Kind == CredentialKindExec
	cc := d.Kind == CredentialKindClientCredentials
	if exec {
		if len(d.Command) == 0 || d.Command[0] == "" {
			bad("command", "required", "command is required: an absolute path, then its arguments")
		} else if !filepath.IsAbs(d.Command[0]) {
			ds = append(ds, FieldDetail(field+".command[0]", "format", "the command's program is an absolute path"))
		}
		for i, n := range d.Env {
			if !credEnvNameRE.MatchString(n) {
				ds = append(ds, FieldDetail(fmt.Sprintf("%s.env[%d]", field, i), "format", "the name of an environment variable"))
			}
		}
		if d.Timeout != nil && (d.Timeout.D() <= 0 || d.Timeout.D() > CredentialExecMaxTimeout) {
			bad("timeout", "range", "timeout is more than 0 and at most 60s")
		}
		if d.MaxOutput < 0 || d.MaxOutput > CredentialExecMaxMaxOutput {
			bad("max_output", "range", "max_output is 0 (the default, 16 KiB) up to 65536")
		}
	} else if d.Kind != "" {
		if len(d.Command) > 0 || len(d.Env) > 0 || d.Timeout != nil || d.MaxOutput != 0 {
			bad("command", "kind", "command, env, timeout and max_output belong to the exec kind")
		}
	}
	if cc {
		if d.Audience == "" {
			bad("audience", "required", "audience is required: the audience the issuer mints the token for")
		}
	} else if d.Kind != "" && (d.Audience != "" || d.Scope != "") {
		bad("audience", "kind", "audience and scope belong to the client_credentials kind")
	}
	aws := d.Kind == CredentialKindAWSWebIdentity
	if aws {
		if n := len(d.Audiences); n == 0 || n > CredentialAWSMaxAudiences {
			bad("audiences", "range", "audiences is required: 1 to 10 audiences for the token's aud claim")
		}
		for i, a := range d.Audiences {
			if len(a) < 1 || len(a) > CredentialAWSMaxAudienceLength {
				ds = append(ds, FieldDetail(fmt.Sprintf("%s.audiences[%d]", field, i), "length", "an audience is 1 to 1000 characters"))
			}
		}
		if d.SigningAlgorithm != "" && d.SigningAlgorithm != "ES384" && d.SigningAlgorithm != "RS256" {
			bad("signing_algorithm", "enum", "signing_algorithm is ES384 (the default) or RS256")
		}
		if d.Duration != nil && (d.Duration.D() < CredentialAWSMinDuration || d.Duration.D() > CredentialAWSMaxDuration) {
			bad("duration", "range", "duration is 60s to 1h (the default is 15m)")
		}
		if d.Region != "" && !awsRegionRE.MatchString(d.Region) {
			bad("region", "format", "region is a Regional STS endpoint's, such as us-east-1 (the global endpoint does not issue these tokens)")
		}
	} else if d.Kind != "" && (len(d.Audiences) > 0 || d.SigningAlgorithm != "" || d.Duration != nil || d.Region != "") {
		bad("audiences", "kind", "audiences, signing_algorithm, duration and region belong to the aws_web_identity kind")
	}
	if len(ds) > 0 {
		return Invalid("invalid credential source", ds...)
	}
	return nil
}

// ValidateCredentialSources checks the node's credential sources, each at
// sources.<name> (the file is the operator's: names, hosts, apps, and what the
// kind needs).
func ValidateCredentialSources(decls map[string]CredentialDecl) error {
	var ds []Detail
	for _, name := range sortedKeys(decls) {
		f := "sources." + name
		if !ValidCredentialName(name) {
			ds = append(ds, FieldDetail(f, "format", "a credential source's name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'"))
		}
		if err := decls[name].Validate(f); err != nil {
			ds = append(ds, As(err).Details...)
		}
	}
	if len(ds) > 0 {
		return Invalid("invalid credential sources", ds...)
	}
	return nil
}

// CredentialBinding is what a CredentialSources lookup answers: the source
// and the rule of the declaration it came from.
type CredentialBinding struct {
	Source CredentialSource
	// Hosts and Apps are the declaration's: where the token may be sent and
	// which apps may ask (empty: any).
	Hosts []string
	Apps  []string
	// ID is the declaration's identity (a digest of its text): it changes when
	// the declaration does, so a client built against the old one is not reused.
	ID string
}

// AllowsRequest is CredentialDecl.AllowsRequest of the binding's rule.
func (b CredentialBinding) AllowsRequest(scheme, host, port string) (string, bool) {
	return CredentialDecl{Hosts: b.Hosts}.AllowsRequest(scheme, host, port)
}

// AllowsApp is CredentialDecl.AllowsApp of the binding's rule.
func (b CredentialBinding) AllowsApp(app string) bool {
	return CredentialDecl{Apps: b.Apps}.AllowsApp(app)
}

// CredentialSources finds a credential source by name, as the node's file
// defines it (the root loads it at boot and reloads it). A name the file does
// not hold is not_found.credential_source; an app the source's apps leave out
// is auth.forbidden.credential_app; a source the node cannot run
// (client_credentials without an issuer) is refused with the reason.
type CredentialSources interface {
	Lookup(ctx context.Context, app, name string) (CredentialBinding, error)
}

// CredentialExpirer is the optional face of a source whose cached token can be
// dropped: the request path asks it after a 401, so the retry mints a new one.
type CredentialExpirer interface {
	Expire(in SecretContext)
}

// CredentialRules is what the settings writers know of the node's credential
// sources: the apps a source admits, and whether it is defined at all.
type CredentialRules interface {
	CredentialApps(name string) (apps []string, ok bool)
}

// credentialRefDetails refuses, in s, a model header that names a source the
// rules do not define, or whose apps leave out s.App (when s names one), at the
// key the header was written.
func credentialRefDetails(s AppSettings, rules CredentialRules) []Detail {
	var ds []Detail
	check := func(path, value string) {
		for _, p := range SplitReferences(value) {
			if p.Credential == "" {
				continue
			}
			var apps []string
			ok := false
			if rules != nil {
				apps, ok = rules.CredentialApps(p.Credential)
			}
			switch {
			case !ok:
				ds = append(ds, FieldDetail(path, "credential_source", fmt.Sprintf("the header names the credential source %q, which this node does not define (its --credential-sources file)", p.Credential)))
			case s.App != "" && !CredentialDecl{Apps: apps}.AllowsApp(s.App):
				ds = append(ds, FieldDetail(path, "credential_apps", fmt.Sprintf("the credential source %q does not admit the app %q", p.Credential, s.App)))
			}
		}
	}
	walkSettingsStrings(s, func(path, value string) {
		if isModelHeaderPath(path) {
			check(path, value)
		}
	})
	return ds
}

var modelHeaderPathRE = regexp.MustCompile(`^(app\.model|model\.[^.]+|actor\.[^.]+\.model)(\.fallbacks\[\d+\])?\.headers\..+$`)

var modelKeyPathRE = regexp.MustCompile(`^(app\.model|model\.[^.]+|actor\.[^.]+\.model)(\.fallbacks\[\d+\])?\.(api_key|base_url)$`)

func isModelHeaderPath(path string) bool { return modelHeaderPathRE.MatchString(path) }

// settingsCredentialPlaceDetails refuses a credential reference written
// anywhere but a model header value (docs/2026-12-20-design-credential-sources.md):
// not an api_key, a base_url, a var or another credential's declaration.
func settingsCredentialPlaceDetails(s AppSettings) []Detail {
	var ds []Detail
	walkSettingsStrings(s, func(path, value string) {
		if isModelHeaderPath(path) || modelKeyPathRE.MatchString(path) {
			return // ModelConfig.Validate says it, at the same key
		}
		if HasCredentialRef(value) {
			ds = append(ds, CredentialPlaceDetail(path))
		}
	})
	return ds
}

// CredentialPlaceDetail is the refusal of a credential reference at field.
func CredentialPlaceDetail(field string) Detail {
	return FieldDetail(field, "credential_place", "a ${credential:<name>} reference is written only in a model header value (model.<role>.headers.<name>)")
}

// HasCredentialRef reports whether value holds a ${credential:<name>} reference.
func HasCredentialRef(value string) bool {
	for _, p := range SplitReferences(value) {
		if p.Credential != "" {
			return true
		}
	}
	return false
}
