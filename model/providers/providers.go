// Package providers is the registry the gateway finds its providers in:
// an API name to a constructor, and one client per endpoint. The three
// built-in APIs are registered by Default; another registers the
// same way.
package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
	"github.com/loaapp/arbor/model/chat"
	"github.com/loaapp/arbor/model/responses"
	"github.com/loaapp/arbor/secrets"
)

// DefaultAPI is the API of a config that names none.
const DefaultAPI = domain.DefaultModelAPI

// Constructor builds a provider for an endpoint.
type Constructor func(ep model.Endpoint) (model.Provider, error)

// Registry finds the provider for a candidate.
type Registry struct {
	// HTTPClient, when set, is the client every provider uses.
	HTTPClient *http.Client
	// Secrets resolves a "secret:<ref>" api_key or header value at the
	// moment a candidate's client is built (For); nil = secrets.Env.
	// Another store is wired in through arbor.WithSecretResolver.
	Secrets domain.SecretResolver
	// Credentials finds the credential source a header's
	// "${credential:<name>}" names (docs/2026-12-20-design-credential-sources.md);
	// the token is filled into the header on each request, never here. Nil: a
	// header naming one is refused.
	Credentials domain.CredentialSources

	mu      sync.Mutex
	ctors   map[string]Constructor
	listers map[string]model.Lister
	clients map[string]model.Provider
	slots   map[string]string // a credentialed client's slot to its current key
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{ctors: map[string]Constructor{}, listers: map[string]model.Lister{}, clients: map[string]model.Provider{}, slots: map[string]string{}}
}

// Default returns a registry with chat, responses and anthropic.
func Default() *Registry {
	r := New()
	r.Register("chat", func(ep model.Endpoint) (model.Provider, error) { return chat.New(ep) })
	r.Register("responses", func(ep model.Endpoint) (model.Provider, error) { return responses.New(ep) })
	r.Register("anthropic", func(ep model.Endpoint) (model.Provider, error) { return anthropic.New(ep) })
	r.RegisterLister("chat", chat.ListModels)
	r.RegisterLister("responses", responses.ListModels)
	r.RegisterLister("anthropic", anthropic.ListModels)
	return r
}

// Register adds or replaces the constructor for an API.
func (r *Registry) Register(api string, c Constructor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ctors[api] = c
}

// RegisterLister adds or replaces how an API's endpoints list their models
// (docs/2026-10-08-design-providers.md §1); an API without one cannot list.
func (r *Registry) RegisterLister(api string, l model.Lister) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listers[api] = l
}

// ListModels lists the model ids the endpoint of c serves, with c's
// references resolved and its key and headers sent as a call would send
// them. An API with no lister, or an endpoint with no models route, is
// model.CodeCannotList.
func (r *Registry) ListModels(ctx context.Context, c domain.ModelConfig) ([]string, error) {
	if c.API == "" {
		c.API = DefaultAPI
	}
	r.mu.Lock()
	l, ok := r.listers[c.API]
	r.mu.Unlock()
	if !ok {
		return nil, domain.New(model.CodeCannotList, fmt.Sprintf("the %s API cannot list its models", c.API))
	}
	ep, _, err := r.endpointIn(ctx, domain.SecretContext{}, c)
	if err != nil {
		if domain.As(err) != nil {
			return nil, err
		}
		return nil, domain.Invalid(err.Error())
	}
	return l(ctx, ep)
}

// APIs lists the registered APIs, sorted.
func (r *Registry) APIs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.ctors))
	for api := range r.ctors {
		out = append(out, api)
	}
	sort.Strings(out)
	return out
}

// For returns the provider for a candidate's endpoint as the environment
// resolves its references: ForIn with no context.
func (r *Registry) For(ctx context.Context, c domain.ModelConfig) (model.Provider, error) {
	return r.ForIn(ctx, domain.SecretContext{}, c)
}

// ForIn returns the provider for a candidate's endpoint, its references
// resolved in the call's context (the session's app and partition): c's
// api_key, base_url and header values are resolved here, at every call
// (docs/tasks.md §8a: a settings reference — "${NAME}" or "secret:<ref>" —
// is resolved at use, never earlier; c itself, and the session params it
// was pinned from, keep only the reference), through the node's chain,
// which caches. One client per endpoint as resolved: the cache key is the
// endpoint's key as given and a SHA-256 of what it resolved to, so one app's
// credential never serves another's call, a rotation reaches the next call,
// and the key never holds the secret itself.
func (r *Registry) ForIn(ctx context.Context, in domain.SecretContext, c domain.ModelConfig) (model.Provider, error) {
	if c.API == "" {
		c.API = DefaultAPI
	}
	// Where the hosted APIs live when a config gives no base URL
	// (domain.ModelAPIHome); Chat Completions has no such home. The same
	// effective URL scopes inherited credentials (ModelConfig.Merge).
	c.BaseURL = c.EffectiveBaseURL()
	r.mu.Lock()
	ctor, ok := r.ctors[c.API]
	r.mu.Unlock()
	if !ok {
		return nil, model.Invalid("gateway", fmt.Sprintf("no provider is registered for api %q", c.API))
	}
	ep, use, err := r.endpointIn(ctx, in, c)
	if err != nil {
		return nil, err
	}
	slot := c.EndpointKey() + "|" + fingerprint(ep) + use.slot()
	key := slot + use.generations()
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.clients[key]; ok {
		return p, nil
	}
	// a client whose source was redefined or reloaded is never used again:
	// the slot holds one, so the map does not grow with reloads
	if use != nil {
		if old, ok := r.slots[slot]; ok && old != key {
			delete(r.clients, old)
		}
	}
	p, err := ctor(ep)
	if err != nil {
		return nil, err
	}
	r.clients[key] = p
	if use != nil {
		if r.slots == nil {
			r.slots = map[string]string{}
		}
		r.slots[slot] = key
	}
	return p, nil
}

