// `.labels({...})`: the labels an agent declares. They are merged into
// manifest.labels by the bundle. Config only (host module "labels"): keys
// marked mutable give the model the runtime's own `set_label` (validated
// against the spec, committed with its call; docs/model.md §6, reserved
// platform tools). Hooks set labels with `ctx.setLabel`.

import type { Json, Module } from '../types';

/** One label's schema (docs/model.md §5). Same vocabulary for vars and inputs. */
export interface LabelSpec {
  type: 'string' | 'boolean' | 'integer';
  enum?: string[];
  /** RE2; string labels only. */
  pattern?: string;
  /** Bytes on the wire. */
  max_length?: number;
  /** May change after creation (through `set_label`). */
  mutable?: boolean;
  /** Must be present at creation. For a var, required is "no default" and need not be written. */
  required?: boolean;
  /**
   * A var's value when settings set none, as its wire string (`'true'`, `'42'`); vars only. A var with a
   * default is optional and settings override it; a var without one is required (docs/model.md §6).
   */
  default?: string;
  /** What the declaration is for, shown to the operator. */
  description?: string;
}

/** A var's declaration as written: a default may be spelled in its type (`true`, `42`). */
export interface VarSpec extends Omit<LabelSpec, 'default' | 'mutable'> {
  default?: string | number | boolean;
}

export type LabelType = LabelSpec['type'];
export type LabelDecl = Record<string, LabelType | LabelSpec>;
/** `vars`: a bare type (required) or a spec with an optional default. */
export type VarDecl = Record<string, LabelType | VarSpec>;

const types: LabelType[] = ['string', 'boolean', 'integer'];

/**
 * Expand the shorthand (`'boolean'`) to a spec and check the schema's own shape. A default (vars only) must
 * be of the var's type and is emitted as its wire string; whether it fits an enum, pattern or max_length is
 * the linter's `vars/default-type` and the manifest validation's.
 */
export function normalizeSpecs(decl: LabelDecl | VarDecl, what: string): Record<string, LabelSpec> {
  const out: Record<string, LabelSpec> = {};
  for (const [key, v] of Object.entries(decl)) {
    if (!key || /[\s]/.test(key)) throw new Error(`${what}: ${JSON.stringify(key)} is not a valid key`);
    const spec = (typeof v === 'string' ? { type: v } : { ...v }) as LabelSpec & { default?: unknown };
    if (!types.includes(spec.type)) {
      throw new Error(`${what}.${key}: unknown type ${JSON.stringify(spec.type)}; want string, boolean, or integer`);
    }
    if (spec.type !== 'string' && (spec.enum !== undefined || spec.pattern !== undefined)) {
      throw new Error(`${what}.${key}: enum and pattern apply to string ${what} only`);
    }
    if (spec.max_length !== undefined && spec.max_length <= 0) {
      throw new Error(`${what}.${key}: max_length must be greater than 0`);
    }
    if (spec.description !== undefined && typeof spec.description !== 'string') {
      throw new Error(`${what}.${key}: description must be a string`);
    }
    if (spec.default !== undefined) {
      if (what !== 'vars') throw new Error(`${what}.${key}: a default applies to vars only`);
      if (spec.required) throw new Error(`${what}.${key}: a var with a default is optional; drop required (or the default)`);
      spec.default = defaultWire(spec.type, spec.default, `${what}.${key}`);
    }
    out[key] = spec as LabelSpec;
  }
  return out;
}

/** A var default as its wire string, refusing one of another type. */
function defaultWire(type: LabelType, d: unknown, where: string): string {
  switch (type) {
    case 'string':
      if (typeof d === 'string') return d;
      break;
    case 'boolean':
      if (typeof d === 'boolean') return String(d);
      if (d === 'true' || d === 'false') return d;
      break;
    case 'integer':
      if (typeof d === 'number' && Number.isInteger(d)) return String(d);
      if (typeof d === 'string' && /^-?[0-9]+$/.test(d)) return d;
      break;
  }
  throw new Error(`${where}: default ${JSON.stringify(d)} is not a ${type}`);
}

export function sameSpec(a: LabelSpec, b: LabelSpec): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

export function labelsModule(decl: LabelDecl): Module {
  const keys = normalizeSpecs(decl, 'labels');
  if (Object.keys(keys).length === 0) throw new Error('labels(): at least one label is required');
  return { name: 'labels', host: 'labels', config: { keys } as unknown as Json };
}
