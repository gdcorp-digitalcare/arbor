package catalog

import (
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// The settings schema's text (docs/configuration-model.md §5): the
// descriptions, examples, enums and defaults of the configuration's fields,
// keyed by the same schema paths the walk of the arbor tags gives
// (the configuration's walk). The structure, the types, the scopes, live, secret
// and required are the tags'; only the words are here, grouped by section as
// the helpers below build them, and flattened by path (schemaText). A path
// here with no field, or a field with no description, fails
// TestSettingsSchemaTextCoversTheWalk.

// fieldText is one field's words. Fields groups the text of the fields under
// it, for reading only: schemaText flattens the groups by Path.
type fieldText struct {
	Path        string
	Default     string
	Enum        []string
	Description string
	Example     string
	Fields      []fieldText
}

// schemaText is the side table: every field's words by schema path.
func schemaText() map[string]fieldText {
	out := map[string]fieldText{}
	var add func([]fieldText)
	add = func(ts []fieldText) {
		for _, t := range ts {
			if _, dup := out[t.Path]; dup {
				panic("catalog: the settings schema's text names " + t.Path + " twice")
			}
			out[t.Path] = t
			add(t.Fields)
		}
	}
	add(settingsText())
	return out
}

// reasoningLevels are ModelConfig.Reasoning's enumerated values.
var reasoningLevels = []string{"none", "low", "medium", "high", "xhigh", "max"}

// settingsText is the words of every field, by section.
func settingsText() []fieldText {
	return []fieldText{
		{Path: "name", Description: "the app's name (the record's, never a document's)", Example: "support-bot"},
		{
			Path: "app", Description: "the app-wide fields: admission and limits that hold for the whole app",
			Fields: appWideText("app"),
		},
		{
			Path: "role", Description: "the role map (role.<role>): for each participant role the bundle declares, who holds it, a list of admits (any one admits; within one, all must match): an audience the deployment's authenticator produces (any ^[a-z][a-z0-9_-]{0,31}$; anonymous, service and authenticated, any signed-in caller, are reserved), or {audience?, attrs?} matching the audience and every attribute the authenticator exposed (an identity's attribute carries several values and matches when the admit's value is one of them, compared whole; a value may hold a space or a comma). A caller may open a session when the map puts them in a role an exposed root admits, and takes that role; the map says nothing about roots",
			Example: `{"customer":["customer","anonymous"],"dm":[{"attrs":{"groups":"rpg-dm"}}]}`,
		},
		{
			Path: "model", Description: "the bundle's model roles mapped to concrete configs (model.<role>), over the app-wide model (app.model) for the agents on that role; an unmapped role falls back to its declared default role, then to app.model",
			Example: `{"fast":{"model":"@cf/meta/llama-3.3-70b-instruct-fp8-fast","api":"chat"}}`,
			Fields:  modelConfigText("model.*"),
		},
		{
			Path: "actor", Description: "one actor by its declared name (actor.<name>): its lifetime, guardrails and caps; an agent's model and the tools it may load (refused on an actor that is not an agent)",
			Fields: actorTuningText("actor.*"),
		},
		{
			Path: "prompt", Description: "a prompt the bundle declares, by declared id (prompt.<id>), wherever it is used: a pointer (\"store:<id>@<tag|latest|vN>\", \"file:prompts/<id>.md\", resolved when a session is created) or the text inline ({\"text\": \"...\"})",
			Example: `{"welcome":"store:welcome@stable","style":{"text":"Be brief."}}`,
		},
		{
			Path: "tool", Description: "one of the bundle's own tools by its declared name (tool.<name>), for every agent that loads it: what the model is shown of it. Never a platform tool",
			Example: `{"transfer_to_human":{"description":"Hand the conversation to a person when the customer asks for one."}}`,
			Fields: []fieldText{
				{Path: "tool.*.name", Description: "the name the model is shown and calls (the call reaches the declared tool); unset: the declared name", Example: "handoff"},
				{Path: "tool.*.description", Description: "the description the model is shown; unset: the bundle's"},
				{
					Path: "tool.*.params", Description: "the tool's parameters by name (tool.<name>.params.<p>), each a parameter the tool declares",
					Fields: []fieldText{
						{Path: "tool.*.params.*.description", Description: "the parameter's description the model is shown; unset: the bundle's"},
					},
				},
			},
		},
		{
			Path: "var", Description: "values for the vars the bundle declares (var.<name>)",
			Example: `{"GREETING":"hi there"}`,
		},
		{
			Path: "schedule", Description: "arms the schedules the bundle declares (bundle({ schedules })), by name (schedule.<name>): when each fires, as a post to its partition, and whether it is paused; a declared schedule with no spec is not armed",
			Example: `{"morning":{"spec":"0 7 * * 1-5","partition":"acme","overlap":"skip"}}`,
			Fields: []fieldText{
				{Path: "schedule.*.spec", Description: "when it fires, in UTC: a five-field cron expression (minute hour day-of-month month day-of-week; @daily and the other macros) or \"every <duration>\" in whole minutes, aligned to the Unix epoch; absent: not armed", Example: "0 7 * * 1-5"},
				{Path: "schedule.*.partition", Description: "the partition it posts to, when the app is partitioned and the declaration leaves it to the environment", Example: "acme"},
				{Path: "schedule.*.ingress", Default: domain.ScheduleIngressDefault, Description: "the ingress it fires through (docs/2026-10-23-design-ingress.md §3.7): which revision a session it opens runs; the publish refuses one that does not exist or reaches no revision with the schedule's root", Example: "prod"},
				{Path: "schedule.*.overlap", Enum: []string{domain.ScheduleOverlapSkip, domain.ScheduleOverlapAllow}, Default: domain.ScheduleOverlapSkip, Description: "skip drops a firing while the partition has a running session; allow posts anyway (under one it lands in the running session, under many it opens another)"},
				{Path: "schedule.*.paused", Description: "computes the next run but fires nothing (the console's and arbor schedule's pause and resume write it)"},
			},
		},
		{
			Path: "capability", Description: "what the environment refuses of the node's modules, by import specifier (capability.<module>; arbor:<name>, a host module or a resource module alike): false refuses it, true is the default; for arbor:http {\"hosts\": [...]} allows it only to endpoints on those hosts. A bundle's imports and uses are its grant, but for arbor:node (Arbor's own API from actor code), which needs {\"scopes\": [...], \"apps\": [...]}: the coarse scopes it acts with and the apps it acts on (self, * or a name), or it is refused. A refused or absent module blocks a revision and session creation",
			Example: `{"arbor:http":{"hosts":["billing.example"]},"arbor:memory":false,"arbor:node":{"scopes":["admin:read"],"apps":["self"]}}`,
		},
		{
			Path: "http", Description: "the environment's values for the outbound endpoints the bundle declares (bundle({ http })), by name (http.<endpoint>); the environment may refuse arbor:http or narrow its hosts (capability)",
			Example: `{"billing":{"url":"${BILLING_URL}","credential":"secret:billing-token","headers":{"X-Tenant":"${TENANT}"}}}`,
			Fields: []fieldText{
				{Path: "http.*.url", Description: "the endpoint's base URL, over the bundle's (https://; a \"${VAR}\" reference resolves at use)", Example: "https://billing.example/api/v2"},
				{Path: "http.*.credential", Description: "what the endpoint's auth carries, always a reference: \"secret:<ref>\" or \"${VAR}\", resolved at use (a literal is refused, so nothing secret is stored)", Example: "secret:billing-token"},
				{Path: "http.*.headers", Description: "headers every call to the endpoint sends, each value a reference (\"secret:<ref>\", or a text carrying \"${VAR}\"), resolved at use; a literal is refused", Example: `{"X-Tenant":"${TENANT}"}`},
				{Path: "http.*.timeout", Description: "the endpoint's default timeout, over the bundle's (at most the node's --http-max-timeout)", Example: "15s"},
			},
		},
		{Path: "version", Description: "optimistic concurrency; bumps on every put"},
		{Path: "updated_at", Description: "stamped by the use case from its clock"},
	}
}

// appWideText is the app object's fields (app.*).
func appWideText(prefix string) []fieldText {
	p := func(s string) string { return prefix + "." + s }
	return []fieldText{
		{
			Path: p("lifetime"), Description: "app-wide override of the platform default lifetime",
			Fields: lifetimeConfigText(p("lifetime")),
		},
		{
			Path: p("budget"), Description: "the default pool for a new session and the mode thresholds (model.md §10)",
			Fields: budgetConfigText(p("budget")),
		},
		{
			Path: p("caps"), Description: "caps on the meter's counters beyond the budget's: a session cap is pinned on each new session, an actor or subtree cap on each root (docs/2026-10-04-design-kernel.md §7)",
			Fields: capFieldsText(p("caps"), domain.CapActor, domain.CapSubtree, domain.CapSession),
		},
		{
			Path: p("steps"), Description: "the steps cap every new session pins (model.md §2.7): at the cap the entry root is told (cap_reached), past the grace the session's actors are held; an open's steps.cap replaces it",
			Fields: []fieldText{
				{Path: p("steps.cap"), Description: "committed steps across the session before its entry root is told; 0 = none", Example: "2000"},
				{Path: p("steps.grace"), Description: "further steps before the session's actors are held; 0 = a tenth of the cap, at least 10"},
			},
		},
		{
			Path: p("guardrails"), Description: "the app-wide tool policy (model.md §6); actor.<name>.guardrails replaces it for one agent",
			Fields: guardrailsConfigText(p("guardrails")),
		},
		{
			Path: p("supervisor"), Description: "what the app's supervisor may do: observe (the default) or heal",
			Fields: supervisorConfigText(p("supervisor")),
		},
		{
			Path: p("loop"), Description: "how the agent loop treats a model's output",
			Fields: []fieldText{
				{Path: p("loop.interim_text"), Default: domain.InterimReply, Enum: []string{domain.InterimReply, domain.InterimDrop},
					Description: "text a model writes beside tool calls: reply delivers it as an interim reply before the tools run; drop keeps it in the journal only"},
			},
		},
		{
			Path: p("tools"), Description: "how the environment treats the bundle's tools",
			Fields: []fieldText{
				{Path: p("tools.mock"), Default: domain.ToolsMockRefuse, Enum: []string{domain.ToolsMockGenerate, domain.ToolsMockRefuse},
					Description: "a mock tool (an output schema and no handler): generate answers its calls with the agent's model in JSON mode, against the schema; refuse blocks a revision and a session that declares one"},
			},
		},
		{
			Path: p("retention"), Description: "how long the app keeps what has ended; absent archives closed sessions after 14 days and keeps archives for good",
			Fields: []fieldText{
				{Path: p("retention.archive_after"), Example: "24h",
					Description: "archive a session (its rows leave the kernel's tables for one archive file in its blob home) once it has been closed this long; absent is 14 days (336h), \"never\" keeps closed sessions as they are"},
				{Path: p("retention.purge_after"), Example: "8760h",
					Description: "purge an archived session (its row, its archive file and its blobs) once it has been archived this long; absent, \"\" or \"never\" keeps archived sessions for good"},
			},
		},
		{
			Path: p("artifacts"), Description: "caps on the bundle's named-artifact kinds, by kind: the bytes of one version and the live names of the kind in one scope",
			Example: `{"sheet":{"max_bytes":65536,"max_count":200}}`,
			Fields: []fieldText{
				{Path: p("artifacts.*.max_bytes"), Default: "262144 structured, 2097152 text", Description: "the most bytes one version may hold"},
				{Path: p("artifacts.*.max_count"), Default: "1000", Description: "the most live names of the kind one scope may hold"},
			},
		},
		{
			Path: p("model"), Description: "app-wide model config; over the node's base, under the bundle's defaults",
			Fields: modelConfigText(p("model")),
		},
	}
}

func lifetimeConfigText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".max", Description: "the agent's maximum lifetime", Example: "2h"},
		{Path: prefix + ".idle", Description: "terminate after this long without a turn; 0 = never", Example: "30m"},
		{Path: prefix + ".onCrash", Enum: []string{string(domain.CrashRetry), string(domain.CrashPark)}, Description: "what happens when a turn crashes"},
		{Path: prefix + ".maxRetries", Default: "3", Description: fmt.Sprintf("how many times a crashed turn is retried before parking (0–%d; 0 is the default); a lifetime set here replaces the bundle's lifetime module whole, so this count wins over the bundle's", domain.MaxRetriesCeiling)},
		{Path: prefix + ".retry_wakes", Description: "how many times a model-unreachable park stages a retry wake instead of parking for good"},
	}
}

