// The configuration tree, built from flat keys (docs/2026-11-08-design-console-views.md §4: the
// view sends catalog.SettingsSchema's paths flat; the console splits them on
// `.`). A group is a key's first segment, in the order the keys come (the
// schema's); inside a group the rest of each key is a path in a trie whose
// one-child chains are folded into one step (`model.reasoning` under
// `triage`), so the tree branches only where the configuration does. Pure, so
// the page and its tests share it.
import type { ConfigKey, KeyValue } from '../../data/revisionsViews';

export interface TreeLeaf { kind: 'leaf'; label: string; key: ConfigKey }
export interface TreeNode { kind: 'node'; label: string; children: TreeItem[] }
export type TreeItem = TreeLeaf | TreeNode;

export interface ConfigGroup {
  /** The first segment (`role`, `actor`). */
  name: string;
  /** What the console calls it: `role.*` is the Access group (docs/2026-11-07-design-console-pages.md §3.7.4). */
  title: string;
  items: TreeItem[];
  /** Its keys, and how many differ from the parent. */
  count: number;
  changed: number;
}

/** The groups' names in the console's words; any other segment is its own name. */
export const GROUP_TITLES: Record<string, string> = {
  app: 'App-wide',
  role: 'Access',
  model: 'Models',
  actor: 'Actors',
  prompt: 'Prompts',
  tool: 'Tools',
  var: 'Vars',
  schedule: 'Schedules',
  capability: 'Capabilities',
  http: 'Endpoints',
  gateway: 'Gateways',
};

interface Trie { children: Map<string, Trie>; leaf?: ConfigKey }

function insert(t: Trie, path: string[], key: ConfigKey) {
  let at = t;
  for (const seg of path) {
    let next = at.children.get(seg);
    if (!next) { next = { children: new Map() }; at.children.set(seg, next); }
    at = next;
  }
  at.leaf = key;
}

/** A trie's children as items, each one-child chain folded into one label. */
function itemsOf(t: Trie): TreeItem[] {
  return [...t.children].map(([seg, child]) => {
    let label = seg;
    let at = child;
    while (!at.leaf && at.children.size === 1) {
      const [nextSeg, next] = [...at.children][0]!;
      label = `${label}.${nextSeg}`;
      at = next;
    }
    return at.leaf ? { kind: 'leaf', label, key: at.leaf } : { kind: 'node', label, children: itemsOf(at) };
  });
}

/** The keys as groups; with onlyChanges, only the keys that differ from the parent (a group left empty is dropped). */
export function groupsOf(keys: readonly ConfigKey[], { onlyChanges = false } = {}): ConfigGroup[] {
  const groups = new Map<string, { trie: Trie; count: number; changed: number }>();
  for (const k of keys) {
    const [first, ...rest] = k.key.split('.');
    const name = first!;
    let g = groups.get(name);
    if (!g) { g = { trie: { children: new Map() }, count: 0, changed: 0 }; groups.set(name, g); }
    g.count += 1;
    if (k.change) g.changed += 1;
    if (onlyChanges && !k.change) continue;
    insert(g.trie, rest.length > 0 ? rest : [name], k);
  }
  return [...groups]
    .filter(([, g]) => g.trie.children.size > 0)
    .map(([name, g]) => ({ name, title: GROUP_TITLES[name] ?? name, items: itemsOf(g.trie), count: g.count, changed: g.changed }));
}

/** An item placed in its tree: its depth's ancestors (whether each has a later sibling) and whether it is the last of its siblings. */
export interface PlacedItem { item: TreeItem; ancestors: boolean[]; last: boolean }

/** A group's items in reading order, each placed for its TreeBranch. */
export function placed(items: readonly TreeItem[], ancestors: boolean[] = []): PlacedItem[] {
  return items.flatMap((item, i) => {
    const last = i === items.length - 1;
    const self: PlacedItem = { item, ancestors, last };
    return item.kind === 'node' ? [self, ...placed(item.children, [...ancestors, !last])] : [self];
  });
}

