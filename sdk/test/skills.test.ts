import { describe, expect, it } from 'vitest';

import { agent, bundle, fromPrompt, isReservedToolName, skill } from '../src/index';
import type { Host } from '../src/runtime';
import type { ToolDef } from '../src/types';

const tool = (name: string): ToolDef => ({
  name,
  description: `The ${name} tool.`,
  params: { type: 'object', properties: {} },
  handler: () => ({ tool: name }),
});

const attack = tool('attack');
const initiative = tool('initiative');
const journey = tool('journey');
const combat = skill('combat', { description: 'Resolving fights: initiative, attacks, harm', prompt: fromPrompt('combat-rules'), tools: [attack, initiative] });
const travel = skill('travel', { description: 'Journeys and supplies', prompt: fromPrompt('travel-rules'), tools: [journey] });

const host = (): Host => ({
  session: JSON.stringify({ id: 's1', vars: {}, inputs: {}, labels: {} }),
  agent: JSON.stringify({ id: 'a1', urn: 'rpg:narrator:1', name: 'narrator', parentId: '', status: 'running', phase: '', state: {} }),
  effect: () => '{}',
  call: async () => JSON.stringify({ reply: null, streamed: false }),
  log: () => {},
  journal: () => {},
});

describe('skills', () => {
  it('emits manifest.skills, the agent list with loaded and max_skills, and declares the prompts', () => {
    const narrator = agent('narrator', { instructions: 'Narrate.' })
      .tool(tool('roll'))
      .skills([combat, { skill: travel, loaded: true }], { maxLoaded: 2 })
      .docs({ search: true, paths: ['docs/rules/**'] });
    const m = bundle({ app: 'rpg', roots: [narrator] , session: { exposed: [narrator] } }).manifest();
    expect(m.skills).toEqual({
      combat: { description: 'Resolving fights: initiative, attacks, harm', prompt: 'prompt:file:combat-rules', tools: ['attack', 'initiative'] },
      travel: { description: 'Journeys and supplies', prompt: 'prompt:file:travel-rules', tools: ['journey'] },
    });
    expect(m.agents['narrator']!.skills).toEqual([{ name: 'combat' }, { name: 'travel', loaded: true }]);
    expect(m.agents['narrator']!.max_skills).toBe(2);
    expect(m.agents['narrator']!.modules['docs']).toEqual({ search: true, paths: ['docs/rules/**'] });
    expect(m.prompts).toEqual([
      { id: 'combat-rules', source: 'file' },
      { id: 'travel-rules', source: 'file' },
    ]);
    // the skill's tools are not in the base modules
    expect(Object.keys(m.agents['narrator']!.modules)).toEqual(['roll', 'docs']);
  });

  it('declares bundle-level skills no agent lists (the linter warns)', () => {
    const narrator = agent('narrator', { instructions: 'Narrate.' }).skills([combat]);
    const m = bundle({ app: 'rpg', roots: [narrator], session: { exposed: [narrator] }, skills: [travel] }).manifest();
    expect(Object.keys(m.skills ?? {})).toEqual(['travel', 'combat']);
    expect(m.agents['narrator']!.max_skills).toBeUndefined();
  });

  it('hands skill tools to the host marked skillOnly, and calls them', async () => {
    const narrator = agent('narrator', { instructions: 'Narrate.' }).tool(attack).skills([combat, travel]);
    const act = bundle({ app: 'rpg', roots: [narrator] , session: { exposed: [narrator] } }).activate('narrator', host());
    const tools = JSON.parse(act.tools()) as { name: string; skillOnly?: boolean }[];
    expect(tools.map((t) => [t.name, t.skillOnly ?? false])).toEqual([
      ['attack', false], // in the base list too: the base tool, always offered
      ['initiative', true],
      ['journey', true],
    ]);
    expect(JSON.parse(await act.callTool('journey', '{}'))).toEqual({ tool: 'journey' });
  });

  it('refuses mistakes at definition time', () => {
    const p = fromPrompt('x');
    expect(() => skill('Combat', { description: 'd', prompt: p })).toThrow(/not a skill name/);
    expect(() => skill('combat', { description: ' ', prompt: p })).toThrow(/description is required/);
    expect(() => skill('combat', { description: 'd', prompt: 'Fight fair.' as never })).toThrow(/declared prompt/);
    expect(() => skill('combat', { description: 'd', prompt: p, tools: [attack, attack] })).toThrow(/listed twice/);
    expect(() => skill('combat', { description: 'd', prompt: p, tools: [tool('spawn')] })).toThrow(/spawn is a platform tool/);
    expect(() => agent('a').skills([])).toThrow(/at least one skill/);
    expect(() => agent('a').skills([combat, combat])).toThrow(/listed twice/);
    expect(() => agent('a').skills([combat]).skills([travel])).toThrow(/called twice/);
    expect(() => agent('a').skills([combat], { maxLoaded: 0 })).toThrow(/positive integer/);
    expect(() => agent('a').skills([{ skill: combat, loaded: true }, { skill: travel, loaded: true }], { maxLoaded: 1 })).toThrow(/more than maxLoaded/);
    expect(() => agent('a').docs({ search: true, paths: ['rules/**'] })).toThrow(/docs path pattern/);
    const other = skill('combat', { description: 'other', prompt: p });
    expect(() => bundle({ app: 'x', roots: [agent('a').skills([combat]), agent('b').skills([other])] , session: { exposed: [agent('a').skills([combat]), agent('b').skills([other])] } })).toThrow(/two different skills/);
    expect(() => bundle({ app: 'x', roots: [agent('a').tool(tool('attack')).skills([combat])] , session: { exposed: [agent('a').tool(tool('attack')).skills([combat])] } })).toThrow(/different tool of that name/);
  });

  it('reserves the skill and doc tool names', () => {
    for (const n of ['skill_list', 'skill_load', 'skill_unload', 'doc_search', 'doc_read']) {
      expect(isReservedToolName(n)).toBe(true);
      expect(() => agent('a').tool(tool(n))).toThrow(`${n} is a platform tool`);
    }
  });
});
