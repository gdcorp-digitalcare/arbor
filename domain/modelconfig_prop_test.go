package domain_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loaapp/arbor/domain"
)

// Property tests share two knobs, read only here: ARBOR_PROPS_N scales the
// number of generated cases (default: each test's own, a few thousand) and
// ARBOR_PROPS_SEED replaces the fixed seed. Case i of a run draws from
// rand.NewPCG(seed, i), so a failure names the seed and the case and is
// replayed by that pair alone.

func propN(t *testing.T, def int) int {
	t.Helper()
	if v := os.Getenv("ARBOR_PROPS_N"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("ARBOR_PROPS_N=%q is not a positive count", v)
		}
		return n
	}
	return def
}

func propSeed(t *testing.T, def uint64) uint64 {
	t.Helper()
	if v := os.Getenv("ARBOR_PROPS_SEED"); v != "" {
		s, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			t.Fatalf("ARBOR_PROPS_SEED=%q is not a seed", v)
		}
		return s
	}
	return def
}

func pick[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }

// --- ModelConfig.Merge: credentials are scoped to an origin -------------
//
// The rule (ModelConfig.Merge, model.md §17.1): a layer is merged field by
// field, the later layer winning each field it sets (options and headers
// key by key, headers case-blind with "" removing one). The credentials
// (api_key, headers) a config carries ride on only while the merged
// config's effective base URL (its base_url, else its API's home, the
// default API's when it names none) keeps the same origin: scheme, host
// (case-blind) and port (the scheme's default made explicit); a URL whose
// authority is a reference ("${VAR}", "secret:<ref>") is its own origin as
// written. A layer that moves the origin starts with no inherited
// credential and carries only its own.
//
// The oracle below never calls the code's origin function: each base URL
// in the pool is written down with the origin a reader of the rule gives
// it, so the property checks the parsing as well as the merge.

type originURL struct{ raw, origin string }

var originPool = []originURL{
	{"https://gw.example.com/v1/acct/gw", "https://gw.example.com:443"},
	{"https://GW.example.com:443/other", "https://gw.example.com:443"},
	{"https://gw.example.com", "https://gw.example.com:443"},
	{"https://gw.example.com/v1?x=1", "https://gw.example.com:443"},
	{"https://gw.example.com:8443/v1", "https://gw.example.com:8443"},
	{"http://gw.example.com/v1", "http://gw.example.com:80"},
	{"HTTP://gw.example.com:80/x", "http://gw.example.com:80"},
	{"https://evil.example.net/v1", "https://evil.example.net:443"},
	{"https://gw.example.com@evil.example.net/v1", "https://evil.example.net:443"},
	{"https://gw.example.com:443@evil.example.net/v1", "https://evil.example.net:443"},
	{"https://gw.example.com.evil.example.net/v1", "https://gw.example.com.evil.example.net:443"},
	{"https://evil-gw.example.com/v1", "https://evil-gw.example.com:443"},
	{`https://evil.example.net\@gw.example.com/v1`, "backslash"},
	{"http://127.0.0.1:8080/v1", "http://127.0.0.1:8080"},
	{"http://127.0.0.1:8080", "http://127.0.0.1:8080"},
	{"http://localhost:11434/v1", "http://localhost:11434"},
	{"https://api.openai.com/v1", "https://api.openai.com:443"},
	{"https://API.OPENAI.COM:443/v2", "https://api.openai.com:443"},
	{"https://api.anthropic.com", "https://api.anthropic.com:443"},
	{"https://api.anthropic.com:443/v1", "https://api.anthropic.com:443"},
	{"${GW_BASE}/v1", "ref:${GW_BASE}"},
	{"${GW_BASE}/v2", "ref:${GW_BASE}"},
	{"${OTHER_BASE}/v1", "ref:${OTHER_BASE}"},
	{"https://${ACCOUNT}.gw.example.com/v1", "ref:https://${ACCOUNT}.gw.example.com"},
	{"secret:gw-base", "ref:secret:gw-base"},
	{"secret:gw-base/v2", "ref:secret:gw-base"},
}

// apiOrigin is where an API's calls go when the config gives no base URL:
// the hosted built-ins' homes; chat and any other registered API have none.
var apiOrigin = map[string]string{
	"":          "https://api.openai.com:443", // the default API, responses
	"responses": "https://api.openai.com:443",
	"anthropic": "https://api.anthropic.com:443",
	"chat":      "",
	"scripted":  "",
}

var originOf = func() map[string]string {
	m := map[string]string{}
	for _, u := range originPool {
		m[u.raw] = u.origin
	}
	return m
}()

func expectedOrigin(api, base string) string {
	if base != "" {
		return originOf[base]
	}
	return apiOrigin[api]
}

var headerNames = []string{"Authorization", "authorization", "AUTHORIZATION", "cf-aig-authorization", "Cf-Aig-Authorization", "X-Gw"}

