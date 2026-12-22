import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { Text } from '../Text';
import type { Lane } from './ActorName';
import { formatClock, formatDuration } from './format';
import s from './MarbleStrip.module.css';

/*
 * A value: the marble strip, a session's span drawn as a marble diagram (as the
 * reactive-streams documentation draws a stream; the owner, 2026-11-12: "it
 * should just be a marble diagram"), one SVG the width of its frame, time from
 * left to right, a lane per actor, its name at the left in its lane colour.
 * ONE kind of line and ONE kind of mark:
 *
 *   line    an actor alive, a thin rule in its lane colour from when it first
 *           appears to when it closes (or the span's end); a short vertical bar
 *           where it closed. While the actor waits on a person the line is
 *           dashed in the waiting role, from the marble that asked to the
 *           marble that was answered (or the end)
 *   marble  something that happened at an instant (a tick), a circle on the
 *           line, all the same size: filled in the lane colour; hollow, ringed
 *           in the waiting role, where it needs a person (a held call); a
 *           failure is the marble diagram's own X, in the failure role
 *
 * Marbles closer than a marble and a hair are stacked into one, drawn as the
 * weightiest of them (a failure over a person's, a person's over the rest),
 * with their count at its right; its name lists each, and a click selects the
 * one it is drawn as. Every marble and wait has an accessible name and a hover
 * title; a click calls back with its key. A cursor marks the selected instant.
 * It takes plain data (lanes of waits and ticks, in epoch milliseconds), so any
 * page that knows its actors' instants can feed it.
 */

/** What happened at an instant: its words in a marble's name. Drawn as one of three marbles (marbleKindOf). */
export type TickKind = 'tool' | 'held' | 'spawn' | 'reply' | 'failed';
const TICK_WORD: Record<TickKind, string> = { tool: 'tool call', held: 'held call', spawn: 'spawn', reply: 'reply', failed: 'failure' };

export interface StripTick {
  /** Epoch milliseconds. */
  at: number;
  kind: TickKind;
  /** The page's own key for it, a click's (through `onSelect`). */
  key: string;
  /** Its words beyond the kind (`lookup_order`). */
  label?: string;
}

/** A wait on a person: the line dashed from one instant to another. */
export interface StripWait {
  from: number;
  to: number;
  key: string;
  label?: string;
}

export interface StripLane {
  name: string;
  colourIndex: Lane;
  waits: readonly StripWait[];
  ticks: readonly StripTick[];
  /** When the actor appears; none: the span's start. */
  from?: number;
  /** When the actor closed, as the page was told it: the line ends there on the bar. None: it lives to the span's end. */
  closedAt?: number;
}

export interface MarbleStripProps {
  lanes: readonly StripLane[];
  /** The span drawn, epoch milliseconds. */
  start: number;
  end: number;
  /** The instant the cursor marks (the selected act's). */
  cursor?: number;
  /** A click on a marble or a wait: its key. */
  onSelect?: (key: string) => void;
  /** The caption before the legend: what the strip draws. */
  caption?: ReactNode;
  /** The end's words under the axis: `now` while live; the clock otherwise. */
  endWord?: string;
}

/** A marble's look, from the tick's kind: the one kind of mark and its two variations. */
export type MarbleKind = 'event' | 'person' | 'failure';
export const marbleKindOf = (k: TickKind): MarbleKind => (k === 'failed' ? 'failure' : k === 'held' ? 'person' : 'event');
const WEIGHT: Record<MarbleKind, number> = { event: 0, person: 1, failure: 2 };

/**
 * The drawing's units, one a CSS pixel (the width is measured): the label
 * column and its gap (the axis is indented by --space-24, their sum), room at
 * the right for a count, a lane's height (a name's line at --text-2xs, a marble
 * and a hair either side), the marble's radius, the closing bar's half height,
 * a stacked marble's count's room a digit.
 */
const LABEL = 88;
const GAP = 8;
const RIGHT = 14;
const LANE_H = 20;
export const R = 4.5;
const BAR_H = 6;
export const DIGIT = 6.5;
/** The least room between two drawn marbles, or a count and the next marble. */
const MIN_GAP = 4;
/** A count's offset from its marble's edge. */
export const COUNT_AT = 1.5;
/** The width drawn before the strip is measured (and in a test, where nothing is laid out). */
const UNMEASURED = 720;

/** A name that fits the label column, in about so many characters. */
const fit = (name: string, n = 12) => (name.length > n ? `${name.slice(0, n - 1)}…` : name);
const clock = (t: number) => formatClock(new Date(t));
const countRoom = (n: number) => (n > 1 ? COUNT_AT + String(n).length * DIGIT : 0);

export function tickWords(lane: string, t: StripTick): string {
  return `${lane}: ${TICK_WORD[t.kind]} at ${clock(t.at)}${t.label ? ` (${t.label})` : ''}`;
}

