/*
 * The topology drawn, the kit's rewrite of the retired console's TopologyView
 * (gone 2026-11-11): a hand-rolled SVG of a TopoGraph's
 * nodes and edges at layout()'s places, on the kit's paper in its roles.
 *
 *   node     a small Panel-like box (the panel's edge on the paper; a waiting
 *            actor's edge in the warn ink, a failed one's in the bad ink):
 *            the KindMark and the ActorName (its lane's dot) on the first
 *            line, the Status under it (a retry in its place), what the
 *            agent says it is doing (else the kernel's line), then its
 *            inclusive spend and the messages a minute across its edges. The ingress a rounded box
 *            with its name. A click is the caller's (the page's drawer).
 *   group    siblings of one definition at rest, three or more (group.ts):
 *            one box, `case × 8`, its members' states, summed spend and
 *            steps; a click (or Enter) opens it, its members then drawn in a
 *            dashed frame whose head hides them again. Open groups are the
 *            caller's (`open`, the page's ?open=).
 *   edge     a cubic in the muted ink, its arrow at the end: spawns solid
 *            (a wrapped tier's a trunk and a bus, layout.ts),
 *            a subscription dashed, a peer binding dash-dot but drawn only
 *            while its binder or its edge is hovered (its box names the peers
 *            it binds on a line of its own, the stub), the ingress
 *            solid; messages between two actors nothing declares connects
 *            in the accent, dotted. A label at the curve's middle: the
 *            binding or stream it is addressed by, and its messages a minute.
 *   hover    a node and its neighbours (an edge and its ends) stay, the rest
 *            dims; a card at the pointer, on the floating paper: a node's
 *            name, kind, state, spend and messages a minute, an edge's kind,
 *            ends, what it is and its messages by kind.
 *   view     drag to pan, the wheel or the buttons to zoom, Fit to fit; the
 *            drawing fits itself until the operator moves it, and again when
 *            its shape changes. A fit never shrinks the text past FIT_MIN: a
 *            drawing larger than that opens at its top left, to be panned. The legend one quiet line under the canvas.
 *
 * Live: the layout is computed from the graph's shape alone (shapeOf: the
 * nodes and edges, not their spend, states or flows), so a tick that changes
 * only the overlay redraws the text in place: no box moves, the pan stays.
 */
import { useCallback, useEffect, useId, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent, type MouseEvent, type PointerEvent, type ReactNode } from 'react';
import { IconButton } from '../Button';
import { KindMark, kindWords } from '../KindMark';
import { Status } from '../Status';
import { Retry } from '../values/Retry';
import { Label, Text } from '../Text';
import { ActorName } from '../values/ActorName';
import { formatMoney } from '../values/format';
import { Alert, Fit, Held, Icon, Pause, ZoomIn, ZoomOut, type IconGlyph } from '../icons';
import { OUTSIDE_ID, compactList, fmtPerMinute, type EdgeKind, type TopoEdge, type TopoGraph, type TopoNode } from './graph';
import { layout, type Layout, type PlacedEdge, type PlacedGroup, type PlacedNode } from './layout';
import { shapeOf } from './fromView';
import s from './TopologyGraph.module.css';

export interface TopologyGraphProps {
  graph: TopoGraph;
  /** The canvas's accessible name. */
  label: string;
  /** A node's click (an actor's, never the ingress's): the caller opens what it opens. */
  onNodeClick?: (node: TopoNode) => void;
  /** Said where the graph has no nodes. */
  empty?: string;
  /** A group's head clicked (its key, NodeGroup.key): the caller opens or closes it; none: groups are not clickable. */
  onToggleGroup?: (key: string) => void;
}

type Hover = { type: 'node' | 'edge'; id: string; x: number; y: number } | null;
type View = { x: number; y: number; k: number };

/** The hover card's width in px: repeats --width-rail (the card's CSS width), for the side it opens to. */
const CARD_W = 240;
/** The largest a fit scales the drawing: its own size, so the boxes' text is the page's. */
const FIT_MAX = 1;
/** The smallest a fit scales it: past this the boxes' text is too small to read (cli's 40 actors fitted to 3 px). */
const FIT_MIN = 0.6;
const ZOOM_MIN = 0.15;
const ZOOM_MAX = 3;
/** An edge label's character, about, in graph units (the label is --text-2xs, 11, in the sans). */
const LABEL_CHAR = 5.6;

