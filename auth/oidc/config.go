package oidc

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
)

// The configuration's defaults (docs/2026-11-11-design-identity.md §4.2).
const (
	DefaultAudience     = "arbor:{app}"
	DefaultSubjectClaim = "sub"
	DefaultSkew         = 60 * time.Second
	MaxSkew             = 5 * time.Minute
	// DefaultAssertionSkew is the outside issuer's tolerance on a client
	// assertion's time, the first issuer's 5 seconds.
	DefaultAssertionSkew = 5 * time.Second
	DefaultMaxValues     = 50
	DefaultJWKSRefetch   = time.Minute
	DefaultJWKSMaxStale  = 24 * time.Hour
	// AppPlaceholder is what audience names the app by.
	AppPlaceholder = "{app}"
)

// The algorithms the generic implementation verifies: ES256 (ECDSA P-256)
// and EdDSA (Ed25519). Never none, an HMAC or an RSA algorithm.
const (
	ES256 = "ES256"
	EdDSA = "EdDSA"
)

// DefaultAlgorithms is ES256 alone.
func DefaultAlgorithms() []string { return []string{ES256} }

// Subject is the configuration's subject block.
type Subject struct {
	// Claim is the claim the subject is read from (default sub).
	Claim string `yaml:"claim"`
	// Kinds maps a subject prefix to the Arbor audience a subject with that
	// prefix gets ("user:" → member); a subject with no listed prefix is
	// refused, the longest listed prefix deciding.
	Kinds map[string]domain.Audience `yaml:"kinds"`
	// Prefix is put in front of every subject (and the actor's), required
	// when Kinds has the empty prefix.
	Prefix string `yaml:"prefix"`
}

// Config is the outside issuer's file (docs/2026-11-11-design-identity.md §4.2): the
// node's trust root, read at boot. Build it with ParseConfig, which applies
// the defaults of the keys the file leaves out, and check it with Check
// before New.
type Config struct {
	Issuer     string            `yaml:"issuer"`
	JWKS       string            `yaml:"jwks"`
	Algorithms []string          `yaml:"algorithms"`
	TokenType  string            `yaml:"token_type"`
	Audience   string            `yaml:"audience"`
	Apps       []string          `yaml:"apps"`
	Claims     map[string]string `yaml:"claims"`
	Subject    Subject           `yaml:"subject"`
	// Attributes maps an attribute name to the claim it is read from.
	Attributes map[string]string `yaml:"attributes"`
	Name       string            `yaml:"name"`
	Actor      string            `yaml:"actor"`
	Partition  string            `yaml:"partition"`
	// Skew is the node's leeway on the times of the tokens it verifies.
	Skew time.Duration `yaml:"skew"`
	// AssertionSkew is how far the node's clock may be from the issuer's
	// before the issuer refuses a client assertion the node dates (the
	// issuer's tolerance, never the node's leeway): the token source warns
	// when the token endpoint's Date is further than it from the node's
	// clock.
	AssertionSkew time.Duration `yaml:"assertion_skew"`
	MaxValues     int           `yaml:"max_values"`
	JWKSRefetch   time.Duration `yaml:"jwks_refetch"`
	JWKSMaxStale  time.Duration `yaml:"jwks_max_stale"`
	// SignIn is the page a person signs in at, for a client to send them
	// to (GET /v1/capabilities publishes it as auth.sign_in): an absolute
	// https URL (http only to a loopback host) with no fragment. The node
	// never redirects to it and never appends a return address; "" is a
	// deployment that offers no sign-in page.
	SignIn string `yaml:"sign_in"`
}

// fileConfig is the file as read: a key the file leaves out stays nil, so
// an explicit zero is told from an absent key.
type fileConfig struct {
	Issuer     string            `yaml:"issuer"`
	JWKS       string            `yaml:"jwks"`
	Algorithms []string          `yaml:"algorithms"`
	TokenType  string            `yaml:"token_type"`
	Audience   *string           `yaml:"audience"`
	Apps       []string          `yaml:"apps"`
	Claims     map[string]string `yaml:"claims"`
	Subject    struct {
		Claim  *string                    `yaml:"claim"`
		Kinds  map[string]domain.Audience `yaml:"kinds"`
		Prefix string                     `yaml:"prefix"`
	} `yaml:"subject"`
	Attributes    map[string]string `yaml:"attributes"`
	Name          string            `yaml:"name"`
	Actor         string            `yaml:"actor"`
	Partition     string            `yaml:"partition"`
	Skew          *time.Duration    `yaml:"skew"`
	AssertionSkew *time.Duration    `yaml:"assertion_skew"`
	MaxValues     *int              `yaml:"max_values"`
	JWKSRefetch   *time.Duration    `yaml:"jwks_refetch"`
	JWKSMaxStale  *time.Duration    `yaml:"jwks_max_stale"`
	SignIn        string            `yaml:"sign_in"`
}

