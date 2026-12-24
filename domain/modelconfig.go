package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// BuiltinModelAPIs are the APIs the framework ships providers for: what a
// model config may name when the node gives no list of its own.
func BuiltinModelAPIs() []string { return []string{"anthropic", "chat", "responses"} }

// ModelReasoningEfforts are the reasoning levels a model config may name; the
// empty string (unset) is valid too. The SDK's union is held equal to it by a test.
func ModelReasoningEfforts() []string {
	return []string{"none", "low", "medium", "high", "xhigh", "max"}
}

// NearestEffort is the level a model that accepts only the levels in
// accepted is sent when level is asked for: level itself when it is
// accepted, else the nearest accepted level below it in the order of
// ModelReasoningEfforts, else (none is below it) the lowest accepted one.
// It never rounds up past what was asked for while a lower level is
// accepted: none must not become xhigh. ok is false when accepted holds
// no level Arbor knows or level is not one (the level goes out as it is).
func NearestEffort(level string, accepted []string) (sent string, ok bool) {
	order := ModelReasoningEfforts()
	at := slices.Index(order, level)
	if at < 0 {
		return level, false
	}
	lowest, best := -1, -1
	for _, a := range accepted {
		i := slices.Index(order, a)
		if i < 0 {
			continue
		}
		if lowest < 0 || i < lowest {
			lowest = i
		}
		if i <= at && i > best {
			best = i
		}
	}
	switch {
	case lowest < 0:
		return level, false
	case best >= 0:
		return order[best], true
	}
	return order[lowest], true
}

// ModelConfig is how an agent talks to a model. It is layered: node flags
// are the base, app settings override app-wide, the bundle's agent
// `defaults` override that, and settings' per-agent tuning wins. The
// resolved value is pinned into the session's params at creation
// (SessionParams.Models, by agent name) so a running conversation never
// switches models.
type ModelConfig struct {
	// Provider names one of the fleet's provider records
	// (docs/2026-10-08-design-providers.md): its api, base_url, api_key and headers
	// are this config's, and the fields below override them. Settings
	// only; resolved where the session's definition is pinned
	// (usecase.CreateSession), so a pinned config carries the provider's
	// endpoint and keeps the name for telemetry. "" is a config that says
	// everything itself.
	Provider string `json:"provider,omitempty" arbor:""`
	Model    string `json:"model,omitempty" arbor:""`
	API      string `json:"api,omitempty" arbor:""` // responses | chat | anthropic, or another API registered on the node
	// BaseURL is the API base. Like api_key and headers, it may name a
	// "${VAR}" (or "secret:<ref>") reference instead of the literal URL
	// (secrets.ResolveRef resolves it at provider construction, never
	// earlier) — handy for a gateway whose account id or route segment
	// lives in .env rather than the settings file. A reference is not a
	// secret: RedactSettings leaves base_url visible either way.
	BaseURL string `json:"base_url,omitempty" arbor:""`
	APIKey  string `json:"api_key,omitempty" arbor:"secret"` // settings only; never in a bundle
	// Headers are sent with every request to the endpoint: gateways
	// authenticate with them. Settings only; merged key by key.
	Headers map[string]string `json:"headers,omitempty" arbor:"secret"`

	// Standard generation options, provider-neutral.
	Temperature *float64 `json:"temperature,omitempty" arbor:""`
	TopP        *float64 `json:"top_p,omitempty" arbor:""`
	MaxTokens   int      `json:"max_tokens,omitempty" arbor:""`
	// ContextWindow is the model's context window in tokens, what it can
	// read in one request (0: not stated). The agent's token budget
	// (the context module's max_input_tokens) defaults from it when unset
	// (DefaultInputBudget); a provider's model record states it, a setting
	// overrides it.
	ContextWindow int    `json:"context_window,omitempty" arbor:""`
	Reasoning     string `json:"reasoning,omitempty" arbor:""` // none | low | medium | high | xhigh | max; a provider maps a level its model lacks to the nearest
	// Structured is how a call that asks for a typed reply (an agent's
	// reply schema, model.Request.Schema) reaches this model:
	// StructuredNative, the provider's own structured output, or
	// StructuredPrompted, the instructions carrying the schema and nothing
	// else in the request; "" is the API's default (native on responses
	// and anthropic, prompted on chat, the API pointed at arbitrary
	// upstreams).
	Structured string `json:"structured,omitempty" arbor:""`

	// Options are passed to the provider verbatim, keyed by the API they are
	// for: {"anthropic": {"thinking": {...}}, "responses": {...}}. A
	// candidate takes the entry for its own API and nothing else (an
	// Anthropic entry never reaches an OpenAI fallback), and each key of it
	// is laid over the request's body, replacing the whole top-level field.
	// This is the escape hatch for provider-specific knobs. Never resolved
	// and never secret: Validate refuses a string reference and the fields
	// a provider builds itself (ModelOptionsReserved).
	Options map[string]map[string]json.RawMessage `json:"options,omitempty" arbor:""`

	// ServerTools are the provider's own tools, run on the provider's side
	// (Anthropic's web search and web fetch), keyed by the API they are for
	// as Options is: {"anthropic": [{"type": "web_search", "max_uses": 5}]}.
	// Each element is one tool object, sent as written beside the agent's
	// function tools, never replacing them; a versionless type
	// (web_search, web_fetch) takes the version the model supports. A
	// candidate takes only its own API's list (ServerToolsFor), and a layer
	// that sets an API's list replaces the lower layers' list for that API
	// whole. Validate refuses an element that is not an object with a type, and
	// a string reference. The environment may refuse them
	// (capability.<api>.server_tools, ServerToolDetails).
	ServerTools map[string][]json.RawMessage `json:"server_tools,omitempty" arbor:""`

	// The policy (model.md §17.3): what serves a call when this model
	// cannot, how hard to try, and how much the endpoint may be asked to
	// carry. Settings only; never in a bundle.
	Fallbacks []ModelConfig  `json:"fallbacks,omitempty" arbor:""` // tried in order; replaced whole by the layer that sets them
	Strategy  *ModelStrategy `json:"strategy,omitempty" arbor:""`  // merged field by field
	Limits    *ModelLimits   `json:"limits,omitempty" arbor:""`    // admission control for this endpoint

	// Price is what this model costs, stated by settings (tasks 30e): the
	// gateway prices what the candidate served with it when the provider
	// returned no figure, ahead of the fleet's price sheets. A local model
	// priced at zero is then priced, at zero, where without it every call
	// would be unpriced. Settings only; replaced whole by a layer that sets
	// it, and left behind by a layer that names another model.
	Price *ModelPrice `json:"price,omitempty" arbor:""`
}

