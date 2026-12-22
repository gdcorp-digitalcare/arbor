package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Redacted replaces a credential's value in anything shown to a reader. A
// PUT of settings treats a field holding exactly this string as "keep the
// value already stored" (docs/tasks.md §8a); ResolveRedactedSettings does
// that merge before validation.
const Redacted = "[redacted]"

// RedactParams returns a session's params safe to show: every model config
// under "models" (and each of its fallbacks, at any depth) loses its
// api_key and has its header values replaced by Redacted, and the plan's
// sources ("sources", PlanSources) are left out. Anything that is
// not an object, or has no models, is returned as given. The pinned config
// is the agent's to use, never the reader's to see (§6: credentials are
// settings, and settings are the operator's).
func RedactParams(raw json.RawMessage) json.RawMessage {
	var params map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &params) != nil {
		return raw
	}
	models, hasModels := params["models"]
	pins, hasHTTP := params["http"]
	uses, hasUses := params["uses"]
	_, hasSources := params["sources"]
	if !hasModels && !hasHTTP && !hasUses && !hasSources {
		return raw
	}
	if hasSources {
		// the plan's sources (PlanSources) are the kernel's provenance for
		// a later overlay's plan, credentials included: not shown at all
		// (what ran is the models above)
		delete(params, "sources")
	}
	if hasUses {
		// the outbound targets' pinned credentials and headers
		// (uses.outbound, OutboundDecl)
		var byModule map[string]json.RawMessage
		if json.Unmarshal(uses, &byModule) != nil {
			return raw
		}
		if decl, ok := byModule[OutboundModule]; ok {
			var d OutboundDecl
			if json.Unmarshal(decl, &d) != nil {
				return raw
			}
			for i, p := range d.Targets {
				d.Targets[i].Target = redactOutbound(p.Target)
			}
			out, err := json.Marshal(d)
			if err != nil {
				return raw
			}
			byModule[OutboundModule] = out
			if out, err = json.Marshal(byModule); err != nil {
				return raw
			}
			params["uses"] = out
		}
	}
	if hasModels {
		var byName map[string]any
		if json.Unmarshal(models, &byName) != nil {
			return raw
		}
		for name, cfg := range byName {
			byName[name] = redactModel(cfg)
		}
		out, err := json.Marshal(byName)
		if err != nil {
			return raw
		}
		params["models"] = out
	}
	if hasHTTP {
		// the endpoints' pinned credentials and headers (SessionParams.HTTP)
		var byName map[string]HTTPEndpointPin
		if json.Unmarshal(pins, &byName) != nil {
			return raw
		}
		for name, p := range byName {
			p.Credential, p.Headers = redactHTTPCredential(p.Credential), redactHTTPHeaders(p.Headers)
			byName[name] = p
		}
		out, err := json.Marshal(byName)
		if err != nil {
			return raw
		}
		params["http"] = out
	}
	redacted, err := json.Marshal(params)
	if err != nil {
		return raw
	}
	return redacted
}

// RedactSettings returns settings safe to show a reader: every field the
// arbor tags mark secret (KeyPolicy's Secret; a test holds the two together)
// with a literal value. api_key is cleared and every header's value replaced
// by Redacted on app.model, on every model.<role> and actor.<name>.model, at
// any depth of fallbacks (domain.ModelConfig, settings only); an endpoint's
// credential and headers' values and a repository's auth are shown Redacted. Everything else — audiences, vars, roles, lifetime,
// budget, imports, guardrails, supervisor — is not a credential and is returned
// as given (model.md §6: settings are the operator's, but only the model
// endpoint's secrets are the reader's business to never see).
func RedactSettings(s AppSettings) AppSettings {
	if s.Model != nil {
		m := redactModelConfig(*s.Model)
		s.Model = &m
	}
	if len(s.Actors) > 0 {
		agents := make(map[string]ActorTuning, len(s.Actors))
		for name, tuning := range s.Actors {
			if tuning.Model != nil {
				m := redactModelConfig(*tuning.Model)
				tuning.Model = &m
			}
			agents[name] = tuning
		}
		s.Actors = agents
	}
	if len(s.Models) > 0 {
		models := make(map[string]ModelConfig, len(s.Models))
		for role, m := range s.Models {
			models[role] = redactModelConfig(m)
		}
		s.Models = models
	}
	if len(s.HTTP) > 0 {
		http := make(map[string]HTTPEndpointSettings, len(s.HTTP))
		for name, h := range s.HTTP {
			h.Credential, h.Headers = redactHTTPCredential(h.Credential), redactHTTPHeaders(h.Headers)
			http[name] = h
		}
		s.HTTP = http
	}
	return s
}