/** One marble drawn: the ticks it stands for (one, or a stack), at the first one's x, drawn as the weightiest. */
export interface Marble { x: number; ticks: StripTick[]; kind: MarbleKind; shown: StripTick }

/**
 * The lane's marbles at their x: a tick a marble, but a tick that would
 * overlap the marble before it (or that marble's count) joins it, a stack.
 * Greedy from the left, so no two drawn marbles or counts touch.
 */
export function marblesOf(ticks: readonly StripTick[], x: (t: number) => number): Marble[] {
  const sorted = [...ticks].sort((p, q) => p.at - q.at);
  const out: Marble[] = [];
  for (const t of sorted) {
    const tx = x(t.at);
    const last = out[out.length - 1];
    if (last) {
      // a stack's count, as it would read with one more in it
      const n = last.ticks.length;
      const right = last.x + R + (n > 1 ? countRoom(n + 1) : 0);
      if (tx - R < right + MIN_GAP) {
        last.ticks.push(t);
        const kind = marbleKindOf(t.kind);
        if (WEIGHT[kind] > WEIGHT[last.kind]) { last.kind = kind; last.shown = t; }
        continue;
      }
    }
    out.push({ x: tx, ticks: [t], kind: marbleKindOf(t.kind), shown: t });
  }
  return out;
}

export function marbleWords(lane: string, m: Marble): string {
  if (m.ticks.length === 1) return tickWords(lane, m.ticks[0]!);
  const first = m.ticks[0]!.at;
  const last = m.ticks[m.ticks.length - 1]!.at;
  const when = clock(first) === clock(last) ? `at ${clock(first)}` : `from ${clock(first)} to ${clock(last)}`;
  return `${lane}: ${m.ticks.length} events ${when}: ${m.ticks.map((t) => tickWords(lane, t).slice(lane.length + 2)).join('; ')}`;
}

export function waitWords(lane: string, g: StripWait, endWord?: string, end?: number): string {
  const to = endWord && end !== undefined && g.to >= end ? endWord : clock(g.to);
  return `${lane} waiting on a person, ${clock(g.from)} to ${to}${g.label ? ` (${g.label})` : ''}`;
}

/** [from, to] of the line less the waits: the solid pieces, and the dashed ones. */
function pieces(from: number, to: number, waits: readonly StripWait[]): { solid: [number, number][]; dashed: StripWait[] } {
  const dashed = waits.map((g) => ({ ...g, from: Math.max(from, g.from), to: Math.min(to, g.to) })).filter((g) => g.to > g.from).sort((p, q) => p.from - q.from);
  const solid: [number, number][] = [];
  let at = from;
  for (const g of dashed) {
    if (g.from > at) solid.push([at, g.from]);
    at = Math.max(at, g.to);
  }
  if (to > at) solid.push([at, to]);
  return { solid, dashed };
}

/** The marble's shape at (cx, cy): a circle, or for a failure the X. */
function MarbleMark({ kind, cx, cy }: { kind: MarbleKind; cx: number; cy: number }) {
  if (kind === 'failure') {
    const h = R - 0.5;
    return <path className={s.marble} data-kind={kind} d={`M${cx - h} ${cy - h}L${cx + h} ${cy + h}M${cx + h} ${cy - h}L${cx - h} ${cy + h}`} />;
  }
  return <circle className={s.marble} data-kind={kind} cx={cx} cy={cy} r={kind === 'person' ? R - 0.75 : R} />;
}

export function MarbleStrip({ lanes, start, end, cursor, onSelect, caption, endWord }: MarbleStripProps) {
  const ref = useRef<HTMLDivElement>(null);
  const [measured, setMeasured] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const read = () => setMeasured(Math.round(el.clientWidth));
    read();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const width = measured > 0 ? measured : UNMEASURED;
  const x0 = LABEL + GAP;
  const plot = Math.max(1, width - x0 - RIGHT);
  const span = Math.max(1, end - start);
  const x = (t: number) => +(x0 + ((Math.min(end, Math.max(start, t)) - start) / span) * plot).toFixed(2);
  const height = Math.max(1, lanes.length) * LANE_H + 2;
  const pick = onSelect ? (key: string) => () => onSelect(key) : undefined;

  return (
    <section className={s.strip} aria-label="Core sample">
      <div className={s.head}>
        {caption !== undefined && <Text size="xs" tone="tertiary">{caption}</Text>}
        <Legend />
      </div>
      <div ref={ref} className={s.frame}>
        <svg className={s.svg} viewBox={`0 0 ${width} ${height}`} height={height} role="group" aria-label={`The session's actors over time, ${lanes.length} ${lanes.length === 1 ? 'lane' : 'lanes'}`}>
          {lanes.map((l, i) => <MarbleLane key={l.name} l={l} mid={i * LANE_H + LANE_H / 2 + 1} x={x} start={start} end={end} pick={pick} {...(endWord ? { endWord } : {})} />)}
          {cursor !== undefined && cursor >= start && cursor <= end && <line className={s.cursor} x1={x(cursor)} x2={x(cursor)} y1={0} y2={height} />}
        </svg>
      </div>
      <div className={s.axis} aria-hidden="true">
        <span className={s.from}><Text size="xs" tone="tertiary" tnum>{clock(start)}</Text></span>
        <span className={s.span}><Text size="xs" tone="tertiary" tnum>{formatDuration(end - start) ?? ''}</Text></span>
        <span className={s.to}><Text size="xs" tone="tertiary" tnum>{endWord ?? clock(end)}</Text></span>
      </div>
    </section>
  );
}

