package control

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// The default client never uses a proxy: with AllowPlainHTTP the bearer token and the git
// credential would otherwise go to whatever proxy the node's environment names, in the clear.
func TestTheDefaultClientIgnoresTheEnvironmentsProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	c, err := New(Config{Endpoint: "http://10.0.0.5:8000", Token: "wst_x", AllowPlainHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Fatalf("transport = %#v: want its own with no Proxy func", c.http.Transport)
	}
}

func TestAConfigPrintsWithoutItsToken(t *testing.T) {
	cfg := Config{Endpoint: "http://127.0.0.1:8000", Token: "wst_SECRETSECRET"}
	for _, s := range []string{fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg), fmt.Sprint(&cfg)} {
		if strings.Contains(s, "SECRET") {
			t.Fatalf("a config prints its token: %s", s)
		}
	}
}
