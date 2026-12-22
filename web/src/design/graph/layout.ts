// The topology's layout, first copied from the retired console's
// (features/topology/layout.ts, gone 2026-11-11). A pure layered layout for a topology graph (≤ ~25 nodes, so no library):
//
//   row 0   gateways, each above the root it fronts
//   row 1   the main roots, the entry in the middle
//   row 2+  templates by spawn depth, each placed once under its first
//           parent (a tidy tree: a parent centered over its children's span)
//   rail    observer roots (wiretap or supervisor) in a column to the right,
//           each aligned to its first tap source's row, with whatever only
//           it spawns beneath it
//   bottom  templates nothing spawns, then the synthetic `forest` node
//
// A parent with more than WRAP_AT children (cli's market day: a desk with 16) wraps them into rows of WRAP_COLS
// under it, its spawn edges one trunk down the grid's middle gap and a bus over each row with a drop to each
// child, so they never bundle; more than LEAF_GRID_AT roots with nothing under them sit in a grid of their own
// right of the trees, so eight roots do not make one wide band.
//
// Edges are cubic Béziers between the facing sides of their endpoints, with
// a bend for parallel edges and a loop for a self-spawn; a label sits at the
// curve's midpoint. Everything is in graph units; the view pans and zooms.
import type { TopoEdge, TopoGraph, TopoGroup, TopoNode } from './graph';

export const NODE_W = 196;
const LINE = 15;
const PAD_Y = 9;
const H_GAP = 28;
const V_GAP = 56;
const RAIL_GAP = 96;
const RAIL_V_GAP = 28;
const MARGIN = 24;
const GROUP_PAD = 8;
/** The most children a parent draws in one row; past it they wrap. */
export const WRAP_AT = 6;
/** A wrapped tier's columns: even, so the trunk runs down the middle gap. */
const WRAP_COLS = 4;
/** The most roots with nothing under them the roots' row takes; past it they sit in a grid. */
const LEAF_GRID_AT = 3;

export interface Box { x: number; y: number; w: number; h: number }
export interface PlacedNode extends Box { node: TopoNode }
export interface PlacedEdge { edge: TopoEdge; path: string; labelX: number; labelY: number; /** the end point and its unit direction, for the arrowhead */ end: { x: number; y: number; dx: number; dy: number } }
export interface PlacedGroup extends Box { group: TopoGroup }
export interface Layout { nodes: Map<string, PlacedNode>; edges: PlacedEdge[]; groups: PlacedGroup[]; width: number; height: number }

/** The text lines a node box holds; the view renders them in this order. */
export function nodeLines(n: TopoNode): number {
  // a group: its name, its members' states, their spend and steps; then the peers it binds
  if (n.kind === 'group') return 3 + (n.binds?.length ? 1 : 0);
  let lines = 2; // label, then the kind/modules subtitle
  if (n.kind === 'template' || n.kind === 'root' || n.kind === 'supervisor') {
    if (n.wake || n.supervisorMode) lines++;
    if (n.notes.length) lines++;
    if (n.admittedRoles?.length) lines++;
  }
  if (n.live) lines++;
  if (n.live && (n.live.spentMicros !== undefined || n.live.summary)) lines++; // the actor view's spend and state
  if (n.binds?.length) lines++; // the peers it binds, the stub line
  return lines;
}
export const nodeHeight = (n: TopoNode) => PAD_Y * 2 + nodeLines(n) * LINE;

type Tree = { id: string; kids: Tree[]; width: number; height: number; rowH: number; grid?: { cols: number; cellW: number; rowHs: number[]; blockHs: number[] } };