// redactHTTPCredential is an endpoint's credential as a reader sees it: a
// reference verbatim, a literal as Redacted.
func redactHTTPCredential(v string) string {
	if v == "" || IsSecretRef(v) {
		return v
	}
	return Redacted
}

// redactHTTPHeaders is an endpoint's settings headers as a reader sees
// them, each value shown as redactHTTPCredential shows a credential (as a
// model config's headers are).
func redactHTTPHeaders(h map[string]string) map[string]string {
	if h == nil {
		return nil
	}
	out := make(map[string]string, len(h))
	for k, v := range h {
		out[k] = redactHTTPCredential(v)
	}
	return out
}

// ResolveRedactedSettings is a PUT's compatibility with a reader that only
// ever sees RedactSettings' output: a field holding exactly Redacted (the
// editor's round trip of a literal it was shown redacted) is replaced by
// the value already stored at the same place (old, nil before the app has
// any), at any depth of fallbacks; everything else in s is returned as
// given. A Redacted field with nothing stored to keep is req.invalid,
// detailed by field path, since there would be nothing to put.
func ResolveRedactedSettings(s AppSettings, old *AppSettings) (AppSettings, error) {
	var details []Detail
	if s.Model != nil {
		m := *s.Model
		var oldM *ModelConfig
		if old != nil {
			oldM = old.Model
		}
		resolveRedactedModelConfig(&m, oldM, "app.model", &details)
		s.Model = &m
	}
	if len(s.Actors) > 0 {
		agents := make(map[string]ActorTuning, len(s.Actors))
		for name, tuning := range s.Actors {
			if tuning.Model != nil {
				m := *tuning.Model
				var oldM *ModelConfig
				if old != nil {
					if ot, ok := old.Actors[name]; ok {
						oldM = ot.Model
					}
				}
				resolveRedactedModelConfig(&m, oldM, "actor."+name+".model", &details)
				tuning.Model = &m
			}
			agents[name] = tuning
		}
		s.Actors = agents
	}
	if len(s.Models) > 0 {
		models := make(map[string]ModelConfig, len(s.Models))
		for role, m := range s.Models {
			var oldM *ModelConfig
			if old != nil {
				if om, ok := old.Models[role]; ok {
					oldM = &om
				}
			}
			resolveRedactedModelConfig(&m, oldM, "model."+role, &details)
			models[role] = m
		}
		s.Models = models
	}
	if len(s.HTTP) > 0 {
		http := make(map[string]HTTPEndpointSettings, len(s.HTTP))
		for name, h := range s.HTTP {
			var oldH HTTPEndpointSettings
			if old != nil {
				oldH = old.HTTP[name]
			}
			resolveRedactedHTTP(&h, oldH, "http."+name, &details)
			http[name] = h
		}
		s.HTTP = http
	}
	if len(details) > 0 {
		return s, Invalid("settings keep a redacted value only where one is already stored", details...)
	}
	return s, nil
}

// resolveRedactedHTTP applies ResolveRedactedSettings' merge to one
// endpoint's settings in place: a Redacted credential or header keeps the
// stored one.
func resolveRedactedHTTP(h *HTTPEndpointSettings, old HTTPEndpointSettings, field string, details *[]Detail) {
	if h.Credential == Redacted {
		if old.Credential == "" {
			*details = append(*details, FieldDetail(field+".credential", "redacted.nothing_stored", "no stored credential to keep"))
		}
		h.Credential = old.Credential
	}
	if len(h.Headers) == 0 {
		return
	}
	headers := make(map[string]string, len(h.Headers))
	for k, v := range h.Headers {
		if v == Redacted {
			if old.Headers[k] == "" {
				*details = append(*details, FieldDetail(fmt.Sprintf("%s.headers.%s", field, k), "redacted.nothing_stored", "no stored header to keep"))
				continue
			}
			v = old.Headers[k]
		}
		headers[k] = v
	}
	h.Headers = headers
}

// resolveRedactedModelConfig applies ResolveRedactedSettings' merge to one
// model config in place, recursing into its fallbacks (matched to old's by
// index: the editor's round trip keeps their order).
func resolveRedactedModelConfig(m *ModelConfig, old *ModelConfig, field string, details *[]Detail) {
	if m.APIKey == Redacted {
		if old != nil && old.APIKey != "" {
			m.APIKey = old.APIKey
		} else {
			*details = append(*details, FieldDetail(field+".api_key", "redacted.nothing_stored", "no stored api_key to keep"))
		}
	}
	if len(m.Headers) > 0 {
		headers := make(map[string]string, len(m.Headers))
		for k, v := range m.Headers {
			if v == Redacted {
				var oh string
				if old != nil {
					oh = old.Headers[k]
				}
				if oh == "" {
					*details = append(*details, FieldDetail(fmt.Sprintf("%s.headers.%s", field, k), "redacted.nothing_stored", "no stored header to keep"))
					continue
				}
				v = oh
			}
			headers[k] = v
		}
		m.Headers = headers
	}
	if len(m.Fallbacks) > 0 {
		fallbacks := make([]ModelConfig, len(m.Fallbacks))
		copy(fallbacks, m.Fallbacks)
		for i := range fallbacks {
			var oldFb *ModelConfig
			if old != nil && i < len(old.Fallbacks) {
				oldFb = &old.Fallbacks[i]
			}
			resolveRedactedModelConfig(&fallbacks[i], oldFb, fmt.Sprintf("%s.fallbacks[%d]", field, i), details)
		}
		m.Fallbacks = fallbacks
	}
}

