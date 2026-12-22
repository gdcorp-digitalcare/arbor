/*
 * A session's Ledger (docs/2026-11-07-design-console-pages.md §3.8.5): the literal record of the
 * session, every step in the order it was committed, each with what it
 * recorded (the account is the Activity page's, the node's own sentences;
 * this page is the commit order). Question: what exactly did each step
 * commit? It reads view/ledger a page at a time from now backwards
 * (LedgerPages; its rows carry their content in short), from the current
 * source; a step's drawer reads that step's commit, its model call's exchange
 * and, on its Trace tab, the turn's trace.
 *
 * The layout is the Sessions page's (owner, 2026-11-12, the dense table): a
 * narrow band at the content's left beside the rows, in one scroll box with
 * them. No strip above them (the owner, 2026-11-12: the lane graph, the
 * commit tree view, "tells a better story"; the marble strip is the Activity
 * page's).
 *
 *   head        the session's (SessionHead.tsx), `Session · Ledger`, then the
 *               page's intro (PageIntro): what the ledger is
 *   filters     one row: by actor (chips), by kind (all, calls, messages,
 *               state), needs me only, a step-number jump, the count in words
 *               (`steps 78–119 of 119`). In the URL (?actor=, ?kind=, ?needs=),
 *               so a link keeps them
 *   the band    the lane graph (graph/LaneGraph.tsx, LedgerDrawings.graphOf),
 *               one SVG at the rows' left in their scroll box; its pips sit on
 *               the rows' measured lines, so an opened row moves the pips
 *               under it and the lanes run straight through it
 *   the rows    the table (LedgerTable.tsx): one line a step, a row opened in
 *               place to its full record and its ways on (?expand=<n>,<n>);
 *               grade windows a line above their first shown step. The box
 *               opens at its end, so *now* is above the fold; *Load earlier
 *               steps* at its top (and on a scroll to the top), the reader's
 *               place kept as the steps arrive above it. Under the box a line
 *               only when the session ended or its stream is reconnecting
 *   new steps   held (held.ts; the owner, 2026-11-12: "nothing happens in
 *               the UI until you click that button"): a read with newer steps
 *               or a changed step redraws nothing (rows, graph,
 *               counts, scroll); the indicator over the box's foot
 *               (NewerPill, an overlay that takes no room) says `3 new
 *               steps`, `1 step updated`, and its click shows them all at
 *               once and scrolls to the end. The reader's own acts show the
 *               live read: the first, a filter, earlier pages, a link or jump
 *               to a step past the snapshot
 *   Follow      ?follow=on, off by default, the switch at the filters' end:
 *               a `tail -f`, every read drawn as it arrives with the box
 *               pinned to its end in the same frame; a scroll away from the
 *               end, any click in the box (a row, the newest's too, a pip, a
 *               link or button in a row), focus moving into it, or a step
 *               selected turns it off
 *   selection   ?at=<n>: a pip, a branch, a row or the step jump
 *               selects; the rows scroll to it and mark it, the graph rings
 *               its pip; a link here with ?at= to a step the loaded ones do not
 *               hold reads the page that holds it, in one read (around_step),
 *               and shows that page: Load earlier steps and Load later steps go
 *               on from it; the newest page joins once the loaded steps reach it
 *               (the Activity's, the turn page's and the step page's way
 *               here). Hovering or focusing a
 *               row lights its pip and its lane; hovering a pip lights its row.
 *               The graph is one tab stop: the arrows move between its pips,
 *               Enter selects
 *   peek        ?peek=step:<n>: the step's drawer (LedgerStep.tsx), from an
 *               opened row's *commit*
 *   the step page   ?step=<n>: the step whole, its turn and the Ledger its parents
 *   the turn page   /ledger/turns/{actor}/{epoch} (LedgerTurn.tsx)
 *
 * What the marks mean, in one place:
 *   the graph   a lane an actor in its lane colour while it lives; a pip a
 *               step, a dot plain, a square a tool call, a triangle a held
 *               call (the hazard's ink), a diamond a failure (the cardinal); a
 *               solid curve a spawn or a close; a dashed curve a message from
 *               the step that sent it to the step that consumed it, a dashed
 *               line ending in an open ring one not yet consumed
 *   the table   a call's tool in the hazard's ink while held, the cardinal when
 *               it failed; the marks column's icons (held, failed, parked, cap,
 *               acted for), each named
 *
 * Responsive (container queries on the page's root and on the table):
 *   1440  Follow at the filters' row's end; the band (about 120 for five actors: lanes 20 apart
 *         up to six, compressed past six to keep that width down to 10 apart
 *         at twelve; past twelve the band grows and the box scrolls sideways)
 *         and every column (the table about 1030)
 *   1024  the band; the table about 620, so the model, state, turn, time and
 *         cost columns go (they are in the opened record)
 *   768   as 1024 (the shell's rail collapses, so the table keeps its width)
 *   390   the filters collapse to a Filters button (a drawer, ?peek=filters),
 *         Follow beside it;
 *         the band hides behind a Graph toggle beside it (?graph=shown; shown,
 *         it pushes the table into the box's sideways scroll); the
 *         table keeps the step, the actor, what it sent and its marks
 */
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import {
  ActorName, Button, Drawer, DrawerBody, DrawerFoot, DrawerHead, PageIntro, Segmented, Status, Switch, Text, TextInput,
} from '../..';
import { Filter, Search } from '../../icons';
import { useQueryState } from '../../console/query';
import { LaneGraph, type GraphRow } from '../../graph/LaneGraph';
import type { LedgerActor, SessionLedgerRead as SessionLedgerView } from '../../data/ledgerViews';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { SessionHead } from './SessionHead';
import { StepPage, StepPeek } from './LedgerStep';
import { useLedgerPages, type LedgerPages } from './LedgerPages';
import { LedgerTable } from './LedgerTable';
import { graphOf } from './LedgerDrawings';
import { GROUPS, filterCount, matches, type KindGroup, type LedgerFilter } from './LedgerWords';
import { counted, useFollow, useHeld, usePinned } from './held';
import { NewerPill } from './NewerPill';
import { AsOf } from './AsOf';
import s from './Ledger.module.css';

