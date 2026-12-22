package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// MaxFallbacks bounds a policy: a primary and at most this many fallbacks.
const MaxFallbacks = 4

// ModelStrategy is the policy's strategy as settings write it: every field
// optional, merged field by field across layers.
type ModelStrategy struct {
	// Retries is how many times a candidate is tried again after a
	// retryable failure, before any output (0..5).
	Retries *int `json:"retries,omitempty" arbor:""`
	// Backoff is the first retry's delay; it doubles, jittered, up to
	// MaxBackoff.
	Backoff    Duration `json:"backoff,omitempty" arbor:""`
	MaxBackoff Duration `json:"max_backoff,omitempty" arbor:""`
	// IdleTimeout fails an attempt over when no event from the provider
	// arrives for this long; every event (the start, an output or reasoning
	// delta, a keep-alive) resets it. A request that does not stream has
	// none: it is bounded by CallTimeout alone.
	IdleTimeout Duration `json:"idle_timeout,omitempty" arbor:""`
	// CallTimeout bounds one model call as a whole, every attempt and every
	// fallback of it: past it the call fails unavailable.model_timeout,
	// retried as an unreachable model is. 0 is DefaultCallTimeout.
	CallTimeout Duration `json:"call_timeout,omitempty" arbor:""`
	// Retract says what happens when a candidate fails after part of its
	// output has streamed: true retracts what streamed and carries on with
	// a retry or a fallback; false fails the call.
	Retract *bool `json:"retract,omitempty" arbor:""`
	// FallbackOnRefusal treats a provider's refusal as a reason to try the
	// next candidate.
	FallbackOnRefusal *bool `json:"fallback_on_refusal,omitempty" arbor:""`
}

func (s ModelStrategy) merge(o ModelStrategy) ModelStrategy {
	if o.Retries != nil {
		v := *o.Retries
		s.Retries = &v
	}
	if o.Backoff != 0 {
		s.Backoff = o.Backoff
	}
	if o.MaxBackoff != 0 {
		s.MaxBackoff = o.MaxBackoff
	}
	if o.IdleTimeout != 0 {
		s.IdleTimeout = o.IdleTimeout
	}
	if o.CallTimeout != 0 {
		s.CallTimeout = o.CallTimeout
	}
	if o.Retract != nil {
		v := *o.Retract
		s.Retract = &v
	}
	if o.FallbackOnRefusal != nil {
		v := *o.FallbackOnRefusal
		s.FallbackOnRefusal = &v
	}
	return s
}

// ModelLimits is admission control for an endpoint: how much this node may
// ask of it at once and per minute, so a fleet does not manufacture its own
// rate-limit storm. Zero means unlimited.
type ModelLimits struct {
	MaxConcurrent int      `json:"max_concurrent,omitempty" arbor:""`
	PerMinute     int      `json:"per_minute,omitempty" arbor:""`
	MaxQueue      Duration `json:"max_queue,omitempty" arbor:""` // how long a call may wait when every candidate is saturated
}

// PolicyStrategy is a strategy with every field decided.
type PolicyStrategy struct {
	Retries           int
	Backoff           time.Duration
	MaxBackoff        time.Duration
	IdleTimeout       time.Duration // no provider event for this long fails an attempt over; none for a request that does not stream
	CallTimeout       time.Duration // the whole call, every attempt and fallback
	Retract           bool
	FallbackOnRefusal bool
}

// DefaultModelStrategy is what a policy without a strategy gets. Retract
// defaults to true: a customer seeing a restart beats a customer seeing
// nothing (model.md §17.3).
func DefaultModelStrategy() PolicyStrategy {
	return PolicyStrategy{
		Retries: 2, Backoff: 200 * time.Millisecond, MaxBackoff: 5 * time.Second,
		IdleTimeout: 3 * time.Minute, CallTimeout: DefaultCallTimeout, Retract: true, FallbackOnRefusal: true,
	}
}

// DefaultCallTimeout is how long one model call, with every retry and
// fallback of it, may run (model.strategy.call_timeout): past it the call fails
// CodeModelTimeout. Longer than an attempt's idle bound (3 minutes) and
// shorter than the turn's duration limit.
const DefaultCallTimeout = 10 * time.Minute

// ModelPolicy is what a session pins per agent: the candidates in the
// order they are tried, and how. Which candidate serves a call is decided
// at call time and recorded per call; the policy never changes
// mid-conversation.
type ModelPolicy struct {
	Candidates []ModelConfig
	Strategy   PolicyStrategy
}

