import { describe, expect, it } from 'vitest';
import { loadPrompt } from 'arbor:prompt';

import * as sdk from '../src/index';
import { agent, bundle, extend, fromPrompt, fromPromptFile, prompt, promptSources } from '../src/index';
import type { Host } from '../src/runtime';
import type { Message } from '../src/types';
import { setPinned } from './fakes/prompt';
import { phase } from './phase';

describe('prompts', () => {
  it('fromPrompt ships prompts/<id>.md as the default; fromPromptFile is its alias; a ref is the retired store form', () => {
    const dm = agent('dm', { instructions: fromPrompt('dm_intro') });
    const npc = agent('npc', { instructions: fromPrompt('npc_voice', { ref: 'stable' }) });
    const rules = agent('rules', { instructions: fromPromptFile('rules') });
    const m = bundle({ app: 'rpg', roots: [dm, npc, rules] , session: { exposed: [dm, npc, rules] } }).manifest();
    expect(m.agents['dm']?.instructions).toBe('prompt:file:dm_intro');
    // the linter refuses this one (prompts/ref-in-bundle): a bundle names no store version
    expect(m.agents['npc']?.instructions).toBe('prompt:store:npc_voice@stable');
    expect(m.agents['rules']?.instructions).toBe('prompt:file:rules');
    expect(m.prompts).toEqual([
      { id: 'dm_intro', source: 'file' },
      { id: 'npc_voice', source: 'store', ref: 'stable' },
      { id: 'rules', source: 'file' },
    ]);
    expect(fromPrompt('x')).toEqual(fromPromptFile('x'));
    expect(Object.keys(m)).toEqual(['app', 'roots', 'session', 'agents', 'prompts']);
    expect(m).not.toHaveProperty('prompt_files');
  });

  it('.prompts() and bundle({ prompts }) declare prompts used at run time, deduped by source and id', () => {
    const dm = agent('dm', { instructions: fromPrompt('dm_intro', { ref: 'latest' }) }).prompts('store:closing@stable', 'store:dm_intro', 'dm_intro');
    const npc = agent('npc').prompts({ id: 'closing', source: 'store', ref: 'stable' }).prompts('store:v_line');
    const m = bundle({ app: 'rpg', roots: [dm, npc], session: { exposed: [dm, npc] }, prompts: ['file:rules'] }).manifest();
    expect(m.prompts).toEqual([
      { id: 'rules', source: 'file' },
      { id: 'dm_intro', source: 'store', ref: 'latest' }, // fromPrompt with a ref keeps it, so the linter sees it
      { id: 'closing', source: 'store', ref: 'stable' },
      { id: 'dm_intro', source: 'file' },
      { id: 'v_line', source: 'store' },
    ]);
    expect(npc.promptDecls).toEqual([{ id: 'closing', source: 'store', ref: 'stable' }, { id: 'v_line', source: 'store' }]);
    expect(extend(npc, { name: 'npc2' }).promptDecls).toEqual(npc.promptDecls);
    // .prompts() is not a module: nothing lands in the agent's modules.
    expect(m.agents['npc']?.modules).toEqual({});
  });

  it('validates sources, ids and refs at definition time; one ref per source and id', () => {
    expect(() => fromPrompt('Bad Id')).toThrow(/not a prompt id/);
    expect(() => fromPrompt('care/x')).toThrow(/not a prompt id/);
    expect(() => fromPrompt('a@stable')).toThrow(/pass the ref as \{ ref \}/);
    expect(() => fromPrompt('a', { ref: 'x y' })).toThrow(/not a ref/);
    expect(() => fromPrompt('a', { ref: 'v0' })).toThrow(/not a ref/);
    expect(() => agent('a').prompts()).toThrow(/at least one prompt/);
    expect(agent('a').prompts('dm_intro').promptDecls).toEqual([{ id: 'dm_intro', source: 'file' }]);
    expect(() => agent('a').prompts('dm_intro@stable')).toThrow(/a shipped prompt takes no ref; a bundle names no store version/);
    expect(() => agent('a').prompts('disk:dm_intro')).toThrow(/source "disk" is not one of store, file$/);
    expect(() => agent('a').prompts('file:rules@v2')).toThrow(/file:rules takes no ref/);
    expect(() => agent('a').prompts('store:ok@')).toThrow(/not a ref/);
    expect(() => agent('a').prompts('store:a@stable', 'store:a@canary')).toThrow(/store:a is declared at stable and at canary/);
    const a = agent('a', { instructions: fromPrompt('x', { ref: 'latest' }) });
    const b = agent('b').prompts('store:x@stable');
    expect(() => bundle({ app: 'demo', roots: [a, b] , session: { exposed: [a, b] } })).toThrow(/bundle demo: prompt store:x is declared at latest and at stable/);
    expect(() => bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, prompts: ['store:NO'] })).toThrow(/bundle demo: prompts: "NO" is not a prompt id/);
  });

  it('has no service source: a prompt is a file or the store, its value the configuration\'s prompt.<id>', () => {
    expect(promptSources).toEqual(['store', 'file']);
    expect(sdk).not.toHaveProperty('fromPromptService');
    expect(() => agent('a').prompts('service:v_line@v3')).toThrow(/source "service" is not one of store, file$/);
    expect(() => agent('a').prompts({ id: 'v_line', source: 'service' as never })).toThrow(/not one of store, file$/);
    expect(() => agent('a', { instructions: {} as never })).toThrow(/instructions must be a string, fromPrompt\(id\) or fromVar\(name\)$/);
  });

  it('refuses instructions that are no object in its own words, not the engine\'s (defect pass D5)', () => {
    for (const bad of [42, null, true]) {
      expect(() => agent('a', { instructions: bad as never })).toThrow(/^agent a: instructions must be a string, fromPrompt\(id\) or fromVar\(name\)$/);
    }
  });

  it('the deprecated prompt() names no source: not declared, passes through', () => {
    const m = bundle({ app: 'care', roots: [agent('o', { instructions: prompt('care/observer') })] , session: { exposed: [agent('o', { instructions: prompt('care/observer') })] } }).manifest();
    expect(m.agents['o']?.instructions).toBe('prompt:care/observer');
    expect(m).not.toHaveProperty('prompts');
  });

  it('loadPrompt reads the session pinned snapshot by declared id, or by source and id', async () => {
    setPinned({ 'store:dm_intro': { version: 3, source: 'store', text: 'You are the dungeon master.' } });
    const replies: string[] = [];
    const errors: string[] = [];
    const dm = agent('dm')
      .prompts('store:dm_intro')
      .hooks({
        beforeTurn: (ctx) => {
          ctx.emit('reply', { text: loadPrompt('dm_intro', { source: 'store' }) });
          for (const f of [() => loadPrompt('dm_intro', { source: 'file' })]) {
            try {
              f();
            } catch (e) {
              errors.push((e as Error).message);
            }
          }
        },
      });
    const host: Host = {
      session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
      agent: JSON.stringify({ id: 'a1', urn: 'rpg:dm:1', name: 'dm', parentId: '', status: 'running', phase: '', state: {} }),
      effect(kind, payload) {
        if (kind === 'emit') replies.push((JSON.parse(payload) as { payload: { text: string } }).payload.text);
        return '{}';
      },
      async call() {
        return '{}';
      },
      log() {},
      journal() {},
    };
    const msg = { seq: 1, id: 'm1', kind: 'user_msg', payload: { text: 'hi' } } as Message<'user_msg'>;
    await bundle({ app: 'rpg', roots: [dm] , session: { exposed: [dm] } }).activate('dm', host).receive(phase('turn', JSON.stringify([msg])));
    expect(replies).toEqual(['You are the dungeon master.']);
    expect(errors).toEqual(["prompt file:dm_intro is not pinned for this session: declare it with .prompts('file:dm_intro')"]);
    expect(loadPrompt('dm_intro')).toBe('You are the dungeon master.');

    // a settings override pinned in the shipped default's place is what the declared id reads
    setPinned({ 'store:style': { version: 3, source: 'store', text: 'Store style.', declared: 'style', override: 'store:style@stable' } });
    expect(loadPrompt('style')).toBe('Store style.');
    expect(loadPrompt('style', { source: 'file' })).toBe('Store style.');
  });
});