export function layout(g: TopoGraph): Layout {
  const byId = new Map(g.nodes.map((n) => [n.id, n]));
  const size = (id: string) => ({ w: NODE_W, h: nodeHeight(byId.get(id)!) });
  const placed = new Map<string, PlacedNode>();
  const put = (id: string, x: number, y: number) => { const s = size(id); placed.set(id, { node: byId.get(id)!, x, y, w: s.w, h: s.h }); };

  const spawnKids = new Map<string, string[]>();
  for (const e of g.edges) if (e.kind === 'spawns') spawnKids.set(e.from, [...(spawnKids.get(e.from) ?? []), e.to]);

  const roots = g.nodes.filter((n) => n.root);
  const railRoots = roots.filter((n) => n.observer);
  const mainRoots = roots.filter((n) => !n.observer);
  // the entry in the middle of the main roots, the others alternating around it
  const entryIdx = mainRoots.findIndex((n) => n.entry);
  if (entryIdx > 0) {
    const [entry] = mainRoots.splice(entryIdx, 1);
    const left: TopoNode[] = [];
    const right: TopoNode[] = [];
    mainRoots.forEach((n, i) => (i % 2 === 0 ? right : left).push(n));
    mainRoots.splice(0, mainRoots.length, ...left.reverse(), entry!, ...right);
  } else if (entryIdx === 0 && mainRoots.length > 2) {
    const [entry, ...rest] = mainRoots;
    const left: TopoNode[] = [];
    const right: TopoNode[] = [];
    rest.forEach((n, i) => (i % 2 === 0 ? right : left).push(n));
    mainRoots.splice(0, mainRoots.length, ...left.reverse(), entry!, ...right);
  }

  // Each template is placed once: under the first parent a breadth-first walk
  // from the main roots (then the rail roots) reaches it from.
  const owner = new Set<string>(roots.map((n) => n.id));
  const buildTrees = (starts: TopoNode[]): Tree[] => {
    const trees = starts.map((n): Tree => ({ id: n.id, kids: [], width: 0, height: 0, rowH: 0 }));
    let frontier = trees;
    while (frontier.length) {
      const next: Tree[] = [];
      for (const t of frontier) {
        for (const k of spawnKids.get(t.id) ?? []) {
          if (owner.has(k) || !byId.has(k)) continue;
          owner.add(k);
          const kt: Tree = { id: k, kids: [], width: 0, height: 0, rowH: 0 };
          t.kids.push(kt);
          next.push(kt);
        }
      }
      frontier = next;
    }
    return trees;
  };
  const mainTrees = buildTrees(mainRoots);
  const railTrees = buildTrees(railRoots);

  // the spawn edges of a wrapped tier, by `from>to`: routed as a trunk, a bus and a drop once everything is placed
  const wrapped = new Set<string>();
  // a tree's block: its node over its children, a row of them or, past WRAP_AT, a grid; rowH is its row's height
  const measure = (t: Tree, rowH: number): number => {
    t.rowH = rowH;
    t.grid = undefined;
    if (!t.kids.length) { t.width = NODE_W; t.height = rowH; return t.width; }
    if (t.kids.length <= WRAP_AT) {
      const kidRowH = Math.max(...t.kids.map((k) => size(k.id).h));
      const kidsW = t.kids.reduce((sum, k) => sum + measure(k, kidRowH), 0) + H_GAP * (t.kids.length - 1);
      t.width = Math.max(NODE_W, kidsW);
      t.height = rowH + V_GAP + Math.max(...t.kids.map((k) => k.height));
      return t.width;
    }
    const cols = WRAP_COLS;
    const rowHs: number[] = [];
    const blockHs: number[] = [];
    for (let r = 0; r * cols < t.kids.length; r++) {
      const row = t.kids.slice(r * cols, (r + 1) * cols);
      rowHs.push(Math.max(...row.map((k) => size(k.id).h)));
      row.forEach((k) => measure(k, rowHs[r]!));
      blockHs.push(Math.max(...row.map((k) => k.height)));
    }
    const cellW = Math.max(...t.kids.map((k) => k.width));
    t.grid = { cols, cellW, rowHs, blockHs };
    t.width = Math.max(NODE_W, cols * cellW + (cols - 1) * H_GAP);
    t.height = rowH + V_GAP + blockHs.reduce((a, b) => a + b, 0) + V_GAP * (blockHs.length - 1);
    return t.width;
  };
  // place a measured tree in [left, left + width), its node's top at top
  const placeTree = (t: Tree, left: number, top: number) => {
    const cx = left + t.width / 2;
    put(t.id, cx - NODE_W / 2, top);
    const kidTop = top + t.rowH + V_GAP;
    if (!t.grid) {
      const kidsW = t.kids.reduce((sum, k) => sum + k.width, 0) + H_GAP * Math.max(0, t.kids.length - 1);
      let x = left + (t.width - kidsW) / 2;
      for (const k of t.kids) { placeTree(k, x, kidTop); x += k.width + H_GAP; }
      return;
    }
    const { cols, cellW, blockHs } = t.grid;
    const gridLeft = cx - (cols * cellW + (cols - 1) * H_GAP) / 2;
    let rowTop = kidTop;
    blockHs.forEach((bh, r) => {
      t.kids.slice(r * cols, (r + 1) * cols).forEach((k, c) => {
        const cellLeft = gridLeft + c * (cellW + H_GAP);
        placeTree(k, cellLeft + (cellW - k.width) / 2, rowTop);
        wrapped.add(`${t.id}>${k.id}`);
      });
      rowTop += bh + V_GAP;
    });
  };

  // row 0 gateways, then the roots' row
  const gateways = g.nodes.filter((n) => n.kind === 'gateway');
  const gatewayH = gateways.reduce((m, n) => Math.max(m, size(n.id).h), 0);
  const rootsTop = gatewayH ? gatewayH + V_GAP : 0;
  const rowTop = (d: number) => (d === 0 ? 0 : rootsTop);

  // roots with nothing under them, past LEAF_GRID_AT, leave the row for a grid right of the trees
  const leaves = mainTrees.filter((t) => !t.kids.length && !byId.get(t.id)!.entry);
  const gridded = leaves.length > LEAF_GRID_AT ? new Set(leaves.map((t) => t.id)) : new Set<string>();
  const rowTrees = mainTrees.filter((t) => !gridded.has(t.id));
  const rootRowH = Math.max(0, ...mainTrees.map((t) => size(t.id).h));
  let x = 0;
  let mainBottom = rootsTop;
  for (const t of rowTrees) { measure(t, rootRowH); placeTree(t, x, rootsTop); x += t.width + H_GAP; mainBottom = Math.max(mainBottom, rootsTop + t.height + V_GAP); }
  if (gridded.size) {
    const cols = Math.min(WRAP_COLS, Math.ceil(gridded.size / 2));
    const left = rowTrees.length ? x - H_GAP + RAIL_GAP : 0;
    let top = rootsTop;
    const rows = leaves.length / cols;
    for (let r = 0; r < rows; r++) {
      const row = leaves.slice(r * cols, (r + 1) * cols);
      const h = Math.max(...row.map((t) => size(t.id).h));
      row.forEach((t, c) => { measure(t, h); placeTree(t, left + c * (NODE_W + H_GAP), top); });
      top += h + RAIL_V_GAP;
    }
    x = left + cols * (NODE_W + H_GAP);
    mainBottom = Math.max(mainBottom, top - RAIL_V_GAP + V_GAP);
  }
  let mainRight = Math.max(0, x - H_GAP);

  // templates nothing reaches: a row of their own under the main block
  const orphans = g.nodes.filter((n) => n.kind === 'template' && !owner.has(n.id));
  let bottom = mainBottom;
  if (orphans.length) {
    const h = Math.max(...orphans.map((n) => size(n.id).h));
    orphans.forEach((n, i) => put(n.id, i * (NODE_W + H_GAP), bottom));
    mainRight = Math.max(mainRight, orphans.length * (NODE_W + H_GAP) - H_GAP);
    bottom += h + V_GAP;
  }

  // the rail: each observer's block aligned to its first source's row, stacked without overlap
  const railX = mainRight + (mainTrees.length || orphans.length ? RAIL_GAP : 0);
  let railFree = rowTop(1);
  let railRight = railX;
  for (const t of railTrees) {
    measure(t, size(t.id).h);
    const firstTap = g.edges.find((e) => e.kind === 'taps' && e.from === t.id);
    const src = firstTap ? placed.get(firstTap.to) : undefined;
    const want = src ? src.y : rowTop(1);
    const top = Math.max(want, railFree);
    placeTree(t, railX, top);
    railFree = top + t.height + RAIL_V_GAP;
    railRight = Math.max(railRight, railX + t.width);
    bottom = Math.max(bottom, top + t.height + V_GAP);
  }

  // gateways above the roots they front; a sweep keeps the row from overlapping
  const want = gateways.map((n) => {
    const e = g.edges.find((ed) => ed.kind === 'fronts' && ed.from === n.id);
    const target = e ? placed.get(e.to) : undefined;
    return { id: n.id, cx: target ? target.x + target.w / 2 : -Infinity };
  });
  // gateways of the same root spread around its center
  const sameTarget = new Map<number, string[]>();
  for (const w of want) sameTarget.set(w.cx, [...(sameTarget.get(w.cx) ?? []), w.id]);
  for (const ids of sameTarget.values()) {
    ids.forEach((id, i) => { const w = want.find((v) => v.id === id)!; if (isFinite(w.cx)) w.cx += (i - (ids.length - 1) / 2) * (NODE_W + H_GAP); });
  }
  want.sort((a, b) => a.cx - b.cx);
  let gx = -Infinity;
  for (const w of want) {
    const left = Math.max(isFinite(w.cx) ? w.cx - NODE_W / 2 : 0, gx);
    put(w.id, left, rowTop(0));
    gx = left + NODE_W + H_GAP;
  }

  // the forest: bottom center of the whole drawing
  const forest = g.nodes.find((n) => n.kind === 'forest');
  if (forest) {
    const xs = [...placed.values()];
    const minX = Math.min(0, ...xs.map((p) => p.x));
    const maxX = Math.max(railRight, mainRight, ...xs.map((p) => p.x + p.w));
    put(forest.id, (minX + maxX) / 2 - NODE_W / 2, Math.max(bottom, ...xs.map((p) => p.y + p.h + V_GAP)));
  }

  // normalize to a margin
  const all = [...placed.values()];
  const minX = Math.min(...all.map((p) => p.x), 0);
  const minY = Math.min(...all.map((p) => p.y), 0);
  for (const p of all) { p.x += MARGIN - minX; p.y += MARGIN - minY; }

  // a group's frame holds its members and what each spawned under it
  const under = (id: string, seen = new Set<string>()): string[] => {
    if (seen.has(id)) return [];
    seen.add(id);
    return [id, ...(spawnKids.get(id) ?? []).flatMap((k) => under(k, seen))];
  };
  const groups: PlacedGroup[] = g.groups.flatMap((gr) => {
    const ms = gr.members.flatMap((m) => under(m)).map((m) => placed.get(m)).filter((p): p is PlacedNode => !!p);
    if (ms.length < 1) return [];
    const x0 = Math.min(...ms.map((p) => p.x)) - GROUP_PAD;
    const y0 = Math.min(...ms.map((p) => p.y)) - GROUP_PAD - 12;
    const x1 = Math.max(...ms.map((p) => p.x + p.w)) + GROUP_PAD;
    const y1 = Math.max(...ms.map((p) => p.y + p.h)) + GROUP_PAD;
    return [{ group: gr, x: x0, y: y0, w: x1 - x0, h: y1 - y0 }];
  });

  const edges = routeEdges(g.edges, placed, wrapped);
  const width = Math.max(0, ...all.map((p) => p.x + p.w), ...groups.map((b) => b.x + b.w)) + MARGIN;
  const height = Math.max(0, ...all.map((p) => p.y + p.h), ...groups.map((b) => b.y + b.h)) + MARGIN;
  return { nodes: placed, edges, groups, width, height };
}