const NEEDS: Record<NonNullable<NonNullable<TopoNode['actor']>['needs']>, IconGlyph> = { held: Held, failed: Alert, park: Pause };
const EDGE_WORD: Record<EdgeKind, string> = { spawns: 'spawned', taps: 'subscription', fronts: 'ingress', binds: 'peer binding', flow: 'messages' };

const clip = (t: string, n: number) => (t.length > n ? `${t.slice(0, n - 1)}…` : t);

/** The canvas's size, as a ResizeObserver reads it (0 × 0 where there is none). */
function useSize() {
  const [size, setSize] = useState({ w: 0, h: 0 });
  const ro = useRef<ResizeObserver | null>(null);
  const ref = useCallback((el: HTMLDivElement | null) => {
    ro.current?.disconnect();
    ro.current = null;
    if (!el || typeof ResizeObserver === 'undefined') return;
    ro.current = new ResizeObserver(([entry]) => {
      const r = entry?.contentRect;
      if (r) setSize((cur) => (cur.w === r.width && cur.h === r.height ? cur : { w: r.width, h: r.height }));
    });
    ro.current.observe(el);
  }, []);
  return { ref, ...size };
}

/** Messages a minute across a node's edges, both ways; undefined where none carries flow. */
function perMinuteOf(graph: TopoGraph, id: string): number | undefined {
  const fl = graph.edges.filter((e) => e.flow && (e.from === id || e.to === id));
  return fl.length ? fl.reduce((t, e) => t + e.flow!.perMinute, 0) : undefined;
}