// genLayer is layer j: every field set or not at random, its credentials
// marked with j ("k3", "h3") so a credential in a result names the layer
// that set it.
func genLayer(r *rand.Rand, j int) domain.ModelConfig {
	var c domain.ModelConfig
	if r.IntN(2) == 0 {
		c.Model = pick(r, []string{"qwen", "gpt", "claude", "llama"})
	}
	if r.IntN(3) == 0 {
		c.API = pick(r, []string{"responses", "anthropic", "chat", "scripted"})
	}
	if r.IntN(3) == 0 {
		c.BaseURL = pick(r, originPool).raw
	}
	if r.IntN(2) == 0 {
		c.APIKey = fmt.Sprintf("k%d", j)
	}
	if r.IntN(2) == 0 {
		c.Headers = map[string]string{}
		for range 1 + r.IntN(3) {
			v := fmt.Sprintf("h%d", j)
			if r.IntN(4) == 0 {
				v = "" // removes the inherited header of that name
			}
			c.Headers[pick(r, headerNames)] = v
		}
	}
	if r.IntN(3) == 0 {
		v := float64(r.IntN(20)) / 10
		c.Temperature = &v
	}
	if r.IntN(3) == 0 {
		v := float64(1+r.IntN(10)) / 10
		c.TopP = &v
	}
	if r.IntN(3) == 0 {
		c.MaxTokens = 1 + r.IntN(4096)
	}
	if r.IntN(3) == 0 {
		c.Reasoning = pick(r, []string{"none", "low", "high"})
	}
	if r.IntN(3) == 0 {
		c.Options = map[string]map[string]json.RawMessage{}
		for range 1 + r.IntN(2) {
			api := pick(r, []string{"anthropic", "chat", "responses"})
			if c.Options[api] == nil {
				c.Options[api] = map[string]json.RawMessage{}
			}
			c.Options[api][pick(r, []string{"seed", "top_k", "stop"})] = json.RawMessage(strconv.Itoa(j))
		}
	}
	if r.IntN(4) == 0 {
		p := float64(j)
		c.Price = &domain.ModelPrice{Input: &p, Output: &p, CacheRead: &p, CacheWrite: &p}
	}
	return c
}

// mergeOracle is the rule above, written from the documentation.
type mergeOracle struct {
	cfg     domain.ModelConfig // the non-credential fields and the price
	key     string
	headers map[string]string
}

func (m *mergeOracle) apply(o domain.ModelConfig) (moved bool) {
	from := expectedOrigin(m.cfg.API, m.cfg.BaseURL)
	oldModel := m.cfg.Model
	if o.Model != "" {
		m.cfg.Model = o.Model
	}
	if o.API != "" {
		m.cfg.API = o.API
	}
	if o.BaseURL != "" {
		m.cfg.BaseURL = o.BaseURL
	}
	if o.Temperature != nil {
		m.cfg.Temperature = o.Temperature
	}
	if o.TopP != nil {
		m.cfg.TopP = o.TopP
	}
	if o.MaxTokens != 0 {
		m.cfg.MaxTokens = o.MaxTokens
	}
	if o.Reasoning != "" {
		m.cfg.Reasoning = o.Reasoning
	}
	if len(o.Options) > 0 {
		opts := map[string]map[string]json.RawMessage{}
		for _, side := range []map[string]map[string]json.RawMessage{m.cfg.Options, o.Options} {
			for api, fields := range side {
				if opts[api] == nil {
					opts[api] = map[string]json.RawMessage{}
				}
				maps.Copy(opts[api], fields)
			}
		}
		m.cfg.Options = opts
	}
	switch {
	case o.Price != nil:
		p := *o.Price
		m.cfg.Price = &p
	case o.Model != "" && o.Model != oldModel:
		m.cfg.Price = nil
	}
	if expectedOrigin(m.cfg.API, m.cfg.BaseURL) != from {
		moved = true
		m.key, m.headers = "", nil
	}
	if o.APIKey != "" {
		m.key = o.APIKey
	}
	if len(o.Headers) > 0 {
		h := maps.Clone(m.headers)
		if h == nil {
			h = map[string]string{}
		}
		for _, name := range slices.Sorted(maps.Keys(o.Headers)) {
			for have := range h {
				if strings.EqualFold(have, name) {
					delete(h, have)
				}
			}
			if v := o.Headers[name]; v != "" {
				h[name] = v
			}
		}
		if len(h) == 0 {
			h = nil
		}
		m.headers = h
	}
	return moved
}

