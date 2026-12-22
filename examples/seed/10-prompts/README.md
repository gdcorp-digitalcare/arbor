# 10 prompts

Same app as the supervisor app, but the instructions no longer live in the code.
Both agents read prompts the bundle ships: the front agent reads
`fromPrompt('style')`, the file `prompts/style.md` in this directory, and the
researcher reads `fromPrompt('helper')`, `prompts/helper.md`. The build embeds
them, so the bundle runs on its own with nothing else in place: these are the
**defaults**. Each session pins the text when it is created and never reads it
again. Chat with it as with the supervisor app: it behaves the same.

**Overriding a prompt without a release.** The operator may replace a shipped
prompt with one from the node's prompt store, which has versions and tags and
is edited in the UI. The override lives in the app's settings only and names
its source and version, so the bundle never depends on anything outside
itself:

```yaml
prompts:
  style: store:style@latest     # or store:style@stable, store:style@v2
```

`arbor seed` puts a store prompt `style` for this demo (`prompts.yaml` in this
directory: the shipped text plus "Always end your answer with one book
recommendation"; `arbor seed --only 10-prompts --prompts` puts the prompts and
nothing else). Nothing uses it yet. To switch to it:

1. Open the app page (Apps, then `seed-prompts`), Settings tab, Prompts
   section: `style` shows "default (shipped)". Pick `latest` from the store's
   versions, which writes `style: store:style@latest`, and save.
2. Publish a revision (the shortcut after saving, or Releases & revisions,
   then "Publish revision…"): the check refuses an override the store cannot
   resolve, so a typo never reaches a session.
3. Open a new session and ask anything: the answer now ends with a book
   recommendation. The Exchange drawer shows the instructions as
   `style (overridden by store:style@latest v1)`; the Prompts section shows
   `style` as overridden.

Edit `style` in the Prompts section and save: that is a new version, and
`latest` moves to it, so the next new session pins it. Sessions already
running keep the text they pinned. Tag a version `stable` and override with
`store:style@stable` to move only when you retag. Remove the override to go
back to the shipped default. The prompt's usage shows which sessions pinned
which store version.

**Model roles.** The agents name roles, not models: the front agent and the
researcher run on `fast`, the supervisor on `smart` (which falls back to `fast`).
These seeds map no roles, so every agent runs on the node's `--model`; the
publish lists the unmapped roles as warnings. Map them in settings
(`models: { fast: {...}, smart: {...} }`;
`examples/settings/cloudflare-ai-gateway.yaml` has an example) to give each
role its own model.
