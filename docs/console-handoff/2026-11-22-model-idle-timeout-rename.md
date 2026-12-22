# 2026-11-22: the model's attempt timeout is an idle bound, renamed; a whole call's deadline beside it

The model strategy's per-attempt timeout no longer bounds the whole attempt: it is an **idle** bound (no event from the
provider for this long fails the attempt over), on a request that streams only. A request that does not stream has no
attempt bound, only the whole call's deadline, a new key. Renamed everywhere, no alias:

| Where | Old | New |
|---|---|---|
| settings key | `app.model.strategy.timeout`, `model.<name>.strategy.timeout`, `actor.<n>.model.strategy.timeout` | `…strategy.idle_timeout` (default 3m) |
| settings key (new) | none | `…strategy.call_timeout` (default 10m): the whole call, every attempt and fallback |
| CLI flag | `--model-timeout` | `--model-idle-timeout` |
| environment | `ARBOR_MODEL_TIMEOUT` | `ARBOR_MODEL_IDLE_TIMEOUT` |
| arbor.yaml | `dev.model.timeout` | `dev.model.idle_timeout` |
| an exchange record's policy | `timeout_ms` | `idle_timeout_ms` |
| error code (new) | none | `unavailable.model_timeout` (retryable): a call past `strategy.call_timeout` |

What the console must honour: the settings form's schema already serves the new keys and their words
(`GET …/settings/schema`; `catalog/testdata/settings.schema.json`). The console's fixture
`web/src/design/data/api/__fixtures__/view-configuration.json` still holds `app.model.strategy.timeout` and
`model.fast.strategy.timeout`, and has no `strategy.call_timeout` rows: it needs them renamed and added. A page that
shows an exchange's policy reads `idle_timeout_ms`.
