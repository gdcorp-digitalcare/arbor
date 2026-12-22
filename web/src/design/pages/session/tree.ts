// The session's tree as its pages read it: the actors in reading order with
// what a TreeBranch needs, and the tally line (`5 actors · 1 running · …`).
// Shared by the Overview's mini topology and the Topology page, so the two
// say the same thing in the same words.
import type { StatusTone } from '../..';

/** A row of the tree: its node, its depth (0 a root), whether it is its siblings' last, and for each ancestor below the root whether a later sibling of that ancestor follows (its line runs on). */
export type TreeRow<T> = { node: T; depth: number; last: boolean; ancestors: boolean[] };

/** The tree in reading order: each root, then its children under it. */
export function inTreeOrder<T extends { name: string; parent?: string }>(nodes: readonly T[]): TreeRow<T>[] {
  const out: TreeRow<T>[] = [];
  const walk = (parent: string | undefined, depth: number, trail: boolean[]) => {
    const kids = nodes.filter((n) => n.parent === parent);
    kids.forEach((n, i) => {
      const last = i === kids.length - 1;
      out.push({ node: n, depth, last, ancestors: trail });
      // a root's children carry no ancestor column; below them, each level adds whether this node has a later sibling
      walk(n.name, depth + 1, depth === 0 ? [] : [...trail, !last]);
    });
  };
  walk(undefined, 0, []);
  return out;
}

/** A state's tone in the tally's words. The neutral tone holds idle, closing and closed alike, so it is told by its state. */
export const TONE_WORD: Record<Exclude<StatusTone, 'neutral'>, string> = { live: 'running', warn: 'waiting', bad: 'failed', ok: 'done' };

const tallyWord = (n: { tone: StatusTone; state: string }) => n.tone === 'neutral' ? n.state.toLowerCase() : TONE_WORD[n.tone];

/** The tally: how many actors, then how many in each state, in the order they first appear (`5 actors · 1 running · 1 idle · 1 closed …`). */
export function tallyLine(nodes: readonly { tone: StatusTone; state: string; parent?: string }[], opts: { roots?: boolean } = {}): string {
  const counts = nodes.reduce<Map<string, number>>((m, n) => m.set(tallyWord(n), (m.get(tallyWord(n)) ?? 0) + 1), new Map());
  const roots = nodes.filter((n) => n.parent === undefined).length;
  // the roots count after the actors where the page asks for it (the Topology's, which has no Actors card)
  const rootsPart = opts.roots ? ` · ${roots} ${roots === 1 ? 'root' : 'roots'}` : '';
  return `${nodes.length} ${nodes.length === 1 ? 'actor' : 'actors'}${rootsPart}${Array.from(counts, ([w, c]) => ` · ${c} ${w}`).join('')}`;
}

/** How many actors are in a tone. */
export const countOf = (nodes: readonly { tone: StatusTone }[], tone: StatusTone) => nodes.filter((n) => n.tone === tone).length;
