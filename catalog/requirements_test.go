package catalog_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func reqManifest(t *testing.T) domain.Manifest {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"app":     "care",
		"roots":   []string{"front"},
		"session": map[string]any{"exposed": []string{"front"}},
		"agents": map[string]any{
			"front": map[string]any{"modules": map[string]any{}, "participants": []string{"user"}},
		},
		"vars": map[string]any{
			"GREETING": map[string]any{"type": "string", "required": true},
			"TONE":     map[string]any{"type": "string", "default": "calm"},
		},
		"inputs": map[string]any{
			"topic": map[string]any{"type": "string", "required": true},
		},
		"imports": []string{"arbor:crypto", "arbor:http"},
		"prompts": []map[string]any{
			{"id": "welcome", "source": "store", "ref": "latest"},
			{"id": "sign_off", "source": "file"},
		},
		"prompt_files": map[string]any{"sign_off": "bye"},
	})
	require.NoError(t, err)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	return m
}

func TestRequirementsOfEmptySettings(t *testing.T) {
	m := reqManifest(t)
	reqs := catalog.RequirementsOf(nil, m, domain.AppSettings{}, nil, nil)

	require.Len(t, reqs.Vars, 2)
	assert.Equal(t, catalog.VarRequirement{Name: "GREETING", Type: "string", Required: true, Satisfied: false}, reqs.Vars[0])
	calm := "calm"
	assert.Equal(t, catalog.VarRequirement{Name: "TONE", Type: "string", Required: false, Default: &calm, Source: domain.VarFromDefault, Satisfied: true}, reqs.Vars[1],
		"a var with a default is satisfied with nothing in settings")

	require.Len(t, reqs.Inputs, 1)
	assert.Equal(t, catalog.InputRequirement{Name: "topic", Type: "string", Required: true}, reqs.Inputs[0])

	require.Len(t, reqs.Roles, 1)
	assert.Equal(t, "user", reqs.Roles[0].Role)
	assert.True(t, reqs.Roles[0].Principal)
	assert.False(t, reqs.Roles[0].Admitted, "no role map: the role admits nothing")

	assert.Equal(t, []catalog.CapabilityRequirement{
		{Name: "arbor:crypto", Kind: catalog.CapabilityHost, Status: catalog.CapabilityOK},
		{Name: "arbor:http", Kind: catalog.CapabilityHost, Status: catalog.CapabilityOK},
	}, reqs.Capabilities, "the import is the grant; the node's capabilities unknown: none absent")

	// Every declared prompt is listed; a file is the shipped default.
	require.Len(t, reqs.Prompts, 2)
	bySource := map[string]catalog.PromptRequirement{}
	for _, p := range reqs.Prompts {
		bySource[p.Source] = p
	}
	assert.Equal(t, catalog.PromptRequirement{ID: "welcome", Source: "store", Ref: "latest", Present: false, Satisfied: false}, bySource["store"])
	assert.Equal(t, catalog.PromptRequirement{ID: "sign_off", Source: "file", Default: true, Present: true, Satisfied: true}, bySource["file"])
}

func TestRequirementsOfSatisfiedSettings(t *testing.T) {
	m := reqManifest(t)
	s := domain.AppSettings{
		App:     "care",
		Roles:   map[string][]domain.Admit{"user": {domain.AdmitAudience("customer"), domain.AdmitAudience("employee")}},
		Vars:    map[string]string{"GREETING": "hi"},
		Prompts: map[string]domain.PromptValue{"welcome": domain.PromptPointer("store:welcome@v3")},
	}
	prompts := []catalog.PromptSummary{{ID: "welcome", Latest: 3}}

	reqs := catalog.RequirementsOf(nil, m, s, prompts, []string{"arbor:crypto", "arbor:http", "arbor:prompt"})

	for _, v := range reqs.Vars {
		assert.True(t, v.Satisfied, "var %s", v.Name)
	}
	// The role map admits both audiences to the role the root's gate takes.
	require.Len(t, reqs.Roles, 1)
	assert.True(t, reqs.Roles[0].Admitted)
	for _, c := range reqs.Capabilities {
		assert.Equal(t, catalog.CapabilityOK, c.Status, "capability %s", c.Name)
	}
	for _, p := range reqs.Prompts {
		assert.True(t, p.Satisfied, "prompt %s/%s", p.Source, p.ID)
		if p.ID == "welcome" {
			assert.Equal(t, "store:welcome@v3", p.Override)
		}
	}
	assert.Equal(t, "settings", reqs.Vars[0].Source)
}