// ParseConfig reads the issuer file, YAML or JSON (JSON is YAML), refusing
// an unknown key, and applies the defaults of the keys it leaves out. It
// checks the file's shape only; Check is the boot's judgement.
func ParseConfig(data []byte) (Config, error) {
	var f fileConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return Config{}, domain.Invalid("the identity issuer file is empty", domain.FieldDetail("issuer", "required", "the file names the issuer"))
		}
		return Config{}, domain.Invalid("the identity issuer file does not parse", domain.FieldDetail("identity_issuer", "format", err.Error()))
	}
	c := Config{
		Issuer: f.Issuer, JWKS: f.JWKS, Algorithms: f.Algorithms, TokenType: f.TokenType,
		Audience: DefaultAudience, Apps: f.Apps, Claims: f.Claims,
		Subject:    Subject{Claim: DefaultSubjectClaim, Kinds: f.Subject.Kinds, Prefix: f.Subject.Prefix},
		Attributes: f.Attributes, Name: f.Name, Actor: f.Actor, Partition: f.Partition,
		Skew: DefaultSkew, AssertionSkew: DefaultAssertionSkew, MaxValues: DefaultMaxValues, JWKSRefetch: DefaultJWKSRefetch, JWKSMaxStale: DefaultJWKSMaxStale,
		SignIn: f.SignIn,
	}
	if c.Algorithms == nil {
		c.Algorithms = DefaultAlgorithms()
	}
	if f.Audience != nil {
		c.Audience = *f.Audience
	}
	if f.Subject.Claim != nil {
		c.Subject.Claim = *f.Subject.Claim
	}
	if f.Skew != nil {
		c.Skew = *f.Skew
	}
	if f.AssertionSkew != nil {
		c.AssertionSkew = *f.AssertionSkew
	}
	if f.MaxValues != nil {
		c.MaxValues = *f.MaxValues
	}
	if f.JWKSRefetch != nil {
		c.JWKSRefetch = *f.JWKSRefetch
	}
	if f.JWKSMaxStale != nil {
		c.JWKSMaxStale = *f.JWKSMaxStale
	}
	return c, nil
}

// NodeSubjectPrefixes are the prefixes of the node's own subjects: a
// session token's (session:), a managed identity's (u_), a development
// token's (dev-) and the local profile's (local). An outside subject never
// meets them.
func NodeSubjectPrefixes() []string { return []string{"session:", "u_", "dev-", "local"} }

// reservedAttributes are the directory's meaningful keys: an outside
// issuer never names one.
func reservedAttributes() []string { return []string{"scopes", "bootstrap"} }

// sessionScopes are the scopes an outside audience may hold at most
// (docs/2026-11-11-design-identity.md §6).
func sessionScopes() []string {
	return []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
}

