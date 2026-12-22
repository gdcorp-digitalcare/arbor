// Prompts (docs/scripting.md "Prompts"): instructions and texts kept apart
// from code, pinned into every session at creation.
//
//   file     the bundle's own prompts/<id>.md, embedded by the build: the
//            shipped default (`fromPrompt('id')`)
//   store    the node's prompt store (versions and tags, edited in the UI)
//
// The bundle declares the prompt with fromPrompt(id) and ships the default;
// the configuration gives its value under the key prompt.<id>: a store or
// file pointer (`prompt.style: store:style@stable`, `file:prompts/style.md`)
// or `{text}` (docs/2026-10-23-design-overlay.md §3.3), so a bundle never depends on
// anything outside itself. A session pins each declared prompt once and never
// reads it again; `loadPrompt` from 'arbor:prompt' is a lookup in that pin by
// the declared id.

/** Where a prompt comes from. Mirrors domain.PromptFrom*. */
export type PromptSource = 'store' | 'file';

export const promptSources: readonly PromptSource[] = Object.freeze(['store', 'file']);

/** One prompt a bundle uses (domain.PromptDecl): source, id, and for the store the ref (absent = latest). */
export interface PromptDecl {
  id: string;
  source: PromptSource;
  ref?: string;
}

/** Instructions read from a pinned prompt; emitted as "prompt:<source>:<id>[@ref]". */
export interface PromptRef {
  readonly prompt: string;
  /** Absent only on the deprecated `prompt()`, which emits a bare "prompt:<id>" that is never pinned. */
  readonly source?: PromptSource;
  readonly ref?: string;
}

/** A prompt id: a lower-case letter, then up to 63 of a-z, 0-9, '_' or '-' (domain.ValidPromptID). */
export const promptIdPattern = /^[a-z][a-z0-9_-]{0,63}$/;
/** A prompt ref: `latest`, a tag, or `v<N>` (N >= 1); the same alphabet, at most 32 (domain.ValidPromptRef). */
export const promptRefPattern = /^[a-z][a-z0-9_-]{0,31}$/;

/** Validate and normalize one declaration (a `latest` ref is dropped: it is the default). */
export function checkPromptDecl(d: PromptDecl, where: string): PromptDecl {
  if (!d || typeof d !== 'object') throw new Error(`${where}: a prompt is "source:id[@ref]" or { id, source, ref? }`);
  if (!promptSources.includes(d.source)) {
    throw new Error(`${where}: prompt ${JSON.stringify(d.id)}: source ${JSON.stringify(d.source)} is not one of store, file`);
  }
  if (typeof d.id !== 'string' || !promptIdPattern.test(d.id)) {
    throw new Error(`${where}: ${JSON.stringify(d.id)} is not a prompt id (a lower-case letter, then up to 63 of a-z, 0-9, '_' or '-')`);
  }
  if (d.ref !== undefined) {
    if (d.source === 'file') throw new Error(`${where}: prompt file:${d.id} takes no ref: a shipped file has one version`);
    if (typeof d.ref !== 'string' || !promptRefPattern.test(d.ref) || (/^v[0-9]+$/.test(d.ref) && !/^v[1-9][0-9]{0,8}$/.test(d.ref))) {
      throw new Error(`${where}: prompt ${d.source}:${d.id}: ${JSON.stringify(d.ref)} is not a ref (latest, a tag, or v<N>)`);
    }
  }
  return d.ref === undefined || d.ref === 'latest' ? { id: d.id, source: d.source } : { id: d.id, source: d.source, ref: d.ref };
}