export function TopologyGraph({ graph, label, onNodeClick, empty = 'no actors', onToggleGroup }: TopologyGraphProps) {
  // the layout from the shape alone: a tick that changes only the overlay keeps every box where it is
  const shape = shapeOf(graph);
  const cache = useRef<{ shape: string; lay: Layout } | null>(null);
  if (!cache.current || cache.current.shape !== shape) cache.current = { shape, lay: layout(graph) };
  const lay = cache.current.lay;
  const nodes = useMemo(() => new Map(graph.nodes.map((n) => [n.id, n])), [graph]);
  const edges = useMemo(() => new Map(graph.edges.map((e) => [e.id, e])), [graph]);

  const { ref: sizeRef, w: cw, h: ch } = useSize();
  const box = useRef<HTMLDivElement | null>(null);
  const [view, setView] = useState<View>({ x: 0, y: 0, k: 1 });
  const [hover, setHover] = useState<Hover>(null);
  const [dragging, setDragging] = useState(false);
  const touched = useRef(false);
  const drag = useRef<{ x: number; y: number; vx: number; vy: number; moved: boolean } | null>(null);
  const suppressClick = useRef(false);
  const dots = `topo-dots-${useId().replace(/[^\w-]/g, '')}`;

  const fit = useCallback(() => {
    if (!cw || !ch || !lay.width) return;
    const k = Math.max(FIT_MIN, Math.min(FIT_MAX, (cw - 16) / lay.width, (ch - 16) / lay.height));
    // what fits is centred; what does not opens at its start, the roots in view
    const at = (room: number, size: number) => (size <= room ? (room - size) / 2 : 8);
    setView({ k, x: at(cw, lay.width * k), y: at(ch, lay.height * k) });
  }, [cw, ch, lay.width, lay.height]);

  // refit when the drawing's shape changes, or the canvas resizes before the operator moved it
  const lastShape = useRef('');
  useEffect(() => {
    if (shape !== lastShape.current) { touched.current = false; lastShape.current = shape; }
    if (!touched.current) fit();
  }, [shape, fit]);

  const zoomAt = useCallback((factor: number, mx?: number, my?: number) => {
    touched.current = true;
    setView((cur) => {
      const k = Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, cur.k * factor));
      const px = mx ?? cw / 2;
      const py = my ?? ch / 2;
      return { k, x: px - (px - cur.x) * (k / cur.k), y: py - (py - cur.y) * (k / cur.k) };
    });
  }, [cw, ch]);

  // the wheel zooms: a listener that is not passive, so the page does not scroll under it
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const r = el.getBoundingClientRect();
      zoomAt(Math.exp(-e.deltaY * 0.0015), e.clientX - r.left, e.clientY - r.top);
    };
    el.addEventListener('wheel', onWheel, { passive: false });
    return () => el.removeEventListener('wheel', onWheel);
  }, [zoomAt]);

  const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    drag.current = { x: e.clientX, y: e.clientY, vx: view.x, vy: view.y, moved: false };
  };
  const onPointerMove = (e: PointerEvent<HTMLDivElement>) => {
    const d = drag.current;
    if (!d) return;
    const dx = e.clientX - d.x;
    const dy = e.clientY - d.y;
    if (!d.moved && Math.hypot(dx, dy) < 4) return;
    if (!d.moved) { d.moved = true; e.currentTarget.setPointerCapture?.(e.pointerId); setHover(null); setDragging(true); }
    touched.current = true;
    setView((cur) => ({ ...cur, x: d.vx + dx, y: d.vy + dy }));
  };
  const onPointerUp = () => { suppressClick.current = !!drag.current?.moved; drag.current = null; setDragging(false); };

  const hoverAt = (type: 'node' | 'edge', id: string) => (e: MouseEvent) => {
    if (drag.current?.moved) return;
    const r = box.current?.getBoundingClientRect();
    setHover({ type, id, x: e.clientX - (r?.left ?? 0), y: e.clientY - (r?.top ?? 0) });
  };
  // a node in focus shows its card beside its box, as the pointer would
  const focusAt = (pn: PlacedNode) => () => setHover({ type: 'node', id: pn.node.id, x: view.x + (pn.x + pn.w) * view.k, y: view.y + pn.y * view.k });

  // what the hover keeps: a node and its neighbours, or an edge and its ends
  const lit = useMemo(() => {
    // a hover on what is no longer drawn (a group just opened under the pointer) keeps nothing lit
    if (!hover || (hover.type === 'node' ? !nodes.has(hover.id) : !edges.has(hover.id))) return null;
    const ns = new Set<string>();
    const es = new Set<string>();
    if (hover.type === 'edge') {
      const e = edges.get(hover.id);
      if (e) { es.add(e.id); ns.add(e.from); ns.add(e.to); }
    } else {
      ns.add(hover.id);
      for (const e of graph.edges) if (e.from === hover.id || e.to === hover.id) { es.add(e.id); ns.add(e.from); ns.add(e.to); }
    }
    return { nodes: ns, edges: es };
  }, [hover, graph.edges, nodes, edges]);

  const click = (n: TopoNode) => {
    if (suppressClick.current) { suppressClick.current = false; return; }
    if (n.group) onToggleGroup?.(n.group.key);
    else if (n.actor) onNodeClick?.(n);
  };
  const toggle = (key: string) => {
    if (suppressClick.current) { suppressClick.current = false; return; }
    onToggleGroup?.(key);
  };
  const setBox = (el: HTMLDivElement | null) => { box.current = el; sizeRef(el); };

  return (
    <div className={s.graph}>
      <div
        ref={setBox}
        className={s.canvas}
        data-dragging={dragging || undefined}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerLeave={() => { if (!drag.current) setHover(null); }}
      >
        {graph.nodes.length === 0 ? <span className={s.empty}><Text tone="tertiary">{empty}</Text></span> : (
          <svg className={s.svg} role="group" aria-label={label}>
            <defs>
              <pattern id={dots} width={20} height={20} patternUnits="userSpaceOnUse" patternTransform={`translate(${view.x},${view.y}) scale(${view.k})`}>
                <circle className={s.dot} cx={1} cy={1} r={0.9} />
              </pattern>
            </defs>
            <rect className={s.ground} width="100%" height="100%" fill={`url(#${dots})`} />
            <g transform={`translate(${view.x},${view.y}) scale(${view.k})`}>
              {lay.groups.map((pg) => <GroupFrame key={pg.group.id} pg={pg} onHide={onToggleGroup ? () => toggle(pg.group.id) : undefined} />)}
              {lay.edges.map((pe) => {
                const e = edges.get(pe.edge.id) ?? pe.edge;
                return <EdgeShape key={e.id} pe={pe} edge={e} dim={!!lit && !lit.edges.has(e.id)} hot={!!lit?.edges.has(e.id)} onEnter={hoverAt('edge', e.id)} onLeave={() => setHover(null)} />;
              })}
              {[...lay.nodes.values()].map((pn) => {
                const n = nodes.get(pn.node.id) ?? pn.node;
                return (
                  <NodeShape
                    key={n.id} pn={pn} node={n} perMinute={perMinuteOf(graph, n.id)} now={graph.asOf}
                    dim={!!lit && !lit.nodes.has(n.id)} hot={hover?.type === 'node' && hover.id === n.id}
                    clickable={n.group ? !!onToggleGroup : !!onNodeClick && !!n.actor}
                    onEnter={hoverAt('node', n.id)} onFocus={focusAt(pn)} onLeave={() => setHover(null)}
                    onClick={() => click(n)}
                  />
                );
              })}
            </g>
          </svg>
        )}
        {graph.nodes.length > 0 && (
          <div className={s.controls} onPointerDown={(e) => e.stopPropagation()}>
            <IconButton icon={ZoomIn} label="Zoom in" size="sm" onClick={() => zoomAt(1.25)} />
            <IconButton icon={ZoomOut} label="Zoom out" size="sm" onClick={() => zoomAt(0.8)} />
            <IconButton icon={Fit} label="Fit" size="sm" onClick={() => { touched.current = false; fit(); }} />
          </div>
        )}
        {hover && lit && <HoverCard hover={hover} graph={graph} nodes={nodes} edges={edges} cw={cw} ch={ch} />}
      </div>
      {graph.nodes.length > 0 && <Legend graph={graph} />}
    </div>
  );
}

