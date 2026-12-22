// The Ledger's view as the page draws it: the lane graph's lanes, pips and
// edges (graph/LaneGraph.tsx). Pure, so the
// tests read what the page draws.
import type { GraphEdge, GraphLane, GraphPip, PipMark } from '../../graph/LaneGraph';
import type { LedgerStepRead as LedgerStep, SessionLedgerRead as SessionLedgerView } from '../../data/ledgerViews';
import { callsOf, summaryOf } from './LedgerWords';

/** A step's weight on its pip: a failure, a held call, a tool call; else a plain dot. */
export function pipMarkOf(r: LedgerStep): PipMark | undefined {
  if (r.marks.some((m) => m.kind === 'failed')) return 'failed';
  if (r.marks.some((m) => m.kind === 'held') || callsOf(r).some((c) => c.state === 'held')) return 'held';
  if (callsOf(r).length > 0) return 'tool';
  return undefined;
}

/** A step in words, for its pip and its row's open button: `step 20, lookup-order: called lookup_order (held)`. */
export const stepWords = (r: LedgerStep) => `step ${r.step}, ${r.actor}: ${summaryOf(r)}`;

/**
 * The lane graph of the view's rows: an actor a lane (from the step that
 * spawned it to the one it closed at), a pip a shown step, a branch a spawn, a
 * merge a close back into its parent, a message an edge from the step that
 * sent it to the step that consumed it (a spawn's first message is the branch
 * itself), and a send no loaded step consumed yet a pending edge to its lane.
 */
export function graphOf(view: SessionLedgerView, shown: readonly LedgerStep[]): { lanes: GraphLane[]; pips: GraphPip[]; edges: GraphEdge[] } {
  const names = new Set(view.actors.map((a) => a.name));
  const lanes = view.actors.map((a): GraphLane => ({
    id: a.name, name: a.name, colour: a.lane,
    ...(a.from > 0 ? { from: a.from } : {}),
    ...(a.closedAt !== undefined ? { until: a.closedAt } : {}),
  }));
  const pips = shown.map((r): GraphPip => ({ key: r.step, lane: r.actor, label: stepWords(r), ...(pipMarkOf(r) ? { mark: pipMarkOf(r)! } : {}) }));
  const edges: GraphEdge[] = [];
  const byStep = new Map(view.rows.map((r) => [r.step, r]));
  for (const r of view.rows) {
    for (const m of r.sent) {
      if (m.to === null || !names.has(m.to) || m.to === r.actor) continue;
      if (m.spawn) { edges.push({ kind: 'spawn', from: { lane: r.actor, key: r.step }, to: { lane: m.to, key: r.step } }); continue; }
      const consumed = view.rows.some((x) => x.actor === m.to && x.consumed.some((c) => c.fromStep === r.step));
      if (!consumed) edges.push({ kind: 'pending', from: { lane: r.actor, key: r.step }, to: { lane: m.to, key: r.step } });
    }
    for (const c of r.consumed) {
      if (c.from === null || c.fromStep === undefined || !names.has(c.from) || c.from === r.actor) continue;
      // a spawn's message is the child's first: the branch draws it
      if (byStep.get(c.fromStep)?.sent.some((m) => m.spawn && m.to === r.actor)) continue;
      edges.push({ kind: 'message', from: { lane: c.from, key: c.fromStep }, to: { lane: r.actor, key: r.step } });
    }
    const me = view.actors.find((a) => a.name === r.actor);
    if (me?.closedAt === r.step && me.parent && names.has(me.parent)) edges.push({ kind: 'merge', from: { lane: r.actor, key: r.step }, to: { lane: me.parent, key: r.step } });
  }
  return { lanes, pips, edges };
}
