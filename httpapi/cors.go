package httpapi

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// CORS on the API (docs/2026-10-10-design-http.md §5, docs/2026-11-08-plan-defects.md F1):
// a browser app on another origin calls the node when its origin is one
// the operator lists (--cors-origins, ARBOR_CORS_ORIGINS, arbor.yaml's
// dev.cors; none by default). The edge answers the preflight itself and
// stamps the headers on every response of the handler: the API, the SSE
// streams, the registry under /npm/ and /healthz alike, so an error
// envelope is readable by the page that caused it. A named origin is
// allowed credentials (the bearer token, a cookie the app's own BFF set);
// the wildcard "*", a development node's only, allows every origin and
// never credentials (a browser refuses a credentialed answer to *). The
// console's own origin is always allowed: the node's public URL, and a
// request whose origin is the host it was sent to. An origin not listed is
// sent nothing: no header, and its preflight falls through to the API's
// 405 envelope.

// corsAllowMethods are the methods the route table uses.
const corsAllowMethods = "GET, POST, PUT, PATCH, DELETE"

// corsAllowHeaders are the request headers a browser app may send: the
// credential, the bodies, a stream's resume, the platform's own headers
// and the W3C trace context.
const corsAllowHeaders = "Authorization, Content-Type, Accept, Last-Event-ID, If-None-Match, " +
	"X-Arbor-Session-Token, X-Arbor-On-Behalf-Of, X-Arbor-Contract, X-Arbor-Price-Sheet, Idempotency-Key, traceparent, tracestate"

// corsExposeHeaders are the response headers a page may read beyond the
// safelisted ones.
const corsExposeHeaders = "Server, ETag, Retry-After, Location, Content-Disposition, Content-Length, X-Arbor-Price-Sheet-Version"

// corsMaxAge is how long a browser may cache a preflight, in seconds.
const corsMaxAge = "600"

// ValidateCORSOrigins checks --cors-origins: each entry is an origin
// (scheme://host[:port], http or https, nothing after it) or "*", which
// only a development node takes. A bad entry is req.invalid with a
// detail on cors_origins.
func ValidateCORSOrigins(origins []string, dev bool) error {
	var details []domain.Detail
	for _, o := range origins {
		if o == "*" {
			if !dev {
				details = append(details, domain.Detail{Field: "cors_origins", Code: "dev_only", Message: "* (any origin) is a development node's only (--dev); list the origins", Value: o})
			}
			continue
		}
		if _, ok := originOf(o); !ok {
			details = append(details, domain.Detail{Field: "cors_origins", Code: "format", Message: o + ": an origin is scheme://host[:port] (http or https), with no path", Value: o})
		}
	}
	if len(details) > 0 {
		return domain.Invalid("invalid CORS origins", details...)
	}
	return nil
}

// originOf is o as an origin, lowercased: scheme://host[:port] with nothing
// after it; ok is false for anything else.
func originOf(o string) (string, bool) {
	u, err := url.Parse(o)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.Contains(u.Host, "*") ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.Opaque != "" {
		return "", false
	}
	return strings.ToLower(u.Scheme + "://" + u.Host), true
}

// corsPolicy is the edge's reading of Deps.CORSOrigins and PublicURL.
type corsPolicy struct {
	any     bool
	origins map[string]bool
}

func newCORSPolicy(origins []string, publicURL string) corsPolicy {
	p := corsPolicy{origins: map[string]bool{}}
	for _, o := range origins {
		if o == "*" {
			p.any = true
			continue
		}
		if n, ok := originOf(o); ok {
			p.origins[n] = true
		}
	}
	if u, err := url.Parse(publicURL); err == nil && u.Host != "" {
		if n, ok := originOf(u.Scheme + "://" + u.Host); ok {
			p.origins[n] = true
		}
	}
	return p
}

// allow decides r's origin: named (a listed origin, the public URL's, or
// the host the request was sent to), any (the wildcard), or neither.
func (p corsPolicy) allow(r *http.Request, origin string) (named, any bool) {
	n, ok := originOf(origin)
	if !ok {
		return false, false
	}
	if p.origins[n] {
		return true, false
	}
	if u, _ := url.Parse(n); u != nil && strings.EqualFold(u.Host, r.Host) {
		return true, false // the console's own origin: the node it is served from
	}
	return false, p.any
}

// cors stamps the headers for an allowed origin on w and answers a
// preflight; handled is true when it did (nothing else runs).
func (s *Server) cors(w http.ResponseWriter, r *http.Request) (handled bool) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	named, any := s.corsPolicy.allow(r, origin)
	if !named && !any {
		return false
	}
	h := w.Header()
	h.Add("Vary", "Origin")
	if named {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
	} else {
		h.Set("Access-Control-Allow-Origin", "*")
	}
	if r.Method != http.MethodOptions || r.Header.Get("Access-Control-Request-Method") == "" {
		h.Set("Access-Control-Expose-Headers", corsExposeHeaders)
		return false
	}
	h.Add("Vary", "Access-Control-Request-Method")
	h.Add("Vary", "Access-Control-Request-Headers")
	h.Set("Access-Control-Allow-Methods", corsAllowMethods)
	h.Set("Access-Control-Allow-Headers", corsAllowHeaders)
	h.Set("Access-Control-Max-Age", corsMaxAge)
	w.WriteHeader(http.StatusNoContent)
	return true
}