/** A value is long when it does not read on one line: an object, a list of anything but a few short words, a long string. */
export function isLong(v: KeyValue | undefined): boolean {
  if (v === undefined || v === null) return false;
  if (typeof v === 'string') return v.length > 56;
  if (typeof v !== 'object') return false;
  if (Array.isArray(v)) return !(v.every((x) => typeof x === 'string' || typeof x === 'number') && v.join(', ').length <= 40);
  return true;
}

/** A value on one line: a string as it is, a list of words joined, a long one cut, an object or list of objects by its size. */
export function shortValue(v: KeyValue | undefined): string {
  if (v === undefined) return '—';
  if (v === null) return 'null';
  if (typeof v === 'string') return v.length > 56 ? `${v.slice(0, 55)}…` : v;
  if (typeof v !== 'object') return String(v);
  if (Array.isArray(v)) {
    if (v.length === 0) return '[]';
    if (!isLong(v)) return v.join(', ');
    return `${v.length} ${v.length === 1 ? 'item' : 'items'}`;
  }
  const n = Object.keys(v).length;
  return `${n} ${n === 1 ? 'key' : 'keys'}`;
}

/**
 * A changed value's after, on one line, when the two do not read short: a list
 * of the same length says how many of its items changed (`1 of 2 items
 * changed`), anything else its short form.
 */
export function changedValue(before: KeyValue | undefined, after: KeyValue | undefined): string {
  if (Array.isArray(before) && Array.isArray(after) && isLong(after) && before.length === after.length) {
    const n = after.filter((x, i) => JSON.stringify(x) !== JSON.stringify(before[i])).length;
    return `${n} of ${after.length} ${after.length === 1 ? 'item' : 'items'} changed`;
  }
  return shortValue(after);
}

/** A value as the JSON a read-only editor shows. */
export const jsonOf = (v: KeyValue | undefined): string => (v === undefined ? '' : JSON.stringify(v, null, 2));

/**
 * A role map's entry as a sentence (docs/2026-11-08-design-console-views.md §1: the view gives
 * the structure, the console writes the sentence): an admit is an audience
 * (`customer`) or an attribute match (`{attrs: {tier: 'enterprise'}}`).
 */
export function accessSentence(role: string, admits: KeyValue | undefined): string {
  const list = Array.isArray(admits) ? admits : admits === undefined ? [] : [admits];
  const audiences = list.filter((a): a is string => typeof a === 'string');
  const attrs = list.flatMap((a) => (a && typeof a === 'object' && !Array.isArray(a) && a.attrs && typeof a.attrs === 'object' && !Array.isArray(a.attrs)
    ? Object.entries(a.attrs).map(([k, v]) => `${k}=${String(v)}`) : []));
  const parts: string[] = [];
  if (audiences.length > 0) parts.push(`the ${joinWords(audiences)} ${audiences.length === 1 ? 'audience' : 'audiences'}`);
  if (attrs.length > 0) parts.push(`${attrs.length === 1 ? 'attribute' : 'attributes'} ${joinWords(attrs)}`);
  return parts.length > 0 ? `${role} admits ${parts.join(' and ')}` : `${role} admits no one`;
}

const joinWords = (w: string[]) => (w.length <= 1 ? (w[0] ?? '') : `${w.slice(0, -1).join(', ')} and ${w[w.length - 1]}`);

/** The minified diff of a revision against the one before (`+1 key · ~2 keys · release 0.1.0-dev.0 → 0.1.0-dev.1, 3 files`). */
export function changeLine(c: { added: number; changed: number; removed: number; release?: { from: string; to: string; files?: number }; first?: boolean }): string {
  const keys = (n: number) => `${n} ${n === 1 ? 'key' : 'keys'}`;
  if (c.first) return `the first revision · ${keys(c.added)}`;
  const parts: string[] = [];
  if (c.added) parts.push(`+${keys(c.added)}`);
  if (c.changed) parts.push(`~${keys(c.changed)}`);
  if (c.removed) parts.push(`−${keys(c.removed)}`);
  if (parts.length === 0) parts.push('no keys changed');
  const files = (n: number | undefined) => (n === undefined ? '' : `, ${n} ${n === 1 ? 'file' : 'files'}`);
  parts.push(c.release ? `release ${c.release.from} → ${c.release.to}${files(c.release.files)}` : 'release unchanged');
  return parts.join(' · ');
}