// fingerprint is a resolved endpoint's identity without its secrets: a
// SHA-256 of its URL, key and headers.
func fingerprint(ep model.Endpoint) string {
	h := sha256.New()
	h.Write([]byte(ep.BaseURL + "\x00" + ep.APIKey))
	keys := make([]string, 0, len(ep.Headers))
	for k := range ep.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Write([]byte("\x00" + k + "\x00" + ep.Headers[k]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// endpointIn is c's endpoint with its references resolved in the call's
// context (docs/tasks.md §8a: at use, never earlier); c.API is set. It does
// not lock the registry. A header naming a credential source
// ("${credential:<name>}") keeps its pieces in the returned credUse and its
// client is wrapped to fill it per request; the endpoint's own headers
// never hold it.
func (r *Registry) endpointIn(ctx context.Context, in domain.SecretContext, c domain.ModelConfig) (model.Endpoint, *credUse, error) {
	c.BaseURL = c.EffectiveBaseURL()
	apiKey, err := secrets.ResolveRef(ctx, r.Secrets, in, c.APIKey)
	if err != nil {
		return model.Endpoint{}, nil, model.Invalid("gateway", fmt.Sprintf("api_key: %s", err))
	}
	// base_url may itself carry a "${VAR}" reference (a gateway account id
	// or route baked into the path, e.g. the Cloudflare AI Gateway);
	// resolved here, same as api_key and headers, never earlier. The cache
	// key For takes is from c.BaseURL as given, before this resolves it.
	baseURL, err := secrets.ResolveRef(ctx, r.Secrets, in, c.BaseURL)
	if err != nil {
		return model.Endpoint{}, nil, model.Invalid("gateway", fmt.Sprintf("base_url: %s", err))
	}
	headers := make(map[string]string, len(c.Headers))
	var use *credUse
	for _, k := range sortedHeaderNames(c.Headers) {
		v := c.Headers[k]
		// a value may name the call ({app}, {partition}): its references
		// are resolved as written and the placeholders substituted into
		// what is left, so the client is the call's and no app or
		// partition ever chooses what a reference names
		// (secrets.ResolveTemplate)
		parts, err := secrets.ResolveTemplateParts(ctx, r.Secrets, in, v)
		if err != nil {
			return model.Endpoint{}, nil, model.Invalid("gateway", fmt.Sprintf("headers.%s: %s", k, err))
		}
		if !hasCredentialPart(parts) {
			headers[k] = joinParts(parts)
			continue
		}
		if use == nil {
			use = &credUse{app: in.App, bindings: map[string]domain.CredentialBinding{}}
		}
		if err := r.bindCredentials(ctx, in, k, parts, use); err != nil {
			return model.Endpoint{}, nil, err
		}
		use.headers = append(use.headers, credHeader{name: k, parts: parts})
	}
	ep := model.Endpoint{BaseURL: baseURL, APIKey: apiKey, Headers: headers, HTTPClient: r.HTTPClient}
	if use != nil {
		ep.HTTPClient = use.wrap(r.HTTPClient)
	}
	return ep, use, nil
}

// bindCredentials looks up each source header k names and refuses an app the
// source's apps leave out.
func (r *Registry) bindCredentials(ctx context.Context, in domain.SecretContext, k string, parts []domain.TemplatePart, use *credUse) error {
	for _, p := range parts {
		if p.Credential == "" {
			continue
		}
		if r.Credentials == nil {
			return model.Invalid("gateway", fmt.Sprintf("headers.%s: names the credential source %q, and this node has no credential sources", k, p.Credential))
		}
		if _, ok := use.bindings[p.Credential]; ok {
			continue
		}
		b, err := r.Credentials.Lookup(ctx, in.App, p.Credential)
		if err != nil {
			if domain.As(err) != nil {
				return err
			}
			return model.Invalid("gateway", fmt.Sprintf("headers.%s: %s", k, err))
		}
		if b.Source == nil {
			return model.Invalid("gateway", fmt.Sprintf("headers.%s: the credential source %q has no source", k, p.Credential))
		}
		if !b.AllowsApp(in.App) {
			return domain.New(domain.CodeCredentialApp, fmt.Sprintf("the credential source %q does not admit the app %q", p.Credential, in.App))
		}
		use.bindings[p.Credential] = b
	}
	return nil
}

func hasCredentialPart(parts []domain.TemplatePart) bool {
	for _, p := range parts {
		if p.Credential != "" {
			return true
		}
	}
	return false
}

func joinParts(parts []domain.TemplatePart) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

func sortedHeaderNames(h map[string]string) []string {
	out := make([]string, 0, len(h))
	for k := range h {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
