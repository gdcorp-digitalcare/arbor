package uplink

import (
	"fmt"
	"strings"
)

// Rule is one rule of a hello's routes (§6.2), `<methods> <path>`: the
// methods it admits (nil: any, written *) and its path, a prefix when it
// ends in /.
type Rule struct {
	Methods []string
	Path    string
}

// Prefix says the rule's path is a prefix (it ends in /).
func (r Rule) Prefix() bool { return strings.HasSuffix(r.Path, "/") }

// String is the rule as declared.
func (r Rule) String() string {
	m := "*"
	if r.Methods != nil {
		m = strings.Join(r.Methods, ",")
	}
	return m + " " + r.Path
}

// ParseRule reads one rule: `*` or a comma-separated list of upper-case
// methods, one space, and a path that starts with / and holds only the
// characters of a URI path (RFC 3986 pchar and /, a % followed by two hex
// digits), no query.
func ParseRule(s string) (Rule, error) {
	methods, path, ok := strings.Cut(s, " ")
	if !ok || methods == "" || path == "" {
		return Rule{}, fmt.Errorf("the rule %q is not `<methods> <path>`", s)
	}
	var r Rule
	if methods != "*" {
		for _, m := range strings.Split(methods, ",") {
			if m == "" || strings.Trim(m, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
				return Rule{}, fmt.Errorf("the rule %q: %q is not an upper-case method", s, m)
			}
			r.Methods = append(r.Methods, m)
		}
	}
	if path[0] != '/' {
		return Rule{}, fmt.Errorf("the rule %q: its path does not start with /", s)
	}
	for i := 0; i < len(path); i++ {
		c := path[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("-._~!$&'()*+,;=:@/", c) >= 0:
		case c == '%' && i+2 < len(path) && hex(path[i+1]) && hex(path[i+2]):
			i += 2
		default:
			return Rule{}, fmt.Errorf("the rule %q: its path holds %q, which a URI path does not", s, string(c))
		}
	}
	r.Path = path
	return r, nil
}

func hex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// Admits says the rule admits a request: its method among the rule's (or
// the rule's *), and its path the rule's exactly, or, for a prefix, one
// that starts with it or is it without its last / (§6.2). Paths are
// compared byte for byte, case-sensitive, before any decoding.
func (r Rule) Admits(method, path string) bool {
	if r.Methods != nil {
		ok := false
		for _, m := range r.Methods {
			ok = ok || m == method
		}
		if !ok {
			return false
		}
	}
	if !r.Prefix() {
		return path == r.Path
	}
	return strings.HasPrefix(path, r.Path) || path == strings.TrimSuffix(r.Path, "/")
}

// Rules is a declaration: a request is admitted when one rule admits it.
type Rules []Rule

// Admits says one rule of rs admits the request.
func (rs Rules) Admits(method, path string) bool {
	for _, r := range rs {
		if r.Admits(method, path) {
			return true
		}
	}
	return false
}

// ParseRules reads a hello's routes.
func ParseRules(routes []string) (Rules, error) {
	out := make(Rules, 0, len(routes))
	for _, s := range routes {
		r, err := ParseRule(s)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// CheckRoutes holds a hello's routes to the declaration's bounds (§2.2): at
// most MaxRules rules, at most MaxRoutesBytes as compact JSON, each a rule.
// A declaration past them is CloseHello.
func CheckRoutes(routes []string) error {
	if len(routes) > MaxRules {
		return fmt.Errorf("routes holds %d rules: at most %d", len(routes), MaxRules)
	}
	if n := RoutesSize(routes); n > MaxRoutesBytes {
		return fmt.Errorf("routes takes %d bytes as JSON: at most %d", n, MaxRoutesBytes)
	}
	_, err := ParseRules(routes)
	return err
}

// The problems an edge finds in a request's path before it matches the
// rules (§6.2).
const (
	// PathEncodedSlash is a %2F or %2f in a segment: every edge refuses it
	// with 400.
	PathEncodedSlash = "encoded_slash"
	// PathEmptySegment is a // in the path: every edge refuses it with 400.
	PathEmptySegment = "empty_segment"
	// PathDotSegment is a . or .. segment, or its %2E spelling: an edge that
	// sees it (the reference edge) refuses it with 400; one whose platform
	// resolved it first never sees it.
	PathDotSegment = "dot_segment"
	// PathNotAbsolute is a path that does not start with /.
	PathNotAbsolute = "not_absolute"
)

// PathProblem is the first problem of a path as received, or "".
func PathProblem(path string) string {
	if path == "" || path[0] != '/' {
		return PathNotAbsolute
	}
	if strings.Contains(strings.ToLower(path), "%2f") {
		return PathEncodedSlash
	}
	segs := strings.Split(path[1:], "/")
	for i, seg := range segs {
		d := strings.ReplaceAll(strings.ToLower(seg), "%2e", ".")
		if d == "." || d == ".." {
			return PathDotSegment
		}
		if seg == "" && i < len(segs)-1 {
			return PathEmptySegment
		}
	}
	return ""
}

// HopByHop says a header is hop-by-hop, dropped by either side from what
// it carries (§3.1): connection, keep-alive, proxy-*, te, trailer,
// transfer-encoding, upgrade. The name is lower case.
func HopByHop(name string) bool {
	switch name {
	case "connection", "keep-alive", "te", "trailer", "transfer-encoding", "upgrade":
		return true
	}
	return strings.HasPrefix(name, "proxy-")
}

// PlatformHeader says a header is the edge's platform's own, dropped from a
// request (§3.1): every cf-* header and cdn-loop.
func PlatformHeader(name string) bool {
	return strings.HasPrefix(name, "cf-") || name == "cdn-loop"
}