// ModelPrice is a model's price in dollars per million tokens per bucket,
// as a price sheet entry's per_million: input and output are required, 0
// when they are free; a cache bucket left out is billed at the input rate
// (Effective), so a forgotten cache price never bills cached tokens at
// nothing, and never at a number nobody wrote without saying so (owner,
// 2026-10-28). Reasoning tokens are billed as output.
type ModelPrice struct {
	Input      *float64 `json:"input,omitempty" arbor:"required"`
	Output     *float64 `json:"output,omitempty" arbor:"required"`
	CacheRead  *float64 `json:"cache_read,omitempty" arbor:"required"`
	CacheWrite *float64 `json:"cache_write,omitempty" arbor:"required"`
	// Tools is the price of a provider's own tool's use, in dollars per
	// 1,000 uses, by the tool's versionless name (web_search, web_fetch;
	// Usage.ServerTools). A use of a tool with no price here leaves the
	// call unpriced, never free: a tool that costs nothing is written 0.
	Tools map[string]float64 `json:"tools,omitempty" arbor:""`
}

// Effective is p with each absent cache bucket at the input rate: the price
// a call is billed at, and what a reader is shown. An absent input stays
// absent (validation refuses it).
func (p ModelPrice) Effective() ModelPrice {
	if p.Input == nil {
		return p
	}
	in := *p.Input
	if p.CacheRead == nil {
		p.CacheRead = &in
	}
	if p.CacheWrite == nil {
		p.CacheWrite = &in
	}
	return p
}