// Policy flattens a config into its policy. Each candidate is one
// endpoint: a fallback takes the primary's generation options
// (temperature, top_p, max_tokens, reasoning, structured, options) unless it sets its
// own, and never its endpoint, credentials, headers, or limits.
func (c ModelConfig) Policy() ModelPolicy {
	p := ModelPolicy{Strategy: DefaultModelStrategy()}
	if c.Strategy != nil {
		s := *c.Strategy
		if s.Retries != nil {
			p.Strategy.Retries = *s.Retries
		}
		if s.Backoff != 0 {
			p.Strategy.Backoff = s.Backoff.D()
		}
		if s.MaxBackoff != 0 {
			p.Strategy.MaxBackoff = s.MaxBackoff.D()
		}
		if s.IdleTimeout != 0 {
			p.Strategy.IdleTimeout = s.IdleTimeout.D()
		}
		if s.CallTimeout != 0 {
			p.Strategy.CallTimeout = s.CallTimeout.D()
		}
		if s.Retract != nil {
			p.Strategy.Retract = *s.Retract
		}
		if s.FallbackOnRefusal != nil {
			p.Strategy.FallbackOnRefusal = *s.FallbackOnRefusal
		}
	}
	primary := c
	primary.Fallbacks, primary.Strategy = nil, nil
	p.Candidates = append(p.Candidates, primary)

	shared := ModelConfig{Temperature: c.Temperature, TopP: c.TopP, MaxTokens: c.MaxTokens, Reasoning: c.Reasoning, Structured: c.Structured, Options: c.Options, ServerTools: c.ServerTools}
	for _, f := range c.Fallbacks {
		f.Fallbacks, f.Strategy = nil, nil
		p.Candidates = append(p.Candidates, shared.Merge(f))
	}
	return p
}

// CheckResolved validates what only holds once every layer is applied: a
// layer may set fallbacks and leave the primary to a lower layer, but the
// resolved policy must name it.
func (c ModelConfig) CheckResolved(field string, apis ...string) error {
	if len(c.Fallbacks) > 0 && c.Model == "" {
		return Invalid("invalid model policy", FieldDetail(field+".model", "required", "a policy with fallbacks names its primary model"))
	}
	return c.Validate(field, apis...)
}

// EndpointKey identifies the client a candidate needs: API, base URL, and
// a digest of its credentials and headers, so two keys on one URL are two
// clients and the key itself reveals nothing.
func (c ModelConfig) EndpointKey() string {
	h := sha256.New()
	h.Write([]byte(c.APIKey))
	names := make([]string, 0, len(c.Headers))
	for k := range c.Headers {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		h.Write([]byte{0})
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(c.Headers[k]))
	}
	return c.API + "|" + c.BaseURL + "|" + hex.EncodeToString(h.Sum(nil))[:12]
}

// CircuitKey identifies a circuit breaker: an endpoint and a model on it.
func (c ModelConfig) CircuitKey() string { return c.EndpointKey() + "|" + c.Model }

// policyDetails validates the policy fields of a config.
func (c ModelConfig) policyDetails(field string, apis []string) []Detail {
	var ds []Detail
	if len(c.Fallbacks) > MaxFallbacks {
		ds = append(ds, FieldDetail(field+".fallbacks", "max_items", fmt.Sprintf("at most %d fallbacks", MaxFallbacks)))
	}
	for i, f := range c.Fallbacks {
		at := fmt.Sprintf("%s.fallbacks[%d]", field, i)
		if f.Model == "" {
			ds = append(ds, FieldDetail(at+".model", "required", "a fallback names its model"))
		}
		if f.API == "" && f.Provider == "" {
			ds = append(ds, FieldDetail(at+".api", "required", "a fallback names its api: it is its own endpoint"))
		}
		if len(f.Fallbacks) > 0 {
			ds = append(ds, FieldDetail(at+".fallbacks", "not_allowed", "fallbacks do not nest: list them in order on the primary"))
		}
		if f.Strategy != nil {
			ds = append(ds, FieldDetail(at+".strategy", "not_allowed", "the strategy belongs to the policy, not to a fallback"))
		}
		f.Fallbacks, f.Strategy = nil, nil
		if err := f.Validate(at, apis...); err != nil {
			ds = append(ds, As(err).Details...)
		}
	}
	if s := c.Strategy; s != nil {
		if s.Retries != nil && (*s.Retries < 0 || *s.Retries > 5) {
			ds = append(ds, FieldDetail(field+".strategy.retries", "range", "retries must be between 0 and 5"))
		}
		for name, d := range map[string]Duration{"backoff": s.Backoff, "max_backoff": s.MaxBackoff, "idle_timeout": s.IdleTimeout, "call_timeout": s.CallTimeout} {
			if d < 0 {
				ds = append(ds, FieldDetail(field+".strategy."+name, "range", name+" must not be negative"))
			}
		}
	}
	if l := c.Limits; l != nil {
		if l.MaxConcurrent < 0 {
			ds = append(ds, FieldDetail(field+".limits.max_concurrent", "range", "max_concurrent must be >= 0"))
		}
		if l.PerMinute < 0 {
			ds = append(ds, FieldDetail(field+".limits.per_minute", "range", "per_minute must be >= 0"))
		}
		if l.MaxQueue < 0 {
			ds = append(ds, FieldDetail(field+".limits.max_queue", "range", "max_queue must not be negative"))
		}
	}
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Field < ds[j].Field })
	return ds
}

