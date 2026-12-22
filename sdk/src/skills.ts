// Skills (docs/scripting.md "Skills", docs/model.md §6): a loadable pair of a
// context fragment and tools. A skill's prompt is a declared prompt (it ships
// as prompts/<id>.md, is pinned at session creation, and settings may override
// it like any prompt); its tools are ordinary script tools that are NOT in the
// agent's base tool list. An agent lists the skills it MAY load with
// `.skills([...])`; the model loads and unloads them with the platform's
// `skill_list`, `skill_load` and `skill_unload`. A loaded skill's prompt is a
// labelled block of the dynamic tail and its tools join the offered set.

import { promptRefDecl, promptWire, type PromptDecl, type PromptRef } from './prompts';
import { checkToolDef } from './modules/host';
import type { ToolDef } from './types';

/** A skill name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-' (domain.ValidSkillName). */
export const skillNamePattern = /^[a-z][a-z0-9_-]{0,31}$/;

/** What `skill()` takes. */
export interface SkillConfig {
  /** What skill_list shows the model: what the skill is for, so it knows when to load it. */
  description: string;
  /** The skill's rules: a declared prompt (`fromPrompt('combat-rules')` ships `prompts/combat-rules.md`). */
  prompt: PromptRef;
  /** The tools the skill brings: offered only while it is loaded. */
  tools?: ToolDef<any>[];
}

/** A skill, frozen. List it on an agent with `.skills([...])`. */
export interface SkillDef {
  readonly kind: 'skill';
  readonly name: string;
  readonly description: string;
  readonly prompt: PromptRef;
  readonly tools: readonly ToolDef<any>[];
}

/** An entry of `.skills([...])`: a skill, or `{ skill, loaded: true }` to load it at start. */
export type SkillEntry = SkillDef | { skill: SkillDef; loaded?: boolean };

/** The options of `.skills()`. */
export interface SkillsOptions {
  /** How many skills may be loaded at once; past it skill_load is a tool error. Default 3. */
  maxLoaded?: number;
}

/** One skill an agent may load, as the definition holds it. */
export interface AgentSkillRef {
  readonly skill: SkillDef;
  readonly loaded: boolean;
}

/** manifest.skills[name] (domain.SkillDecl). */
export interface ManifestSkill {
  description: string;
  /** "prompt:<source>:<id>[@ref]" */
  prompt: string;
  tools?: string[];
}

/** agents[name].skills[] (domain.AgentSkill). */
export interface ManifestAgentSkill {
  name: string;
  loaded?: boolean;
}

/**
 * Declare a skill: `skill('combat', { description: 'Resolving fights', prompt: fromPrompt('combat-rules'),
 * tools: [attack] })`. Throws on a bad name, an empty description, a prompt that is not a declared
 * prompt reference, a malformed or reserved tool, or two tools of one name.
 */
export function skill(name: string, config: SkillConfig): SkillDef {
  if (typeof name !== 'string' || !skillNamePattern.test(name)) {
    throw new Error(`skill(): ${JSON.stringify(name)} is not a skill name (a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-')`);
  }
  if (!config || typeof config !== 'object') throw new Error(`skill ${name}: { description, prompt, tools? } is required`);
  if (typeof config.description !== 'string' || !config.description.trim()) {
    throw new Error(`skill ${name}: a description is required (skill_list shows it to the model)`);
  }
  const p = config.prompt;
  if (!p || typeof p !== 'object' || typeof p.prompt !== 'string' || !p.source) {
    throw new Error(`skill ${name}: prompt must be a declared prompt: fromPrompt('<id>')`);
  }
  const tools = config.tools ?? [];
  if (!Array.isArray(tools)) throw new Error(`skill ${name}: tools is a list of tool definitions`);
  const seen = new Set<string>();
  for (const t of tools) {
    checkToolDef(t, `skill ${name}`);
    if (seen.has(t.name)) throw new Error(`skill ${name}: tool ${JSON.stringify(t.name)} is listed twice`);
    seen.add(t.name);
  }
  return Object.freeze({ kind: 'skill' as const, name, description: config.description, prompt: p, tools: Object.freeze([...tools]) });
}

/** Whether x is a SkillDef. */
export function isSkillDef(x: unknown): x is SkillDef {
  return typeof x === 'object' && x !== null && (x as SkillDef).kind === 'skill' && typeof (x as SkillDef).name === 'string';
}

/** Normalize `.skills()` entries; throws on a non-skill, a duplicate name, or a bad `loaded`. */
export function normalizeSkillEntries(entries: SkillEntry[], where: string): AgentSkillRef[] {
  if (!Array.isArray(entries) || entries.length === 0) throw new Error(`${where}: .skills() needs a list of at least one skill`);
  const out: AgentSkillRef[] = [];
  for (const e of entries) {
    let ref: AgentSkillRef;
    if (isSkillDef(e)) {
      ref = { skill: e, loaded: false };
    } else if (e && typeof e === 'object' && isSkillDef((e as { skill?: unknown }).skill)) {
      const loaded = (e as { loaded?: unknown }).loaded;
      if (loaded !== undefined && typeof loaded !== 'boolean') throw new Error(`${where}: .skills(): loaded must be true or false`);
      ref = { skill: e.skill, loaded: loaded === true };
    } else {
      throw new Error(`${where}: .skills() takes skills (skill(...)) or { skill, loaded }`);
    }
    if (out.some((x) => x.skill.name === ref.skill.name)) throw new Error(`${where}: skill ${JSON.stringify(ref.skill.name)} is listed twice`);
    out.push(Object.freeze(ref));
  }
  return out;
}

/** The manifest form of a skill. */
export function skillWire(s: SkillDef): ManifestSkill {
  return { description: s.description, prompt: promptWire(s.prompt), ...(s.tools.length ? { tools: s.tools.map((t) => t.name) } : {}) };
}

/** The prompt declaration a skill makes. */
export function skillPromptDecl(s: SkillDef): PromptDecl | undefined {
  return promptRefDecl(s.prompt);
}
