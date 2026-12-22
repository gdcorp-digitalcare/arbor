// Seed 16, artifacts (docs/2026-10-04-design-resource.md §4: the artifacts module):
// seed 13's campaign table, with what the narrator keeps on paper. A character sheet is a structured document a player owns and the
// narrator patches; a handout is text the narrator writes once and looks up
// later. Both live across the campaign (the partition), so every evening
// reads the same sheets. It builds on 13-campaign (one root here: the
// whispers and the NPCs add nothing to the point).
import { agent, bundle } from '@arbor/sdk';

// New: a structured kind. Its content is one JSON value its schema admits;
// a change is a JSON merge patch ({ hp: 7 } changes hp and nothing else),
// checked against the schema after it is applied.
const sheet = {
  description: 'a character sheet',
  schema: {
    type: 'object',
    properties: {
      name: { type: 'string', minLength: 1 },
      hp: { type: 'integer', minimum: 0, maximum: 30 },
      stats: {
        type: 'object',
        properties: { might: { type: 'integer' }, wits: { type: 'integer' }, grace: { type: 'integer' } },
        additionalProperties: false,
      },
      inventory: { type: 'array', items: { type: 'string' } },
    },
    required: ['name', 'hp'],
    additionalProperties: false,
  },
  // every evening of the campaign; every agent that lists the kind
  across: 'partition' as const,
  // no owner flag: every instance may have an owner (whoever creates it, or
  // the player the narrator names), who reads it whatever their role is
  // granted; what a person may write is what their role is granted
  // (participants, below)
};

// New: a text kind, searchable.
const handout = {
  description: 'a handout: a map, a letter, a rumour',
  across: 'partition' as const,
  search: 'lexical' as const,
};

const table = agent('table', {
  instructions:
    'You are the game master of a long-running campaign, narrating for the whole table. ' +
    'Each message starts with who said it in brackets. Never write a bracketed prefix yourself. ' +
    'Keep every character on a sheet (kind sheet, named after the character, owned by its player: artifact_write with owner). ' +
    'When a character is hurt or heals, change only hp with artifact_patch. During a fight, pin the fighters\' sheets ' +
    '(artifact_pin) so you always see their latest state; unpin them afterwards. ' +
    'Write what the players are handed (maps, letters) as handouts; when you need a detail from one, search for it.',
})
  .wake('chat')
  .participants(['gm', 'player'])
  // New: the kinds this agent reads (and pins and searches), and the ones it writes.
  .artifacts(['sheet', 'handout'], { write: ['sheet', 'handout'], maxPins: 2 });

export default bundle({
  app: 'seed-artifacts',
  roots: [table],
  // New: what each role may do with the artifacts: the gm reads every
  // sheet and handout (and writes nothing by hand: the narrator does); a
  // player reads the handouts and makes their own sheet (artifacts.create:
  // a player creates a sheet, owns it, and writes the ones they own), and
  // reads their own sheet as its owner. The campaign comes from the input.
  session: {
    roles: {
      gm: { max: 2, principal: true, may: ['artifacts.read'] },
      player: { max: 6, may: ['artifacts.read:handout', 'artifacts.create:sheet'] },
    },
    partition: { by: 'campaign', from: 'input' },
    exposed: [table],
  },
  inputs: { campaign: { type: 'string', description: 'the campaign this evening belongs to' } },
  // New: the app uses the node's artifacts module, with these kinds.
  uses: { artifacts: { kinds: { sheet, handout } } },
});
