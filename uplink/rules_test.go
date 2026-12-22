package uplink

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuleSyntax(t *testing.T) {
	for _, s := range []string{"* /v1/apps/a/sessions/", "GET,POST,DELETE /v1/apps/a/connections/", "GET /v1/me", "PATCH /a%2Fb", "* /"} {
		r, err := ParseRule(s)
		require.NoError(t, err, s)
		assert.Equal(t, s, r.String())
	}
	for _, s := range []string{"", "GET", "GET  /a", " GET /a", "get /a", "GET, /a", ",GET /a", "GET /a b", "GET a", "GET /a?b", "GET /a#b", "GET /a%2", "GET /a%zz", "* /é", `GET /a"b`, `GET /a\b`, "GET\t/a"} {
		_, err := ParseRule(s)
		assert.Error(t, err, "%q", s)
	}
}

func TestTheMatcher(t *testing.T) {
	rules, err := ParseRules([]string{"GET,POST,DELETE /v1/apps/a/connections/", "GET /v1/me", "* /v1/apps/a/sessions/"})
	require.NoError(t, err)
	for _, c := range []struct {
		method, path string
		ok           bool
	}{
		{"GET", "/v1/apps/a/connections", true}, // the prefix without its last /
		{"GET", "/v1/apps/a/connections/", true},
		{"POST", "/v1/apps/a/connections/x/authorize", true},
		{"PUT", "/v1/apps/a/connections/x", false}, // not among the methods
		{"GET", "/v1/apps/a/connectionsx", false},
		{"GET", "/v1/me", true},
		{"GET", "/v1/me/", false}, // exact
		{"POST", "/v1/me", false},
		{"GET", "/V1/me", false}, // case-sensitive
		{"PATCH", "/v1/apps/a/sessions/s1/x", true},
		{"GET", "/v1/apps/b/sessions/s1", false},
		{"GET", "/v1/apps/a/sessions%2Fs1", false}, // byte for byte, before decoding
		{"GET", "/v1/apps/a/sessions", true},
	} {
		assert.Equal(t, c.ok, rules.Admits(c.method, c.path), "%s %s", c.method, c.path)
	}
	assert.False(t, Rules(nil).Admits("GET", "/"))
}

func TestPathProblems(t *testing.T) {
	for p, want := range map[string]string{
		"/v1/apps/a/sessions/s1":    "",
		"/v1/apps/a/sessions/":      "",
		"/":                         "",
		"/v1/a%20b/%7E":             "",
		"/v1/a%2Fb":                 PathEncodedSlash,
		"/v1/a%2fb":                 PathEncodedSlash,
		"/v1//a":                    PathEmptySegment,
		"//v1":                      PathEmptySegment,
		"/v1/./a":                   PathDotSegment,
		"/v1/../a":                  PathDotSegment,
		"/v1/%2e%2E/a":              PathDotSegment,
		"/v1/.%2e":                  PathDotSegment,
		"/v1/%2E":                   PathDotSegment,
		"/v1/...":                   "",
		"/v1/.well-known":           "",
		"v1":                        PathNotAbsolute,
		"":                          PathNotAbsolute,
		"/v1/apps/a/sessions/x/../": PathDotSegment,
	} {
		assert.Equal(t, want, PathProblem(p), p)
	}
}

func TestHeaders(t *testing.T) {
	for _, h := range []string{"connection", "keep-alive", "proxy-authorization", "proxy-x", "te", "trailer", "transfer-encoding", "upgrade"} {
		assert.True(t, HopByHop(h), h)
	}
	for _, h := range []string{"authorization", "host", "content-length", "proxy"} {
		assert.False(t, HopByHop(h), h)
	}
	assert.True(t, PlatformHeader("cf-connecting-ip") && PlatformHeader("cdn-loop"))
	assert.False(t, PlatformHeader("x-forwarded-for"))
}
