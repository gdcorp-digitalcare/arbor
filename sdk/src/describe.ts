// What a definition says of itself (`.describe()`), what an exposed root carries for an edge
// (`annotations`), and the reserved `cancel` client event: protocol-neutral declarations the kernel
// never reads (docs/scripting.md "Describe and annotations", "The cancel event").

import type { Json } from './types';

/**
 * What a definition says of itself to the people and programs that meet it (domain.Describe): a
 * one-line summary, a description, tags and example requests. An Agent2Agent card's skill, the
 * generated client package's documentation and the console's actor view read it.
 */
export interface Describe {
  /** One line, at most 200 characters. */
  summary?: string;
  /** At most 8000 characters. */
  description?: string;
  /** At most 32, each at most 64 characters. */
  tags?: string[];
  /** Example requests: at most 32, each at most 2000 characters. */
  examples?: string[];
}

/** The bounds of a describe (domain.MaxDescribe*). */
const maxSummary = 200;
const maxDescription = 8000;
const maxTag = 64;
const maxExample = 2000;
const maxItems = 32;

/** A describe as given, checked and copied. Throws on a shape the manifest refuses. */
export function checkDescribe(d: Describe, at: string): Describe {
  if (d === null || typeof d !== 'object' || Array.isArray(d)) throw new Error(`${at}: describe is { summary?, description?, tags?, examples? }`);
  for (const k of Object.keys(d)) {
    if (!['summary', 'description', 'tags', 'examples'].includes(k)) throw new Error(`${at}: unknown field "${k}" (describe is { summary, description, tags, examples })`);
  }
  const out: Describe = {};
  if (d.summary !== undefined) {
    if (typeof d.summary !== 'string') throw new Error(`${at}: summary is a string`);
    if (/[\r\n]/.test(d.summary)) throw new Error(`${at}: a summary is one line`);
    if ([...d.summary].length > maxSummary) throw new Error(`${at}: a summary is at most ${maxSummary} characters`);
    out.summary = d.summary;
  }
  if (d.description !== undefined) {
    if (typeof d.description !== 'string') throw new Error(`${at}: description is a string`);
    if ([...d.description].length > maxDescription) throw new Error(`${at}: a description is at most ${maxDescription} characters`);
    out.description = d.description;
  }
  const list = (name: 'tags' | 'examples', max: number) => {
    const v = d[name];
    if (v === undefined) return;
    if (!Array.isArray(v) || v.some((s) => typeof s !== 'string')) throw new Error(`${at}: ${name} is a list of strings`);
    if (v.length > maxItems) throw new Error(`${at}: at most ${maxItems} ${name}`);
    for (const s of v) {
      if (s.trim() === '') throw new Error(`${at}: an entry of ${name} is empty`);
      if ([...s].length > max) throw new Error(`${at}: an entry of ${name} is at most ${max} characters`);
    }
    out[name] = [...v];
  };
  list('tags', maxTag);
  list('examples', maxExample);
  return out;
}

/** An annotation's key: namespaced by the edge that reads it, `<consumer>.<key>` (domain.AnnotationKeyPattern). */
export const annotationKeyPattern = /^[a-z][a-z0-9-]*(\.[a-z][a-z0-9_-]*)+$/;

/** All the annotations of one exposed root, keys and values as JSON (domain.MaxAnnotationsBytes). */
export const maxAnnotationsBytes = 16 * 1024;

/** An exposed root's annotations as given, checked and copied (JSON round trip). */
export function checkAnnotations(ann: unknown, at: string): Record<string, Json> {
  if (ann === null || typeof ann !== 'object' || Array.isArray(ann)) throw new Error(`${at}: annotations is an object of <consumer>.<key> to a JSON value`);
  let size = 0;
  const out: Record<string, Json> = {};
  for (const [k, v] of Object.entries(ann as Record<string, unknown>)) {
    if (!annotationKeyPattern.test(k)) throw new Error(`${at}: annotation ${JSON.stringify(k)}: a key is <consumer>.<key> (a2a.skills), lower-case`);
    if (v === undefined || v === null) throw new Error(`${at}: annotation ${k} is a JSON value`);
    const raw = JSON.stringify(v);
    if (raw === undefined) throw new Error(`${at}: annotation ${k} is a JSON value`);
    size += utf8Length(k) + utf8Length(raw);
    out[k] = JSON.parse(raw) as Json;
  }
  if (size > maxAnnotationsBytes) throw new Error(`${at}: a root's annotations are at most 16 KiB together (they are ${size} bytes)`);
  return out;
}

/**
 * The reserved client event every root may receive without declaring it: a client asks that the
 * work a post started stop (an Agent2Agent `CancelTask` posts one). The root sees it in its receive
 * and does what the app means by it; Arbor stops nothing in flight.
 */
export const CANCEL_EVENT = 'cancel';

/** A `cancel` client event's payload: the task it names (`<session>:<pos>`, the post's position). */
export interface CancelEvent {
  subtype: 'cancel';
  task: string;
  reason?: string;
}

/** Whether a client event's payload is a `cancel`. */
export function isCancel(payload: unknown): payload is CancelEvent {
  return typeof payload === 'object' && payload !== null && (payload as { subtype?: unknown }).subtype === CANCEL_EVENT;
}

/** The length of s in UTF-8 bytes (the sandbox has no TextEncoder). */
function utf8Length(s: string): number {
  let n = 0;
  for (const ch of s) {
    const c = ch.codePointAt(0)!;
    n += c < 0x80 ? 1 : c < 0x800 ? 2 : c < 0x10000 ? 3 : 4;
  }
  return n;
}