/** Parse "source:id[@ref]" or a bare id (a shipped file, as fromPrompt), or take a declaration object, and validate it. */
export function parsePromptDecl(spec: string | PromptDecl, where: string): PromptDecl {
  if (typeof spec !== 'string') return checkPromptDecl(spec, where);
  const colon = spec.indexOf(':');
  if (colon < 0) {
    if (spec.includes('@')) {
      throw new Error(`${where}: ${JSON.stringify(spec)}: a shipped prompt takes no ref; a bundle names no store version (override it in settings)`);
    }
    return checkPromptDecl({ id: spec, source: 'file' }, where);
  }
  const source = spec.slice(0, colon) as PromptSource;
  let id = spec.slice(colon + 1);
  let ref: string | undefined;
  const at = id.lastIndexOf('@');
  if (at >= 0) {
    ref = id.slice(at + 1);
    id = id.slice(0, at);
  }
  return checkPromptDecl(ref === undefined ? { id, source } : { id, source, ref }, where);
}

/** The pin key of a declaration: "<source>:<id>" (session.params.prompts). */
export function promptKey(d: { source: PromptSource; id: string }): string {
  return `${d.source}:${d.id}`;
}

/**
 * Dedupe declarations by source and id, keeping the first; one source:id at two refs throws (a
 * session pins one version of each). Latest and no ref are the same.
 */
export function mergePromptDecls(decls: readonly PromptDecl[], where: string): PromptDecl[] {
  const byKey = new Map<string, PromptDecl>();
  for (const d of decls) {
    const k = promptKey(d);
    const prior = byKey.get(k);
    if (!prior) {
      byKey.set(k, d);
    } else if ((prior.ref ?? 'latest') !== (d.ref ?? 'latest')) {
      throw new Error(`${where}: prompt ${k} is declared at ${prior.ref ?? 'latest'} and at ${d.ref ?? 'latest'}; a session pins one version of each`);
    }
  }
  return [...byKey.values()];
}

function ref(source: PromptSource, id: string, r: string | undefined, fn: string): PromptRef {
  if (typeof id === 'string' && id.includes('@')) throw new Error(`${fn}(): pass the ref as { ref }, not in the id (${JSON.stringify(id)})`);
  const d = checkPromptDecl(r === undefined ? { id, source } : { id, source, ref: r }, `${fn}()`);
  return Object.freeze(d.ref === undefined ? { prompt: d.id, source } : { prompt: d.id, source, ref: d.ref });
}

/**
 * Instructions from the bundle's own `prompts/<id>.md`, the default every session pins; the
 * configuration gives its value under prompt.<id> (a store or file pointer, `store:<id>@stable`, or
 * `{text}`). Emits "prompt:file:<id>" and declares the prompt; the build requires the file (lint
 * `prompts/missing-file`).
 *
 * `{ ref }` is the retired explicit store reference (emits "prompt:store:<id>@<ref>"): the linter refuses
 * it (`prompts/ref-in-bundle`) — a bundle names no store version; give prompt.<id> in the configuration instead.
 */
export function fromPrompt(id: string, opts: { ref?: string } = {}): PromptRef {
  if (opts.ref === undefined) return ref('file', id, undefined, 'fromPrompt');
  const r = ref('store', id, opts.ref, 'fromPrompt');
  return Object.freeze({ prompt: r.prompt, source: 'store', ref: opts.ref });
}

/** @deprecated Use fromPrompt(id): the same shipped default, overridable in settings. */
export function fromPromptFile(id: string): PromptRef {
  return ref('file', id, undefined, 'fromPromptFile');
}

/**
 * @deprecated Use fromPrompt(). Emits a bare
 * "prompt:<id>" that names no source: it is never declared or pinned and passes through.
 */
export function prompt(id: string): PromptRef {
  if (!id) throw new Error('prompt(): id is required');
  return Object.freeze({ prompt: id });
}

/** The wire form of a prompt reference. */
export function promptWire(p: PromptRef): string {
  if (!p.source) return `prompt:${p.prompt}`;
  return `prompt:${p.source}:${p.prompt}${p.ref ? `@${p.ref}` : ''}`;
}

/** The declaration a prompt reference makes (none for the deprecated sourceless form). */
export function promptRefDecl(p: PromptRef): PromptDecl | undefined {
  if (!p.source) return undefined;
  return p.ref === undefined ? { id: p.prompt, source: p.source } : { id: p.prompt, source: p.source, ref: p.ref };
}