/* ---- shapes ---- */

function NodeShape({ pn, node: n, perMinute, now, dim, hot, clickable, onEnter, onFocus, onLeave, onClick }: {
  pn: PlacedNode; node: TopoNode; perMinute?: number; now?: string; dim: boolean; hot: boolean; clickable: boolean;
  onEnter: (e: MouseEvent) => void; onFocus: () => void; onLeave: () => void; onClick: () => void;
}) {
  const { x, y, w, h } = pn;
  const a = n.actor;
  const onKey = (e: KeyboardEvent<SVGGElement>) => {
    if (!clickable) return;
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onClick(); }
  };
  const gr = n.group;
  const name = gr ? `${n.label}, ${statesWords(gr.states)}` : a ? `${n.label}, ${kindWords(a.kind, a.instanced)}, ${a.state}` : n.label;
  const stub = n.binds?.length ? <span className={s.meta}><Text size="xs" tone="secondary">binds {compactList(n.binds, 2).replace(/,/g, ', ').replace('+', ' +')}</Text></span> : null;
  return (
    <g
      className={s.node}
      data-node={n.id}
      data-kind={n.kind}
      data-tone={a?.tone}
      data-dim={dim || undefined}
      data-hot={hot || undefined}
      data-clickable={clickable || undefined}
      role={clickable ? 'button' : 'img'}
      tabIndex={clickable ? 0 : undefined}
      aria-label={clickable ? `${name}; ${gr ? 'show them' : 'open its drawer'}` : name}
      onMouseEnter={onEnter} onMouseMove={onEnter} onMouseLeave={onLeave}
      onFocus={onFocus} onBlur={onLeave}
      onClick={onClick} onKeyDown={onKey}
    >
      <rect className={s.box} x={x} y={y} width={w} height={h} rx={n.kind === 'gateway' ? h / 2 : 2} />
      <foreignObject x={x} y={y} width={w} height={h}>
        {gr ? (
          <div className={s.body}>
            <span className={s.nameLine}>
              <KindMark kind={gr.kind} />
              <Text size="sm" weight="medium">{n.label}</Text>
            </span>
            <span className={s.meta}><Text size="xs" tone="secondary">{statesWords(gr.states)}</Text></span>
            <span className={s.meta}><Text size="xs" tone="tertiary" tnum>{formatMoney(gr.inclusive)} · {gr.steps} {gr.steps === 1 ? 'step' : 'steps'}{perMinute !== undefined ? ` · ${fmtPerMinute(perMinute)}` : ''}</Text></span>
            {stub}
          </div>
        ) : a ? (
          <div className={s.body}>
            <span className={s.nameLine}>
              <KindMark kind={a.kind} instanced={a.instanced} />
              <ActorName name={n.label} lane={a.lane} emphasis={hot} />
              {a.needs && <span className={s.needs} data-needs={a.needs}><Icon icon={NEEDS[a.needs]} size="sm" /></span>}
            </span>
            {a.retry ? <Retry retry={a.retry} now={now ?? a.retry.at} size="sm" /> : <Status tone={a.tone} size="sm" pulse={a.tone === 'live'}>{a.state}</Status>}
            {/* what it says it is doing, else the kernel's line (its turn, what it waits on) */}
            {(a.says ?? a.doing) && <span className={s.meta}><Text size="xs" tone="secondary">{a.says ?? a.doing}</Text></span>}
            <span className={s.meta}>
              <Text size="xs" tone="tertiary" tnum>
                {formatMoney(a.inclusive)}{perMinute !== undefined ? ` · ${fmtPerMinute(perMinute)}` : ''}
              </Text>
            </span>
            {stub}
          </div>
        ) : (
          <div className={s.body} data-centred>
            <Label>{n.gatewayKind ?? n.kind}</Label>
            <Text size="sm" mono>{n.label.replace(/^ingress /, '')}</Text>
          </div>
        )}
      </foreignObject>
    </g>
  );
}

