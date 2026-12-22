// Seed 14, skills: a storyteller that loads rules when the story needs them.
// It builds on a one-agent chat (one root), not on the whole chain: the point is
// the two new capabilities, nothing else.
//
// New: skills. A skill is a declared prompt (its rules) plus the tools that
// go with them. The narrator MAY load `combat` or `travel`; none is loaded at
// start. The model calls skill_list, skill_load and skill_unload: a loaded
// skill's rules appear in the dynamic tail as `[skill: combat]`, and its tool
// joins the narrator's tools until it is unloaded.
//
// New: reference search. The app ships docs/rules/*.md; `.docs({ search: true })`
// gives the model search and read over them, so the rule book is never
// dumped into the context.
import { agent, bundle, fromPrompt, skill } from '@arbor/sdk';

/** n six-sided dice, summed (Math.random is the node's injected source). */
const roll = (n: number): number[] => Array.from({ length: n }, () => 1 + Math.floor(Math.random() * 6));

const strike = {
  name: 'strike',
  description: 'Resolve one attack: rolls 2d6 plus the attacker\'s edge against the defender\'s guard. Returns the dice, the total, and hit or miss with the harm dealt.',
  params: {
    type: 'object' as const,
    properties: {
      edge: { type: 'integer', description: 'the attacker\'s edge, -1 to 3' },
      guard: { type: 'integer', description: 'the defender\'s guard, usually 7 to 10' },
    },
    required: ['edge', 'guard'],
  },
  handler: (args: Record<string, unknown>) => {
    const edge = Number(args['edge'] ?? 0);
    const guard = Number(args['guard'] ?? 8);
    const dice = roll(2);
    const total = dice[0]! + dice[1]! + edge;
    const hit = total >= guard;
    return { dice, edge, total, guard, hit, harm: hit ? (total - guard >= 3 ? 2 : 1) : 0 };
  },
};

const forage = {
  name: 'forage',
  description: 'Search the land for food at the end of a travel leg: rolls 1d6 plus the party\'s woodcraft. Returns the roll and the days of supplies found.',
  params: {
    type: 'object' as const,
    properties: { woodcraft: { type: 'integer', description: 'the best woodcraft in the party, 0 to 2' } },
    required: ['woodcraft'],
  },
  handler: (args: Record<string, unknown>) => {
    const woodcraft = Number(args['woodcraft'] ?? 0);
    const die = roll(1)[0]!;
    const total = die + woodcraft;
    return { die, woodcraft, total, days_found: total >= 6 ? 2 : total >= 4 ? 1 : 0 };
  },
};

const combat = skill('combat', {
  description: 'Resolving fights: who acts first, attacks against guard, harm and vigour',
  prompt: fromPrompt('combat-rules'),
  tools: [strike],
});

const travel = skill('travel', {
  description: 'Journeys: legs, supplies, foraging and weather',
  prompt: fromPrompt('travel-rules'),
  tools: [forage],
});

const narrator = agent('front', { instructions: fromPrompt('narrator') })
  .wake('chat')
  .skills([combat, travel], { maxLoaded: 2 })
  .docs({ search: true, paths: ['docs/rules/**'] });

// search and read over docs/ are the artifacts module's tools: the app
// declares the module (no kinds: the reference files only)
export default bundle({ app: 'seed-skills', roots: [narrator], session: { exposed: [narrator] }, uses: { artifacts: {} } });
