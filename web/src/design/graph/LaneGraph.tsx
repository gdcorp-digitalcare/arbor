/*
 * The lane graph: a vertical, git-like drawing of who stepped when, one SVG
 * beside a list whose rows it follows (the Ledger's band; the Activity's can
 * feed it too). Time runs down. A lane is an actor, a rule in its lane colour
 * while it lives; a pip is a step on the stepping actor's lane, its shape the
 * step's weight (a plain dot, a square for a tool call, a triangle for a held
 * call, a diamond for a failure); a spawn is a branch, a curve off the
 * parent's pip into the child's lane (the old console's commit graph drew it
 * so); a close a merge back; a message one actor sent and another consumed a
 * dashed curve from the sender's pip to the consumer's; one sent and not yet
 * consumed a dashed line to the addressee's lane ending in an open ring.
 *
 * It takes plain data, not a view: the lanes, the pips by key (a number that
 * orders them: the Ledger's step), the edges between keys, and where each
 * key's row sits in the list beside it (`rows`: its top, its pip's y and its
 * bottom, in CSS pixels from the list's top, as the caller measured them), so
 * a row that grows (expanded in place) moves the pips below it and the lanes
 * run straight through it. The graph and the list scroll together (the caller
 * puts both in one scroll box) but are separate elements.
 *
 * Interaction: a hovered or focused row (`hovered`) lights its pip and its
 * lane; a pip under the pointer says so (`onHover`), so the caller lights the
 * row; a click on a pip or a branch selects that key (`onSelect`), and the
 * selected key (`selected`) carries a ring. Keyboard: the graph is one tab
 * stop (a roving tabindex on the pips: the selected one, else the last);
 * ArrowUp and ArrowDown move between pips, Home and End to the ends, Enter or
 * Space selects. Every pip has its accessible name and a hover title.
 */
import { useRef, useState, type KeyboardEvent } from 'react';
import type { Lane } from '../values/ActorName';
import s from './LaneGraph.module.css';

/**
 * The drawing's units (a CSS pixel each): a lane's width, the margin either
 * side, a branch's drop. A lane is LANE_W wide up to six lanes; past six the
 * lanes compress to keep the band at six lanes' width, down to MIN_LANE_W
 * (twelve lanes), and past that the band grows and its box scrolls sideways.
 */
const LANE_W = 20;
const MIN_LANE_W = 10;
const BAND_LANES = 6;
const PAD = 6;
const BEND = 12;
/** A pip's radius, its marks' half-size, the selection's ring and the pointer's target. */
const PIP = 3.5;
const MARK = 4;
const RING = 7;
const HIT = 9;

export interface GraphLane {
  /** The lane's id: what pips and edges name. */
  id: string;
  /** Its words (an actor's name), for its title. */
  name: string;
  colour: Lane;
  /** The key it branched at; none: it was there before the first row. */
  from?: number;
  /** The key it ended at; none: it lives past the last row. */
  until?: number;
}

/** A step's weight on its pip: none, a plain dot. */
export type PipMark = 'tool' | 'held' | 'failed';

export interface GraphPip {
  key: number;
  lane: string;
  mark?: PipMark;
  /** Its accessible name and hover title. */
  label: string;
}

export interface GraphEdge {
  /** spawn: a branch into a new lane; merge: a close back into the parent's; message: sent and consumed; pending: sent, not yet consumed. */
  kind: 'spawn' | 'merge' | 'message' | 'pending';
  from: { lane: string; key: number };
  to: { lane: string; key: number };
}

/** Where a key's row sits in the list beside the graph, in CSS pixels from the list's top. */
export interface GraphRow {
  key: number;
  top: number;
  /** The pip's y: the middle of the row's first line. */
  y: number;
  bottom: number;
}

export interface LaneGraphProps {
  lanes: readonly GraphLane[];
  pips: readonly GraphPip[];
  edges: readonly GraphEdge[];
  /** The rows in list order, keys ascending. */
  rows: readonly GraphRow[];
  /** The list's height: the lanes that live past the last row run to it. */
  height: number;
  selected?: number;
  hovered?: number;
  onSelect?: (key: number) => void;
  onHover?: (key: number | undefined) => void;
  /** The graph's accessible name. */
  label: string;
}