/** A group's members' states in words: `8 closed`, `5 closed · 3 idle`. */
const statesWords = (states: [string, number][]) => states.map(([w, c]) => `${c} ${w}`).join(' · ');

/** An opened group: a dashed frame around its members, its head the way to fold them back. */
function GroupFrame({ pg, onHide }: { pg: PlacedGroup; onHide?: () => void }) {
  const onKey = (e: KeyboardEvent<SVGGElement>) => {
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onHide?.(); }
  };
  return (
    <g className={s.frame} data-group={pg.group.id}>
      <rect className={s.frameBox} x={pg.x} y={pg.y} width={pg.w} height={pg.h} rx={4} />
      {onHide ? (
        <g className={s.frameHead} role="button" tabIndex={0} aria-label={`Hide ${pg.group.label}`} onClick={onHide} onKeyDown={onKey} onPointerDown={(e) => e.stopPropagation()}>
          <text className={s.frameLabel} x={pg.x + 8} y={pg.y + 12}>{pg.group.label} · hide</text>
        </g>
      ) : <text className={s.frameLabel} x={pg.x + 8} y={pg.y + 12}>{pg.group.label}</text>}
    </g>
  );
}

function EdgeShape({ pe, edge: e, dim, hot, onEnter, onLeave }: { pe: PlacedEdge; edge: TopoEdge; dim: boolean; hot: boolean; onEnter: (e: MouseEvent) => void; onLeave: () => void }) {
  const { x, y, dx, dy } = pe.end;
  // an arrowhead: its tip on the end point, its base 7 back along the end's direction
  const bx = x - dx * 7;
  const by = y - dy * 7;
  const head = `${x},${y} ${bx - dy * 3.5},${by + dx * 3.5} ${bx + dy * 3.5},${by - dx * 3.5}`;
  const full = [e.label ? clip(e.label, 28) : '', ...e.badges, e.flow ? fmtPerMinute(e.flow.perMinute) : ''].filter(Boolean).join(' · ');
  // a label longer than its edge would sit on the boxes: such an edge says it in its hover card instead
  const start = /^M([\d.-]+),([\d.-]+)/.exec(pe.path);
  const chord = start ? Math.hypot(x - Number(start[1]), y - Number(start[2])) : Infinity;
  const text = full.length * LABEL_CHAR + 16 <= chord ? full : '';
  return (
    <g className={s.edge} data-edge={e.id} data-kind={e.kind} data-active={e.active || undefined} data-dim={dim || undefined} data-hot={hot || undefined} onMouseEnter={onEnter} onMouseMove={onEnter} onMouseLeave={onLeave}>
      <path className={s.line} d={pe.path} />
      <polygon className={s.head} points={head} />
      <path className={s.hit} d={pe.path} />
      {text && <text className={s.edgeLabel} x={pe.labelX} y={pe.labelY + 3.5} textAnchor="middle">{text}</text>}
    </g>
  );
}

/* ---- the hover card ---- */

const nameOf = (nodes: Map<string, TopoNode>, id: string) => (id === OUTSIDE_ID ? 'the outside' : nodes.get(id)?.label ?? id);

