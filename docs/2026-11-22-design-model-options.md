# Model options and a provider's own tools (2026-11-22)

**Design · approved by the coordinator 2026-11-22, on the owner's delegation · not built · written by `backend`.**

The owner wants an easy way to pass model options through on the provider and model declarations, including a provider's native tools (Anthropic's web search and web fetch). This note says what exists, what is missing, and the smallest slice that makes it work.

## 1. What exists today (READ, origin/main)

- **The configuration:** `domain.ModelConfig.Options` (`model.options`, and `models.<role>.options`, `actor.<name>.model.options`), a map of top-level request fields, tagged `arbor:""` (scope app, not live, not secret).
  - Layers merge it key by key (`ModelConfig.Merge`).
  - It is pinned with the session like the rest of the model, and recorded on the exchange (`loop/exchange.go`) and the replay's `options` part.
- **The SDK:** the same map as `ModelDefaults.options` on `agent(name, { model: { options } })` and the bundle's defaults, "passed to the provider verbatim".
- **The gateway and the providers:** `model.Request.Options`. Each provider lays it over the built body last, each key replacing a whole top-level field (`body.SetExtraFields`; the Anthropic provider's `TestOptionsAreLaidOverTheBody`).
- **Not on provider records:** the fleet's provider records (`catalog.Provider`, `ProviderModel`) carry no options. A model's record has a price, a reasoning default and a context window.

So a pass-through exists. It has three problems.

1. **It is not provider-scoped.** A primary's options are copied to every fallback (`domain/modelpolicy.go`: `shared := ModelConfig{… Options: c.Options}`). An Anthropic `thinking` option goes to an OpenAI fallback, which refuses the unknown field, so the fallback fails exactly when it is needed.
2. **It replaces, it doesn't add.** `tools` set as an option replaces the whole `tools` array, so the agent's own function tools are gone. That makes a native tool impossible to add through it today.
3. **It is unchecked.** A typo or a field the API refuses fails at call time as `invalid` (a parked turn), never at publish or `settings set`.

## 2. A pass-through shape

- **Options keyed by API:** `model.options` becomes `{ <api>: { <field>: <json> } }`, for example `options: { anthropic: { thinking: {…} }, responses: { … } }`.
  - A candidate takes the entry for its own `api` and nothing else, so a fallback of another API gets none of the primary's.
  - No alias for the flat form, per the no-compatibility rule. The SDK's `options` changes to match, with a console handoff note.
- **On the provider's model record too:** `ProviderModel.Options` (the same per-API map, the operator's), applied below the settings' options the way `Reasoning` and `ContextWindow` are today (`Resolve`).
- **Tagging:** `arbor:"scope=actor"`, so a single agent can turn on a tool. Not live, since it is pinned with the session like the model.
  - Not secret. An option carries no credential, and a value that looks like a reference (`${…}`, `secret:`) is refused rather than resolved, so no secret ever rides in it.
- **Checked:** each provider declares the top-level fields it accepts as options (`model.Capabilities.Options`, a list), and `ModelConfig.Validate` refuses any other at `settings set`, publish and review, with the field and the API named.
  - Fields the provider builds itself (`model`, `messages`, `system`, `tools`, `stream`) are refused as options. Tools get their own key (§3).
  - The value's shape stays the API's to judge (`invalid` at call time). The node does not copy each API's schema.

## 3. A provider's own tools

- **Declared apart from options:** `model.server_tools: { anthropic: [ {type: "web_search_20260209", max_uses: 5, allowed_domains: […]}, {type: "web_fetch_20260209"} ] }`, same scope and check as options.
  - The value is a list of the provider's own tool objects, so code execution and the provider's other server tools fit later with no new design.
  - The provider appends them to the agent's function tools. It never replaces them.
  - **Versions:** the current ones are `web_search_20260209` and `web_fetch_20260209` (dynamic filtering) on Sonnet 5.5, Opus 5.x and Fable; the basic `web_search_20250305` stays for older models.
  - The SDK's spelling: `agent(name, { model: { serverTools: { anthropic: [webSearch({ maxUses: 5 }), webFetch()] } } })`. `webSearch()` and `webFetch()` pick the version for the agent's model and take an explicit `type` that wins.
