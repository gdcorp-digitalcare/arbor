package domain

import "fmt"

// ServerToolDetails is the environment's refusal of the provider's own tools
// (capability.<api>.server_tools, CapabilityPolicy): one detail per tool a
// model config of s or of the bundle m declares that the policy of its API
// does not allow, its field the config's key with the tool's place in the
// list, its message naming the tool. A tool is allowed when no policy is
// set: the default needs no operator. m may be the zero manifest, which
// checks the settings alone.
func ServerToolDetails(m Manifest, s AppSettings) []Detail {
	if len(s.Capabilities) == 0 {
		return nil
	}
	var out []Detail
	check := func(field string, c ModelConfig) {
		out = append(out, serverToolConfigDetails(field, c, s.Capabilities)...)
		for i, f := range c.Fallbacks {
			out = append(out, serverToolConfigDetails(fmt.Sprintf("%s.fallbacks[%d]", field, i), f, s.Capabilities)...)
		}
	}
	for _, name := range sortedKeys(m.Agents) {
		if cfg, err := m.Agents[name].ModelDefaults(); err == nil {
			check("agents."+name+".defaults", cfg)
		}
	}
	if s.Model != nil {
		check("app.model", *s.Model)
	}
	for _, role := range sortedKeys(s.Models) {
		check("model."+role, s.Models[role])
	}
	for _, name := range sortedKeys(s.Actors) {
		if t := s.Actors[name]; t.Model != nil {
			check("actor."+name+".model", *t.Model)
		}
	}
	return out
}

// serverToolConfigDetails checks one config's own server tools (its
// fallbacks are the caller's), each against the capability of its API.
func serverToolConfigDetails(field string, c ModelConfig, caps map[string]CapabilityPolicy) []Detail {
	var out []Detail
	for _, api := range sortedKeys(c.ServerTools) {
		p, ok := caps[api]
		if !ok {
			continue
		}
		for i, raw := range c.ServerTools[api] {
			typ := ServerToolType(raw)
			if typ == "" || p.AllowsServerTool(typ) {
				continue
			}
			why := fmt.Sprintf("capability.%s.server_tools is false", api)
			if !p.NoServerTools {
				why = fmt.Sprintf("capability.%s.server_tools allows only %v", api, p.ServerTools)
				if len(p.ServerTools) == 0 {
					why = fmt.Sprintf("capability.%s.server_tools allows none", api)
				}
			}
			out = append(out, FieldDetail(fmt.Sprintf("%s.server_tools.%s[%d]", field, api, i), "refused",
				fmt.Sprintf("the environment refuses the %s server tool %s: %s", api, ServerToolName(typ), why)))
		}
	}
	return out
}