export const LEDGER_INTRO = 'The ledger is the literal record of this session: every step each actor committed, in commit order, with what it consumed, called, sent and saved. For the same session told as sentences, read its Activity.';

export function Ledger({ app, id }: { app: string; id: string }) {
  const url = useQueryState();
  const q = useLedgerPages(app, id, targetOf(url.get('step'), url.get('at'), url.get(PEEK)));
  if (q.pending) return <ViewLoading what="the session's ledger" />;
  if (!q.pages) return <ViewFailed what="The session's ledger" error={q.error} source={q.source} />;
  return <LedgerBody view={q.pages.view} pages={q.pages} />;
}

const PEEK = 'peek';
const PEEK_STEP = 'step:';
const PEEK_FILTERS = 'filters';
/** The steps open in place: ?expand=4,20. */
export const EXPAND = 'expand';
const GRAPH = 'graph';

/** The filter in the URL: ?actor=front,triage&kind=calls&needs=1. */
function filterOf(q: ReturnType<typeof useQueryState>, actors: readonly LedgerActor[]): LedgerFilter {
  const names = new Set(actors.map((a) => a.name));
  const kind = q.get('kind');
  return {
    actors: (q.get('actor') ?? '').split(',').filter((n) => names.has(n)),
    group: GROUPS.some((g) => g.value === kind) ? (kind as KindGroup) : 'all',
    needsMe: q.get('needs') === '1',
  };
}

const stepParam = (v: string | null) => (v !== null && /^\d+$/.test(v) ? Number(v) : undefined);

/** The step the URL names: its page (?step=), else the selected (?at=), else the opened peek's. */
const targetOf = (page: string | null, at: string | null, peek: string | null) =>
  stepParam(page) ?? stepParam(at) ?? (peek?.startsWith(PEEK_STEP) ? stepParam(peek.slice(PEEK_STEP.length)) : undefined);

/** The steps open in place, as the URL holds them, and the toggle of one (which selects it too). */
export function useExpanded() {
  const q = useQueryState();
  const expanded = new Set((q.get(EXPAND) ?? '').split(',').filter((x) => /^\d+$/.test(x)).map(Number));
  const toggle = (step: number, also: Record<string, string> = {}) => {
    const next = new Set(expanded);
    if (next.has(step)) next.delete(step); else next.add(step);
    q.set({ ...also, [EXPAND]: next.size > 0 ? [...next].sort((a, b) => a - b).join(',') : null }, { replace: true });
  };
  return { expanded, toggle };
}

