/*
 * The Ledger's steps as a table (the Ledger's and a turn's page): one line a
 * step in commit order, real columns, in the manner of a log explorer's. Mono
 * for ids, numbers and times, tabular numerals, small-capital heads that stay
 * at the top of the rows' box, hairline rules between rows; no chip inside a
 * text column (the marks have a column of their own). A collapsed row is one
 * fixed height (one line, nothing wraps), so the lane graph's pips sit on it.
 *
 *   open       a button (aria-expanded, named by the step in words) that opens
 *              the step in place: its record in full, a line a slot
 *              (LedgerRecord's), and its ways on: the step's page, its turn's
 *              page, its commit and model exchange (the step's drawer,
 *              ?peek=step:<n>), the act that tells it on the Activity page.
 *              A click on the row does the same; Escape closes it
 *   step       its session number (mono)
 *   time       its clock time alone (the full date in its title); the day is said
 *              once, in a row across the table where it changes (above the first
 *              loaded step, and wherever the next falls on a later day), and
 *              not at all while every loaded step is on the view's own day
 *   actor      the lane-dotted name
 *   turn       its turn and its step in it (`5 · 3`, mono)
 *   consumed   each message in: its kind (mono) and from whom, truncated
 *   call       each recorded call: the tool (mono, in the hazard's ink while
 *              held, the cardinal when it failed) and its state when not done
 *   model      the model call: the model (after its last `/`, cut at its
 *              start with the ellipsis there when it still does not fit, so
 *              its tail shows; the whole in the cell's title) and its
 *              tokens in/out, which never shrink
 *   sent       each message out: its kind and to whom, truncated
 *   state      the keys it changed, bound or remembered; closed
 *   marks      held, failed, parked, cap, acted for: icons, in their column
 *   cost       what it added to the meter
 *   window     a grade window: a line above its first shown step, spanning
 *              the columns: the eval (to the session's Quality), the steps it
 *              judged and the grade
 *
 * Responsive (the columns by the table's own width, a container query):
 *   at least about 960 of table: every column (1440: about 1060)
 *   under about 960: model, state, turn and time go (they are in the opened
 *   record); under about 640 the cost;
 *   under about 480 consumed and call, leaving the step, the actor, what it
 *   sent and its marks. Anything wider scrolls inside the rows' own box.
 */
import { useLayoutEffect, useRef, useState, type KeyboardEvent, type MouseEvent, type RefObject } from 'react';
import { ActorName, Icon, Label, Money, Text, Time } from '../..';
import { ChevronRight } from '../../icons';
import { cn } from '../../cn';
import { dayBreaks } from '../../values/format';
import { href, routes } from '../../console/paths';
import type { GradeWindowRead as GradeWindow, LedgerStepRead as LedgerStep, SessionLedgerRead as SessionLedgerView } from '../../data/ledgerViews';
import { ActedForMark, ActivityLink, Marks, Record } from './LedgerRecord';
import { callsOf, gradeWords } from './LedgerWords';
import { stepWords } from './LedgerDrawings';
import t from './LedgerTable.module.css';

export interface LedgerTableProps {
  view: SessionLedgerView;
  /** The rows to draw, oldest first (the view's, filtered). */
  rows: readonly LedgerStep[];
  /** The selected step (?at=): marked. */
  selected?: number;
  /** The step under the pointer or the focus, here or on its pip: lit. */
  hovered?: number;
  /** The steps open in place (?expand=). */
  expanded: ReadonlySet<number>;
  /** A row's click or its open button: select it and open or close it in place. */
  onToggle: (step: number) => void;
  onHover?: (step: number | undefined) => void;
  /** Open the step's drawer. */
  onPeek: (step: number) => void;
  /** Draw the grade windows above their first shown step. */
  windows?: boolean;
  /** The table's wrapper, for the caller to measure its rows. */
  listRef?: RefObject<HTMLDivElement | null>;
}

const COLUMNS = 12;

/**
 * How many columns show at the table's width (its stylesheet drops some): an
 * opened row and a window's line span exactly those, since a fixed table
 * gives a span past its columns phantom columns that take the text columns'
 * room.
 */