// ServerToolMicros prices uses of the provider's own tools (Usage.ServerTools)
// at perThousand (ModelPrice.Tools: dollars per 1,000 uses, by tool name):
// micro-dollars, one use of a $10 tool being 10,000. ok is false when a
// tool that was used has no price there: the call is then unpriced, never
// priced at nothing. A tool that costs nothing is priced 0.
func ServerToolMicros(uses map[string]int64, perThousand map[string]float64) (micros int64, ok bool) {
	for _, name := range sortedKeys(uses) {
		n := uses[name]
		if n <= 0 {
			continue
		}
		per, priced := perThousand[name]
		if !priced {
			return 0, false
		}
		micros += int64(math.Round(float64(n) * per * 1000))
	}
	return micros, true
}

func (p ModelPrice) details(field string) []Detail {
	var ds []Detail
	for _, b := range []struct {
		name     string
		v        *float64
		optional bool
	}{{"input", p.Input, false}, {"output", p.Output, false}, {"cache_read", p.CacheRead, true}, {"cache_write", p.CacheWrite, true}} {
		switch {
		case b.v == nil && b.optional:
		case b.v == nil:
			ds = append(ds, FieldDetail(field+"."+b.name, "required", b.name+" must be priced, as 0 when it is free"))
		case *b.v < 0 || *b.v != *b.v || *b.v > 1e9:
			ds = append(ds, FieldDetail(field+"."+b.name, "range", b.name+" must be a price of 0 or more, in dollars per million tokens"))
		}
	}
	for _, name := range sortedKeys(p.Tools) {
		if v := p.Tools[name]; v < 0 || v != v || v > 1e9 {
			ds = append(ds, FieldDetail(field+".tools."+name, "range", name+" must be a price of 0 or more, in dollars per 1,000 uses"))
		}
	}
	return ds
}

// Merge returns c with every non-zero field of o applied on top. Options are
// merged key by key.
//
// Credentials (api_key, headers) are scoped to an origin (model.md §17.1):
// what c carries rides on only while the merged config's effective base
// URL (EffectiveBaseURL) has the same origin (scheme, host, port) as c's.
// When o moves the endpoint to another origin, by its base_url or by an
// api whose home is elsewhere, the result starts with no inherited
// credentials and carries only o's own. A header o sets to "" removes the
// inherited header of that name (names compare case-blind, as HTTP's do);
// a header is never sent empty.
func (c ModelConfig) Merge(o ModelConfig) ModelConfig {
	from := modelOrigin(c.EffectiveBaseURL())
	model := c.Model
	if o.Provider != "" {
		c.Provider = o.Provider
	}
	if o.Model != "" {
		c.Model = o.Model
	}
	if o.API != "" {
		c.API = o.API
	}
	if o.BaseURL != "" {
		c.BaseURL = o.BaseURL
	}
	if o.Temperature != nil {
		c.Temperature = o.Temperature
	}
	if o.TopP != nil {
		c.TopP = o.TopP
	}
	if o.MaxTokens != 0 {
		c.MaxTokens = o.MaxTokens
	}
	if o.ContextWindow != 0 {
		c.ContextWindow = o.ContextWindow
	}
	if o.Reasoning != "" {
		c.Reasoning = o.Reasoning
	}
	if o.Structured != "" {
		c.Structured = o.Structured
	}
	if modelOrigin(c.EffectiveBaseURL()) != from {
		c.APIKey, c.Headers = "", nil
		if o.Provider == "" {
			c.Provider = "" // the endpoint left the provider behind
		}
	}
	if o.Price != nil {
		pr := *o.Price
		c.Price = &pr
	} else if o.Model != "" && o.Model != model {
		c.Price = nil // it priced the model below, not this one
	}
	if o.APIKey != "" {
		c.APIKey = o.APIKey
	}
	if len(o.Headers) > 0 {
		c.Headers = mergeHeaders(c.Headers, o.Headers)
	}
	if o.Fallbacks != nil {
		c.Fallbacks = append([]ModelConfig(nil), o.Fallbacks...)
	}
	if o.Strategy != nil {
		merged := ModelStrategy{}
		if c.Strategy != nil {
			merged = *c.Strategy
		}
		merged = merged.merge(*o.Strategy)
		c.Strategy = &merged
	}
	if o.Limits != nil {
		merged := ModelLimits{}
		if c.Limits != nil {
			merged = *c.Limits
		}
		if o.Limits.MaxConcurrent != 0 {
			merged.MaxConcurrent = o.Limits.MaxConcurrent
		}
		if o.Limits.PerMinute != 0 {
			merged.PerMinute = o.Limits.PerMinute
		}
		if o.Limits.MaxQueue != 0 {
			merged.MaxQueue = o.Limits.MaxQueue
		}
		c.Limits = &merged
	}
	c.Options = MergeModelOptions(c.Options, o.Options)
	c.ServerTools = MergeServerTools(c.ServerTools, o.ServerTools)
	return c
}