export function LedgerBody({ view, pages }: { view: SessionLedgerView; pages?: LedgerPages }) {
  const q = useQueryState();
  const page = stepParam(q.get('step'));
  if (page !== undefined) return <StepPage view={view} step={page} reading={pages?.loading ?? false} />;
  return <Timeline live={view} pages={pages} />;
}

/**
 * What the live read holds that the snapshot does not: its steps after the
 * snapshot's last, and the snapshot's steps it holds changed (an answer, a
 * result arriving), in words: `3 new steps`, `3 new steps, 1 updated`,
 * `1 step updated`; none when the rows are the same.
 */
export function ledgerNewer(shown: Pick<SessionLedgerView, 'rows'>, live: Pick<SessionLedgerView, 'rows'>): string | undefined {
  const last = shown.rows[shown.rows.length - 1]?.step ?? 0;
  const before = new Map(shown.rows.map((r) => [r.step, JSON.stringify(r)]));
  const added = live.rows.filter((r) => r.step > last).length;
  const updated = live.rows.filter((r) => before.has(r.step) && before.get(r.step) !== JSON.stringify(r)).length;
  if (added === 0 && updated === 0) return undefined;
  if (added === 0) return `${counted(updated, 'step', 'steps')} updated`;
  return `${counted(added, 'new step', 'new steps')}${updated > 0 ? `, ${updated} updated` : ''}`;
}

/** The loaded steps in words: `all 36 steps`, `steps 78–119 of 119`. */
function countWords(view: SessionLedgerView): string {
  const first = view.rows[0]?.step;
  const last = view.rows[view.rows.length - 1]?.step;
  const total = view.steps.count;
  if (first === undefined || last === undefined) return total > 0 ? `none of ${total} steps loaded` : 'no steps yet';
  if (first === 1 && last >= total) return `all ${total} ${total === 1 ? 'step' : 'steps'}`;
  return `steps ${first}–${last} of ${total}`;
}

/** The filter as the URL holds it, its setter (in place, so Back leaves the page) and how many loaded rows match it (none: no filter set). */
function useLedgerFilter(view: SessionLedgerView) {
  const q = useQueryState();
  const filter = filterOf(q, view.actors);
  const setFilter = (f: LedgerFilter) => q.set({
    actor: f.actors.length > 0 ? f.actors.join(',') : null,
    kind: f.group === 'all' ? null : f.group,
    needs: f.needsMe ? '1' : null,
  }, { replace: true });
  const shown = filterCount(filter) > 0 ? view.rows.filter((r) => matches(r, filter)).length : undefined;
  return { filter, setFilter, shown };
}

/** A collapsed row's height where nothing is laid out (a test): the rows are one fixed height. */
const UNLAID_ROW = 28;

/**
 * Where each step's row sits in the table, in CSS pixels from its wrapper's
 * top, for the lane graph: the row's top and bottom and its middle. Measured
 * after layout and again whenever the table changes size; where nothing is
 * laid out, a fixed row height in list order.
 */