- **The provider's response mapping** (`model/anthropic`): today a `server_tool_use` block and its `web_search_tool_result` or `web_fetch_tool_result` are dropped silently (no case in the accumulator), and a text block's `citations` are lost when texts are joined. Wanted:
  - each server block becomes an item of the API's own type kept whole, as the Responses provider already keeps a hosted tool's output item (`web_search_call` as its own item type, `{provider, raw}` in `ProviderData`, sent back as it came: `TestUnknownOutputItemsArePreserved`). No new item type;
  - the text keeps its citations as parts;
  - `stop_reason: pause_turn` (a long server-tool turn) is not a stop. It is "send the conversation back as it is to continue", which the loop does today for nothing.
- **The loop:**
  - keeps those items in the history in their place;
  - sends them back unchanged to the same provider (the API verifies them, as with thinking);
  - leaves them out for any other provider, as foreign reasoning is left out (`TestForeignReasoningIsNotSent`);
  - continues on `pause_turn` without a tool result.
  - They are not function calls: nothing runs on the node, no held call, no approval.
- **The ledger record:** the step's recorded items carry them like any item, so a replay, a fork and the journal round-trip them. The supervisor and the judge see a plain sentence of their own ("searched the web for …: 5 results"), never the raw blocks.
- **Cost:**
  - The API reports `usage.server_tool_use.web_search_requests` (and fetches), and web search is billed per search.
  - `domain.Usage` gains `ServerTools map[string]int64` (by tool), the meter a counter per tool, and the price sheet a per-call price per tool (`ModelPrice.Tools`, dollars per thousand).
  - `limit.budget` counts them like tokens. A search returned with no price is unpriced, flagged as today, never free.
  - The fetched pages' tokens are input tokens already.
- **The console:** a server tool's use shows on Activity and the Ledger as an act ("Searched the web: 'market hours Saturday', 5 results", the sources as links), and its cost in the step's figures. This goes in `docs/console-handoff/` when built.

## 4. Size, slices and order

- **Overall: M**, about three PRs, each with tests on the recorded request and response bodies.
- **The first slice (S):** provider-scoped options. The per-API map in `ModelConfig` and `ProviderModel`, fallbacks taking only their API's entry, and the accepted-fields check. It fixes the fallback break on its own, and the next slice builds on it. The console and SDK renames go with it.
- **Second (M):** Anthropic's web search and web fetch end to end:
  - `server_tools` appended, never replacing;
  - the response blocks kept, citations kept, `pause_turn` continued;
  - the loop's round trip and the ledger sentence;
  - usage, meter and price per search;
  - the console handoff.
- **Order (the coordinator's, 2026-11-22):** slice 1 now (it also cures the fallback break, a defect), then slice 2, then the Postgres session_head work; slice 3 waits until it is wanted. Each slice touches the model path and the loop, so each goes to the coordinator with auto-merge off.
- **Slice 2's live test:** on pre-approved Sonnet credit, one search, its usage counted and priced, and the turn round-tripped on a second call.
- **Third (S, when wanted):** the Responses API's hosted tools (`web_search`). Its provider already keeps and returns their `web_search_call` items whole, so what is left is declaring the tool through `server_tools`, the cost path and the ledger sentence.

## 5. Who may turn on a server tool (ruled 2026-11-22)

- **The app declares it, and it is on unless the environment refuses it.** `capability.<provider>.server_tools: false` refuses every one; a list narrows them, as `capability.arbor:<module>` does for modules.
- **The cost guard is `limit.budget`:** searches count against it like tokens.
- **No operator step:** the default never needs one.
