// Seed 13, a campaign (model.md §2.1 "The forest: sessions, actors, instances, partitions", §3.4 "Resource modules"): seed 12's
// table and whispers, played over several evenings. Each evening is a
// session; the campaign is the partition they share. What the table
// establishes about the world, and what the narrators keep from the
// players, outlive the evening. It builds on 12-instances.
import { agent, bundle } from '@arbor/sdk';

// A character the narrator voices for a scene: a child of the table. It
// sees the campaign's world, never the narrators' secrets (it is no
// narrator: a group lists definitions, and npc is not listed).
const npc = agent('npc', {
  instructions:
    'You voice one character of the campaign for a single scene, in the first person, in two or three sentences. ' +
    'Stay true to the world notes you are shown; never write a note.',
});

const table = agent('table', {
  instructions:
    'You are the game master of a long-running campaign, narrating for the whole table. ' +
    'Each message starts with who said it in brackets: [player <name>] or [dm <name>]. Never write a bracketed prefix yourself. ' +
    'When something becomes true of the world that later evenings must remember (a place, a person, an event), ' +
    'rewrite the world note with remember, keeping it under 400 characters. ' +
    'The secrets note is for you and the whispers only; never reveal it at the table. ' +
    'When a player speaks to a character, spawn npc with the character and the scene as the task, and relay its line.',
})
  .wake('chat')
  .participants(['player', 'dm'])
  .subagents({ template: npc, when: 'a player speaks to a character of the world' });

const whisper = agent('whisper', {
  instructions:
    'You are the game master, in a private line with one player: secrets, asides, a private roll. ' +
    'Never repeat here what was said at the table, and never repeat at the table what is said here. ' +
    'When the player learns or sets up something the table must not know yet, add it to the secrets note with remember ' +
    '(keep what is there; under 400 characters).',
})
  .wake('chat')
  .participants(['player'])
  .instance('participant')
  // a player's line acts for that player (docs/scripting.md "Principals")
  .principal('opener');

export default bundle({
  app: 'seed-campaign',
  roots: [table, whisper],
  // New: the campaign is the partition. Every evening names it, from the
  // input (the default, spelled out): only an operator or a service may
  // open an evening of a campaign, so a player can never open one of another
  // campaign and read its notes. With `from: 'identity.subject'` every caller
  // would get a campaign of their own instead; `identity.attr:<name>` reads
  // one the authenticator exposed.
  session: {
    roles: {
      dm: { max: 1, principal: true },
      player: { max: 6 },
    },
    partition: { by: 'campaign', from: 'input' },
    exposed: [table, whisper],
  },
  inputs: { campaign: { type: 'string', description: 'the campaign this evening belongs to' } },
  // New: notes across the partition, declared once for the app (uses.memory).
  // world: every agent of every evening of this campaign; secrets: only the
  // narrators (table and the whispers) of every evening of this campaign.
  // narrator is a group of definitions. A declared note may be written by
  // every agent that sees it: the npc could write world too, and the table
  // and the whispers both write secrets; only the instructions keep the npc
  // to reading (per-agent write rights are gone with .notes()).
  uses: {
    memory: {
      groups: { narrator: [table, whisper] },
      notes: {
        world: { across: 'partition', description: 'what is true of the campaign world' },
        secrets: { across: 'partition', among: 'narrator', description: 'what the narrators keep from the table' },
      },
    },
  },
});