// RedactModelConfig is the one redaction rule for a model endpoint's
// credentials (redactModelConfig), for a reader of anything that holds
// one: settings, and the fleet's provider records.
func RedactModelConfig(m ModelConfig) ModelConfig { return redactModelConfig(m) }

// ResolveRedactedModelConfig is ResolveRedactedSettings' merge for one
// model config (m in place; old is the stored one, or nil), returning the
// details of a redacted value with nothing stored to keep.
func ResolveRedactedModelConfig(m *ModelConfig, old *ModelConfig, field string) []Detail {
	var details []Detail
	resolveRedactedModelConfig(m, old, field, &details)
	return details
}

// redactModelConfig strips one model config's credential literals, and
// those of its fallbacks at any depth, without touching the config the
// caller holds. A reference (IsSecretRef: "${NAME}" or "secret:<ref>") is
// not a secret and is kept verbatim, so a reader sees what the operator
// named, never what it resolves to.
func redactModelConfig(m ModelConfig) ModelConfig {
	if m.APIKey != "" && !IsSecretRef(m.APIKey) {
		m.APIKey = ""
	}
	if m.Headers != nil {
		headers := make(map[string]string, len(m.Headers))
		for k, v := range m.Headers {
			if IsSecretRef(v) {
				headers[k] = v
			} else {
				headers[k] = Redacted
			}
		}
		m.Headers = headers
	}
	if m.Fallbacks != nil {
		fallbacks := make([]ModelConfig, len(m.Fallbacks))
		for i, fb := range m.Fallbacks {
			fallbacks[i] = redactModelConfig(fb)
		}
		m.Fallbacks = fallbacks
	}
	return m
}

// credentialHeaderNames are the substrings (case-insensitive) that mark a
// header name as carrying a credential, for RedactNodeHeaders.
var credentialHeaderNames = []string{"authorization", "api-key", "token"}

// LooksLikeCredentialHeader reports whether a header's name suggests it
// carries a credential ("authorization", "api-key" or "token" anywhere in
// it, case-insensitive) rather than routing or diagnostic information (a
// gateway id such as cf-aig-gateway-id).
func LooksLikeCredentialHeader(name string) bool {
	lower := strings.ToLower(name)
	for _, s := range credentialHeaderNames {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

// RedactNodeHeaders returns headers safe to show an admin reader of the
// node's own base model configuration (e.g. the fleet/node reads), as
// opposed to an app's settings (RedactSettings): the node's --model-header
// flags are boot configuration, not an operator's stored credentials, and
// not every header on it is a secret — a gateway routing header such as
// cf-aig-gateway-id is diagnostic and worth showing as given. So only a
// header whose name LooksLikeCredentialHeader has its value replaced by
// Redacted; a value that already names a reference (IsSecretRef, "${VAR}"
// or "secret:<ref>") is shown verbatim regardless, the same as
// RedactSettings keeps a settings header's reference visible: a reference
// is not a secret, it is what the operator named. Everything else is
// returned as given; a nil or empty map is returned as given too.
func RedactNodeHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return headers
	}
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		if IsSecretRef(v) || !LooksLikeCredentialHeader(k) {
			out[k] = v
			continue
		}
		out[k] = Redacted
	}
	return out
}

// redactModel strips the credential literals of one model config object,
// and of the configs under its "fallbacks"; a reference (IsSecretRef) is
// kept verbatim (see redactModelConfig).
func redactModel(v any) any {
	cfg, ok := v.(map[string]any)
	if !ok {
		return v
	}
	if ak, ok := cfg["api_key"].(string); ok && !IsSecretRef(ak) {
		delete(cfg, "api_key")
	}
	if headers, ok := cfg["headers"].(map[string]any); ok {
		for k, v := range headers {
			if s, ok := v.(string); ok && IsSecretRef(s) {
				continue
			}
			headers[k] = Redacted
		}
	}
	if fallbacks, ok := cfg["fallbacks"].([]any); ok {
		for i, fb := range fallbacks {
			fallbacks[i] = redactModel(fb)
		}
	}
	return cfg
}