// A shipped default overridden in settings by a named source and version
// (model.md §6 "Prompts"): satisfied only when the override resolves.
func TestRequirementsOfPromptOverride(t *testing.T) {
	m := reqManifest(t)
	byID := func(reqs catalog.AppRequirements) map[string]catalog.PromptRequirement {
		out := map[string]catalog.PromptRequirement{}
		for _, p := range reqs.Prompts {
			out[p.ID] = p
		}
		return out
	}
	s := domain.AppSettings{App: "care", Prompts: map[string]domain.PromptValue{"sign_off": domain.PromptPointer("store:sign_off@stable")}}
	p := byID(catalog.RequirementsOf(nil, m, s, nil, nil))["sign_off"]
	assert.Equal(t, catalog.PromptRequirement{ID: "sign_off", Source: "file", Default: true, Override: "store:sign_off@stable"}, p,
		"the store has no such prompt: the override does not resolve")

	stored := []catalog.PromptSummary{{ID: "sign_off", Latest: 2, Tags: map[string]int{"latest": 2}}}
	assert.False(t, byID(catalog.RequirementsOf(nil, m, s, stored, nil))["sign_off"].Satisfied, "no stable tag")
	stored[0].Tags["stable"] = 1
	assert.True(t, byID(catalog.RequirementsOf(nil, m, s, stored, nil))["sign_off"].Satisfied)

	s.Prompts["sign_off"] = domain.PromptPointer("store:sign_off@v3")
	assert.False(t, byID(catalog.RequirementsOf(nil, m, s, stored, nil))["sign_off"].Satisfied, "v3 is past latest")
	s.Prompts["sign_off"] = domain.InlinePrompt("Bye.")
	p = byID(catalog.RequirementsOf(nil, m, s, nil, nil))["sign_off"]
	assert.True(t, p.Satisfied, "a text given inline needs nothing")
	assert.Equal(t, domain.PromptFromText, p.Override)

	// a bare ref is no pointer (only "<source>:<id>@<ref>" is): the
	// default stands
	s.Prompts["sign_off"] = domain.PromptPointer("stable")
	p = byID(catalog.RequirementsOf(nil, m, s, nil, nil))["sign_off"]
	assert.Empty(t, p.Override)
	assert.True(t, p.Satisfied)
}

// Model roles (model.md §6): mapped, or falling back down the declared
// chain, then to the app's model, then to the node's; never a block.
func TestRequirementsOfModelRoles(t *testing.T) {
	raw := json.RawMessage(`{"app":"care","roots":["front"], "session": {"exposed": ["front"]},
	  "models":{"fast":{"description":"cheap"},"smart":{"default":"fast"}},
	  "agents":{"front":{"model":"fast","modules":{}},"supervisor":{"model":"smart","modules":{}}}}`)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)

	reqs := catalog.RequirementsOf(nil, m, domain.AppSettings{}, nil, nil)
	require.Len(t, reqs.Models, 2)
	assert.Equal(t, catalog.ModelRoleRequirement{Role: "fast", Description: "cheap", FallsBackTo: domain.ModelFallbackNode, Agents: []string{"front"}}, reqs.Models[0])
	assert.Equal(t, catalog.ModelRoleRequirement{Role: "smart", Default: "fast", FallsBackTo: domain.ModelFallbackNode, Agents: []string{"supervisor"}}, reqs.Models[1])
	w := fieldsOf(catalog.RequirementWarnings(reqs))
	assert.Equal(t, "unmapped", w["model.fast"])
	assert.Equal(t, "unmapped", w["model.smart"])

	s := domain.AppSettings{AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{Model: "base"}}}
	assert.Equal(t, domain.ModelFallbackApp, catalog.RequirementsOf(nil, m, s, nil, nil).Models[0].FallsBackTo)

	s.Models = map[string]domain.ModelConfig{"fast": {Model: "llama"}}
	reqs = catalog.RequirementsOf(nil, m, s, nil, nil)
	assert.True(t, reqs.Models[0].Mapped)
	assert.False(t, reqs.Models[1].Mapped)
	assert.Equal(t, "fast", reqs.Models[1].FallsBackTo, "smart falls back to its declared default")
	for _, w := range catalog.RequirementWarnings(reqs) {
		assert.False(t, strings.HasPrefix(w.Field, "model."), "a role falling back to a mapped role warns about nothing: %v", w)
	}
	assert.NoError(t, catalog.CheckRevision(nil, m, domain.AppSettings{App: "care"}, nil, nil).Err(), "unmapped never blocks")

	cfg, via, ok := s.ModelForRole(m, "smart")
	assert.True(t, ok)
	assert.Equal(t, "fast", via)
	assert.Equal(t, "llama", cfg.Model)
}