func budgetConfigText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".session_micros", Description: "the default pool, in micro-dollars; 0 = none"},
		{Path: prefix + ".soft_pct", Default: "80", Description: "conserve mode from here, as a percentage of the pool"},
		{Path: prefix + ".wrap_pct", Default: "95", Description: "wrap_up mode from here, as a percentage of the pool"},
		{Path: prefix + ".overage_pct", Default: "10", Description: "the overage allowance, in percent of the pool, a turn already talking to a person may finish on"},
		{
			Path: prefix + ".on_exhausted", Default: domain.OnExhaustedFinish, Enum: []string{domain.OnExhaustedFinish, domain.OnExhaustedRefuse},
			Description: "what an exhausted session does with a new user message",
		},
		{Path: prefix + ".conserve_child_fraction", Default: "0.25", Description: "the share of the parent's headroom a child spawned in conserve mode may get"},
	}
}

func modelConfigText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".provider", Description: "one of the fleet's providers (Fleet › Providers): its api, base_url, api_key and headers are this model's, and the fields set here override them; without one, the fields here are the whole configuration", Example: "cf"},
		{Path: prefix + ".model", Description: "the model name (with a provider: an id it serves)", Example: "claude-sonnet-5"},
		{Path: prefix + ".api", Enum: domain.BuiltinModelAPIs(), Description: "responses | chat | anthropic, or another API registered on the node"},
		{Path: prefix + ".base_url", Description: "the API base"},
		{Path: prefix + ".api_key", Description: "a literal key (stored, never shown again), or a \"${ENV}\" / \"secret:<ref>\" reference", Example: "${ANTHROPIC_API_KEY}"},
		{Path: prefix + ".headers", Description: "sent with every request to the endpoint; gateways authenticate with them. A value may name the calling app with {app} and the session's partition with {partition}, substituted per call (an endpoint that meters tenants attributes usage by it); any other {name} is refused, and a secret: reference takes none. A value may also carry ${credential:<name>}, a token the node mints from a credential source its operator defines (the node's --credential-sources file, never an app's setting) and fills in on each request over https (never stored); the source must list this app, and the reference is written only here, in a header", Example: `{"x-loa-app":"{app}","authorization":"Bearer ${credential:gateway}"}`},
		{Path: prefix + ".temperature", Description: "0 to 2"},
		{Path: prefix + ".top_p", Description: "in (0, 1]"},
		{Path: prefix + ".max_tokens", Description: "0 = provider default"},
		{Path: prefix + ".context_window", Description: "the model's context window in tokens; the token budget defaults from it (0 = unstated)"},
		{Path: prefix + ".reasoning", Enum: reasoningLevels, Description: "a provider maps a level its model lacks to the nearest"},
		{Path: prefix + ".structured", Enum: []string{domain.StructuredNative, domain.StructuredPrompted}, Description: "how an agent's typed reply reaches the model: native (the provider's structured output) or prompted (the schema in the instructions, nothing else in the request); unset is the API's default, native on responses and anthropic, prompted on chat"},
		{Path: prefix + ".options", Description: "request fields passed to the provider as written, keyed by the API they are for (anthropic, chat, responses): a candidate takes only its own API's entry, so a fallback on another API gets none of the primary's; each key replaces the whole top-level field; the fields the provider builds itself (model, messages, system, tools, tool_choice, stream, input, instructions) and a ${...} or secret: reference are refused", Example: `{"anthropic":{"thinking":{"type":"adaptive"}}}`},
		{Path: prefix + ".server_tools", Description: "the provider's own tools, run on its side (Anthropic's web search and web fetch), keyed by the API they are for (anthropic): a list of tool objects sent as written beside the agent's own tools, never replacing them; a type without a version (web_search, web_fetch) takes the version the model supports; a candidate takes only its own API's list, and a layer that sets an API's list replaces the lower layers' whole. The environment may refuse them (capability.anthropic.server_tools); each search is billed by the provider", Example: `{"anthropic":[{"type":"web_search","max_uses":5}]}`},
		{
			Path: prefix + ".fallbacks", Description: "tried in order when this model cannot serve the call (model.md §17.3); each item has the same shape as the model it falls back from",
		},
		{Path: prefix + ".strategy", Description: "how hard to try before falling back", Fields: modelStrategyText(prefix + ".strategy")},
		{Path: prefix + ".limits", Description: "admission control for this endpoint", Fields: modelLimitsText(prefix + ".limits")},
		{Path: prefix + ".price", Description: "what this model costs, dollars per million tokens; every bucket required, 0 when free (a local model priced at 0 is priced, not unpriced)", Fields: modelPriceText(prefix + ".price")},
	}
}