func cloneConfig(c domain.ModelConfig) domain.ModelConfig {
	raw, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	var out domain.ModelConfig
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

func dumpLayers(layers []domain.ModelConfig) string {
	var b strings.Builder
	for j, l := range layers {
		raw, _ := json.Marshal(l)
		fmt.Fprintf(&b, "\n  layer %d: %s", j, raw)
	}
	return b.String()
}

// layerOf is the layer a credential value names ("k3", "h3": 3).
func layerOf(t *testing.T, v string) int {
	t.Helper()
	n, err := strconv.Atoi(v[1:])
	if err != nil {
		t.Fatalf("credential %q names no layer", v)
	}
	return n
}

// Every fold of random layers (node flags, app settings, a model role, the
// agent's defaults, settings' per-agent tuning: any order, any count) ends
// where the documented rule does, and in particular: a credential in the
// result was set by a layer at or after the last layer that moved the
// origin, so nothing set for one origin reaches another.
func TestPropMergeScopesCredentialsToTheOrigin(t *testing.T) {
	seed, n := propSeed(t, 0x6d6f64656c), propN(t, 3000)
	dropped, carried := 0, 0 // layers that dropped an inherited credential, that carried one on
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		layers := make([]domain.ModelConfig, 1+r.IntN(7))
		for j := range layers {
			layers[j] = genLayer(r, j)
		}
		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf("seed %d case %d: %s%s", seed, i, fmt.Sprintf(format, args...), dumpLayers(layers))
		}

		// The fold starts from the zero config, so the bottom layer is merged
		// like the others (its own "" header is a removal, not a value; the
		// node's base config is folded the same way, app.go).
		var oracle mergeOracle
		var got domain.ModelConfig
		lastMove := 0
		for j := range layers {
			before, layer := cloneConfig(got), cloneConfig(layers[j])
			next := got.Merge(layers[j])
			if !reflect.DeepEqual(layer, cloneConfig(layers[j])) {
				fail("Merge wrote through to layer %d", j)
			}
			if !reflect.DeepEqual(before, cloneConfig(got)) {
				fail("Merge wrote through to the config below layer %d", j)
			}
			got = next
			had := oracle.key != "" || len(oracle.headers) > 0
			if oracle.apply(layers[j]) {
				lastMove = j
				if had {
					dropped++
				}
			} else if had && j > 0 {
				carried++
			}
		}

		// the credential property, stated directly
		if got.APIKey != "" && layerOf(t, got.APIKey) < lastMove {
			fail("api_key %q set before the origin moved at layer %d survived", got.APIKey, lastMove)
		}
		for name, v := range got.Headers {
			if v == "" {
				fail("header %q is sent empty", name)
			}
			if layerOf(t, v) < lastMove {
				fail("header %s=%q set before the origin moved at layer %d survived", name, v, lastMove)
			}
		}
		// a layer that keeps the origin keeps the credential: the oracle
		// keeps it, and the result must agree with the oracle
		if got.APIKey != oracle.key {
			fail("api_key %q, the rule gives %q", got.APIKey, oracle.key)
		}
		if !reflect.DeepEqual(got.Headers, oracle.headers) {
			fail("headers %v, the rule gives %v", got.Headers, oracle.headers)
		}
		// everything else: later wins, field by field
		rest := cloneConfig(got)
		rest.APIKey, rest.Headers = "", nil
		if !reflect.DeepEqual(rest, cloneConfig(oracle.cfg)) {
			a, _ := json.Marshal(rest)
			b, _ := json.Marshal(oracle.cfg)
			fail("merged %s, the rule gives %s", a, b)
		}
	}
	t.Logf("seed %d: %d folds; %d layers moved the origin off a credential, %d kept it", seed, n, dropped, carried)
	if dropped == 0 || carried == 0 {
		t.Fatalf("the generator never exercised both sides of the rule")
	}
}

// The origin a pool entry is written down with is the one Merge sees:
// merging a bare base_url onto a config with a key keeps the key exactly
// when the two origins are equal, for every ordered pair of the pool and
// every API (the pairwise table the random folds sample).
func TestPropMergeOriginPairs(t *testing.T) {
	apis := slices.Sorted(maps.Keys(apiOrigin))
	var bases []string
	for _, u := range originPool {
		bases = append(bases, u.raw)
	}
	bases = append(bases, "")
	for _, api := range apis {
		for _, from := range bases {
			for _, to := range bases {
				for _, toAPI := range apis {
					c := domain.ModelConfig{API: api, BaseURL: from, APIKey: "k0", Headers: map[string]string{"X-Gw": "h0"}}
					got := c.Merge(domain.ModelConfig{API: toAPI, BaseURL: to})
					effAPI, effBase := api, from
					if toAPI != "" {
						effAPI = toAPI
					}
					if to != "" {
						effBase = to
					}
					same := expectedOrigin(api, from) == expectedOrigin(effAPI, effBase)
					if (got.APIKey == "k0") != same || (got.Headers["X-Gw"] == "h0") != same {
						t.Fatalf("api %q base %q, then api %q base %q: same origin %v, key %q headers %v", api, from, toAPI, to, same, got.APIKey, got.Headers)
					}
				}
			}
		}
	}
}