/** A lane's width for so many lanes: LANE_W, compressed past six lanes, never under MIN_LANE_W. */
export const laneWidth = (lanes: number) => (lanes <= BAND_LANES ? LANE_W : Math.max(MIN_LANE_W, (BAND_LANES * LANE_W) / lanes));
/** A lane's x: its centre, for lanes `w` wide. */
const laneXOf = (i: number, w: number) => PAD + i * w + w / 2;
/** The graph's width for so many lanes. */
export const graphWidth = (lanes: number) => PAD * 2 + Math.max(1, lanes) * laneWidth(lanes);

/** A lane's run in the list: from its branch (the branch's end where a spawn drew one) or the first row, to its end or the list's foot; none when it lives in no shown row. */
export function laneSpan(lane: GraphLane, rows: readonly GraphRow[], height: number, branched: boolean): { y0: number; y1: number } | null {
  if (rows.length === 0) return null;
  const firstKey = rows[0]!.key;
  const lastKey = rows[rows.length - 1]!.key;
  let y0: number;
  if (lane.from === undefined || lane.from < firstKey) y0 = rows[0]!.top;
  else {
    const at = rows.find((r) => r.key === lane.from);
    const after = rows.find((r) => r.key > lane.from!);
    if (at) y0 = at.y + (branched ? BEND : 0);
    else if (after) y0 = after.top;
    else return null;
  }
  let y1: number;
  if (lane.until === undefined || lane.until > lastKey) y1 = lane.until === undefined ? height : rows[rows.length - 1]!.bottom;
  else if (lane.until < firstKey) return null;
  else {
    const at = rows.find((r) => r.key === lane.until);
    const after = rows.find((r) => r.key > lane.until!);
    y1 = at ? at.y : after ? after.top : rows[rows.length - 1]!.bottom;
  }
  return y1 > y0 ? { y0, y1 } : null;
}

/** A branch: off the parent's pip, over to the child's lane, down into it (git's). */
const branchPath = (x1: number, y1: number, x2: number) => `M${x1} ${y1}C${x1} ${y1 + BEND / 2} ${x2} ${y1 + BEND / 2} ${x2} ${y1 + BEND}`;
/** A merge: off the child's last pip, curving down into the parent's lane. */
const mergePath = (x1: number, y1: number, x2: number) => `M${x1} ${y1}C${x1} ${y1 + BEND / 2} ${x2} ${y1 + BEND / 2} ${x2} ${y1 + BEND}`;
/** A message: an S from the sender's pip to the consumer's, leaving and arriving upright. */
const messagePath = (x1: number, y1: number, x2: number, y2: number) => {
  const mid = (y1 + y2) / 2;
  return y1 === y2 ? `M${x1} ${y1}H${x2}` : `M${x1} ${y1}C${x1} ${mid} ${x2} ${mid} ${x2} ${y2}`;
};

/** A mark's outline at (x, y): a square, a triangle, a diamond. */
function markPath(mark: PipMark, x: number, y: number): string {
  const h = MARK;
  if (mark === 'tool') return `M${x - h + 0.5} ${y - h + 0.5}H${x + h - 0.5}V${y + h - 0.5}H${x - h + 0.5}Z`;
  if (mark === 'held') return `M${x} ${y - h - 0.5}L${x + h + 0.5} ${y + h}H${x - h - 0.5}Z`;
  return `M${x} ${y - h - 1}L${x + h + 1} ${y}L${x} ${y + h + 1}L${x - h - 1} ${y}Z`;
}

