// Seed 12, instanced roots (model.md §2.1 "The forest: sessions, actors, instances, partitions"): a tabletop session
// with a shared table (every player and the DM see it) and a whisper line
// per player, created on demand the first time each one addresses it. It
// builds on 11-participants, not on 10-prompts.
import { agent, bundle } from '@arbor/sdk';

const table = agent('table', {
  instructions:
    'You are the game master of a small dungeon crawl, narrating for the whole table. ' +
    'Players and the DM both post here; keep the scene moving for everyone present. ' +
    'Each message starts with who said it in brackets: [player <name>] or [dm <name>]. ' +
    'Never write a bracketed prefix yourself.',
})
  .wake('chat')
  // The shared room: one row, made with the session, that every admitted
  // role talks to (the group case).
  .participants(['player', 'dm']);

const whisper = agent('whisper', {
  instructions:
    'You are the game master, in a private line with one player: secrets, asides, a private roll. ' +
    'Never repeat here what was said at the table, and never repeat at the table what is said here.',
})
  .wake('chat')
  .participants(['player'])
  // One row per player, made on demand the first time they post here
  // (POST /v1/apps/{app}/sessions/{id}/roots/whisper/messages): named whisper[<their
  // participant id>], and only that player reaches it. Its working memory
  // (what it remembers: session/actor) is its own: each player's whisper
  // starts with nothing of another's.
  .instance('participant')
  // Each player's line acts for that player (its principal, docs/scripting.md
  // "Principals"): what it says is theirs alone, and it may use only their
  // connections.
  .principal('opener');

export default bundle({
  app: 'seed-instances',
  roots: [table, whisper],
  // Exactly one role is principal. dm is: the settings admit the session's
  // creator to it directly (whoever opens the table runs it), and any
  // number of players self-join afterward. Both roots are exposed: the
  // table for everyone it admits, and each player's whisper to that player
  // alone (a grant on an instanced root covers the caller's own instance).
  session: {
    roles: {
      dm: { max: 1, principal: true },
      player: { max: 6 },
    },
    exposed: [table, whisper],
  },
  // Working memory for every agent of the app: remember, recall and forget,
  // each instance over its own notes.
  uses: { memory: {} },
});
