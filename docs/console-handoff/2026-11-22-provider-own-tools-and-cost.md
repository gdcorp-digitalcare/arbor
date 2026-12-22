# 2026-11-22: a provider's own tools (web search, web fetch): new items, a usage count, a price, a sentence

An agent on the Anthropic API may use the provider's own tools (`server_tools`, declared with `model.server_tools.anthropic`
or the SDK's `serverTools`; `capability.anthropic.server_tools` is the environment's refusal or narrowing: `false`, or a list
of tool names). The provider runs them, not the node: nothing is held, approved or retried, and there is no function call.
What the console sees of one is below. Nothing here renames anything; every change is an addition.

| Where | What |
|---|---|
| New item types | `server_tool_use` (the model's use of a tool: name and input), `web_search_tool_result`, `web_fetch_tool_result` and, later, another tool's own `<tool>_tool_result`. They are items of a step's `entries` like any other, in their place between the model's messages. `function_call` and `function_call_result` are untouched. |
| An item's `providerData` | `{provider: "anthropic", model, raw}`; `raw` is the provider's block as it came, whole. A search result's `raw.content` is a list of `web_search_result` (`url`, `title`, `page_age`, `encrypted_content`), or an error object `{type: "web_search_tool_result_error", error_code}`; a fetch result's `raw.content` is a `web_fetch_result` (`url`, `content`, `retrieved_at`) or `{type: "web_fetch_tool_error", error_code}`; a use's `raw.input` is `{query}` for a search and `{url}` for a fetch. `encrypted_content` is opaque: never show it. |
| A message's `providerData` | an assistant message whose text carries citations holds `text_blocks` (the text blocks whole, with their `citations`: `url`, `title`, `cited_text`) beside the usual stamp. The message's own text is unchanged. |
| `usage.server_tools` | `{web_search?: n, web_fetch?: n}`: the uses in one model call, by the tool's versionless name. Omitted when none. On `ItemMeta.usage` of the call's response item, on the call rows (`CostCall.usage`), in the exchange, and summed wherever usages are summed. |
| The cost | `cost.tools_micros` (omitted when 0): the tools' share of `total_micros`, which includes it. A call that used a tool with no price is `priced: false` and `total_micros: null`, as an unpriced model call is (never 0). |
| The meter | one counter per tool, `server_tool_web_search` and `server_tool_web_fetch` (`domain.ServerToolCounter`), the uses a step added; the actor's, the subtree's and the session's sums carry them, and they appear as the `arbor.meter.server_tool_<name>` metric. `cost_micros` and `model_micros` include a search's price, so `limit.budget` counts a search like tokens. |
| The price | `model.price.tools` (and `model.<name>.price.tools`, a provider model's price): a map from tool name to dollars per 1,000 uses, e.g. `{"web_search": 10, "web_fetch": 0}`. A tool the price does not list leaves its call unpriced, so a free tool is written `0`. The price sheet entry has the same as `per_thousand`; `GET` of the sheet and of a provider's models shows it as `tools` in the entry's price. The built-in sheet states `web_search` 10 and `web_fetch` 0 for every Anthropic model it lists (version `builtin-2026-11-22`). |
| The settings form | `model.price.tools` is an object of numbers (the schema's `minimum` 0); the form needs a key/number map editor beside the four token prices. A refused value is a field detail at `<field>.tools.<name>` (code `range`). |
| The sentences | every reader that tells a model what happened (the ranger's inspect, the judge's transcript, and the canonical step compare and checks read: a recorded item of kind `server_tool`) gives the block as one sentence: `searched the web for "<query>"` for a search's use; `<n> results` or `the search failed: <error_code>` for its result; `fetched <url>` for a fetch's use; `fetched <url>: ok` or `fetched <url>: failed (<error_code>)` for its result; `used the provider's <tool> tool` for any other block or one that cannot be read. The console may use the same words. |

What the console should show:

- On the Ledger, a step's server tool items as acts of their own, in place: "Searched the web: 'market hours Saturday', 5 results", the
  result's `url` and `title` as links (never `encrypted_content`), a failure as its `error_code`; a fetch as the URL, linked. A
  citation on an assistant message (`providerData.text_blocks[].citations`) is a link on the sentence it supports.
- In a step's figures, the searches and fetches beside the tokens (`usage.server_tools`), and the tools' share of the cost
  (`cost.tools_micros`); a priced search is 0.01 dollars at the built-in rate, so a step's cost may now be mostly searches.
- In the settings and the provider's model editor, the price's `tools` map.
- A call row of `unpriced` with `usage.server_tools` and no `tools` price says why: name the tool.
- Activity: the node does not yet write a server tool's use as an act (the assembler shows a model call, a function call and a reply; a
  search sits inside the model call's step). The `said` act's `calls` lists function calls only. The console composes the search from the
  step's items until the node's Activity gives it an act (a node change that adds an act kind, with its words, walks and fixtures;
  it was left out of this change as more than a small one).