// MergeServerTools is base with over applied per API: an API's list in over
// replaces base's whole (the tools are a set the layer states, not keys to
// lay over each other). The result shares no map with its arguments.
func MergeServerTools(base, over map[string][]json.RawMessage) map[string][]json.RawMessage {
	if len(base) == 0 && len(over) == 0 {
		return base
	}
	m := make(map[string][]json.RawMessage, len(base)+len(over))
	for _, side := range []map[string][]json.RawMessage{base, over} {
		for api, tools := range side {
			m[api] = slices.Clone(tools)
		}
	}
	return m
}

// ServerToolsFor is the server tools a candidate of this config's API takes:
// its own API's list, or DefaultModelAPI's when it names none. Nil when
// there is none.
func (c ModelConfig) ServerToolsFor() []json.RawMessage {
	api := c.API
	if api == "" {
		api = DefaultModelAPI
	}
	return c.ServerTools[api]
}

// ServerToolType is the type of one server tool object ("" when it is not an
// object with a string type).
func ServerToolType(raw json.RawMessage) string {
	var t struct {
		Type any `json:"type"`
	}
	if json.Unmarshal(raw, &t) != nil {
		return ""
	}
	s, _ := t.Type.(string)
	return s
}

// ServerToolName is a server tool's type without its version: web_search for
// web_search_20260209 (a trailing _YYYYMMDD is the version), the name
// capability.<api>.server_tools lists.
func ServerToolName(typ string) string {
	if i := strings.LastIndexByte(typ, '_'); i > 0 && len(typ)-i-1 == 8 {
		if _, err := strconv.Atoi(typ[i+1:]); err == nil {
			return typ[:i]
		}
	}
	return typ
}

// serverToolsDetails checks ServerTools: each key an API the node serves
// (apis), each element a JSON object with a non-empty string type, and no
// string reference (a tool object is passed as written, never resolved).
func (c ModelConfig) serverToolsDetails(field string, apis []string) []Detail {
	var ds []Detail
	for _, api := range slices.Sorted(maps.Keys(c.ServerTools)) {
		at := field + ".server_tools." + api
		if !slices.Contains(apis, api) {
			ds = append(ds, FieldDetail(at, "enum", "server tools are keyed by an api, one of: "+strings.Join(slices.Sorted(slices.Values(apis)), ", ")))
			continue
		}
		for i, raw := range c.ServerTools[api] {
			at := fmt.Sprintf("%s[%d]", at, i)
			switch t := bytes.TrimSpace(raw); {
			case isOptionReference(raw):
				ds = append(ds, FieldDetail(at, "reference", "a server tool is passed as written: a ${...} or secret: reference is never resolved, and no secret rides in a tool"))
			case len(t) == 0 || t[0] != '{':
				ds = append(ds, FieldDetail(at, "format", "a server tool is one of the provider's tool objects, such as {\"type\": \"web_search\"}"))
			case ServerToolType(raw) == "":
				ds = append(ds, FieldDetail(at+".type", "required", "a server tool names its type, such as web_search"))
			}
		}
	}
	return ds
}

// MergeModelOptions is base with over applied per API, then key by key
// (over wins). The result shares nothing with its arguments' maps.
func MergeModelOptions(base, over map[string]map[string]json.RawMessage) map[string]map[string]json.RawMessage {
	if len(base) == 0 && len(over) == 0 {
		return base
	}
	m := make(map[string]map[string]json.RawMessage, len(base)+len(over))
	for _, side := range []map[string]map[string]json.RawMessage{base, over} {
		for api, fields := range side {
			into := m[api]
			if into == nil {
				into = make(map[string]json.RawMessage, len(fields))
				m[api] = into
			}
			for k, v := range fields {
				into[k] = v
			}
		}
	}
	return m
}

