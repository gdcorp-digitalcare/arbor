package catalog

import (
	"fmt"
	"net/netip"
	"net/url"

	"github.com/loaapp/arbor/domain"
)

// HTTPRequirement is one outbound endpoint the bundle declares
// (Manifest.HTTP, arbor:http) against the settings: where its URL comes
// from (URLSource "bundle" or "settings"; "" when nothing gives one),
// whether it needs a credential (it declares auth) and the credential the
// settings give, as a reader may see it (a reference verbatim, a literal
// as domain.Redacted). Satisfied: it has a URL, and a credential when it
// needs one. MissingEnv is what a use case's environment probe found
// absent on this node (a warning: another node may have it); catalog
// never fills it.
type HTTPRequirement struct {
	Endpoint        string `json:"endpoint"`
	Description     string `json:"description,omitempty"`
	URL             string `json:"url,omitempty"`
	URLSource       string `json:"url_source,omitempty"`
	NeedsCredential bool   `json:"needs_credential"`
	// Connection is the connection an endpoint's auth names: its
	// credential is the calling actor's holder's token, never a setting's
	// (docs/2026-11-10-design-connections.md §5), so it needs none here.
	Connection string   `json:"connection,omitempty"`
	Credential string   `json:"credential,omitempty"`
	Satisfied  bool     `json:"satisfied"`
	MissingEnv []string `json:"missing_env,omitempty"`
}

func httpRequirements(m domain.Manifest, s domain.AppSettings) []HTTPRequirement {
	pins := domain.PinHTTP(m.HTTP, s.HTTP)
	out := make([]HTTPRequirement, 0, len(pins))
	for _, name := range sortedKeys(pins) {
		p := pins[name]
		r := HTTPRequirement{Endpoint: name, Description: m.HTTP[name].Description, URL: p.URL, URLSource: p.URLSource, NeedsCredential: p.Auth != nil && p.Auth.Connection == ""}
		if p.Auth != nil {
			r.Connection = p.Auth.Connection
		}
		if p.Credential != "" {
			r.Credential = domain.Redacted
			if domain.IsSecretRef(p.Credential) {
				r.Credential = p.Credential
			}
		}
		r.Satisfied = p.URL != "" && (!r.NeedsCredential || p.Credential != "")
		out = append(out, r)
	}
	return out
}

// httpMissingDetails are the endpoints a session could not call: no URL
// anywhere, or auth declared and no credential (a CrashRiskDetails part:
// they block a revision and a session as an ungranted import does).
func httpMissingDetails(m domain.Manifest, s domain.AppSettings) []domain.Detail {
	var out []domain.Detail
	for _, r := range httpRequirements(m, s) {
		if r.URL == "" {
			out = append(out, domain.FieldDetail("http."+r.Endpoint+".url", "required", fmt.Sprintf("endpoint %s has no URL: the bundle gives none, so settings must (http.%s.url)", r.Endpoint, r.Endpoint)))
		}
		if r.NeedsCredential && r.Credential == "" {
			out = append(out, domain.FieldDetail("http."+r.Endpoint+".credential", "required", fmt.Sprintf("endpoint %s declares auth; settings give it no credential (http.%s.credential, a secret: or ${VAR} reference)", r.Endpoint, r.Endpoint)))
		}
	}
	return out
}

// httpWarnings are what an operator should look at: settings for an
// endpoint the release does not declare, and a URL on a private or
// loopback address (the node refuses it unless --http-allow allows it).
func httpWarnings(m domain.Manifest, s domain.AppSettings) []domain.Detail {
	var out []domain.Detail
	for _, name := range sortedKeys(s.HTTP) {
		if _, ok := m.HTTP[name]; !ok {
			out = append(out, domain.FieldDetail("http."+name, CodeUnused, fmt.Sprintf("endpoint %q has settings but the release declares no such endpoint", name)))
		}
	}
	pins := domain.PinHTTP(m.HTTP, s.HTTP)
	for _, name := range sortedKeys(pins) {
		if raw := pins[name].URL; raw != "" && !domain.IsSecretRef(raw) && privateHost(raw) {
			out = append(out, domain.FieldDetail("http."+name+".url", "private_host", fmt.Sprintf("endpoint %s points at a private or loopback address; the node refuses it unless the operator allows it (--http-allow)", name)))
		}
	}
	return out
}

// privateHost says a URL names a loopback host, or an address literal a
// node refuses by default.
func privateHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if domain.IsLoopbackHost(host) {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}