func modelPriceText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".input", Description: "dollars per million input tokens", Example: "0"},
		{Path: prefix + ".output", Description: "dollars per million output tokens (reasoning included)", Example: "0"},
		{Path: prefix + ".cache_read", Description: "dollars per million cached input tokens read", Example: "0"},
		{Path: prefix + ".cache_write", Description: "dollars per million input tokens written to the cache", Example: "0"},
		{Path: prefix + ".tools", Description: "dollars per 1,000 uses of the provider's own tools, by tool name (web_search, web_fetch); a use of a tool listed nowhere leaves the call unpriced, so a free tool is written 0", Example: "{\"web_search\": 10, \"web_fetch\": 0}"},
	}
}

func modelStrategyText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".retries", Description: "how many times a candidate is retried after a retryable failure, before any output (0..5)"},
		{Path: prefix + ".backoff", Description: "the first retry's delay; it doubles, jittered, up to max_backoff", Example: "500ms"},
		{Path: prefix + ".max_backoff", Description: "the longest a retry waits, however often the delay has doubled", Example: "10s"},
		{Path: prefix + ".idle_timeout", Description: "no event from the provider for this long fails the attempt over; a request that doesn't stream has none, bounded by call_timeout", Example: "3m"},
		{Path: prefix + ".call_timeout", Description: "bounds the whole call, every attempt and fallback included; past it the call fails unavailable.model_timeout and the turn is retried as for an unreachable model; a call in flight counts as the turn's activity until then; read when a session opens; 0 = 10m", Example: "10m"},
		{Path: prefix + ".retract", Description: "retract streamed output and carry on with a retry or fallback, instead of failing the call"},
		{Path: prefix + ".fallback_on_refusal", Description: "treat a provider's refusal as a reason to try the next candidate"},
	}
}