function HoverCard({ hover, graph, nodes, edges, cw, ch }: { hover: NonNullable<Hover>; graph: TopoGraph; nodes: Map<string, TopoNode>; edges: Map<string, TopoEdge>; cw: number; ch: number }) {
  // the card opens away from the nearer edges: left of the pointer where the right has no room, above it in the lower half
  const left = hover.x + 14 + CARD_W > cw && hover.x > CARD_W;
  const up = ch > 0 && hover.y > ch / 2;
  const place = ({ '--card-x': `${left ? hover.x - 14 : hover.x + 14}px`, '--card-y': `${up ? hover.y - 12 : hover.y + 12}px` }) as CSSProperties;
  let body: ReactNode = null;
  if (hover.type === 'edge') {
    const e = edges.get(hover.id);
    if (!e) return null;
    body = (
      <>
        <span className={s.cardHead}>
          <Label>{EDGE_WORD[e.kind]}</Label>
          <Text size="sm" weight="medium">{nameOf(nodes, e.from)} → {nameOf(nodes, e.to)}</Text>
        </span>
        {e.detail && <Text size="xs" tone="secondary">{e.detail}</Text>}
        {e.flow && (
          <>
            <Text size="xs" tnum>{e.flow.count} {e.flow.count === 1 ? 'message' : 'messages'} · {fmtPerMinute(e.flow.perMinute)}</Text>
            <ul className={s.cardList}>
              {e.flow.kinds.map((k) => (
                <li key={`${k.from}>${k.to}:${k.kind}`}><Text size="xs" tone="tertiary" tnum><Text size="xs" mono tone="secondary">{k.kind}</Text> {nameOf(nodes, k.from)} → {nameOf(nodes, k.to)}: {k.count}</Text></li>
              ))}
            </ul>
          </>
        )}
      </>
    );
  } else {
    const n = nodes.get(hover.id);
    if (!n) return null;
    body = <NodeCard node={n} graph={graph} nodes={nodes} />;
  }
  return (
    <div className={s.card} style={place} data-side={left ? 'left' : 'right'} data-up={up || undefined} role="tooltip">
      {body}
    </div>
  );
}

