package soak

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The live guard: a soak that spends real money must say so (--live).
//
// No route reports the node's own model flags (the base layer of every
// agent's policy), so the guard reads what is visible from a client:
//
//  1. the server: a node that is not on loopback is never assumed free;
//  2. the app's settings (GET /v1/admin/apps/{app}/settings): a model the
//     settings pin with an api or base_url;
//  3. the first session's pinned params (GET /v1/apps/{app}/sessions/{id}): every
//     agent's resolved model config, node flags merged in. A session is
//     created for this (and terminated when the guard refuses); no message
//     is posted to it.
//
// A model config is a real provider when its api is one the framework
// ships a network provider for (anthropic, chat, responses, or empty: the
// node's default, responses) and its base_url is not on loopback (a local
// Ollama is free). Any other api (scripted, a test double) is not.

// CodeLiveRequired is the guard's refusal.
const CodeLiveRequired = "req.live_required"

// realAPIs are the APIs whose providers call a paid network endpoint.
var realAPIs = map[string]bool{"": true, "responses": true, "chat": true, "anthropic": true}

// IsLoopback says whether a URL's host is the local machine.
func IsLoopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// realEndpoints scans a JSON document for model configs (objects with a
// "model" string) and returns "api base_url" for each real one, sorted and
// distinct. With explicitOnly, a config naming neither api nor base_url is
// skipped: in settings it inherits the node's flags, which only a pinned
// session shows.
func realEndpoints(raw json.RawMessage, explicitOnly bool) []string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	found := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if _, ok := t["model"].(string); ok {
				api, _ := t["api"].(string)
				base, _ := t["base_url"].(string)
				if !(explicitOnly && api == "" && base == "") && realAPIs[api] && !IsLoopback(base) {
					found[describeEndpoint(api, base)] = true
				}
			}
			for _, x := range t {
				walk(x)
			}
		case []any:
			for _, x := range t {
				walk(x)
			}
		}
	}
	walk(v)
	out := make([]string, 0, len(found))
	for k := range found {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// describeEndpoint names an endpoint without anything secret: the api and
// the base URL's scheme and host.
func describeEndpoint(api, base string) string {
	if api == "" {
		api = "responses (node default)"
	}
	host := "the provider's default URL"
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		host = u.Scheme + "://" + u.Host
	}
	return api + " at " + host
}

func liveRequired(why string) error {
	return domain.New(CodeLiveRequired, fmt.Sprintf("%s; a soak that spends real money must be explicit: pass --live", why))
}
