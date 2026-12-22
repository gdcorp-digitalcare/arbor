# Capability sheet: seed-prompts

Code release 0.1.0-dev.1; configuration of revision r2.

## About

### 10 prompts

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

- **release**: 0.1.0-dev.1

## Actors

- **front**: agent · exposed root · model role fast · instructions: prompt style (shipped): You are the assistant of a small bookshop. Answer briefly and plainly.
  - kind: agent
  - place: exposed root
  - model: role fast (cheap, quick replies)
  - instructions: prompt style (shipped): You are the assistant of a small bookshop. Answer briefly and plainly.
  - modules: memory
  - spawns: researcher (one independent question that needs looking up)
  - tool forget: Deletes a note you remembered (or one of the app's notes, when your instructions say it no longer holds). (module memory)
  - tool recall: Brings a note back into your context by its key: one from your working-memory index, or any note you can see. (module memory)
  - tool refund: Refund an order. (bundle)
  - tool remember: Keeps a short note under a key, so it stays one recall away after the conversation moves on: a preference, a decision, an identifier. (module memory)
- **watcher**: actor · internal root
  - kind: actor
  - place: internal root
  - wiretaps: front and its descendants
- **supervisor**: agent · internal root · model role smart · instructions: You are the supervisor: the supervisor of this session's forest of agents. You are woken only when an agent parks, crashes a turn, or exhausts its budget; each wiretap message in your batch is one suc…
  - kind: agent
  - place: internal root
  - model: role smart (careful reasoning over evidence)
  - instructions: You are the supervisor: the supervisor of this session's forest of agents. You are woken only when an agent parks, crashes a turn, or exhausts its budget; each wiretap message in your batch is one suc…
  - modules: memory
  - wiretaps: every other root and its descendants
  - registry tools: supervisor.*
  - tool forget: Deletes a note you remembered (or one of the app's notes, when your instructions say it no longer holds). (module memory)
  - tool recall: Brings a note back into your context by its key: one from your working-memory index, or any note you can see. (module memory)
  - tool remember: Keeps a short note under a key, so it stays one recall away after the conversation moves on: a preference, a decision, an identifier. (module memory)
- **researcher**: agent · template, spawned by front · model role fast · instructions: prompt helper (shipped): You research one question about books for a bookshop.
  - kind: agent
  - place: template, spawned by front
  - model: role fast (cheap, quick replies)
  - instructions: prompt helper (shipped): You research one question about books for a bookshop.
  - modules: memory
  - tool forget: Deletes a note you remembered (or one of the app's notes, when your instructions say it no longer holds). (module memory)
  - tool recall: Brings a note back into your context by its key: one from your working-memory index, or any note you can see. (module memory)
  - tool remember: Keeps a short note under a key, so it stays one recall away after the conversation moves on: a preference, a decision, an identifier. (module memory)

## People

- [x] **user**: principal · at most 1 · self join · admits anonymous, customer, employee
- **exposed front**: takes posts from user (admitting anonymous, customer, employee)

## A session

- **label sale_captured**: boolean, mutable
- **partition**: none: the app is not partitioned

## Prompts

- [x] **helper**: shipped with the bundle (prompts/helper.md)
  - source: file
- [x] **style**: overridden: store:style@latest, today v1
  - source: file
  - override: store:style@latest
  - version: 1

## Needs

2 of 3 not met.

- [ ] **model role fast**: not mapped; its agents run on the node's model
- [ ] **model role smart**: not mapped; its agents run on the node's model
- [x] **prompt style**: store:style@latest resolves

## Configuration

From revision r2.

- **role.user**: the role user is held by anonymous, customer, employee
- **app.budget.session_micros**: sessions may spend $0.10
- **app.guardrails**: tool policy: refund → warn (refunds are reviewed in the weekly audit); refund at most 1 a turn
- **app.supervisor.mode**: the supervisor may observe
- **prompt.style**: read from store:style@latest
- **everything else**: is the node's default