// ---- cost -----------------------------------------------------------------

// Where a cost came from.
const (
	CostFromProvider = "provider"    // the provider or a gateway in front of it returned it
	CostFromSheet    = "price_sheet" // usage priced from a sheet
	CostFromSettings = "settings"    // usage priced by the price the app's settings gave the model (ModelConfig.Price)
	CostReported     = "reported"    // a tool reported it
	CostUnpriced     = "unpriced"    // nothing could price it: unknown, never zero
	CostReplayed     = "replayed"    // answered from a recorded exchange (a replay fork): nothing was spent
	CostStubbed      = "stubbed"     // answered by an intercept's stub (model.md §2.12 "Intercepts"): nothing was spent
)

// Cost is what a call cost, in micro-dollars, by bucket. Reasoning is the
// part of Output spent on reasoning; it is reported, not added again.
// Total is Input + Output + CacheRead + CacheWrite + Tools. A cost that could not
// be established has Priced false and no numbers: it is written as null,
// never as zero (model.md §17.2).
type Cost struct {
	Priced     bool
	Total      int64
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	Reasoning  int64
	// Tools is the provider's own tools' share (Usage.ServerTools at the
	// price's Tools), and is part of Total.
	Tools        int64
	Source       string
	SheetVersion string
}

// Unpriced is the cost nothing could establish.
func Unpriced() Cost { return Cost{Source: CostUnpriced} }

// Priced is a cost known as one total (a tool's fee, a provider's figure):
// micro-dollars, where it came from, and the sheet version when a sheet
// said so.
func Priced(totalMicros int64, source, sheetVersion string) Cost {
	return Cost{Priced: true, Total: totalMicros, Source: source, SheetVersion: sheetVersion}
}

type costJSON struct {
	Priced       bool   `json:"priced"`
	Total        *int64 `json:"total_micros"`
	Input        *int64 `json:"input_micros,omitempty"`
	Output       *int64 `json:"output_micros,omitempty"`
	CacheRead    *int64 `json:"cache_read_micros,omitempty"`
	CacheWrite   *int64 `json:"cache_write_micros,omitempty"`
	Reasoning    *int64 `json:"reasoning_micros,omitempty"`
	Tools        *int64 `json:"tools_micros,omitempty"`
	Source       string `json:"source"`
	SheetVersion string `json:"sheet_version,omitempty"`
}

// MarshalJSON writes an unpriced cost with a null total and no buckets.
func (c Cost) MarshalJSON() ([]byte, error) {
	out := costJSON{Priced: c.Priced, Source: c.Source, SheetVersion: c.SheetVersion}
	if c.Priced {
		out.Total, out.Input, out.Output = &c.Total, &c.Input, &c.Output
		out.CacheRead, out.CacheWrite, out.Reasoning = &c.CacheRead, &c.CacheWrite, &c.Reasoning
		if c.Tools != 0 {
			out.Tools = &c.Tools
		}
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads what MarshalJSON writes.
func (c *Cost) UnmarshalJSON(raw []byte) error {
	var in costJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	*c = Cost{Priced: in.Priced, Source: in.Source, SheetVersion: in.SheetVersion}
	get := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	c.Total, c.Input, c.Output = get(in.Total), get(in.Input), get(in.Output)
	c.CacheRead, c.CacheWrite, c.Reasoning = get(in.CacheRead), get(in.CacheWrite), get(in.Reasoning)
	c.Tools = get(in.Tools)
	return nil
}
