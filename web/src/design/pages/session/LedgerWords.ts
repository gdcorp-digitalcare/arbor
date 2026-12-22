// The Ledger's sentences, from the view's structure (the view
// carries no summary: docs/2026-11-08-design-console-views.md §1, plain-words sources). Pure, so
// the page's tests and its stories read the same words.
import type { IconGlyph } from '../../icons';
import {
  Alert, Bound, Called, Closed, Coin, Consumed, Held, LabelSet, Pause, Refused, Remembered, Replied, Send, Spawned,
} from '../../icons';
import type { GradeWindowRead as GradeWindow, LedgerCall, LedgerStepRead as LedgerStep, StepKind, StepMark } from '../../data/ledgerViews';

/** Each step kind's symbol and word: the row's kind cell. */
export const KIND: Record<StepKind, { icon: IconGlyph; word: string }> = {
  consumed: { icon: Consumed, word: 'consumed' },
  called: { icon: Called, word: 'called' },
  held: { icon: Held, word: 'held' },
  replied: { icon: Replied, word: 'replied' },
  sent: { icon: Send, word: 'sent' },
  spawned: { icon: Spawned, word: 'spawned' },
  bound: { icon: Bound, word: 'bound' },
  remembered: { icon: Remembered, word: 'remembered' },
  parked: { icon: Pause, word: 'parked' },
  failed: { icon: Alert, word: 'failed' },
  closed: { icon: Closed, word: 'closed' },
  refused: { icon: Refused, word: 'refused' },
};

/** Each mark's symbol and word (the table's marks column, the step's head); the held, failed and park are the Overview's needs-me symbols. */
export const MARK: Record<StepMark['kind'], { icon: IconGlyph; word: string }> = {
  held: { icon: Held, word: 'held' },
  failed: { icon: Alert, word: 'failed' },
  park: { icon: Pause, word: 'parked' },
  cap: { icon: Coin, word: 'cap' },
  label: { icon: LabelSet, word: 'label set' },
  refusal: { icon: Refused, word: 'refusal' },
  spawn: { icon: Spawned, word: 'spawn' },
  close: { icon: Closed, word: 'closed' },
};

/** The calls a step recorded: the node's several, or the mock's one. */
export const callsOf = (r: Pick<LedgerStep, 'call' | 'calls'>): LedgerCall[] => r.calls ?? (r.call ? [r.call] : []);

/** A sender in words: an actor by name; a participant by theirs; the kernel's boot by none. */
const fromWords = (from: string | null, speaker?: string) => (from ?? speaker ?? undefined);

/**
 * The row's one line: what the step did, in the order it did it, joined by
 * middots: `consumed user_msg from Ana · replied`, `called lookup_order (held)`,
 * `spawned lookup-order` (the message a spawn carries is the child's first, so
 * it is not said twice), `sent child_report → front`, `failed: model returned
 * no tool call`. Replies to the outside are one `replied`, however many.
 */
export function summaryOf(r: LedgerStep): string {
  const parts: string[] = [];
  for (const c of r.consumed) {
    const who = fromWords(c.from, c.speaker);
    parts.push(`consumed ${c.kind}${who ? ` from ${who}` : ''}`);
  }
  if (r.kind === 'refused') parts.push('refused at the door');
  for (const c of callsOf(r)) parts.push(`called ${c.tool}${c.state === 'done' ? '' : ` (${c.state})`}`);
  for (const k of r.remembered ?? []) parts.push(`remembered ${k}`);
  for (const b of r.bound ?? []) parts.push(`bound ${b}`);
  let replied = false;
  const spawned = new Set(r.sent.filter((m) => m.spawn).map((m) => m.to));
  for (const m of r.sent) {
    // a spawned child's boot is the spawn's own message (the node lists it apart)
    if (!m.spawn && m.kind === 'boot' && spawned.has(m.to)) continue;
    if (m.spawn) parts.push(`spawned ${m.to}`);
    else if (m.to === null) { if (!replied) parts.push('replied'); replied = true; }
    else parts.push(`sent ${m.kind} → ${m.via ?? m.to}`);
  }
  for (const m of r.marks) {
    if (m.kind === 'failed') parts.push(`failed: ${m.detail}`);
    if (m.kind === 'close' || m.kind === 'park' || m.kind === 'cap') parts.push(m.detail);
  }
  return parts.length > 0 ? parts.join(' · ') : 'no change';
}

/** The kind filter's groups (the card's calls, messages, state). */
export type KindGroup = 'all' | 'calls' | 'messages' | 'state';
export const GROUPS: { value: KindGroup; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'calls', label: 'Calls' },
  { value: 'messages', label: 'Messages' },
  { value: 'state', label: 'State' },
];

/** Whether a step is in a kind group: a recorded call or a model call; a message in or out; a state, label or memory change. */
export function inGroup(r: LedgerStep, g: KindGroup): boolean {
  switch (g) {
    case 'calls': return callsOf(r).length > 0 || r.model !== undefined;
    case 'messages': return r.consumed.length > 0 || r.sent.length > 0;
    case 'state': return (r.changed?.length ?? 0) > 0 || r.stateChanged === true || (r.remembered?.length ?? 0) > 0 || (r.bound?.length ?? 0) > 0 || r.marks.some((m) => m.kind === 'label');
    default: return true;
  }
}

/** A step waits on a human: one of its marks is open. */
export const needsMe = (r: LedgerStep) => r.marks.some((m) => m.open);

export interface LedgerFilter {
  /** The actors shown; empty: every actor. */
  actors: readonly string[];
  group: KindGroup;
  needsMe: boolean;
}

export const NO_FILTER: LedgerFilter = { actors: [], group: 'all', needsMe: false };

export function matches(r: LedgerStep, f: LedgerFilter): boolean {
  if (f.actors.length > 0 && !f.actors.includes(r.actor)) return false;
  if (f.needsMe && !needsMe(r)) return false;
  return inGroup(r, f.group);
}

/** How many of a filter's parts are set: the Filters button's count at a phone's width. */
export const filterCount = (f: LedgerFilter) => (f.actors.length > 0 ? 1 : 0) + (f.group !== 'all' ? 1 : 0) + (f.needsMe ? 1 : 0);

/** A grade in words: `0.6, below its 0.7`. */
export function gradeWords(g: GradeWindow): string {
  const v = g.grade.toFixed(1);
  if (g.threshold === undefined) return v;
  return g.grade < g.threshold ? `${v}, below its ${g.threshold.toFixed(1)}` : v;
}