// OptionsFor is the options entry a candidate of this config's API takes: its
// own API's, or DefaultModelAPI's when it names none. Nil when there is none.
func (c ModelConfig) OptionsFor() map[string]json.RawMessage {
	api := c.API
	if api == "" {
		api = DefaultModelAPI
	}
	return c.Options[api]
}

// ModelOptionsReserved are the top-level request fields every API's provider
// builds itself, so an option never names them: the model, the conversation
// (messages, system, input, instructions), the agent's tools (tools,
// tool_choice) and the streaming switch. An option lays a field over the
// body last, so one of these would silently replace what the loop built.
func ModelOptionsReserved() []string {
	return []string{"model", "messages", "system", "tools", "tool_choice", "stream", "input", "instructions"}
}

// optionsDetails checks Options: each key an API the node serves (apis), no
// reserved field, and no value that is a string reference (options are never
// resolved, never secret). The value's shape is the API's to judge.
func (c ModelConfig) optionsDetails(field string, apis []string) []Detail {
	var ds []Detail
	reserved := ModelOptionsReserved()
	for _, api := range slices.Sorted(maps.Keys(c.Options)) {
		at := field + ".options." + api
		if !slices.Contains(apis, api) {
			ds = append(ds, FieldDetail(at, "enum", "options are keyed by an api, one of: "+strings.Join(slices.Sorted(slices.Values(apis)), ", ")))
			continue
		}
		fields := c.Options[api]
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			switch {
			case slices.Contains(reserved, k):
				ds = append(ds, FieldDetail(at+"."+k, "reserved", k+" is built by the provider itself and is not an option; reserved: "+strings.Join(reserved, ", ")))
			case isOptionReference(fields[k]):
				ds = append(ds, FieldDetail(at+"."+k, "reference", "an option is passed as written: a ${...} or secret: reference is never resolved, and no secret rides in an option"))
			}
		}
	}
	return ds
}

// isOptionReference is whether an option's value is a string that names a
// reference (${...} or secret:...).
func isOptionReference(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "${") || strings.HasPrefix(s, "secret:")
}