func TestParseManifestModelRoles(t *testing.T) {
	for name, tc := range map[string]struct{ raw, field, code string }{
		"undeclared role": {`{"app":"abc","roots":["x"], "session": {"exposed": ["x"]},"agents":{"x":{"model":"fast","modules":{}}}}`, "agents.x.model", "unknown_model_role"},
		"bad default":     {`{"app":"abc","roots":["x"], "session": {"exposed": ["x"]},"models":{"fast":{"default":"nope"}},"agents":{"x":{"modules":{}}}}`, "models.fast.default", "unknown_model_role"},
		"cycle":           {`{"app":"abc","roots":["x"], "session": {"exposed": ["x"]},"models":{"a":{"default":"b"},"b":{"default":"a"}},"agents":{"x":{"modules":{}}}}`, "models.a.default", "cycle"},
		"bad name":        {`{"app":"abc","roots":["x"], "session": {"exposed": ["x"]},"models":{"Fast":{}},"agents":{"x":{"modules":{}}}}`, "models.Fast", "format"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(json.RawMessage(tc.raw))
			require.Error(t, err)
			assert.Equal(t, tc.code, fieldsOf(domain.As(err).Details)[tc.field], "%v", domain.As(err).Details)
		})
	}
}

// Var defaults (model.md §6 "Defaults in the bundle"): the old string form
// still parses, a default may be spelled in its type, and must fit its spec.
func TestParseManifestVarDefaults(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{"app":"abc","roots":["x"], "session": {"exposed": ["x"]},"agents":{"x":{"modules":{}}},
	  "vars":{"A":"string","B":{"type":"boolean","default":true},"C":{"type":"integer","default":42,"description":"how many"},"D":{"type":"string","default":"hi"}}}`))
	require.NoError(t, err)
	assert.True(t, m.Vars["A"].VarRequired())
	assert.Equal(t, "true", *m.Vars["B"].Default)
	assert.Equal(t, "42", *m.Vars["C"].Default)
	assert.Equal(t, "how many", m.Vars["C"].Description)
	assert.False(t, m.Vars["D"].VarRequired())
	assert.Equal(t, map[string]string{"B": "true", "C": "42", "D": "hi"}, domain.ResolveVars(m, domain.AppSettings{}))
	assert.Equal(t, "yo", domain.ResolveVars(m, domain.AppSettings{Vars: map[string]string{"D": "yo"}})["D"], "settings override a default")

	_, err = domain.ParseManifest(json.RawMessage(`{"app":"abc","roots":["x"], "session": {"exposed": ["x"]},"agents":{"x":{"modules":{}}},
	  "vars":{"N":{"type":"integer","default":"many"},"E":{"type":"string","enum":["a","b"],"default":"c"}},
	  "labels":{"L":{"type":"string","default":"x"}}}`))
	require.Error(t, err)
	codes := fieldsOf(domain.As(err).Details)
	assert.Equal(t, "default.format.integer", codes["vars.N.default"])
	assert.Equal(t, "default.enum", codes["vars.E.default"])
	assert.Equal(t, "not_applicable", codes["labels.L.default"])
}

// CheckCrashRisk refuses a required var left entirely unset (not a bad
// value, which is ValidateSettings' job) with code req.invalid.settings,
// naming the agent(s) that read it; an optional var left unset is never a
// crash risk.
func TestCheckCrashRisk_Vars(t *testing.T) {
	m := careManifest(t) // front: "instructions": "var:FRONT_PROMPT", required
	s := goodSettings()
	require.NoError(t, catalog.CheckCrashRisk(m, s))

	delete(s.Vars, "FRONT_PROMPT")
	err := catalog.CheckCrashRisk(m, s)
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidSettings, domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	details := domain.As(err).Details
	require.Len(t, details, 1)
	assert.Equal(t, "var.FRONT_PROMPT", details[0].Field)
	assert.Equal(t, "required", details[0].Code)
	assert.Contains(t, details[0].Message, "front", "names the agent that reads it")

	s = goodSettings()
	delete(s.Vars, "TONE")
	require.NoError(t, catalog.CheckCrashRisk(m, s), "a var with a default left unset is never a crash risk")

	s = goodSettings()
	s.Vars["TONE"] = "deafening"
	require.NoError(t, catalog.CheckCrashRisk(m, s), "a supplied-but-invalid value is ValidateSettings' job")
}

// Capabilities are code: every module the bundle imports or uses is
// listed, ok unless the node lacks it (absent) or the environment's
// capabilities setting forbids it (refused: false, or arbor:http allowed
// only to hosts an endpoint is not on). CheckCapabilities refuses a session
// for either, an absent one first.
func TestCapabilityRequirements(t *testing.T) {
	raw, err := json.Marshal(map[string]any{
		"app": "care", "roots": []string{"front"}, "session": map[string]any{"exposed": []string{"front"}},
		"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
		"imports": []string{"arbor:crypto", "arbor:http"},
		"uses":    map[string]any{"memory": map[string]any{}},
		"http": map[string]any{
			"billing": map[string]any{"url": "https://billing.example/api"},
			"crm":     map[string]any{},
		},
	})
	require.NoError(t, err)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	node := []string{"arbor:crypto", "arbor:http", "arbor:prompt", "arbor:memory"}
	status := func(s domain.AppSettings, caps []string) map[string]string {
		out := map[string]string{}
		for _, c := range catalog.RequirementsOf(nil, m, s, nil, caps).Capabilities {
			out[c.Name] = c.Status + "/" + c.Kind
		}
		return out
	}

	assert.Equal(t, map[string]string{"arbor:crypto": "ok/host", "arbor:http": "ok/host", "arbor:memory": "ok/resource"}, status(domain.AppSettings{}, node))
	require.NoError(t, catalog.CheckCapabilities(nil, m, domain.AppSettings{}, node))

	// absent: the node does not have it
	assert.Equal(t, map[string]string{"arbor:crypto": "ok/host", "arbor:http": "absent/host", "arbor:memory": "absent/resource"},
		status(domain.AppSettings{}, []string{"arbor:crypto"}))
	err = catalog.CheckCapabilities(nil, m, domain.AppSettings{}, []string{"arbor:crypto"})
	require.Error(t, err)
	assert.Equal(t, catalog.CodeCapabilityAbsent, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
	assert.False(t, domain.IsRetryable(err), "this node will not grow the module")
	assert.Equal(t, map[string]string{"capability.arbor:http": "absent", "capability.arbor:memory": "absent"}, fieldsOf(domain.As(err).Details))

	// refused: the environment says false
	no := false
	refuse := domain.AppSettings{Capabilities: map[string]domain.CapabilityPolicy{"arbor:memory": {Allow: &no}}}
	assert.Equal(t, "refused/resource", status(refuse, node)["arbor:memory"])
	err = catalog.CheckCapabilities(nil, m, refuse, node)
	require.Error(t, err)
	assert.Equal(t, catalog.CodeCapabilityRefused, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, domain.CodeForbidden))
	assert.Equal(t, map[string]string{"capability.arbor:memory": "refused"}, fieldsOf(domain.As(err).Details))
	err = catalog.CheckCapabilities(nil, m, refuse, []string{"arbor:crypto", "arbor:http"})
	assert.Equal(t, catalog.CodeCapabilityAbsent, domain.CodeOf(err), "absent is named before refused")

	// hosts: every endpoint's effective URL must be on the list; a
	// reference cannot be checked, and no URL is its own requirement
	hosts := func(h ...string) domain.AppSettings {
		return domain.AppSettings{Capabilities: map[string]domain.CapabilityPolicy{"arbor:http": {Hosts: h}}}
	}
	assert.Equal(t, "ok/host", status(hosts("billing.example"), node)["arbor:http"])
	assert.Equal(t, "refused/host", status(hosts("api.example"), node)["arbor:http"])
	s := hosts("billing.example")
	s.HTTP = map[string]domain.HTTPEndpointSettings{"crm": {URL: "https://crm.example/v1"}}
	reqs := catalog.RequirementsOf(nil, m, s, nil, node)
	assert.Equal(t, catalog.CapabilityRefused, reqs.Capabilities[1].Status)
	assert.Contains(t, reqs.Capabilities[1].Detail, "endpoint crm is https://crm.example/v1")
	s.HTTP["crm"] = domain.HTTPEndpointSettings{URL: "${CRM_URL}"}
	assert.Equal(t, "refused/host", status(s, node)["arbor:http"], "a reference's host cannot be checked")
	s.HTTP["crm"] = domain.HTTPEndpointSettings{URL: "https://crm.example/v1"}
	s.Capabilities["arbor:http"] = domain.CapabilityPolicy{Hosts: []string{"billing.example", "crm.example"}}
	assert.Equal(t, "ok/host", status(s, node)["arbor:http"])

	// a capability is never a crash-risk detail: it has its own refusal
	if err := catalog.CheckCrashRisk(m, refuse); err != nil {
		assert.NotContains(t, fieldsOf(domain.As(err).Details), "capability.arbor:memory")
	}

	// the revision check blocks on both
	check := catalog.CheckRevision(nil, m, refuse, nil, []string{"arbor:crypto", "arbor:http"})
	assert.Equal(t, "absent", fieldsOf(check.Blocking)["capability.arbor:memory"])
	check = catalog.CheckRevision(nil, m, refuse, nil, node)
	assert.Equal(t, "refused", fieldsOf(check.Blocking)["capability.arbor:memory"])
}

// arbor:node's import is not its grant (docs/2026-10-11-design-node.md §1): a bundle
// importing it is refused until the environment states a policy with
// scopes, and the detail says what is missing; absent stays absent.
func TestNodeCapabilityNeedsAPolicy(t *testing.T) {
	raw, err := json.Marshal(map[string]any{
		"app": "monitor", "roots": []string{"front"}, "session": map[string]any{"exposed": []string{"front"}},
		"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
		"imports": []string{"arbor:node"},
	})
	require.NoError(t, err)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	node := []string{"arbor:crypto", "arbor:http", "arbor:node", "arbor:prompt"}
	req := func(s domain.AppSettings, caps []string) catalog.CapabilityRequirement {
		reqs := catalog.RequirementsOf(nil, m, s, nil, caps).Capabilities
		require.Len(t, reqs, 1)
		return reqs[0]
	}
	policy := func(p domain.CapabilityPolicy) domain.AppSettings {
		return domain.AppSettings{Capabilities: map[string]domain.CapabilityPolicy{domain.NodeModule: p}}
	}
	yes := true

	for name, s := range map[string]domain.AppSettings{
		"no policy":         {},
		"true":              policy(domain.CapabilityPolicy{Allow: &yes}),
		"apps but noscopes": policy(domain.CapabilityPolicy{Apps: []string{"self"}}),
		"empty scopes":      policy(domain.CapabilityPolicy{Scopes: []string{}, Apps: []string{"self"}}),
	} {
		r := req(s, node)
		assert.Equal(t, catalog.CapabilityRefused, r.Status, name)
		assert.Contains(t, r.Detail, "needs an environment policy: capability.arbor:node with scopes and apps", name)
		err := catalog.CheckCapabilities(nil, m, s, node)
		require.Error(t, err, name)
		assert.Equal(t, catalog.CodeCapabilityRefused, domain.CodeOf(err), name)
	}

	ok := policy(domain.CapabilityPolicy{Scopes: []string{domain.ScopeAdminRead}, Apps: []string{}})
	assert.Equal(t, catalog.CapabilityOK, req(ok, node).Status, "apps [] is a policy: the calls are refused, the session is not")
	require.NoError(t, catalog.CheckCapabilities(nil, m, ok, node))

	assert.Equal(t, catalog.CapabilityAbsent, req(ok, []string{"arbor:crypto"}).Status, "a node without the module: absent")
	no := false
	assert.Contains(t, req(policy(domain.CapabilityPolicy{Allow: &no}), node).Detail, "is false")
}

// RequirementWarnings turns every unsatisfied RequirementsOf entry into a
// detail: PutAppSettings' warnings. Satisfied settings produce none.
func TestRequirementWarnings(t *testing.T) {
	m := reqManifest(t)
	reqs := catalog.RequirementsOf(nil, m, domain.AppSettings{}, nil, []string{"arbor:crypto"})
	warnings := catalog.RequirementWarnings(reqs)

	byField := map[string]domain.Detail{}
	for _, w := range warnings {
		byField[w.Field] = w
	}
	assert.Equal(t, "required", byField["var.GREETING"].Code)
	assert.Equal(t, "absent", byField["capability.arbor:http"].Code, "a capability the node lacks warns at a put")
	assert.Equal(t, "not_found", byField["prompt.welcome"].Code)
	_, toneWarned := byField["var.TONE"]
	assert.False(t, toneWarned, "a var with a default and no value is satisfied")
	assert.Equal(t, "not_admitted", byField["role.user"].Code, "no settings: the role admits nobody")

	// Settings that satisfy the bundle warn about nothing.
	s := domain.AppSettings{
		App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience("customer"), domain.AdmitAudience("employee")}},
		Vars:    map[string]string{"GREETING": "hi"},
		Prompts: map[string]domain.PromptValue{"welcome": domain.PromptPointer("store:welcome@v3")},
	}
	reqs = catalog.RequirementsOf(nil, m, s, []catalog.PromptSummary{{ID: "welcome", Latest: 3}}, nil)
	assert.Empty(t, catalog.RequirementWarnings(reqs))
}
