# 2026-11-22: a model's options are keyed by API; the provider's model record carries them too

A model's `options` (request fields passed to the provider as written) are no longer one flat map. They are keyed by the API
they are for, and a candidate takes only its own API's entry, so an Anthropic option no longer reaches an OpenAI fallback.
No alias: the flat form is refused everywhere.

| Where | Old | New |
|---|---|---|
| settings value | `model.options` = `{"seed": 7}` | `model.options` = `{"chat": {"seed": 7}}` (the same at `model.<name>.options`, `actor.<n>.model.options`, a fallback's `options`) |
| flat key | `model.fast.options.seed` | `model.fast.options.chat.seed` (API, then field) |
| SDK | `model: { options: { seed: 7 } }` | `model: { options: { chat: { seed: 7 } } }` (`ModelOptions`, `Partial<Record<'anthropic' \| 'chat' \| 'responses', Record<string, unknown>>>`) |
| bundle manifest | `defaults.options` = `{"seed": 7}` | `defaults.options` = `{"chat": {"seed": 7}}` |
| provider's model record (new) | none | `ProviderModel.options`, the same keyed map, the operator's: `GET/PUT /v1/admin/providers/{name}` models carry `options`; a configuration naming the model takes them below its own options, key by key |
| settings schema | `options`: an object of anything | `options`: an object whose entries are objects (`catalog/testdata/settings.schema.json`) |
| check (new) | none | `req.invalid` with a field detail at `<field>.options.<api>[.<key>]`: code `enum` (an API the node does not serve), `reserved` (a field the provider builds: `model`, `messages`, `system`, `tools`, `tool_choice`, `stream`, `input`, `instructions`), `reference` (a `${...}` or `secret:` string value) |

What the console must honour: the settings form's `options` field is a map of maps (API, then field) and the form should
offer the three API names; the provider's model editor gains an `options` field of the same shape; a refused options key
is a field detail like any other. The exchange record and the replay's `options` part still show the request's own
(flat) options, the entry its API took. A console fixture holding a flat `options` needs the keyed form.