func modelLimitsText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".max_concurrent", Description: "0 = unlimited"},
		{Path: prefix + ".per_minute", Description: "0 = unlimited"},
		{Path: prefix + ".max_queue", Description: "how long a call may wait when every candidate is saturated", Example: "5s"},
	}
}

func actorTuningText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".lifetime", Description: "overrides the app-wide lifetime for this actor", Fields: lifetimeConfigText(prefix + ".lifetime")},
		{Path: prefix + ".model", Description: "an agent's only: overrides the app-wide and bundle model config for this agent", Fields: modelConfigText(prefix + ".model")},
		{Path: prefix + ".guardrails", Description: "replaces the app-wide tool policy for this agent", Fields: guardrailsConfigText(prefix + ".guardrails")},
		{
			Path: prefix + ".caps", Description: "caps on every actor of this definition, after the app-wide ones: a root takes them at creation, a child at its spawn (actor or subtree; a session cap belongs in app.caps)",
			Fields: capFieldsText(prefix+".caps", domain.CapActor, domain.CapSubtree),
		},
		{Path: prefix + ".tools", Description: "an agent's only: by tool name (actor.<name>.tools.<tool>), whether the agent may load the tool (true) or not (false)", Example: `{"transfer_to_human":true}`},
	}
}

// capFieldsText is a cap list's fields under prefix, its scope one of scopes.
func capFieldsText(prefix string, scopes ...domain.CapScope) []fieldText {
	enum := make([]string, len(scopes))
	for i, sc := range scopes {
		enum[i] = string(sc)
	}
	scopeDesc := "what it counts: the actor alone, the actor and its descendants, or the whole session"
	if len(scopes) == 2 {
		scopeDesc = "what it counts: the actor alone, or the actor and its descendants"
	}
	return []fieldText{
		{Path: prefix + "[].counter", Description: "the counter: cost_micros, tokens_in, steps, or any a bundle counts", Example: "steps"},
		{Path: prefix + "[].scope", Enum: enum, Description: scopeDesc},
		{
			Path: prefix + "[].thresholds", Description: "one or more lines, each with what reaching it does",
			Fields: []fieldText{
				{Path: prefix + "[].thresholds[].at", Description: "the count that reaches it"},
				{Path: prefix + "[].thresholds[].action", Enum: []string{string(domain.CapNotify), string(domain.CapTell), string(domain.CapRefuse), string(domain.CapStop)}, Description: "notify (cap_reached to the parent), tell (a session cap's: notify, and cap_reached to the session's entry root), refuse (a call declaring the counter is refused), stop (the turn ends and the actor is held)"},
			},
		},
	}
}

