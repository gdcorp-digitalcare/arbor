package agentcore

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// A session's endpoint is an address the node will send a signed request, the daemon's token and the
// repository's credential to. The service returns it in a response header, and a value that is not an
// AgentCore address of the runtimes' region must never be stored, signed to or dialled.
//
// The rule is one structure and no heuristic, the one form a live run read (2026-12-18, us-east-1): the host is exactly
//
//	<id>.runtime.bedrock-agentcore.<region>.<domain>
//
// where <id> is one label (24 characters in the run), runtime and bedrock-agentcore are the whole of the next two
// labels, <region> is the configured region and nothing else, and <domain> is on.aws
// (the aws partition's). The run read https://<id>.runtime.bedrock-agentcore.us-east-1.on.aws from the command API's response header,
// and the same host answered the control routes and the MCP route over SigV4 for the service bedrock-agentcore. It is
// not the SDK's address of the service (bedrock-agentcore.<region>.amazonaws.com, which is the API's) and nothing of
// the first design's guess (an id under that address) was ever served. A host that is anything else (another service's,
// a bucket a customer named to look like this one, a name with no region, the port-prefixed form, the API's own
// address, the FIPS service) is refused.
//
// What the form cannot do is tell this account's runtime from another account's AgentCore endpoint: any session of the
// service in the region has this shape. That leaks nothing. The address is never taken from a caller: it is the service's
// own response to a call made on the configured runtime ARN, so the node only ever meets the address of a session of that
// runtime; and a signed request to another account's runtime is refused by AWS (the signature names this account's
// credentials, which that runtime's policy does not admit) before any container sees the node's token or a repository's
// credential. The fixed labels are what keep every other service and every customer's name (a Lambda function URL is
// <id>.lambda-url.<region>.on.aws) out.

// sessionPartition is the one partition whose session address form has been observed, and sessionDomain the domain of a
// session address in it. Another partition is refused at the boot, saying its form has not been observed: a form is added
// by a code change when it has been seen.
const (
	sessionPartition = "aws"
	sessionDomain    = "on.aws"
)

// serviceLabel is the label every AgentCore address carries, the whole of it, and runtimeLabel the one a session's
// address carries before it (the data plane of a runtime).
const (
	serviceLabel = "bedrock-agentcore"
	runtimeLabel = "runtime"
)

// idLabel is a session's id: one label of letters and digits and single hyphens, never the port prefix's
// double hyphen and never the service's own name.
var idLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9]|-[a-z0-9])*$`)

// checkEndpoint is the base URL (https and the host) of the raw header value, or the refusal that names
// what is wrong with it. region is the runtimes' region.
func checkEndpoint(raw, region string) (string, error) {
	bad := func(format string, a ...any) (string, error) {
		return "", fmt.Errorf("%w: %s", ErrEndpointRefused, fmt.Sprintf(format, a...))
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return bad("%q is not a URL", clip(raw))
	}
	if u.Scheme != "https" {
		return bad("%s is not https", u.Redacted())
	}
	if u.User != nil {
		return bad("the address of %s carries a user", u.Hostname())
	}
	if u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return bad("the address of %s has a path, a query or a fragment", u.Hostname())
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if _, err := netip.ParseAddr(host); err == nil {
		return bad("%s is an IP address: a session is a name under AWS's domain", host)
	}
	if p := u.Port(); p != "" && p != "443" {
		return bad("%s is on port %s, not 443", host, p)
	}
	id, rest, ok := strings.Cut(host, ".")
	if !ok || !idLabel.MatchString(id) || len(id) > 63 || id == serviceLabel || id == runtimeLabel {
		return bad("%s does not begin with one session id label", host)
	}
	if rest != runtimeLabel+"."+serviceLabel+"."+region+"."+sessionDomain {
		return bad("%s is not <id>.%s.%s.%s.%s", host, runtimeLabel, serviceLabel, region, sessionDomain)
	}
	return "https://" + host, nil
}

func clip(s string) string {
	if len(s) > 80 {
		return s[:80] + "..."
	}
	return s
}