// mergeHeaders is base with over applied key by key, names compared
// case-blind; an empty value in over removes the name. Nil when nothing is
// left.
func mergeHeaders(base, over map[string]string) map[string]string {
	m := make(map[string]string, len(base)+len(over))
	for k, v := range base {
		m[k] = v
	}
	for _, k := range slices.Sorted(maps.Keys(over)) {
		for have := range m {
			if strings.EqualFold(have, k) {
				delete(m, have)
			}
		}
		if v := over[k]; v != "" {
			m[k] = v
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

var providerNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidProviderName reports a provider record's name
// (docs/2026-10-08-design-providers.md §1): a lower-case letter, then up to 31 of
// a-z, 0-9, '_' or '-'.
func ValidProviderName(name string) bool { return providerNameRE.MatchString(name) }

// ModelConfig.Structured's values.
const (
	StructuredNative   = "native"
	StructuredPrompted = "prompted"
)

// DefaultModelAPI is the API of a config that names none.
const DefaultModelAPI = "responses"

// modelAPIHomes are where the hosted built-in APIs live when a config gives
// no base URL. They stay in domain (docs/2026-10-04-design-catalog.md 5d) because
// Merge scopes inherited credentials to the effective origin, which for a
// config with no base_url is its API's home: CreateSession (usecase, which
// cannot reach the model gateway) merges with it. Moving them to the
// gateway would change which credentials a merged config carries. Chat Completions has no such home: it is what local servers
// speak.
var modelAPIHomes = map[string]string{
	"responses": "https://api.openai.com/v1",
	"anthropic": "https://api.anthropic.com",
}

// ModelAPIHome is the base URL of a built-in hosted API ("" for any other).
func ModelAPIHome(api string) string { return modelAPIHomes[api] }

// EffectiveBaseURL is where a config's calls go: its base_url, else its
// API's home (DefaultModelAPI when it names none). It may hold an unresolved
// "${VAR}" reference.
func (c ModelConfig) EffectiveBaseURL() string {
	if c.BaseURL != "" {
		return c.BaseURL
	}
	api := c.API
	if api == "" {
		api = DefaultModelAPI
	}
	return ModelAPIHome(api)
}

// modelOrigin is a base URL's origin, scheme://host:port, lower-cased with
// the scheme's default port made explicit. A URL whose scheme or authority
// holds a reference ("${VAR}", "secret:<ref>") cannot be resolved here
// (references resolve at provider construction), so its origin is the
// reference text as written: two layers on the same reference are one
// origin, anything else is another. "" stays "".
func modelOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	if !ok || strings.Contains(scheme, "${") || strings.Contains(authority, "${") || strings.HasPrefix(raw, "secret:") {
		if !ok {
			if i := strings.Index(raw, "/"); i >= 0 {
				return "ref:" + raw[:i]
			}
			return "ref:" + raw
		}
		return "ref:" + scheme + "://" + authority
	}
	u, err := url.Parse(scheme + "://" + authority)
	if err != nil {
		return "ref:" + scheme + "://" + authority
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	scheme = strings.ToLower(scheme)
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return scheme + "://" + host + ":" + port
}

// Endpoint identifies the client a config needs: the same endpoint may
// serve many agents with different generation options.
func (c ModelConfig) Endpoint() string { return c.API + "|" + c.BaseURL + "|" + c.Model }

// Validate checks the enumerated fields. apis are the API names the node
// has a provider for (its registry, arbor.WithProviders); none given means
// BuiltinModelAPIs. An empty api is the node's default and always valid.
func (c ModelConfig) Validate(field string, apis ...string) error {
	if len(apis) == 0 {
		apis = BuiltinModelAPIs()
	}
	var details []Detail
	if c.Provider != "" && !ValidProviderName(c.Provider) {
		details = append(details, FieldDetail(field+".provider", "format", "provider: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'"))
	}
	if c.API != "" && !slices.Contains(apis, c.API) {
		sorted := slices.Sorted(slices.Values(apis))
		details = append(details, FieldDetail(field+".api", "enum", "api must be one of: "+strings.Join(sorted, ", ")))
	}
	if c.Reasoning != "" && !slices.Contains(ModelReasoningEfforts(), c.Reasoning) {
		details = append(details, FieldDetail(field+".reasoning", "enum", "reasoning must be none, low, medium, high, xhigh, or max"))
	}
	switch c.Structured {
	case "", StructuredNative, StructuredPrompted:
	default:
		details = append(details, FieldDetail(field+".structured", "enum", "structured must be native or prompted"))
	}
	if c.Temperature != nil && (*c.Temperature < 0 || *c.Temperature > 2) {
		details = append(details, FieldDetail(field+".temperature", "range", "temperature must be between 0 and 2"))
	}
	if c.TopP != nil && (*c.TopP <= 0 || *c.TopP > 1) {
		details = append(details, FieldDetail(field+".top_p", "range", "top_p must be in (0, 1]"))
	}
	if c.MaxTokens < 0 {
		details = append(details, FieldDetail(field+".max_tokens", "range", "max_tokens must be >= 0"))
	}
	if c.ContextWindow < 0 {
		details = append(details, FieldDetail(field+".context_window", "range", "context_window must be >= 0"))
	}
	if c.Price != nil {
		details = append(details, c.Price.details(field+".price")...)
	}
	details = append(details, HeaderPlaceholderDetails(field, c.Headers)...)
	if HasCredentialRef(c.APIKey) {
		details = append(details, CredentialPlaceDetail(field+".api_key"))
	}
	if HasCredentialRef(c.BaseURL) {
		details = append(details, CredentialPlaceDetail(field+".base_url"))
	}
	details = append(details, c.optionsDetails(field, apis)...)
	details = append(details, c.serverToolsDetails(field, apis)...)
	details = append(details, c.policyDetails(field, apis)...)
	if len(details) > 0 {
		return Invalid("invalid model config", details...)
	}
	return nil
}