// Check is the boot's judgement of the file (docs/2026-11-11-design-identity.md
// §4.2), every failure a req.invalid detail whose field is the key:
// issuer, apps and subject.kinds required; algorithms only ES256 and
// EdDSA; every audience of subject.kinds well formed, not reserved, not
// among operatorAudiences (the node's --operator-audiences) and holding by
// audienceScopes (the node's --audience-scopes rows) no scope beyond the
// session scopes; the effective prefixes disjoint from the node's own
// subjects, the empty one only with subject.prefix; no attribute named
// scopes or bootstrap and every name in the directory's key format; skew
// between 0 and 5m and assertion_skew between 1s and 5m; audience holding
// {app}; the counts and intervals positive;
// sign_in, when set, an absolute https URL (http only to a loopback host)
// with no fragment.
func (c Config) Check(operatorAudiences []domain.Audience, audienceScopes map[domain.Audience][]string) error {
	var d []domain.Detail
	add := func(field, code, msg string) { d = append(d, domain.FieldDetail(field, code, msg)) }

	switch u, err := url.Parse(c.Issuer); {
	case c.Issuer == "":
		add("issuer", "required", "the issuer URL a token's iss must equal")
	case err != nil || !u.IsAbs() || u.Host == "":
		add("issuer", "format", "an absolute URL")
	}
	if c.JWKS != "" {
		if u, err := url.Parse(c.JWKS); err != nil || !u.IsAbs() || u.Host == "" {
			add("jwks", "format", "an absolute URL")
		}
	}
	if len(c.Algorithms) == 0 {
		add("algorithms", "required", "at least one of ES256, EdDSA")
	}
	for _, a := range c.Algorithms {
		if a != ES256 && a != EdDSA {
			add("algorithms", "enum", fmt.Sprintf("%q is not accepted: only ES256 and EdDSA (never none, an HMAC or an RSA algorithm)", a))
		}
	}
	if !strings.Contains(c.Audience, AppPlaceholder) {
		add("audience", "format", "the audience names the app by {app}")
	}
	if len(c.Apps) == 0 {
		add("apps", "required", "the apps on this node that take this issuer's tokens")
	}
	for _, app := range c.Apps {
		if app == "" {
			add("apps", "format", "an app's name is never empty")
		}
	}
	for _, k := range sortedKeys(c.Claims) {
		if k == "" || c.Claims[k] == "" {
			add("claims", "format", "each entry names a claim and the string it must equal")
		}
	}
	if c.Subject.Claim == "" {
		add("subject.claim", "required", "the claim the subject is read from")
	}
	if len(c.Subject.Kinds) == 0 {
		add("subject.kinds", "required", "a map from a subject prefix to the audience it gets")
	}
	for _, p := range sortedKeys(c.Subject.Kinds) {
		a := c.Subject.Kinds[p]
		switch {
		case !domain.ValidAudience(a):
			add("subject.kinds", "format.audience", fmt.Sprintf("the kind %q names a malformed audience %q", p, a))
		case a.Reserved():
			add("subject.kinds", "reserved", fmt.Sprintf("the kind %q names the reserved audience %s: an outside caller is never anonymous, service or authenticated", p, a))
		case slices.Contains(operatorAudiences, a):
			add("subject.kinds", "operator_audience", fmt.Sprintf("the kind %q names %s, an operator audience: an outside caller is never an operator", p, a))
		default:
			if rows, ok := audienceScopes[a]; ok {
				for _, s := range rows {
					if !slices.Contains(sessionScopes(), s) {
						add("subject.kinds", "scopes", fmt.Sprintf("the kind %q names %s, which the audience scopes give %s: an outside audience holds the session scopes at most", p, a, s))
						break
					}
				}
			}
		}
		if p == "" && c.Subject.Prefix == "" {
			add("subject.kinds", "empty_prefix", "the empty prefix needs subject.prefix, so the issuer's subjects never meet the node's own")
			continue
		}
		eff := c.Subject.Prefix + p
		for _, own := range NodeSubjectPrefixes() {
			if strings.HasPrefix(eff, own) || strings.HasPrefix(own, eff) {
				field := "subject.kinds"
				if p == "" {
					field = "subject.prefix"
				}
				add(field, "node_subject", fmt.Sprintf("the subjects of kind %q would meet the node's own (%s)", p, own))
			}
		}
	}
	for _, name := range sortedKeys(c.Attributes) {
		switch {
		case slices.Contains(reservedAttributes(), name):
			add("attributes", "reserved", fmt.Sprintf("%s means something to the node (the directory's key): an outside issuer never names it", name))
		case !domain.ValidAttributeKey(name):
			add("attributes", "format", fmt.Sprintf("%q: attribute names are ^[a-z][a-z0-9_.-]{0,63}$", name))
		}
		if c.Attributes[name] == "" {
			add("attributes", "format", fmt.Sprintf("the attribute %s names no claim", name))
		}
	}
	if c.Actor != "" {
		if parts := strings.Split(c.Actor, "."); slices.Contains(parts, "") {
			add("actor", "format", "a claim path, act.sub for RFC 8693")
		}
	}
	if c.Skew < 0 || c.Skew > MaxSkew {
		add("skew", "range", fmt.Sprintf("between 0 and %s", MaxSkew))
	}
	if c.AssertionSkew < time.Second || c.AssertionSkew > MaxSkew {
		// Date has one-second resolution: nothing under a second is measured
		add("assertion_skew", "range", fmt.Sprintf("between 1s and %s", MaxSkew))
	}
	if c.MaxValues < 1 {
		add("max_values", "range", "at least 1")
	}
	if c.JWKSRefetch <= 0 {
		add("jwks_refetch", "range", "a positive interval")
	}
	if c.JWKSMaxStale <= 0 {
		add("jwks_max_stale", "range", "a positive interval")
	}
	if c.SignIn != "" {
		u, err := url.Parse(c.SignIn)
		switch {
		case err != nil || !u.IsAbs() || u.Host == "":
			add("sign_in", "format", "an absolute URL, the page a person signs in at")
		case u.Fragment != "" || strings.Contains(c.SignIn, "#"):
			add("sign_in", "format", "a URL with no fragment")
		case u.Scheme == "https", u.Scheme == "http" && domain.IsLoopbackHost(u.Hostname()):
		default:
			add("sign_in", "scheme", "https, or http to a loopback host")
		}
	}
	if len(d) > 0 {
		return domain.Invalid("the identity issuer file is refused", d...)
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