function useShownColumns() {
  const head = useRef<HTMLTableRowElement>(null);
  const [n, setN] = useState(COLUMNS);
  useLayoutEffect(() => {
    const el = head.current;
    if (!el) return;
    const read = () => {
      const shown = Array.from(el.children).filter((c) => getComputedStyle(c).display !== 'none').length;
      setN(shown > 0 ? shown : COLUMNS);
    };
    read();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return { head, n };
}

/** Each grade window by the first shown step inside it. */
function windowsAt(view: SessionLedgerView, rows: readonly LedgerStep[]): Map<number, GradeWindow[]> {
  const at = new Map<number, GradeWindow[]>();
  for (const g of view.grades) {
    const first = rows.find((r) => r.step >= g.from && r.step <= g.to && (!g.actor || r.actor === g.actor));
    if (first) at.set(first.step, [...(at.get(first.step) ?? []), g]);
  }
  return at;
}

export function LedgerTable({ view, rows, selected, hovered, expanded, onToggle, onHover = () => {}, onPeek, windows = true, listRef }: LedgerTableProps) {
  const { head, n } = useShownColumns();
  const days = dayBreaks(rows.map((r) => r.at), view.asOf);
  const windowAt = windows ? windowsAt(view, rows) : new Map<number, GradeWindow[]>();
  return (
    <div className={t.list} ref={listRef}>
      <div className={t.frame}>
        <table className={t.table} aria-label="Steps">
          <thead>
            <tr ref={head}>
              <th className={t.cOpen} scope="col"><span className={t.hidden}>Open</span></th>
              <th className={cn(t.cStep, t.num)} scope="col"><Label>Step</Label></th>
              <th className={t.cTime} scope="col"><Label>Time</Label></th>
              <th className={t.cActor} scope="col"><Label>Actor</Label></th>
              <th className={t.cTurn} scope="col"><Label>Turn</Label></th>
              <th className={t.cConsumed} scope="col"><Label>Consumed</Label></th>
              <th className={t.cCall} scope="col"><Label>Call</Label></th>
              <th className={t.cModel} scope="col"><Label>Model</Label></th>
              <th scope="col"><Label>Sent</Label></th>
              <th className={t.cState} scope="col"><Label>State</Label></th>
              <th className={t.cMarks} scope="col"><Label>Marks</Label></th>
              <th className={cn(t.cCost, t.num)} scope="col"><Label>Cost</Label></th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && <tr><td colSpan={n}><Text tone="tertiary">no steps match the filters</Text></td></tr>}
            {rows.map((r, i) => (
              <StepRows
                key={r.step} day={days[i]} view={view} row={r} open={expanded.has(r.step)} selected={selected === r.step} hot={hovered === r.step}
                onToggle={onToggle} onHover={onHover} onPeek={onPeek} span={n} windows={windowAt.get(r.step)}
              />
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

/** A model's name after its last `/` (`@cf/qwen/qwen3-30b-a3b-fp8` is `qwen3-30b-a3b-fp8`): the end is what tells models apart; the cell's title has it whole. */
const modelTail = (name: string) => name.slice(name.lastIndexOf('/') + 1) || name;

const lane = (view: SessionLedgerView, name: string | null) => view.actors.find((a) => a.name === name)?.lane;

/** A message's other end in words: an actor, a person, the outside, the outbox. */
const fromWords = (c: LedgerStep['consumed'][number]) => (c.from ?? c.speaker ?? (c.kind === 'boot' ? '' : 'outside'));
const toWords = (r: LedgerStep, m: LedgerStep['sent'][number]) => (m.to === null ? 'outbox' : m.to === r.actor ? 'itself' : m.via ?? m.to);

function StepRows({ day, view, row: r, open, selected, hot, onToggle, onHover, onPeek, span, windows }: {
  day?: string | undefined; view: SessionLedgerView; row: LedgerStep; open: boolean; selected: boolean; hot: boolean; span: number; windows?: GradeWindow[];
  onToggle: (step: number) => void; onHover: (step: number | undefined) => void; onPeek: (step: number) => void;
}) {
  const calls = callsOf(r);
  const state = [...(r.changed ?? []), ...(r.bound ?? []).map((b) => `bound ${b}`), ...(r.remembered ?? []).map((k) => `remembered ${k}`)];
  const consumed = r.consumed.map((c) => `${c.kind}${fromWords(c) ? ` ← ${fromWords(c)}` : ''}`).join(', ');
  const sent = r.sent.map((m) => `${m.spawn ? 'spawn ' : ''}${m.kind} → ${toWords(r, m)}`).join(', ');
  const onRow = (e: MouseEvent) => { if (!(e.target as HTMLElement).closest('a, button, [tabindex]')) onToggle(r.step); };
  const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape' && open) { e.preventDefault(); onToggle(r.step); } };
  return (
    <>
      {day && <tr className={t.dayRow} data-day={day}><td colSpan={span}><Text size="xs" weight="medium" tone="secondary">{day}</Text></td></tr>}
      {windows?.map((g) => <WindowRow key={`${g.eval}:${g.from}`} view={view} grade={g} span={span} />)}
      <tr
        className={cn(t.row, selected && t.selected)} data-step={r.step} data-actor={r.actor} data-hot={hot || undefined} data-open={open || undefined}
        data-needs={r.marks.some((m) => m.open) || undefined}
        onClick={onRow} onPointerEnter={() => onHover(r.step)} onPointerLeave={() => onHover(undefined)} onKeyDown={onKey}
      >
        <td className={t.cOpen}>
          <button type="button" className={t.open} aria-expanded={open} aria-label={stepWords(r)} onClick={() => onToggle(r.step)} onFocus={() => onHover(r.step)} onBlur={() => onHover(undefined)}>
            <Icon icon={ChevronRight} size="sm" />
          </button>
        </td>
        <td className={cn(t.cStep, t.num)}><span className={t.mono}>{r.step}</span></td>
        <td className={t.cTime}><Time at={r.at} size="xs" /></td>
        <td className={t.cActor}><ActorName name={r.actor} lane={lane(view, r.actor)} size="xs" /></td>
        <td className={t.cTurn}><span className={t.mono} title={`turn ${r.epoch}, its step ${r.turnStep}${r.final ? ', the last' : ''}`}>{r.epoch}<span className={t.quiet}> · {r.turnStep}</span></span></td>
        <td className={t.cConsumed} title={consumed || undefined}>
          <span className={t.cell}>
            {r.consumed.map((c, i) => (
              <span key={i}>{i > 0 && ', '}<span className={t.code}>{c.kind}</span>{fromWords(c) && <span className={t.quiet}> ← {fromWords(c)}</span>}</span>
            ))}
          </span>
        </td>
        <td className={t.cCall} title={calls.map((c) => `${c.tool} ${c.state}`).join(', ') || undefined}>
          <span className={t.cell}>
            {calls.map((c, i) => (
              <span key={i}>{i > 0 && ', '}<span className={t.code} data-tone={c.state === 'failed' || c.error ? 'bad' : c.open || c.state === 'held' ? 'warn' : undefined}>{c.tool}</span>{c.state !== 'done' && <span className={t.quiet}> {c.state}</span>}</span>
            ))}
          </span>
        </td>
        <td className={t.cModel} title={r.model?.model ?? undefined}>
          {r.model && (
            <span className={t.modelCell}>
              <span className={cn(t.code, t.modelName)} data-model-name><bdi>{modelTail(r.model.model ?? 'model')}</bdi></span>{' '}
              <span className={cn(t.quiet, t.tokens)} data-model-tokens>{(r.model.tokensIn ?? 0).toLocaleString('en-US')}/{(r.model.tokensOut ?? 0).toLocaleString('en-US')}</span>
            </span>
          )}
        </td>
        <td title={sent || undefined}>
          <span className={t.cell}>
            {r.sent.map((m, i) => (
              <span key={i}>{i > 0 && ', '}<span className={t.code}>{m.kind}</span><span className={t.quiet}> → {toWords(r, m)}</span></span>
            ))}
          </span>
        </td>
        <td className={t.cState} title={state.join(', ') || undefined}><span className={cn(t.cell, t.code)}>{state.join(', ')}{r.closed ? (state.length ? ', closed' : 'closed') : ''}</span></td>
        <td className={t.cMarks}><span className={t.marks}><Marks row={r} /><ActedForMark who={r.actedFor} /></span></td>
        <td className={cn(t.cCost, t.num)}>{r.cost > 0 && <Money micros={r.cost} size="xs" />}</td>
      </tr>
      {open && (
        <tr className={t.detailRow} data-detail={r.step}>
          <td className={t.cOpen} />
          <td colSpan={Math.max(1, span - 1)}><StepDetail view={view} row={r} onPeek={onPeek} /></td>
        </tr>
      )}
    </>
  );
}

/** A step opened in place: what it recorded, a line a slot, then its ways on. */
function StepDetail({ view, row: r, onPeek }: { view: SessionLedgerView; row: LedgerStep; onPeek: (step: number) => void }) {
  const { app, id } = view.head;
  return (
    <div className={t.detail}>
      <Record row={r} view={view} />
      <nav className={t.ways} aria-label={`Step ${r.step}'s pages`}>
        <a className={t.way} href={href(routes.step(app, id, r.step))}>step {r.step} whole</a>
        <a className={t.way} href={href(routes.turn(app, id, r.actor, r.epoch))}>{r.actor}&apos;s turn {r.epoch}</a>
        <button type="button" className={t.way} onClick={() => onPeek(r.step)}>{r.model ? 'commit and model exchange' : 'commit'}</button>
        <ActivityLink row={r} app={app} session={id} />
      </nav>
    </div>
  );
}

/** A grade window's line above its first shown step: the eval (to the session's Quality), the steps it judged, the grade. */
function WindowRow({ view, grade: g, span }: { view: SessionLedgerView; grade: GradeWindow; span: number }) {
  const below = g.threshold !== undefined && g.grade < g.threshold;
  return (
    <tr className={t.windowRow} data-window-eval={g.eval}>
      <td className={t.cOpen} />
      <td colSpan={Math.max(1, span - 1)}>
        <span className={t.windowText}>
          <a className={t.way} href={href(routes.sessionPage(view.head.app, view.head.id, 'quality'))}>{g.eval}</a>
          <Text size="xs" tone="tertiary">judged {g.actor ? <>{g.actor}&apos;s steps</> : 'steps'} {g.from}–{g.to}:</Text>
          <Text size="xs" weight="medium" tone={below ? 'warn' : 'secondary'} tnum>{gradeWords(g)}</Text>
        </span>
      </td>
    </tr>
  );
}