function NodeCard({ node: n, graph, nodes }: { node: TopoNode; graph: TopoGraph; nodes: Map<string, TopoNode> }) {
  const a = n.actor;
  const perMinute = perMinuteOf(graph, n.id);
  if (n.group) {
    const gr = n.group;
    const parent = graph.edges.filter((e) => e.kind === 'spawns' && e.to === n.id).map((e) => nameOf(nodes, e.from));
    return (
      <>
        <span className={s.cardHead}><KindMark kind={gr.kind} /><Text size="sm" weight="medium">{n.label}</Text></span>
        <Text size="xs" tone="secondary">{gr.members.length} {kindWords(gr.kind, false)}s of {gr.definition}{gr.name !== gr.definition ? ` named ${gr.name}` : ''}{parent.length ? `, spawned by ${parent.join(', ')}` : ''}</Text>
        <dl className={s.facts}>
          <dt><Label>States</Label></dt><dd><Text size="xs">{statesWords(gr.states)}</Text></dd>
          <dt><Label>Spend</Label></dt><dd><Text size="xs" tnum>{formatMoney(gr.inclusive)} inclusive</Text></dd>
          <dt><Label>Steps</Label></dt><dd><Text size="xs" tnum>{gr.steps}</Text></dd>
          {n.binds?.length ? <><dt><Label>Binds</Label></dt><dd><Text size="xs">{n.binds.join(', ')}</Text></dd></> : null}
        </dl>
        <Text size="xs" tone="tertiary">click to show them</Text>
      </>
    );
  }
  const messages = graph.edges.filter((e) => e.flow && (e.from === n.id || e.to === n.id)).reduce((t, e) => t + e.flow!.count, 0);
  const spawnedBy = graph.edges.filter((e) => e.kind === 'spawns' && e.to === n.id).map((e) => nameOf(nodes, e.from));
  const spawns = graph.edges.filter((e) => e.kind === 'spawns' && e.from === n.id).map((e) => nameOf(nodes, e.to));
  if (!a) {
    const fronts = graph.edges.filter((e) => e.kind === 'fronts' && e.from === n.id).map((e) => nameOf(nodes, e.to));
    return (
      <>
        <span className={s.cardHead}><Label>{n.gatewayKind ?? n.kind}</Label><Text size="sm" weight="medium" mono>{n.label.replace(/^ingress /, '')}</Text></span>
        {fronts.length > 0 && <Text size="xs" tone="secondary">addresses {fronts.join(', ')}</Text>}
        {perMinute !== undefined && <Text size="xs" tnum>{messages} {messages === 1 ? 'message' : 'messages'} · {fmtPerMinute(perMinute)}</Text>}
      </>
    );
  }
  return (
    <>
      <span className={s.cardHead}>
        <KindMark kind={a.kind} instanced={a.instanced} />
        <ActorName name={n.label} lane={a.lane} emphasis />
        <Text size="xs" tone="tertiary">{kindWords(a.kind, a.instanced)}{n.entry ? ', the entry' : ''}</Text>
      </span>
      <span className={s.cardState}>
        {a.retry ? <Retry retry={a.retry} now={graph.asOf ?? a.retry.at} size="sm" /> : <Status tone={a.tone} size="sm" pulse={a.tone === 'live'}>{a.state}</Status>}
        {/* what it says it is doing, then the kernel's line (its turn, what it waits on) */}
        {a.says && <Text size="xs" tone="secondary">{a.says}</Text>}
        {a.doing && <Text size="xs" tone={a.says ? 'tertiary' : 'secondary'}>{a.doing}</Text>}
      </span>
      <dl className={s.facts}>
        {a.retry && <><dt><Label>Retry</Label></dt><dd><Text size="xs">{a.retry.reason}</Text></dd></>}
        <dt><Label>Spend</Label></dt><dd><Text size="xs" tnum>{formatMoney(a.own)} own · {formatMoney(a.inclusive)} inclusive</Text></dd>
        <dt><Label>Steps</Label></dt><dd><Text size="xs" tnum>{a.steps}</Text></dd>
        <dt><Label>Messages</Label></dt><dd><Text size="xs" tnum>{perMinute === undefined ? 'none' : `${messages} · ${fmtPerMinute(perMinute)}`}</Text></dd>
        {n.binds?.length ? <><dt><Label>Binds</Label></dt><dd><Text size="xs">{n.binds.join(', ')}</Text></dd></> : null}
        {spawnedBy.length > 0 && <><dt><Label>Parent</Label></dt><dd><Text size="xs">{spawnedBy.join(', ')}</Text></dd></>}
        {spawns.length > 0 && <><dt><Label>Children</Label></dt><dd><Text size="xs">{spawns.join(', ')}</Text></dd></>}
      </dl>
      <Text size="xs" tone="tertiary">click to open its drawer</Text>
    </>
  );
}

/* ---- the legend: one quiet line ---- */

function Swatch({ kind }: { kind: EdgeKind }) {
  return (
    <svg className={s.swatch} viewBox="0 0 24 8" aria-hidden="true" data-kind={kind}>
      <path className={s.swatchLine} d="M1,4 L17,4" />
      <polygon className={s.swatchHead} points="23,4 17,1 17,7" />
    </svg>
  );
}

function Legend({ graph }: { graph: TopoGraph }) {
  const has = (k: EdgeKind) => graph.edges.some((e) => e.kind === k);
  const items: [EdgeKind, string][] = [
    ['spawns', 'spawned'],
    ...(has('taps') ? [['taps', 'subscribes'] as [EdgeKind, string]] : []),
    ...(has('binds') ? [['binds', 'peer binding, drawn on hover'] as [EdgeKind, string]] : []),
    ...(has('fronts') ? [['fronts', 'ingress'] as [EdgeKind, string]] : []),
    ...(has('flow') ? [['flow', 'messages nothing declares'] as [EdgeKind, string]] : []),
  ];
  return (
    <p className={s.legend}>
      {items.map(([k, word]) => <span key={k} className={s.legendItem}><Swatch kind={k} /><Text size="xs" tone="tertiary">{word}</Text></span>)}
      {graph.edges.some((e) => e.flow) && <span className={s.legendItem}><Text size="xs" tone="tertiary">n/min: messages a minute since the session opened</Text></span>}
      <span className={s.legendItem}><Text size="xs" tone="tertiary">drag to pan · scroll to zoom</Text></span>
    </p>
  );
}