func guardrailsConfigText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".leaked_calls", Enum: []string{domain.LeakedCallsRetry, domain.LeakedCallsStrip, domain.LeakedCallsOff}, Default: domain.LeakedCallsRetry,
			Description: "a final reply that prints a tool call as text: retry (ask the model once more, then strip), strip (send it without the call), or off; a tag wrapping prose (ask) is unwrapped and a secret tag removed, never retried, unless off"},
		{
			Path: prefix + ".rules", Description: "judged in order; the first whose match selects the tool decides",
			Fields: []fieldText{
				{Path: prefix + ".rules[].match", Description: "a tool name, \"prefix.*\", or \"*\"", Example: "dns.*"},
				{Path: prefix + ".rules[].action", Description: "what a call the rule selects meets: allow runs it, warn runs it and records a warning, block refuses it, halt refuses it and ends the turn, approve holds it for a person's approval", Enum: []string{domain.GuardAllow, domain.GuardWarn, domain.GuardBlock, domain.GuardHalt, domain.GuardApprove}},
				{Path: prefix + ".rules[].reason", Description: "shown to the model and recorded on the ledger"},
				{Path: prefix + ".rules[].to", Description: "approve or allow only (allow: the approval the tool asks for itself, the call not held before it runs): who answers the approval, one of {role}, {participant}, {operators: true} or {parent: true}; default: the operators in an app that declares participants, else anyone who may post",
					Fields: []fieldText{
						{Path: prefix + ".rules[].to.role", Description: "the participants in this role answer the approval", Example: "gm"},
						{Path: prefix + ".rules[].to.participant", Description: "this participant, by id, answers the approval"},
						{Path: prefix + ".rules[].to.operators", Description: "the operators answer the approval"},
						{Path: prefix + ".rules[].to.parent", Description: "the actor that spawned the one asking answers the approval, through its code; its parent is told when the call is held"},
					}},
			},
		},
		{Path: prefix + ".per_turn_cap", Description: "bounds the calls of one tool in one turn, by tool name; \"*\" bounds every tool not named"},
		{Path: prefix + ".max_repeat_calls", Description: "how many identical calls (name and arguments) a turn may make; 0 = unbounded"},
		{Path: prefix + ".pin_signatures", Description: "block calls of a registry tool whose parameter schema changed since the session began"},
		{
			Path: prefix + ".cycles", Description: "the loop-cycle guard: a repeated call whose result cannot have changed is answered with a stub; a repeating cycle of calls brings a note, then ends tool use for the turn",
			Fields: []fieldText{
				{Path: prefix + ".cycles.off", Description: "turn off stubs and cycle detection"},
				{Path: prefix + ".cycles.no_stubs", Description: "run every repeated call (cycle detection stays on)"},
				{Path: prefix + ".cycles.max_period", Default: "4", Description: "the longest cycle detected, in calls (1–8)"},
				{Path: prefix + ".cycles.repeats", Default: "3", Description: "repetitions before the model is told it is repeating itself (2–10); one more ends tool use for the turn"},
			},
		},
	}
}

func supervisorConfigText(prefix string) []fieldText {
	return []fieldText{
		{Path: prefix + ".mode", Default: string(domain.SupervisorObserve), Enum: []string{string(domain.SupervisorObserve), string(domain.SupervisorHeal)}, Description: "observe diagnoses and leaves notes; heal may also steer, terminate a parked agent, or answer for a parked root"},
	}
}

// SchemaTextPaths is every path the schema's text describes, for the test that
// holds the table to the walk.
func SchemaTextPaths() []string { return sortedKeys(schemaText()) }
