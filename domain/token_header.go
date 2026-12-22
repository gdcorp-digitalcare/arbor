package domain

import "strings"

// TokenHeaderRefusal says why name cannot be the header a workspace host's
// token rides in, or "" when it can. It is the one rule of the provisioner's
// transport, the control client and the MCP caller: a short name of letters,
// digits and dashes, which is none of the headers the client or the transport
// sets itself or that carry another meaning (Authorization is the default
// carrier and is never named; Host, Content-*, Accept*, the hop-by-hop headers,
// cookies and the signing platform's X-Amz-* are refused).
func TokenHeaderRefusal(name string) string {
	if name == "" || len(name) > 64 {
		return "a header name of 1 to 64 characters"
	}
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-':
		default:
			return "a header name of letters, digits and dashes"
		}
	}
	l := strings.ToLower(name)
	switch l {
	case "authorization", "proxy-authorization", "host", "accept", "accept-encoding", "connection", "proxy-connection", "keep-alive",
		"transfer-encoding", "te", "trailer", "upgrade", "expect", "cookie", "set-cookie", "user-agent", "origin", "referer", "via", "forwarded":
		return "a header that is not one the client or the transport sets itself (" + name + " is)"
	}
	if strings.HasPrefix(l, "content-") || strings.HasPrefix(l, "x-amz-") || strings.HasPrefix(l, "x-forwarded-") || strings.HasPrefix(l, "sec-") {
		return "a header that is not one the client, the transport or a signer sets (" + name + " is)"
	}
	return ""
}