function MarbleLane({ l, mid, x, start, end, pick, endWord }: {
  l: StripLane; mid: number; x: (t: number) => number; start: number; end: number; endWord?: string;
  pick: ((key: string) => () => void) | undefined;
}) {
  const from = l.from ?? start;
  const to = Math.max(from, l.closedAt ?? end);
  const { solid, dashed } = pieces(from, to, l.waits);
  const marbles = marblesOf(l.ticks, x);
  const picks = pick ? true : undefined;
  return (
    <g className={s.laneRow} data-lane={l.colourIndex}>
      <text className={s.name} x={0} y={mid} dominantBaseline="central"><title>{l.name}</title>{fit(l.name)}</text>
      {solid.map(([f, t], j) => <line key={j} className={s.line} x1={x(f)} x2={Math.max(x(t), x(f) + 1)} y1={mid} y2={mid} />)}
      {solid.length === 0 && dashed.length === 0 && <line className={s.line} x1={x(from)} x2={x(from) + 1} y1={mid} y2={mid} />}
      {dashed.map((g, j) => {
        const words = waitWords(l.name, g, endWord, end);
        return (
          <g key={`w${j}`} className={s.waitAt} data-pick={picks} role="img" aria-label={words} onClick={pick?.(g.key)}>
            <title>{words}</title>
            <rect className={s.target} x={x(g.from)} y={mid - R} width={Math.max(2, x(g.to) - x(g.from))} height={R * 2} />
            <line className={s.wait} x1={x(g.from)} x2={Math.max(x(g.to), x(g.from) + 1)} y1={mid} y2={mid} />
          </g>
        );
      })}
      {l.closedAt !== undefined && <line className={s.done} data-done="" x1={x(to)} x2={x(to)} y1={mid - BAR_H} y2={mid + BAR_H}><title>{`${l.name} closed at ${clock(to)}`}</title></line>}
      {marbles.map((m, j) => {
        const words = marbleWords(l.name, m);
        const n = m.ticks.length;
        return (
          <g key={j} className={s.marbleAt} data-pick={picks} data-stack={n > 1 ? n : undefined} role="img" aria-label={words} onClick={pick?.(m.shown.key)}>
            <title>{words}</title>
            <rect className={s.target} x={m.x - R - 1} y={mid - R - 2} width={R * 2 + 2 + countRoom(n)} height={R * 2 + 4} />
            <MarbleMark kind={m.kind} cx={m.x} cy={mid} />
            {n > 1 && (
              <>
                {/* the line stops under the count, so the digit is read clear of it */}
                <rect className={s.countBg} x={m.x + R + 0.5} y={mid - 2} width={countRoom(n)} height={4} />
                <text className={s.count} x={m.x + R + COUNT_AT} y={mid} dominantBaseline="central">{n}</text>
              </>
            )}
          </g>
        );
      })}
    </g>
  );
}

/** The legend, ONE short line: a marble, the hollow one, the X, the dashed wait, the closing bar. */
function Legend() {
  const item = (key: string, mark: ReactNode, word: string) => (
    <span key={key} className={s.item} role="listitem">
      <svg className={s.swatch} viewBox="0 0 12 12" aria-hidden="true">{mark}</svg>
      <Text size="xs" tone="secondary">{word}</Text>
    </span>
  );
  return (
    <span className={s.legend} role="list" aria-label="Legend">
      {item('event', <circle className={s.marble} data-kind="event" cx={6} cy={6} r={R} />, 'event')}
      {item('person', <circle className={s.marble} data-kind="person" cx={6} cy={6} r={R - 0.75} />, 'needs a person')}
      {item('failure', <MarbleMark kind="failure" cx={6} cy={6} />, 'failed')}
      {item('wait', <line className={s.wait} x1={0} x2={12} y1={6} y2={6} />, 'waiting')}
      {item('done', <line className={s.done} x1={6} x2={6} y1={0} y2={12} />, 'closed')}
    </span>
  );
}
