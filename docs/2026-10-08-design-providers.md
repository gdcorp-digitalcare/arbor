# Model providers: the fleet's LLM endpoints, named by apps

**Design · stands · written by the owner with Claude sessions.**

> **The gateway removed (2026-11-06).** The *gateway* this brief steps around (where an
> app's sessions come from) is gone; the word now means only the model gateway. The
> design that removed it is `docs/2026-11-06-design-exposure.md`: the session declaration
> (`bundle({ session: { roles, partition, exposed } })`) says how an app's sessions are
> made and which roots the outside reaches, each root's `.participants` is its gate, and
> the ingress carries the protocol and the outbound target. `docs/model.md` is the
> system as it is; the text below is the record as built.

> **Brief, 2026-10-08.** The owner, after creating an app with the creator: the `limits`
> step asked for model ids, which an operator should never type. "Select the provider
> first, then list its models with pricing; define LLM gateways globally, add one to an
> app with optional overrides of URL and key." Agreed. The record is called a
> **provider** here, because *gateway* already means where an app's sessions come from
> (`docs/2026-10-05-design-rollout.md` §2), and the console cannot carry the word twice; a provider
> is an endpoint, a vendor's API or an AI gateway in front of one (the owner's is
> Cloudflare's).

## 1. The record

A provider is fleet configuration, beside the price sheet and the tunables
(`catalog.Config`), put by an operator, read by every node:

```
Provider {
  Name      string            // ^[a-z][a-z0-9_-]{0,31}$: "cf", "anthropic", "local"
  API       string            // responses | chat | anthropic, or another API registered on the node
  BaseURL   string            // may be a ${VAR} reference, as settings' base_url may
  APIKey    string            // a reference (${NAME}, secret:<ref>); redacted on read as settings' is
  Headers   map[string]string // the same; a gateway's auth header lives here
  Note      string
  Models    []ProviderModel   // what the provider serves, as last listed, plus the operator's curation
  ListedAt  time.Time         // when Models was last refreshed from the endpoint
  UpdatedAt time.Time; UpdatedBy string
}
ProviderModel {
  ID        string            // the model id the endpoint takes
  Offered   bool              // the operator's curation: shown to apps and the drafter; off by default for a list of hundreds
  Price     *domain.ModelPrice // from the price sheet when it names the id, else what the operator typed here
  Note      string            // "cheap, fast", "the one for the ranger"
  Reasoning string            // the default reasoning level an app gets for this model ("" = the provider's default)
}
```

`catalog_provider` on the three stores (one row per name, JSON body), in the catalog's
contract suite, with the `Unavailable`/`FailNext` faults. `Config` gains
`PutProvider`, `GetProvider`, `ListProviders`, `DeleteProvider`.

**Listing models** is a call to the endpoint: `GET {base_url}/models` for `chat` and
`responses` (OpenAI's shape, which Workers AI and the gateways serve), `GET /v1/models` for
`anthropic`; each model package exposes `ListModels(ctx, cfg) ([]string, error)` beside
its client. A refresh keeps the operator's curation (`Offered`, `Note`, `Price`,
`Reasoning`) for ids that are still served, drops ids that are gone, and adds new ones
un-offered. A provider whose endpoint cannot list (a 404 on `/models`) keeps whatever
ids the operator typed; the console says listing is not available for it.

**Prices** join from the price sheet by model id when the sheet names it; a price typed
on the provider's model is the fallback. One pricer, as today.

## 2. What an app says

An app's model configuration (`model`, `models.<role>`, `agents.<name>.model`) gains
`provider`: the name of a provider; `model` is then an id the provider serves (a publish
warns, never blocks, on an id the provider's list lacks: the list may be stale).
`base_url`, `api`, `api_key`, `headers` become **overrides** on top of the provider's,
rarely used; without `provider` they are the whole configuration, as today (that is the
local-model case, not a legacy form). Resolution happens where the
session's definition is pinned (`planFromSettings`): the provider's fields first, the
role's overrides on top, then the layering that exists (node flags, `model`, the role, the
bundle's defaults, the agent's). A provider that does not exist at publish blocks
(`req.invalid.settings`, `models.<role>.provider not_found`); one deleted after a
revision pinned it does not affect the revision (the pin holds the resolved config).

The JSON Schema gains `provider` with an `enum` of the fleet's provider names (the
schema route reads them), so JSON mode completes them; the configuration reference
describes it; the capability sheet's configuration prose says "the `fast` role runs
`qwen3.8-27b` on `cf`".

## 3. In the console

A **Providers** page (fleet section, beside Nodes and Metrics): the list; a provider's
page with its endpoint (key and headers redacted, written as references), a **Refresh
models** action, and the model table: id, offered toggle, price (from the sheet, or
editable here), note, default reasoning. The Picker gets a `providers` source and a
`providerModels(name)` source (offered first). `arbor admin provider set|get|list|rm|refresh`.

## 4. The drafter and the creator

The console module gains `list_providers` (names, APIs, notes) and `list_models(provider)`
(offered models with prices and notes). The `limits` step proposes a provider and a
model per role from them ("the `fast` role on `cf` · `qwen3.8-27b` at $0.30/M in; the
`smart` role on `anthropic` · `claude-sonnet-5-5`"), states the prices, and confirms once;
it never asks for an id. A node with no providers: it proposes the node's base model and
says a provider would give it a list.

## 5. Tasks

| # | Task | Owns | Deliverable |
|---|---|---|---|
| **P1** The record and the resolution (Go) | `catalog/provider*.go`, the three stores' provider files and schema lines, `catalog/catalogtest/provider.go`, `usecase/provider*.go`, `httpapi/provider*.go`, `cli/admin_provider.go`, `domain.ModelConfig.Provider` + validation, `planFromSettings` resolution, `model/<api>/list.go` per API, the JSON schema's `provider` enum, the reference, the sheet's prose, `docs/model.md` §3.2 and §5.3 paragraphs | §1 and §2 complete, with the contract suite, the redaction of a provider's key and headers, a refresh test against a fake endpoint per API, a publish block on a missing provider, a resolution test (provider + overrides → the pinned config), the access matrix (operators read; `settings:write` to put, delete, refresh). |
| **P2** The page (web) | `web/src/features/providers/*`, the navigation entry, the Picker sources, `adminTypes.ts` additions | §3 against P1's wire (mock until it lands): list, provider page, refresh, the model table with the offered toggle and editable prices, references for secrets. |
| **P3** The drafter (after K5 and P1) | `module/console` tools, `apps/drafter/prompts/create-limits.md` | §4. |

Wire: `GET /v1/admin/providers` → `{providers: [Provider]}`; `GET|PUT|DELETE /v1/admin/providers/{name}`;
`POST /v1/admin/providers/{name}/refresh` → the provider with its models; `GET
/v1/admin/providers/{name}/models?offered=1` → `{models: [ProviderModel]}`. JSON snake_case,
`api_key` and header values as `[redacted]` on read and kept on a round trip.