const f = (n: number) => Math.round(n * 10) / 10;

/** Cubic Béziers between the facing sides of the endpoints; parallel edges between one pair bend apart. */
function routeEdges(edges: TopoEdge[], placed: Map<string, PlacedNode>, wrapped: ReadonlySet<string>): PlacedEdge[] {
  const pairCount = new Map<string, number>();
  const pairKey = (e: TopoEdge) => [e.from, e.to].sort().join('|');
  for (const e of edges) pairCount.set(pairKey(e), (pairCount.get(pairKey(e)) ?? 0) + 1);
  const pairSeen = new Map<string, number>();
  const out: PlacedEdge[] = [];
  for (const e of edges) {
    const a = placed.get(e.from);
    const b = placed.get(e.to);
    if (!a || !b) continue;
    if (e.kind === 'spawns' && wrapped.has(`${e.from}>${e.to}`)) {
      // a wrapped tier: the trunk down the grid's middle gap (under the parent's middle), the row's bus, the drop
      const cx = a.x + a.w / 2;
      const kx = b.x + b.w / 2;
      const bus = b.y - V_GAP / 2;
      out.push({ edge: e, path: `M${f(cx)},${f(a.y + a.h)} V${f(bus)} H${f(kx)} V${f(b.y)}`, labelX: kx, labelY: (bus + b.y) / 2, end: { x: kx, y: b.y, dx: 0, dy: 1 } });
      continue;
    }
    const k = pairKey(e);
    const i = pairSeen.get(k) ?? 0;
    pairSeen.set(k, i + 1);
    const bend = (i - ((pairCount.get(k) ?? 1) - 1) / 2) * 28;

    if (a === b) { // a self-spawn: a loop off the right side
      const x = a.x + a.w;
      const y0 = a.y + a.h * 0.3;
      const y1 = a.y + a.h * 0.7;
      out.push({ edge: e, path: `M${f(x)},${f(y0)} C${f(x + 48)},${f(y0 - 18)} ${f(x + 48)},${f(y1 + 18)} ${f(x)},${f(y1)}`, labelX: x + 40, labelY: (y0 + y1) / 2, end: { x, y: y1, dx: -1, dy: 0 } });
      continue;
    }

    let p0: [number, number]; let p3: [number, number]; let d0: [number, number]; let d3: [number, number];
    if (b.y >= a.y + a.h - 1) { // below: bottom -> top
      p0 = [a.x + a.w / 2, a.y + a.h]; p3 = [b.x + b.w / 2, b.y]; d0 = [0, 1]; d3 = [0, -1];
    } else if (b.y + b.h <= a.y + 1) { // above: top -> bottom
      p0 = [a.x + a.w / 2, a.y]; p3 = [b.x + b.w / 2, b.y + b.h]; d0 = [0, -1]; d3 = [0, 1];
    } else if (b.x >= a.x) { // overlapping rows, to the right
      p0 = [a.x + a.w, a.y + a.h / 2]; p3 = [b.x, b.y + b.h / 2]; d0 = [1, 0]; d3 = [-1, 0];
    } else { // overlapping rows, to the left
      p0 = [a.x, a.y + a.h / 2]; p3 = [b.x + b.w, b.y + b.h / 2]; d0 = [-1, 0]; d3 = [1, 0];
    }
    const dist = Math.hypot(p3[0] - p0[0], p3[1] - p0[1]);
    const reach = Math.max(30, Math.min(140, dist * 0.45));
    // the bend pushes both control points sideways, perpendicular to the chord; the
    // normal is the pair's, not the edge's (the kit's fix: the old one flipped with the
    // edge's direction, so two edges a → b and b → a bent to the same side and crossed)
    const flip = e.from < e.to ? 1 : -1;
    const nx = dist ? (-(p3[1] - p0[1]) / dist) * flip : 0;
    const ny = dist ? ((p3[0] - p0[0]) / dist) * flip : 0;
    const p1: [number, number] = [p0[0] + d0[0] * reach + nx * bend, p0[1] + d0[1] * reach + ny * bend];
    const p2: [number, number] = [p3[0] + d3[0] * reach + nx * bend, p3[1] + d3[1] * reach + ny * bend];
    const path = `M${f(p0[0])},${f(p0[1])} C${f(p1[0])},${f(p1[1])} ${f(p2[0])},${f(p2[1])} ${f(p3[0])},${f(p3[1])}`;
    // B(1/2) = (P0 + 3P1 + 3P2 + P3) / 8
    const labelX = (p0[0] + 3 * p1[0] + 3 * p2[0] + p3[0]) / 8;
    const labelY = (p0[1] + 3 * p1[1] + 3 * p2[1] + p3[1]) / 8;
    out.push({ edge: e, path, labelX, labelY, end: { x: p3[0], y: p3[1], dx: -d3[0], dy: -d3[1] } });
  }
  return out;
}

/** True when two boxes overlap (touching edges do not count). */
export const overlaps = (a: Box, b: Box) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