function useRowGeometry(list: RefObject<HTMLDivElement | null>, key: string): { rows: GraphRow[]; height: number } {
  const [geo, setGeo] = useState<{ rows: GraphRow[]; height: number }>({ rows: [], height: 0 });
  useLayoutEffect(() => {
    const el = list.current;
    if (!el) return;
    const measure = () => {
      const base = el.getBoundingClientRect();
      const lines = Array.from(el.querySelectorAll<HTMLElement>('[data-step]'));
      let rows: GraphRow[];
      let height: number;
      if (base.height === 0) {
        rows = lines.map((l, i) => ({ key: Number(l.dataset.step), top: i * UNLAID_ROW, y: i * UNLAID_ROW + UNLAID_ROW / 2, bottom: (i + 1) * UNLAID_ROW }));
        height = lines.length * UNLAID_ROW;
      } else {
        rows = lines.map((l) => {
          const r = l.getBoundingClientRect();
          return { key: Number(l.dataset.step), top: r.top - base.top, y: r.top - base.top + r.height / 2, bottom: r.bottom - base.top };
        });
        height = base.height;
      }
      setGeo((g) => (JSON.stringify(g) === JSON.stringify({ rows, height }) ? g : { rows, height }));
    };
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [key]);
  return geo;
}

function Timeline({ live, pages }: { live: SessionLedgerView; pages?: LedgerPages }) {
  const q = useQueryState();
  const peek = q.get(PEEK);
  const peekedStep = peek?.startsWith(PEEK_STEP) ? stepParam(peek.slice(PEEK_STEP.length)) : undefined;
  const selected = stepParam(q.get('at'));
  const { follow, set: setFollow, suspend, listProps } = useFollow();
  // the snapshot: taken again by the reader alone (the pill, Follow, a filter, earlier pages, a link to a step past it)
  const target = selected ?? peekedStep;
  const held = useHeld(live, {
    reset: [live.head.app, live.head.id, live.rows[0]?.step ?? '', pages?.laterReads ?? 0, q.get('actor') ?? '', q.get('kind') ?? '', q.get('needs') ?? ''].join('|'),
    follow,
    wants: (shown, now) => target !== undefined && !shown.rows.some((r) => r.step === target) && now.rows.some((r) => r.step === target),
    newer: ledgerNewer,
  });
  const view = held.shown;
  const { filter, setFilter, shown } = useLedgerFilter(view);
  const peeked = peekedStep !== undefined ? view.rows.find((r) => r.step === peekedStep) : undefined;
  const [focus, setFocus] = useState<{ step: number; n: number } | undefined>(selected !== undefined ? { step: selected, n: 0 } : undefined);
  const [hovered, setHovered] = useState<number | undefined>(undefined);
  const { expanded, toggle } = useExpanded();
  const graphShown = q.get(GRAPH) === 'shown';

  const select = (step: number) => {
    suspend();
    q.set({ at: String(step) }, { replace: true });
    setFocus((f) => ({ step, n: (f?.n ?? 0) + 1 }));
    if (peek === PEEK_FILTERS) q.close(PEEK);
  };

  const rows = view.rows.filter((r) => matches(r, filter) || r.step === selected);
  const { box, onScroll } = useStepsBox(view, pages, focus, rows.length, { follow, applied: held.applied, away: () => setFollow(false) });
  const list = useRef<HTMLDivElement>(null);
  const geo = useRowGeometry(list, `${rows.map((r) => r.step).join(',')}|${[...expanded].join(',')}`);
  const graph = graphOf(view, rows);
  const filters = <Filters view={view} filter={filter} shown={shown} onChange={setFilter} onJump={select} />;

  return (
    <div className={s.page}>
      <SessionHead head={view.head} labels={view.labels} page="Ledger" plate="session.ledger" />
      <PageIntro>{LEDGER_INTRO}</PageIntro>
      <div className={s.filterBar}>
        <div className={s.filtersInline}>{filters}</div>
        <div className={s.filtersButton}>
          <Button size="sm" icon={Filter} onClick={() => q.set({ [PEEK]: PEEK_FILTERS })}>
            {filterCount(filter) > 0 ? `Filters · ${filterCount(filter)}` : 'Filters'}
          </Button>
          <Button size="sm" aria-pressed={graphShown} onClick={() => q.set({ [GRAPH]: graphShown ? null : 'shown' }, { replace: true })}>Graph</Button>
          <Text size="xs" tone="tertiary" tnum>{countWords(view)}</Text>
          <AsOf view={view} />
        </div>
        <span className={s.follow}>
          <Switch checked={follow} onChange={setFollow}
            label={<Text size="sm" title="Show new steps as they arrive and keep the newest in view; a click or a scroll in the list turns it off">Follow</Text>} />
        </span>
      </div>
      {pages?.missing !== undefined && <Text as="p" size="xs" tone="tertiary">The ledger holds no step {pages.missing}.</Text>}
      <section className={s.timeline} aria-label="Timeline">
        <div className={s.boxWrap}>
          <div className={s.box} ref={box} onScroll={onScroll} data-scroll {...listProps}>
            <ol className={s.earlierList}><Earlier view={view} pages={pages} /></ol>
            <div className={s.track} data-graph={graphShown || undefined}>
              <div className={s.band} data-shown={graphShown || undefined}>
                <LaneGraph
                  {...graph} rows={geo.rows} height={geo.height}
                  {...(selected !== undefined ? { selected } : {})}
                  {...(hovered !== undefined ? { hovered } : {})}
                  onSelect={select} onHover={setHovered}
                  label="The lane graph: an actor a lane, a step a pip; arrow keys move between the steps, Enter selects one"
                />
              </div>
              <LedgerTable
                view={view} rows={rows} expanded={expanded} listRef={list}
                {...(selected !== undefined ? { selected } : {})}
                {...(hovered !== undefined ? { hovered } : {})}
                onToggle={(step) => toggle(step, { at: String(step) })} onHover={setHovered}
                onPeek={(n) => q.set({ [PEEK]: `${PEEK_STEP}${n}` })}
              />
            </div>
            <ol className={s.earlierList}><Later view={view} pages={pages} /></ol>
          </div>
          <NewerPill at="box" {...(held.newer ? { words: held.newer } : {})} onClick={held.apply} />
        </div>
        {!live.newer && <Tail view={live} />}
      </section>
      <Drawer open={peeked !== undefined} onClose={() => q.close(PEEK, 'tab')}>
        {peeked && <StepPeek view={view} row={peeked} />}
      </Drawer>
      <Drawer open={peek === PEEK_FILTERS} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="Filters" title="Steps" />
        <DrawerBody>{peek === PEEK_FILTERS && filters}</DrawerBody>
        <DrawerFoot label="Filter actions">
          <Button variant="primary" onClick={() => q.close(PEEK)}>Apply</Button>
          <Button variant="tertiary" disabled={filterCount(filter) === 0} onClick={() => setFilter({ actors: [], group: 'all', needsMe: false })}>Clear</Button>
        </DrawerFoot>
      </Drawer>
    </div>
  );
}

/* The filters: actors, kind, needs me only, the jump; inline above the box, in a drawer at 390. */

function Filters({ view, filter, shown, onChange, onJump }: {
  view: SessionLedgerView; filter: LedgerFilter; shown?: number; onChange: (f: LedgerFilter) => void; onJump: (step: number) => void;
}) {
  const [step, setStep] = useState('');
  const toggle = (name: string) => onChange({ ...filter, actors: filter.actors.includes(name) ? filter.actors.filter((n) => n !== name) : [...filter.actors, name] });
  const max = view.steps.count;
  return (
    <div className={s.filters} role="group" aria-label="Filters">
      <div className={s.chips} role="group" aria-label="Actors">
        {view.actors.map((a) => (
          <button key={a.name} type="button" className={s.chip} aria-pressed={filter.actors.includes(a.name)} onClick={() => toggle(a.name)}>
            <ActorName name={a.name} lane={a.lane} size="xs" />
          </button>
        ))}
      </div>
      <Segmented label="Kind" size="sm" options={GROUPS} value={filter.group} onChange={(v) => onChange({ ...filter, group: v as KindGroup })} />
      <Switch checked={filter.needsMe} onChange={(on) => onChange({ ...filter, needsMe: on })} label={<Text size="sm">Needs me only</Text>} />
      <form className={s.jumpForm} role="search" aria-label="Jump to a step" onSubmit={(e) => {
        e.preventDefault();
        const n = Number(step);
        if (Number.isInteger(n) && n >= 1 && n <= max) onJump(n);
      }}>
        <TextInput size="sm" mono icon={Search} inputMode="numeric" placeholder={`step 1–${max}`} aria-label="Step number" value={step} onChange={(e) => setStep(e.target.value.replace(/\D/g, ''))} />
      </form>
      <span className={s.shown}>
        <Text size="xs" tone="tertiary" tnum>{countWords(view)}{shown !== undefined ? ` · ${shown} ${shown === 1 ? 'matches' : 'match'}` : ''}</Text>
      </span>
    </div>
  );
}

/* The rows' box: every step, the newest at the bottom, opened at the end. */

/** How near the box's end (or its top, for reading back) counts as at it, in CSS pixels. */
const AT_END = 8;
const AT_TOP = 48;

/**
 * The rows' scroll box: opened at its end (now above the fold) or at the
 * selected step; keeping the reader's place as older steps arrive above;
 * reading back on a scroll to the top; the selected step scrolled to (the
 * focus stays where it was, so the graph's keyboard path keeps its place).
 * With Follow on, pinned to its end in the frame every read is drawn in (a
 * layout effect sets scrollTop before the browser paints; the scroll is never
 * smooth), and a scroll away from the end turns Follow off. Never moved by a
 * read otherwise: the reader's apply scrolls to the end.
 */
function useStepsBox(view: SessionLedgerView, pages: LedgerPages | undefined, focus: { step: number; n: number } | undefined, shown: number,
  live: { follow: boolean; applied: number; away: () => void }) {
  const box = useRef<HTMLDivElement>(null);
  const first = view.rows[0]?.step;
  const before = useRef<{ first?: number; height: number; top: number }>({ first, height: 0, top: 0 });
  const toEnd = () => {
    const el = box.current;
    if (el && el.scrollTop < el.scrollHeight - el.clientHeight) el.scrollTop = el.scrollHeight;
  };

  // opened at the end: now is above the fold; a link to a step opens at that step instead
  useLayoutEffect(() => {
    toEnd();
    if (focus !== undefined) {
      box.current?.querySelector<HTMLElement>(`[data-step="${focus.step}"]`)?.scrollIntoView?.({ block: 'center' });
      onScroll();
    }
  }, []);
  // older steps above: keep the reader's place
  useLayoutEffect(() => {
    const el = box.current;
    if (el && before.current.first !== undefined && first !== undefined && first < before.current.first) {
      el.scrollTop = before.current.top + (el.scrollHeight - before.current.height);
    }
    before.current = { first, height: el?.scrollHeight ?? 0, top: el?.scrollTop ?? 0 };
  }, [first]);
  useEffect(() => {
    if (!focus) return;
    box.current?.querySelector<HTMLElement>(`[data-step="${focus.step}"]`)?.scrollIntoView?.({ block: 'center' });
  }, [focus, shown]);
  usePinned(live.follow, live.applied, toEnd);

  const onScroll = () => {
    const el = box.current;
    if (!el) return;
    before.current = { ...before.current, height: el.scrollHeight, top: el.scrollTop };
    if (live.follow && el.scrollHeight - el.scrollTop - el.clientHeight > AT_END) live.away();
    if (el.scrollTop <= AT_TOP && el.scrollHeight > el.clientHeight && pages?.next && !pages.loading && !pages.failed) pages.loadEarlier();
  };
  return { box, onScroll };
}

/** The top of the rows: Load earlier steps while steps remain before the loaded ones; the session's start once they are all here. */
function Earlier({ view, pages }: { view: SessionLedgerView; pages?: LedgerPages }): ReactNode {
  const first = view.rows[0]?.step;
  if (first === undefined) return null;
  if (!pages?.next && first <= 1) return <li className={s.earlier}><Text size="xs" tone="tertiary">The session began here.</Text></li>;
  if (!pages?.next) return <li className={s.earlier}><Text size="xs" tone="tertiary">Steps 1–{first - 1} are not on this page.</Text></li>;
  // the cursor is the step the older page ends before: the steps before it are 1 to the one before
  const before = pages.next.beforeStep - 1;
  return (
    <li className={s.earlier}>
      <Button size="sm" onClick={pages.loadEarlier} disabled={pages.loading}>{pages.loading ? 'Reading earlier steps…' : 'Load earlier steps'}</Button>
      <Text size="xs" tone="tertiary" tnum>{before === 1 ? 'step 1 is' : `steps 1–${before} are`} before these</Text>
      {pages.failed && <Text size="xs" tone="bad">The read failed: {pages.failed}</Text>}
    </li>
  );
}

/**
 * The foot of the rows: Load later steps while the loaded steps do not reach
 * the newest (a page opened on a far step). Nothing where they do: the newest
 * page is then merged, and the poll and the new-steps indicator are as ever.
 */
function Later({ view, pages }: { view: SessionLedgerView; pages?: LedgerPages }): ReactNode {
  const last = view.rows[view.rows.length - 1]?.step;
  if (!pages?.later || last === undefined) return null;
  const total = view.steps.count;
  const after = last + 1;
  return (
    <li className={s.earlier}>
      <Button size="sm" onClick={pages.loadLater} disabled={pages.loadingLater}>{pages.loadingLater ? 'Reading later steps…' : 'Load later steps'}</Button>
      <Text size="xs" tone="tertiary" tnum>{after >= total ? `step ${total} is` : `steps ${after}–${total} are`} after these</Text>
      {pages.failedLater && <Text size="xs" tone="bad">The read failed: {pages.failedLater}</Text>}
    </li>
  );
}

/** The read's line under the box, only where it has something to say: the session ended, or its stream dropped. */
function Tail({ view }: { view: SessionLedgerView }): ReactNode {
  const last = view.rows[view.rows.length - 1];
  if (view.tail === 'ended') return <Text as="p" size="xs" tone="tertiary">The session has ended{last ? `; its last step was ${last.step}` : ''}.</Text>;
  if (view.tail !== 'reconnecting') return null;
  return (
    <p className={s.tail}>
      <Status tone="warn" size="sm">Reconnecting</Status>
      <Text size="xs" tone="tertiary">the reads resume when the node answers</Text>
    </p>
  );
}
