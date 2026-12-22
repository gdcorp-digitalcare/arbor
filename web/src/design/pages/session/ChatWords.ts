// The Chat's words and its board's state, apart from the page so a test reads
// them alone: a tile as a token in the URL (?tiles=root:front,actor:triage),
// the default board, a tile's title, and the sentence of a quiet line.
import type { ChatItem, SessionChatView } from '../../data/chatViews';

/**
 * A tile:
 *   root     a conversation tile: an exposed root, posted to as whoever the
 *            console is (on a development node, the identity it acts as)
 *   actor    an actor tile: its inbox and outbox side by side (the card's two columns)
 *   inbox, outbox   one side of an actor alone
 */
export type Tile =
  | { kind: 'root'; name: string }
  | { kind: 'actor' | 'inbox' | 'outbox'; name: string };

export const TILE_KINDS = ['root', 'actor', 'inbox', 'outbox'] as const;

/** A tile's token: `root:front`, `actor:triage`. */
export function tokenOf(t: Tile): string {
  return `${t.kind}:${t.name}`;
}

/** The board when the URL names none: one conversation tile per exposed root (the card's default). */
export const defaultTiles = (view: Pick<SessionChatView, 'roots'>): Tile[] => view.roots.map((r) => ({ kind: 'root', name: r.name }));

/** The URL's value for an empty board (an absent key is the default board). */
export const NO_TILES = 'none';

/**
 * The board in the URL: each token that names what the view has (a root for a
 * conversation, an actor for the rest), in order; the rest dropped. Absent: the default board.
 */
export function parseTiles(raw: string | null, view: Pick<SessionChatView, 'roots' | 'actors'>): Tile[] {
  if (raw === null) return defaultTiles(view);
  if (raw === NO_TILES) return [];
  const out: Tile[] = [];
  for (const token of raw.split(',')) {
    const [kind, name] = token.split(':');
    if (!name) continue;
    if (kind === 'root' && view.roots.some((r) => r.name === name)) {
      out.push({ kind, name });
    } else if ((kind === 'actor' || kind === 'inbox' || kind === 'outbox') && view.actors.some((a) => a.name === name)) {
      out.push({ kind, name });
    }
  }
  return out;
}

/** The board as the URL's value: null when it is the default (the key is left out), `none` when empty. */
export function serializeTiles(tiles: readonly Tile[], view: Pick<SessionChatView, 'roots'>): string | null {
  const s = tiles.map(tokenOf).join(',');
  if (s === defaultTiles(view).map(tokenOf).join(',')) return null;
  return s === '' ? NO_TILES : s;
}

/** A tile's kind in words, the header's: `root conversation`, `inbox and outbox of triage`. */
export function tileWords(t: Tile): string {
  switch (t.kind) {
    case 'root': return 'root conversation';
    case 'actor': return `inbox and outbox of ${t.name}`;
    case 'inbox': return `inbox of ${t.name}`;
    case 'outbox': return `outbox of ${t.name}`;
  }
}

/**
 * A quiet line's sentence (a call, a held call, a refusal, a failure, a join or
 * a leave). In an actor's own stream (`own`) its calls drop its name: the
 * tile's head already says whose they are.
 */
export function quietWords(it: ChatItem, own = false): string {
  const who = it.speaker ? `${it.speaker.participant} (${it.speaker.role})` : it.from ?? 'someone';
  switch (it.what) {
    case 'call': return own ? `called ${it.tool}` : `${it.from} called ${it.tool}`;
    case 'held':
      if (it.hold) return `waiting to connect ${it.hold.connection}: ${it.from} asked to call ${it.tool}`;
      // the runtime asks, not the tool: the call was in flight when its node restarted
      if (it.interrupted) return `interrupted by a restart: ${it.from}'s call to ${it.tool} waits on a person to say whether to run it again`;
      return `waiting on approval: ${it.from} asked to call ${it.tool}`;
    case 'refused': return `${who} was turned away: ${it.detail ?? 'refused at the door'}`;
    case 'failed': return `failed: ${it.detail ?? 'the turn crashed'}`;
    case 'joined': return `${it.speaker?.participant ?? 'someone'} joined as ${it.speaker?.role ?? 'a participant'}`;
    case 'left': return `${it.speaker?.participant ?? 'someone'} left`;
    default: return it.kind;
  }
}

/** Whether an item is a quiet line rather than something said. */
export const isQuiet = (it: ChatItem) => it.what !== 'said' && it.what !== 'reply' && it.what !== 'message';

/**
 * A payload without a text, in one line of words: an object's keys with their
 * values (`request: "support", from: "front"`), anything else as JSON; cut short.
 */
export function payloadLine(payload: unknown, max = 96): string {
  const s = payload !== null && typeof payload === 'object' && !Array.isArray(payload)
    ? Object.entries(payload as Record<string, unknown>).map(([k, v]) => `${k}: ${JSON.stringify(v)}`).join(', ') || '{}'
    : JSON.stringify(payload ?? null) ?? 'null';
  return s.length > max ? `${s.slice(0, max - 1)}…` : s;
}

/** The audiences the node reserves (domain.Audience.Reserved): no development token is minted for one. */
const RESERVED_AUDIENCES = new Set(['anonymous', 'service', 'authenticated']);

/**
 * The audience "Join as" mints for a role, from what the role admits: the
 * first that a development token can carry. Not an admit with attributes
 * (words with a space: a token carries an audience alone), and not a reserved
 * audience, which the node refuses to mint (`not a development token`): a
 * role that admits `anonymous, customer, service` is joined as `customer`.
 */
export const joinAudience = (admits: readonly string[]): string | undefined =>
  admits.find((a) => !a.includes(' ') && !RESERVED_AUDIENCES.has(a));