export function LaneGraph({ lanes, pips, edges, rows, height, selected, hovered, onSelect, onHover, label }: LaneGraphProps) {
  const index = new Map(lanes.map((l, i) => [l.id, i]));
  const rowOf = new Map(rows.map((r) => [r.key, r]));
  const shown = pips.filter((p) => rowOf.has(p.key) && index.has(p.lane));
  const width = graphWidth(lanes.length);
  const w = laneWidth(lanes.length);
  const laneX = (i: number) => laneXOf(i, w);
  const hotLane = shown.find((p) => p.key === hovered)?.lane;
  const pipRefs = useRef(new Map<number, SVGGElement>());
  const [roving, setRoving] = useState<number | undefined>(undefined);
  const tabKey = roving !== undefined && rowOf.has(roving) ? roving : selected !== undefined && rowOf.has(selected) ? selected : shown[shown.length - 1]?.key;
  const branched = new Set(edges.filter((e) => e.kind === 'spawn').map((e) => `${e.to.lane}:${e.to.key}`));

  const move = (e: KeyboardEvent<SVGGElement>, key: number) => {
    const at = shown.findIndex((p) => p.key === key);
    let next = at;
    if (e.key === 'ArrowDown') next = Math.min(shown.length - 1, at + 1);
    else if (e.key === 'ArrowUp') next = Math.max(0, at - 1);
    else if (e.key === 'Home') next = 0;
    else if (e.key === 'End') next = shown.length - 1;
    else if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onSelect?.(key); return; }
    else return;
    e.preventDefault();
    const k = shown[next]?.key;
    if (k === undefined) return;
    setRoving(k);
    onHover?.(k);
    pipRefs.current.get(k)?.focus();
  };

  return (
    <svg className={s.graph} width={width} height={Math.max(height, 1)} viewBox={`0 0 ${width} ${Math.max(height, 1)}`} role="group" aria-label={label}>
      {lanes.map((l, i) => {
        const span = laneSpan(l, rows, height, l.from !== undefined && branched.has(`${l.id}:${l.from}`));
        if (!span) return null;
        return (
          <line key={l.id} className={s.lane} data-lane={l.colour} data-hot={hotLane === l.id || undefined}
            x1={laneX(i)} x2={laneX(i)} y1={span.y0} y2={span.y1}>
            <title>{l.name}</title>
          </line>
        );
      })}
      {edges.map((e, i) => {
        const a = index.get(e.from.lane);
        const b = index.get(e.to.lane);
        const ra = rowOf.get(e.from.key);
        const rb = rowOf.get(e.to.key);
        if (a === undefined || b === undefined || !ra || !rb || a === b) return null;
        const colour = lanes[e.kind === 'spawn' ? b : a]!.colour;
        const d = e.kind === 'spawn' ? branchPath(laneX(a), ra.y, laneX(b))
          : e.kind === 'merge' ? mergePath(laneX(a), ra.y, laneX(b))
          : messagePath(laneX(a), ra.y, laneX(b), rb.y);
        const branch = e.kind === 'spawn' || e.kind === 'merge';
        return (
          <g key={i} className={s.edge} data-kind={e.kind} data-lane={colour}
            data-hot={hotLane !== undefined && (hotLane === e.from.lane || hotLane === e.to.lane) || undefined}
            {...(branch && onSelect ? { onClick: () => onSelect(e.from.key) } : {})}>
            {branch && <path className={s.hit} d={d} />}
            <path className={s.stroke} d={d} />
            {e.kind === 'pending' && <circle className={s.open} cx={laneX(b)} cy={rb.y} r={2.5} />}
          </g>
        );
      })}
      {shown.map((p) => {
        const i = index.get(p.lane)!;
        const r = rowOf.get(p.key)!;
        const x = laneX(i);
        const colour = lanes[i]!.colour;
        return (
          <g
            key={p.key}
            ref={(el) => { if (el) pipRefs.current.set(p.key, el); else pipRefs.current.delete(p.key); }}
            className={s.pip}
            data-lane={colour}
            data-mark={p.mark}
            data-key={p.key}
            data-selected={selected === p.key || undefined}
            data-hot={hovered === p.key || undefined}
            role="button"
            aria-label={p.label}
            aria-pressed={selected === p.key}
            tabIndex={p.key === tabKey ? 0 : -1}
            onClick={() => { setRoving(p.key); onSelect?.(p.key); }}
            onKeyDown={(e) => move(e, p.key)}
            onPointerEnter={() => onHover?.(p.key)}
            onPointerLeave={() => onHover?.(undefined)}
            onFocus={() => onHover?.(p.key)}
            onBlur={() => onHover?.(undefined)}
          >
            <title>{p.label}</title>
            <circle className={s.target} cx={x} cy={r.y} r={HIT} />
            <circle className={s.ring} cx={x} cy={r.y} r={RING} />
            {p.mark ? <path className={s.mark} d={markPath(p.mark, x, r.y)} /> : <circle className={s.dot} cx={x} cy={r.y} r={PIP} />}
          </g>
        );
      })}
    </svg>
  );
}
