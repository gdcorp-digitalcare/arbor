# Capability sheet: care

Code release 0.1.0-dev.1; configuration of revision r1.

## About

- **release**: 0.1.0-dev.1

## Actors

- **front**: agent · exposed root · model role fast · instructions: the var FRONT_PROMPT
  - kind: agent
  - place: exposed root
  - model: role fast (cheap, quick replies)
  - instructions: the var FRONT_PROMPT
  - modules: memory
  - spawns: researcher
  - registry tools: dns.*, billing.lookup
  - tool forget: Deletes a note you remembered (or one of the app's notes, when your instructions say it no longer holds). (module memory)
  - tool recall: Brings a note back into your context by its key: one from your working-memory index, or any note you can see. (module memory)
  - tool remember: Keeps a short note under a key, so it stays one recall away after the conversation moves on: a preference, a decision, an identifier. (module memory)
- **observer**: actor · internal root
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
- **researcher**: agent · template, spawned by front · model role fast · instructions: the var RESEARCHER_PROMPT
  - kind: agent
  - place: template, spawned by front
  - model: role fast (cheap, quick replies)
  - instructions: the var RESEARCHER_PROMPT
  - modules: memory
  - tool forget: Deletes a note you remembered (or one of the app's notes, when your instructions say it no longer holds). (module memory)
  - tool note: Keep a note for the rest of this task; returns every note so far. (bundle)
  - tool recall: Brings a note back into your context by its key: one from your working-memory index, or any note you can see. (module memory)
  - tool remember: Keeps a short note under a key, so it stays one recall away after the conversation moves on: a preference, a decision, an identifier. (module memory)

## People

- [x] **user**: principal · at most 1 · self join · admits employee
- **exposed front**: takes posts from user (admitting employee)

## A session

- **input customer_id**: string
- **label sale_captured**: boolean, mutable
- **partition**: none: the app is not partitioned

## Prompts

The bundle declares no prompts.

## Needs

4 of 4 not met.

- [ ] **var FRONT_PROMPT**: required string; not set: set vars.FRONT_PROMPT
- [ ] **var RESEARCHER_PROMPT**: required string; not set: set vars.RESEARCHER_PROMPT
- [ ] **model role fast**: not mapped; its agents run on the node's model
- [ ] **model role smart**: not mapped; its agents run on the node's model

## Configuration

Revision r1 has no configuration: the app runs on the defaults (employees in every role).

- **everything else**: is the node's default
