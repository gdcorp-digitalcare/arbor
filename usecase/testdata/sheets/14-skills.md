# Capability sheet: seed-skills

Code release 0.1.0-dev.1; configuration of revision r2.

## About

### 14 skills

A storyteller that loads rules when the story needs them. It builds on
a one-agent chat (one root, `front`, as in `03-labels` without its label),
not on the whole chain from 02 to 13: the
point is the two new capabilities.

- **Skills.** `skill('combat', { description, prompt: fromPrompt('combat-rules'), tools: [strike] })`
  pairs a rules prompt (`prompts/combat-rules.md`) with the tool that goes with
  it; `travel` pairs `prompts/travel-rules.md` with `forage`. The narrator
  lists both with `.skills([combat, travel], { maxLoaded: 2 })`; none is loaded
  at start. The model gets `skill_list`, `skill_load` and `skill_unload`.
- **Reference search.** The app ships an original, generic rule book as
  `docs/rules/*.md`. `.docs({ search: true, paths: ['docs/rules/**'] })` gives
  the model `search` (the best-matching sections, with snippets) and
  `read` (one section whole). The rule book never sits in the context.

Open a session and type "A goblin leaps out of the bushes!". The narrator
should load `combat` (`skill_load`), may look up who acts first
(`search` "initiative"), and resolves the attack with `strike`. Then type
"We set off north for the hills" and it should unload `combat` and load
`travel`; "We look for food" calls `forage`. Ask "how does initiative work?"
and it searches the rule book rather than guessing.

Where to look:

- **Exchange drawer** (Ledger tab, a step): after a load, the request's last
  system item is the `[skill: combat]` block, drawn apart from the other tail
  items, and the tools list includes `strike`. The instructions never change,
  so the cached prefix stays warm. After an unload both are gone.
- **Memory tab**: the narrator's loaded skills, and the `skill_loaded` /
  `skill_unloaded` events that recorded each change.
- **Ledger**: `search` and `read` results are ordinary tool results.

- **release**: 0.1.0-dev.1

## Actors

- **front**: agent · exposed root · instructions: prompt narrator (shipped): You are the narrator of a short fantasy adventure told in turns with one player.
  - kind: agent
  - place: exposed root
  - model: the app's model
  - instructions: prompt narrator (shipped): You are the narrator of a short fantasy adventure told in turns with one player.
  - modules: artifacts
  - docs: docs/rules/**, searchable
  - skills: combat (Resolving fights: who acts first, attacks against guard, harm and vigour); travel (Journeys: legs, supplies, foraging and weather)
  - tool forage: Search the land for food at the end of a travel leg: rolls 1d6 plus the party's woodcraft. (skill travel)
  - tool read: Reads one thing whole into this turn: a named artifact by "kind/name" (or "kind/name@3" for an earlier version), a shipped reference file by its path ("docs/rules/combat.md") with an optional section (the heading path or its last part), or … (module artifacts)
  - tool search: Searches by words and returns the best-matching sections: source, ref, section, a snippet and a score. (module artifacts)
  - tool strike: Resolve one attack: rolls 2d6 plus the attacker's edge against the defender's guard. (skill combat)

## People

- [x] **user**: principal · at most 1 · self join · admits anonymous, customer, employee
- **exposed front**: takes posts from user (admitting anonymous, customer, employee)

## A session

- **partition**: none: the app is not partitioned

## Prompts

- [x] **combat-rules**: shipped with the bundle (prompts/combat-rules.md)
  - source: file
- [x] **narrator**: shipped with the bundle (prompts/narrator.md)
  - source: file
- [x] **travel-rules**: shipped with the bundle (prompts/travel-rules.md)
  - source: file

## Needs

Nothing to provide: the bundle declares no vars, model roles, imports needing a grant or prompts from a store or a service.

## Configuration

From revision r2.

- **role.user**: the role user is held by anonymous, customer, employee
- **app.budget.session_micros**: sessions may spend $0.10
- **everything else**: is the node's default
