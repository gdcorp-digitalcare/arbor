# 2026-11-20: the Langfuse ingestion sink is removed (flags and one description)

For `ui`. Langfuse's ingestion API is retired, so the sink that posted to it is gone. Langfuse is reached through the OTLP
exporter (`--otlp`, the GenAI conventions), which is unchanged.

**Removed**
- The node flags `--langfuse-host`, `--langfuse-public-key`, `--langfuse-secret-key` (and `ARBOR_LANGFUSE_*`). A settings form or
  help text that lists them drops them.

**Changed**
- The description of the `exchanges` tunable (`GET /v1/admin/tunables`) no longer says "and Langfuse, when configured at boot":
  it reads "record every model call's request and response as a session artifact". Its key, type, enum and default are the same.

No view body in `testdata/views` changed. `web/src/design/data/api/__fixtures__/views-settings.json` (line 244) still holds the old
`exchanges` description with "(and Langfuse, when configured at boot)"; it is the console's to update.
