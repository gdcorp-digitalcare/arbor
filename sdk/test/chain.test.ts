import { describe, expect, it } from 'vitest';

import { actor, agent, fromPrompt, skill } from '../src/index';
import type { ToolDef } from '../src/types';

// The builder's chain: a branch never sees its sibling's additions, and every definition at every
// step is frozen and stays as it was when a later call is made on it.

const tool = (name: string): ToolDef => ({
  name,
  description: `The ${name} tool.`,
  params: { type: 'object', properties: {} },
  handler: () => ({ tool: name }),
});
const mod = (name: string) => ({ name, config: {} });
const toolNames = (d: { modules: readonly { tools?: readonly { name: string }[] }[] }) => d.modules.flatMap((m) => (m.tools ?? []).map((t) => t.name));
const moduleNames = (d: { modules: readonly { name: string }[] }) => d.modules.map((m) => m.name);

describe('the builder chain: branching', () => {
  const base = () => agent('a', { instructions: 'x' });

  it('tool', () => {
    const b = base();
    const x = b.tool(tool('x'));
    const y = b.tool(tool('y'));
    expect(toolNames(x)).toContain('x');
    expect(toolNames(x)).not.toContain('y');
    expect(toolNames(y)).toContain('y');
    expect(toolNames(y)).not.toContain('x');
    expect(toolNames(b)).toEqual([]);
  });

  it('use (a module)', () => {
    const b = base();
    const x = b.use(mod('mx'));
    const y = b.use(mod('my'));
    expect(moduleNames(x)).toEqual(['mx']);
    expect(moduleNames(y)).toEqual(['my']);
    expect(moduleNames(b)).toEqual([]);
  });

  it('hooks', () => {
    const b = base();
    const x = b.hooks({ beforeTurn: () => {} });
    const y = b.hooks({ afterTurn: () => {} });
    expect(Object.keys(x.hookSet)).toEqual(['beforeTurn']);
    expect(Object.keys(y.hookSet)).toEqual(['afterTurn']);
    expect(Object.keys(b.hookSet)).toEqual([]);
  });

  it('prompts', () => {
    const b = base();
    const x = b.prompts('store:one');
    const y = b.prompts('store:two');
    expect(x.promptDecls.map((d) => d.id)).toEqual(['one']);
    expect(y.promptDecls.map((d) => d.id)).toEqual(['two']);
    expect(b.promptDecls).toEqual([]);
  });

  it('skills, participants, instance, principal, describe, reply', () => {
    const b = base();
    const sk = skill('s1', { description: 'd', prompt: fromPrompt('p1'), tools: [tool('t1')] });
    const s1 = b.skills([sk]);
    expect(s1.skillRefs.map((r) => r.skill.name)).toEqual(['s1']);
    expect(b.skillRefs).toEqual([]);
    const p1 = b.participants(['staff']);
    const p2 = b.participants(['player']);
    expect(p1.participantRoles).toEqual(['staff']);
    expect(p2.participantRoles).toEqual(['player']);
    expect(b.participantRoles).toBeUndefined();
    const i = b.instance('participant');
    expect(i.instanceMode).toBe('participant');
    expect(b.instanceMode).toBeUndefined();
    expect(b.principal('opener').principalDecl).toBe('opener');
    expect(b.principalDecl).toBeUndefined();
    expect(b.describe({ summary: 'hi' }).description).toEqual({ summary: 'hi' });
    expect(b.description).toBeUndefined();
    const r = b.reply({ type: 'object', properties: {} });
    expect(r.replyDecl).toBeDefined();
    expect(b.replyDecl).toBeUndefined();
  });

  it('an actor: use, participants and instance branch', () => {
    const b = actor('s', { receive() {} });
    const x = b.use(mod('mx'));
    const y = b.use(mod('my'));
    expect(moduleNames(x)).toEqual(['mx']);
    expect(moduleNames(y)).toEqual(['my']);
    expect(moduleNames(b)).toEqual([]);
    expect(b.participants(['a']).participantRoles).toEqual(['a']);
    expect(b.participantRoles).toBeUndefined();
    expect(b.instance('role').instanceMode).toBe('role');
    expect(b.instanceMode).toBeUndefined();
  });
});

describe('the builder chain: frozen', () => {
  const steps = () => {
    const sk = skill('s1', { description: 'd', prompt: fromPrompt('p1'), tools: [tool('t1')] });
    const out: any[] = [];
    let d: any = agent('a', { instructions: 'x', model: 'fast' });
    out.push(d);
    for (const next of [
      (x: any) => x.tool(tool('x')),
      (x: any) => x.use(mod('m')),
      (x: any) => x.hooks({ beforeTurn: () => {} }),
      (x: any) => x.prompts('store:one'),
      (x: any) => x.skills([sk]),
      (x: any) => x.participants(['staff']),
      (x: any) => x.instance('participant'),
      (x: any) => x.principal('opener'),
      (x: any) => x.describe({ summary: 'hi' }),
      (x: any) => x.reply({ type: 'object', properties: {} }),
    ]) {
      d = next(d);
      out.push(d);
    }
    let a: any = actor('s', { receive() {} });
    out.push(a);
    for (const next of [(x: any) => x.use(mod('m')), (x: any) => x.participants(['g']), (x: any) => x.instance('role'), (x: any) => x.principal('app')]) {
      a = next(a);
      out.push(a);
    }
    return out;
  };

  const snapshot = (d: any) => JSON.stringify({ kind: d.kind, name: d.name, config: d.config, modules: d.modules.map((m: any) => m.name), hooks: Object.keys(d.hookSet), prompts: d.promptDecls, roles: d.participantRoles, inst: d.instanceMode, pr: d.principalDecl, skills: d.skillRefs.map((r: any) => r.skill.name), reply: d.replyDecl, desc: d.description });

  it('every definition and its arrays are frozen, and a write throws', () => {
    for (const d of steps()) {
      expect(Object.isFrozen(d)).toBe(true);
      expect(Object.isFrozen(d.modules)).toBe(true);
      expect(Object.isFrozen(d.config)).toBe(true);
      expect(Object.isFrozen(d.hookSet)).toBe(true);
      expect(Object.isFrozen(d.promptDecls)).toBe(true);
      expect(Object.isFrozen(d.skillRefs)).toBe(true);
      if (d.participantRoles) expect(Object.isFrozen(d.participantRoles)).toBe(true);
      expect(() => {
        'use strict';
        d.name = 'other';
      }).toThrow();
      expect(() => {
        'use strict';
        d.extra = 1;
      }).toThrow();
      expect(() => d.modules.push(mod('z'))).toThrow();
    }
  });

  it('a later call leaves the receiver unchanged', () => {
    for (const d of steps()) {
      const before = snapshot(d);
      const modulesBefore = d.modules;
      for (const call of [
        () => d.use(mod('later')),
        () => d.participants(['later']),
        () => d.instance('key'),
        () => d.principal('app'),
        () => d.describe({ summary: 'later' }),
        () => d.hooks?.({ afterTurn: () => {} }),
        () => d.prompts?.('store:later'),
        () => d.tool?.(tool('later')),
      ]) {
        try {
          call();
        } catch {
          // a second declaration is refused; the receiver is untouched either way
        }
      }
      expect(snapshot(d)).toBe(before);
      expect(d.modules).toBe(modulesBefore);
    }
  });
});
