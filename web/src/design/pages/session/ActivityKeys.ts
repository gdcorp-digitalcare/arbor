// How the Activity page names an act in a URL, a selector and a React key.
// An act's name is its served `key` (S22): opaque, unique in the session, and
// it does not move when the activity's acts do. Never parse it. It may hold
// `.` and `:` (`812.2`, `grade:abc`), and an activity's id holds `:` too
// (`<actor>:<epoch>`), so every compound form below escapes each part first
// (`enc`, below): an escaped part holds none of `#`, `:` or `,`, which makes
// the separators unambiguous.
//
//   ?activity=<id>&act=<key>         two parameters, each one value (the query encodes it)
//   ?acts=<id>#<key>,<id>#<key>      opened acts: each part escaped, `#` between, `,` between entries
//   ?peek=act:<id>:<key>             the drawer: each part escaped, `:` between
//   strip tick key  x:<id>#<key>     each part escaped, `#` between
//
// An index is never a key: a link that holds one names an act that does not
// exist, and the page shows the activity with no act selected.

// Each part is escaped by `enc` before it is joined: the characters that are a separator or that the
// location's own coding would eat (`%` among them: the router decodes a query once more than the
// URLSearchParams it feeds, so a percent-encoded part would come out decoded) become `*` and two hex digits (`*` is the one escape character URLSearchParams leaves as it is).
// An escaped part holds none of those characters, so `#`, `:` and `,` split it unambiguously.
const SPECIAL = /[*:#,%+&=?\s]/g;
const enc = (v: string) => v.replace(SPECIAL, (c) => `*${c.charCodeAt(0).toString(16).padStart(2, '0')}`);
const dec = (v: string): string | undefined => (/\*(?![0-9a-f]{2})/.test(v) ? undefined : v.replace(/\*([0-9a-f]{2})/g, (_, h: string) => String.fromCharCode(parseInt(h, 16))));

export interface ActRef { activity: string; key: string }

/** `<id>#<key>`, each part escaped (the opened acts' entry, the strip tick's tail). */
export const refOf = (activity: string, key: string) => `${enc(activity)}#${enc(key)}`;

/** The reverse of `refOf`; undefined for anything that is not exactly two escaped parts. */
export function parseRef(v: string): ActRef | undefined {
  const p = v.split('#');
  if (p.length !== 2 || !p[0] || !p[1]) return undefined;
  const activity = dec(p[0]);
  const key = dec(p[1]);
  return activity && key ? { activity, key } : undefined;
}

/** The `acts` query value: the opened acts, joined. */
export const openActsOf = (refs: readonly ActRef[]) => refs.map((r) => refOf(r.activity, r.key)).join(',');

/** The opened acts of an `acts` query value (an entry that does not parse is dropped). */
export const parseOpenActs = (v: string | null | undefined): ActRef[] =>
  (v ?? '').split(',').filter(Boolean).map(parseRef).filter((r): r is ActRef => r !== undefined);

/** The drawer's `peek` value for an act. */
export const peekValueOf = (activity: string, key: string) => `act:${enc(activity)}:${enc(key)}`;

/** The act a `peek` value names; undefined for any other peek or a malformed one. */
export function parsePeek(v: string | null | undefined): ActRef | undefined {
  if (!v?.startsWith('act:')) return undefined;
  const p = v.slice('act:'.length).split(':');
  if (p.length !== 2 || !p[0] || !p[1]) return undefined;
  const activity = dec(p[0]);
  const key = dec(p[1]);
  return activity && key ? { activity, key } : undefined;
}

/** The marble strip's keys: an activity's (`a:<id>`) and an act's (`x:<id>#<key>`). */
export const activityKey = (id: string) => `a:${enc(id)}`;
export const actKey = (id: string, key: string) => `x:${refOf(id, key)}`;
export function keyOf(k: string): { activity: string; act?: string } | undefined {
  if (k.startsWith('a:')) { const activity = dec(k.slice(2)); return activity ? { activity } : undefined; }
  if (!k.startsWith('x:')) return undefined;
  const r = parseRef(k.slice(2));
  return r ? { activity: r.activity, act: r.key } : undefined;
}

/**
 * An act row's attributes: the act's key alone in `data-act` and its activity's id alone in `data-act-in`
 * (`data-activity` stays the activity's header row's, so a header is still the one row of its activity).
 */
export const actRowAttrs = (activity: string, key: string) => ({ 'data-act-in': activity, 'data-act': key });

/** A selector for an act's row; both values escaped. */
export const actRowSelector = (activity: string, key: string) => `tr[data-act-in="${CSS.escape(activity)}"][data-act="${CSS.escape(key)}"]`;
