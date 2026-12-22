/*
 * A session's Activity (docs/2026-11-07-design-console-pages.md §3.8.4a; built 2026-11-11, laid
 * out as one table 2026-11-12 after the owner chose between three variants):
 * the session told for people, as the node tells it (view/activity, AV). Each
 * time an actor was busy (an activity, idle to idle) and what it did, act by
 * act, in the order it happened. Question: what happened in this session, in
 * words?
 *
 *   head        the session's (SessionHead), `Session · Activity`, the intro
 *   strip       the marble strip (values/MarbleStrip.tsx), captioned `Core
 *               sample`, across the width: a line an actor from when it was
 *               started to its close (the bar), dashed in the waiting colour
 *               while it waits on a person; a marble an act (filled a tool
 *               call, a spawn, a reply; hollow a held call; the X a failure;
 *               marbles that would touch stacked with their count), fed from
 *               the activities and their acts (ActivityDrawings.ts says which
 *               act is which and when a wait is); a click on a marble marks
 *               its act, on a wait its activity (?activity=&act=, the served key), the cursor
 *               at the mark
 *   band        at the left, as the Sessions page's filter column: the actors as
 *               a filter list (the lane's dot, the name, its activities on the
 *               loaded pages at the right; one at a time, ?actor=, the view's
 *               own filter), Show mechanics (?mechanics=1), the node's count,
 *               Clear; under them each actor's figures, its name and then ONE
 *               line in four aligned columns, one grid down the band: time busy
 *               in its turns, steps a minute while busy, its model calls, tool
 *               calls and actions (ACTION_COUNT) as one plain `18/5/15`, spend;
 *               the quiet total at their foot in the same columns, saying so
 *               when only some pages are loaded. A one-line legend under the
 *               heading names the columns, and each cell's title and name say
 *               its figure in full. The activity count is the filter list's
 *               alone; tokens are the opened rows'.
 *   table       ONE table (ActivityTable.tsx). An activity is a section header
 *               row in the table's own columns (when it began, the actor and
 *               its kind, `Activity 3`, what woke it and its turns and calls in
 *               words, its outcome, steps, cost and span), set off by weight and
 *               the room above it; a child's activity follows the act that
 *               started it, its actor cell indented. Every act row has the same
 *               eight cells in the same order: time, actor, action, summary,
 *               outcome, steps, cost, took. The action is the
 *               act's icon and a phrase from a closed vocabulary (ACTIONS in
 *               ActivityWords.ts, one table, `actionOf` the rule); the summary
 *               the node's sentence after its verb, one line, cut with an
 *               ellipsis; the outcome a status mark and a word only where the
 *               act ended in a way worth one (actOutcomeOf). No tokens in a
 *               row: a model call's are in its opened row, beside its model's
 *               name. The action is the button that
 *               opens the act in place (?acts=<activity>#<key>,…, each part URL-encoded: ActivityKeys.ts): its sentence
 *               whole, the model and its figures in full, its output, its
 *               whole text, its links, the request and the response (the
 *               drawer, ?peek=act:<activity>:<key>). A held call's callout, a
 *               failure, a timer's start, a quiet run, who it still waits on:
 *               rows spanning the table under their act or header.
 *   deep link   ?activity=<id> (and &act=<key>, the served key): read back until it is loaded,
 *               scrolled to and marked (the header row, or the act's row); a
 *               mechanical activity or act asked for so is shown
 *   paging      *Load earlier activities* above the table, by the view's cursor
 *   new acts    held (held.ts; the owner, 2026-11-12: "nothing happens in
 *               the UI until you click that button"): a read with new acts,
 *               new activities or a changed activity (an outcome arriving)
 *               redraws nothing (the table, the marble strip, the band's
 *               figures and counts, the scroll); the indicator held to the
 *               viewport's foot over the table (NewerPill, a zero-height
 *               sticky strip, so it takes no room) says `3 new acts`, `1 new
 *               activity`, `1 activity updated`, and its click shows them all
 *               at once and scrolls the newest act's row into view. The
 *               reader's own acts show the live read: the first, the actor
 *               filter, Show mechanics, earlier pages, a link to an activity
 *               past the snapshot
 *   Follow      ?follow=on, off by default, the switch at the right of the
 *               table's top line: a `tail -f`, every read drawn as it
 *               arrives with the newest act's row (newestActRow) pinned to the viewport's
 *               foot in the same frame; a scroll away from the end, any click
 *               in the table or the strip (a row, the newest's too, a marble,
 *               a link or button in a row) or focus moving into them turns it
 *               off
 *
 * Responsive (the band by the shell's 768, where its rail collapses, as the
 * Ledger's and Sessions' do; the columns by the table's own width, a container
 * query, dropping in this order: took, then the time, then the cost, then
 * the actor and the steps, and at 390 the action's and the outcome's words,
 * never their marks; the page never scrolls sideways, and anything wider
 * scrolls in the table's own frame; the band's figures never wrap, and a
 * line wider than the band scrolls in its own grid):
 *   1440  the marble strip across the width (1152, a plot of about 1040;
 *         a marble 9 across, a lane 20 high; the sample's marbles all apart);
 *         the band (192) beside the table (about 940): every column; the
 *         summary about 345 wide, a typical sentence on one line, a long quote
 *         cut with an ellipsis (the opened row has it whole)
 *   1024  the strip 736 (a plot of about 625), its legend still on the
 *         caption's line, marbles a few seconds apart stacked in twos; the
 *         band stays; the table (about 525): action, summary and outcome (a
 *         header row names its actor in its summary; the opened row has the
 *         rest)
 *   768   the strip as at 1024 (the shell's rail collapses); the band folds
 *         into a disclosure above the table (`Filters`, ?band=shown opens
 *         it), its three groups side by side; the table (about 735): actor,
 *         action, summary, outcome, steps and cost
 *   390   the legend wraps under the caption; the strip keeps its 96 of
 *         names, so its plot is about 250 and close marbles stack (the
 *         sample's busiest lane reads as nine marbles, two of them stacks of
 *         four and five); the disclosure's groups stack; the table: the
 *         action's icon, the summary (a header row's names its actor and
 *         activity) and the outcome's mark, their words their names
 */
import { useEffect, useMemo, useRef, type ReactNode } from 'react';
import {
  ActorName, Button, Drawer, DrawerBody, DrawerHead, DrawerSection, Label, PageIntro, Switch, Text,
} from '../..';
import { useQueryState } from '../../console/query';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { stepLoaders } from '../../data/ledger';
import { jsonOrText } from '../../data/api/ledger';
import { nodeRefOf } from '../../data/api/words';
import { useView } from '../../data/useView';
import { MarbleStrip } from '../../values/MarbleStrip';
import { formatDuration, formatMoney, formatNum } from '../../values/format';
import type { Act, Activity as ActivityItem, SessionActivityView } from '../../data/activityViews';
import type { ModelCallRead, RecordedCallRead } from '../../data/ledgerViews';
import { SessionHead } from './SessionHead';
import { ModelPanes, ToolPanes } from './LedgerExchange';
import { useActivityPages, type ActivityPages } from './ActivityPages';
import { actWords, firstStepOf, stepsWords, totalWords, treeOf } from './ActivityWords';
import { figuresOf, perMinute, stripLanesOf, stripSpanOf, tableRowsOf, type ActorFigures, type FigureTotals } from './ActivityDrawings';
import { actRowSelector, keyOf, parsePeek, peekValueOf } from './ActivityKeys';
import { ActsTable, lanesOf, type Ctx } from './ActivityTable';
import { counted, scrollerOf, useFollow, useHeld, usePinned, useScrollAway } from './held';
import { NewerPill } from './NewerPill';
import { AsOf } from './AsOf';
import s from './Activity.module.css';

export const ACTIVITY_INTRO = 'Activity tells this session as an account: each time an actor was busy, what woke it and what it did, in the order it happened. Every act links to the steps that recorded it in the Ledger.';

/**
 * The page's reads: the table's (one actor's when filtered, the view's own
 * filter) and, for the band, the whole session's loaded pages (the same read
 * when nothing is filtered).
 */
export function Activity({ app, id }: { app: string; id: string }) {
  const q = useQueryState();
  const actor = q.get('actor') ?? undefined;
  const all = useActivityPages(app, id);
  const one = useActivityPages(app, id, actor);
  const p = actor ? one : all;
  if (p.pending) return <ViewLoading what="the session's activity" />;
  if (!p.pages) return <ViewFailed what="The session's activity" error={p.error} source={p.source} />;
  return <ActivityBody view={p.pages.view} pages={p.pages} {...(all.pages ? { whole: all.pages } : {})} />;
}

const PEEK = 'peek';
const BAND = 'band';

/**
 * What the live read holds that the snapshot does not, in words: its acts
 * whose keys the snapshot lacks (new activities' and the open ones' alike), else its
 * new activities, and, beside either, the activities already shown that changed
 * in place (an outcome arriving, a state or an ending changed), as the Ledger's
 * pill says it: `3 new acts`, `3 new acts, 1 updated`, `1 new activity`,
 * `1 activity updated`; none when the same.
 */
/**
 * Whether an activity already shown changed in place: one of the acts it showed
 * (by key) differs, or its outcome, ending, need, failure or expectations do. The
 * counts (steps, cost) and the acts it gained are not a change: they come with
 * new acts, and a resent activity unchanged is none.
 */
function changedInPlace(was: ActivityItem, now: ActivityItem): boolean {
  const same = (x: unknown, y: unknown) => JSON.stringify(x) === JSON.stringify(y);
  const acts = new Map(now.acts.map((x) => [x.key, x]));
  if (was.acts.some((x) => { const y = acts.get(x.key); return y !== undefined && !same(x, y); })) return true;
  return !same([was.outcome, was.endedAt, was.needs, was.failure, was.expecting], [now.outcome, now.endedAt, now.needs, now.failure, now.expecting]);
}

export function activityNewer(shown: Pick<SessionActivityView, 'activities'>, live: Pick<SessionActivityView, 'activities'>): string | undefined {
  const before = new Map(shown.activities.map((a) => [a.id, a]));
  // a new act is one whose key the shown view does not hold anywhere: by position or length nothing is told, since an act inserted mid-list moves the rest, and an act that changed in place keeps its key
  const known = new Set(shown.activities.flatMap((a) => a.acts.map((x) => x.key)));
  let acts = 0;
  let fresh = 0;
  let updated = 0;
  for (const a of live.activities) {
    const o = before.get(a.id);
    if (!o) { fresh += 1; acts += a.acts.filter((x) => !known.has(x.key)).length; continue; }
    const more = a.acts.filter((x) => !known.has(x.key)).length;
    acts += more;
    if (changedInPlace(o, a)) updated += 1;
  }
  const added = acts > 0 ? counted(acts, 'new act', 'new acts') : fresh > 0 ? counted(fresh, 'new activity', 'new activities') : undefined;
  if (added) return `${added}${updated > 0 ? `, ${updated} updated` : ''}`;
  return updated > 0 ? `${counted(updated, 'activity', 'activities')} updated` : undefined;
}

/**
 * The drawn act row of the newest act: the one with the latest `at` (the time
 * the acts are told in, which every act carries; `sessionStep` where the
 * times tie, then the later row). A child activity is nested under the act
 * that started it, so the newest act can be in the middle of the table and
 * the last row is not it. None when no act row is drawn (the caller takes the
 * last row).
 */
export function newestActRow(rows: readonly HTMLElement[], activities: readonly ActivityItem[]): HTMLElement | undefined {
  const byId = new Map(activities.map((a) => [a.id, new Map(a.acts.map((x) => [x.key, x]))]));
  let best: HTMLElement | undefined;
  let bestAct: ActivityItem['acts'][number] | undefined;
  for (const r of rows) {
    const key = r.dataset.act;
    const activity = r.dataset.actIn;
    if (key === undefined || activity === undefined) continue;
    const x = byId.get(activity)?.get(key);
    if (!x) continue;
    if (!bestAct || x.at > bestAct.at || (x.at === bestAct.at && (x.sessionStep ?? 0) >= (bestAct.sessionStep ?? 0))) { best = r; bestAct = x; }
  }
  return best;
}

/** How near the table's last row's foot must be to the scroller's to count as at the end, in CSS pixels. */
const AT_END = 8;

export function ActivityBody({ view: liveView, pages, whole: liveWhole }: { view: SessionActivityView; pages?: ActivityPages; whole?: ActivityPages }) {
  const q = useQueryState();
  const mechanics = q.get('mechanics') === '1';
  const actor = q.get('actor') ?? undefined;
  const markedId = q.get('activity') ?? undefined;
  const { follow, set: setFollow, listProps } = useFollow();
  // the snapshot, the table's read and the band's together: taken again by the reader alone (the pill, Follow, a filter, earlier pages, a link past it)
  const live = useMemo(() => ({ view: liveView, whole: liveWhole?.view }), [liveView, liveWhole?.view]);
  const held = useHeld(live, {
    reset: [liveView.head.app, liveView.head.id, actor ?? '', mechanics ? 1 : 0, pages?.earlier ?? '', liveWhole?.earlier ?? ''].join('|'),
    follow,
    wants: (shown, now) => markedId !== undefined && !shown.view.activities.some((a) => a.id === markedId) && now.view.activities.some((a) => a.id === markedId),
    newer: (shown, now) => activityNewer(shown.view, now.view) ?? (shown.whole && now.whole ? activityNewer(shown.whole, now.whole) : undefined),
  });
  const view = held.shown.view;
  const whole = held.shown.whole;
  // Follow's pin: the newest act's row at the scroller's foot, in the frame the read is drawn in (never smooth)
  const list = useRef<HTMLDivElement>(null);
  // the scroll check keeps the closure of the render Follow came on in, so it reads the activities through a ref
  const shownActivities = useRef(view.activities);
  shownActivities.current = view.activities;
  const newestRow = () => {
    const rows = list.current?.querySelectorAll<HTMLElement>('tr');
    if (!rows || rows.length === 0) return null;
    return newestActRow(Array.from(rows), shownActivities.current) ?? rows[rows.length - 1]!;
  };
  const toNewest = () => newestRow()?.scrollIntoView?.({ block: 'end', inline: 'nearest', behavior: 'instant' });
  usePinned(follow, held.applied, toNewest);
  useScrollAway(follow, () => {
    const r = newestRow();
    if (!r) return true;
    const foot = scrollerOf(list.current)?.getBoundingClientRect().bottom ?? window.innerHeight;
    return r.getBoundingClientRect().bottom <= foot + AT_END;
  }, () => setFollow(false));
  const markedAct = q.get('act');
  // the act is named by its served key (opaque); a key the view does not hold (an old index, an act gone) marks nothing but the activity
  const marked = markedId ? { activity: markedId, ...(markedAct ? { act: markedAct } : {}) } : undefined;
  const peek = parsePeek(q.get(PEEK));
  const tree = treeOf(view);
  const found = markedId !== undefined && tree.byId.has(markedId);
  const bandShown = q.get(BAND) === 'shown';
  const bandView = whole ?? view;
  const partial = (liveWhole ?? pages)?.next !== undefined;

  // a deep link to an activity before the loaded ones reads back until it holds it
  useEffect(() => {
    if (!markedId || found || !pages?.next || pages.loading || pages.failed) return;
    pages.loadEarlier();
  }, [markedId, found, pages?.next?.beforeActivity, pages?.loading]);
  // once it is here, scroll to it (to the act's row, when one is named)
  useEffect(() => {
    if (!found) return;
    const act = marked?.act !== undefined ? document.querySelector<HTMLElement>(actRowSelector(markedId!, marked.act)) : null;
    const el = act ?? document.querySelector<HTMLElement>(`tr[data-activity="${CSS.escape(markedId!)}"]`);
    el?.scrollIntoView?.({ block: 'center' });
  }, [found, markedId, markedAct]);

  const ctx: Ctx = {
    view, app: view.head.app, session: view.head.id, lanes: lanesOf(view.actors), mechanics, byId: tree.byId,
    ...(marked ? { marked } : {}),
    onPeek: (activity, key) => q.set({ [PEEK]: peekValueOf(activity, key) }),
  };
  const select = (key: string) => {
    const k = keyOf(key);
    if (k) q.set({ activity: k.activity, act: k.act ?? null }, { replace: true });
  };
  const onActor = (name: string | null) => q.set({ actor: name, activity: null, act: null }, { replace: true });
  const onMechanics = (on: boolean) => q.set({ mechanics: on ? '1' : null }, { replace: true });

  const span = stripSpanOf(view);
  const markedItem = markedId ? tree.byId.get(markedId) : undefined;
  const cursorAt = markedItem ? (marked?.act !== undefined ? markedItem.acts.find((x) => x.key === marked.act)?.at : undefined) ?? markedItem.startedAt : undefined;
  const peeked = peek ? tree.byId.get(peek.activity) : undefined;
  const peekedAct = peeked?.acts.find((x) => x.key === peek!.key);
  const set = (actor ? 1 : 0) + (mechanics ? 1 : 0);
  const rows = tableRowsOf(view, { mechanics, ...(marked ? { marked } : {}) });

  return (
    <div className={s.page}>
      <SessionHead head={view.head} labels={view.labels} page="Activity" plate="session.activity" />
      <PageIntro>{ACTIVITY_INTRO}</PageIntro>
      <div {...listProps}>
        <MarbleStrip
          lanes={stripLanesOf(view, mechanics)} start={span.start} end={span.end}
          {...(cursorAt ? { cursor: Date.parse(cursorAt) } : {})}
          onSelect={select}
          caption={<>Core sample · the loaded activities, a line an actor</>}
          {...(span.open ? { endWord: 'now' } : {})}
        />
      </div>
      <div className={s.columns}>
        <aside className={s.band} aria-label="Filters and figures">
          <span className={s.disclose}>
            <Button size="sm" aria-expanded={bandShown} aria-controls="activity-band" onClick={() => q.set({ [BAND]: bandShown ? null : 'shown' }, { replace: true })}>
              {set > 0 ? `Filters · ${set}` : 'Filters'}
            </Button>
          </span>
          <div className={s.bandIn} id="activity-band" data-shown={bandShown || undefined}>
            <Band view={view} figures={bandView} partial={partial} actor={actor} mechanics={mechanics} pages={pages} onActor={onActor} onMechanics={onMechanics} />
          </div>
        </aside>
        <section className={s.main} aria-label="Activities">
          <div className={s.listBar}>
            <Earlier view={view} pages={pages} />
            <AsOf view={view} />
            <span className={s.follow}>
              <Switch checked={follow} onChange={setFollow}
                label={<Text size="sm" title="Show new acts as they arrive and keep the newest in view; a click or a scroll in the account turns it off">Follow</Text>} />
            </span>
          </div>
          <div ref={list} className={s.list} {...listProps}>
            <ActsTable ctx={ctx} rows={rows} />
            {tree.top.length === 0 && <Text as="p" tone="tertiary">{actor ? `No activity of ${actor} on the loaded pages.` : 'No activity yet.'}</Text>}
            {markedId && !found && !pages?.next && !pages?.loading && <Text as="p" size="xs" tone="tertiary">This session has no activity {markedId}.</Text>}
          </div>
          <NewerPill at="page" {...(held.newer ? { words: held.newer } : {})} onClick={held.apply} />
        </section>
      </div>
      <Drawer open={peekedAct !== undefined} onClose={() => q.close(PEEK)}>
        {peeked && peekedAct && <ActPeek ctx={ctx} a={peeked} x={peekedAct} />}
      </Drawer>
    </div>
  );
}

/** The top of the table: Load earlier activities while some remain before the loaded ones; the session's start once all are here. */
function Earlier({ view, pages }: { view: SessionActivityView; pages?: ActivityPages }): ReactNode {
  if (view.activities.length === 0) return null;
  if (!pages?.next) return <Text as="p" size="xs" tone="tertiary">The session began here.</Text>;
  return (
    <p className={s.earlier}>
      <Button size="sm" onClick={pages.loadEarlier} disabled={pages.loading}>{pages.loading ? 'Reading earlier activities…' : 'Load earlier activities'}</Button>
      {pages.failed && <Text size="xs" tone="bad">The read failed: {pages.failed}</Text>}
    </p>
  );
}

/* The band: the actors as a filter, the mechanics, the count; under them each actor's figures. */

function Band({ view, figures, partial, actor, mechanics, pages, onActor, onMechanics }: {
  view: SessionActivityView; figures: SessionActivityView; partial: boolean; actor?: string; mechanics: boolean; pages?: ActivityPages;
  onActor: (name: string | null) => void; onMechanics: (on: boolean) => void;
}) {
  const f = figuresOf(figures, mechanics);
  return (
    <>
      <div className={s.group} role="group" aria-label="Actors">
        <Label>Actors</Label>
        <ul className={s.options}>
          {f.actors.map((a) => (
            <li key={a.actor}>
              {/* the filter names the actor as the node takes it: its key, or its id where its name repeats (nodeRefOf) */}
              <button type="button" className={s.option} aria-pressed={actor === nodeRefOf(a.name, a.actor)} onClick={() => onActor(actor === nodeRefOf(a.name, a.actor) ? null : nodeRefOf(a.name, a.actor))}
                title={`${a.activities} ${a.activities === 1 ? 'activity' : 'activities'}${partial ? ' on the loaded pages' : ''}`}>
                <ActorName name={a.name} lane={a.lane} size="xs" />
                <span className={s.count}>{a.activities}</span>
              </button>
            </li>
          ))}
        </ul>
      </div>
      <div className={s.group} role="group" aria-label="Filters">
        <Switch checked={mechanics} onChange={onMechanics}
          label={<Text size="sm" title="The bookkeeping the node does around the work: a start with nothing else, a stop and its close, a status set, a call's result as JSON">Show mechanics</Text>} />
        <Text as="p" size="xs" tone="tertiary" tnum>{totalWords(view.total, mechanics, pages?.next ? view.activities.length : undefined)}</Text>
        {(actor || mechanics) && <span className={s.clear}><Button size="sm" variant="tertiary" onClick={() => { onActor(null); onMechanics(false); }}>Clear the filters</Button></span>}
      </div>
      <Figures figures={f} partial={partial} />
    </>
  );
}

const dash = '–';

/** The three counts of an actor's acts (ACTION_COUNT), drawn as one cell `18/5/15` in this order. */
const COUNTS = [
  { key: 'modelCalls', one: 'model call', many: 'model calls' },
  { key: 'toolCalls', one: 'tool call', many: 'tool calls' },
  { key: 'actions', one: 'action', many: 'actions' },
] as const;

const countWords = (n: number, c: (typeof COUNTS)[number]) => `${n.toLocaleString('en-US')} ${n === 1 ? c.one : c.many}`;
const busyWords = (f: Pick<FigureTotals, 'busyMs'>) => (f.busyMs > 0 ? formatDuration(f.busyMs) ?? dash : dash);

/** The band's legend over its four columns, in their order: what each figure is (`act` for action: `model/tool/action` is wider than the band's 192 leaves the counts once the other three are set; the titles say it whole). */
export const FIGURE_HEADS = ['busy', 'steps/m', 'model/tool/act', 'cost'] as const;

/**
 * A time at a glance, its largest unit only, rounded down: `830ms`, `35s`,
 * `12m`, `2h`, `3d` (the owner's `10m`); the cell's title has it in full. The
 * band's line has room for no more.
 */
export function durationShort(ms: number): string {
  if (!(ms > 0)) return dash;
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const sec = Math.floor(ms / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m`;
  const hr = Math.floor(min / 60);
  return hr < 24 ? `${hr}h` : `${Math.floor(hr / 24)}d`;
}

/** A busy time in full, for a title: `48 seconds busy`, `12 minutes busy`. */
export function busyTitle(ms: number): string {
  if (!(ms > 0)) return 'Not busy on the loaded pages';
  if (ms < 1000) return `${Math.round(ms)} milliseconds busy`;
  const units: [number, string][] = [[86_400_000, 'day'], [3_600_000, 'hour'], [60_000, 'minute'], [1000, 'second']];
  const [size, unit] = units.find(([u]) => ms >= u)!;
  const n = Math.floor(ms / size);
  return `${n} ${unit}${n === 1 ? '' : 's'} busy`;
}

/**
 * Each actor's figures over the loaded activities the mechanics show: its name,
 * and under it ONE line in the band's four aligned columns (time busy in its
 * turns, steps a minute while busy, its model calls, tool calls and actions as
 * one `18/5/15`, its spend), one grid for every row so they line up down the
 * band; the quiet total at the foot in the same columns. Not its activities:
 * the filter list above counts them. The legend under the heading names the
 * columns; each cell's title and name say its figure in full.
 */
function Figures({ figures, partial }: { figures: ReturnType<typeof figuresOf>; partial: boolean }) {
  if (figures.actors.length === 0 || figures.total.activities === 0) return null;
  return (
    <div className={s.group} role="group" aria-label="Each actor's figures">
      <Label>Figures</Label>
      <div className={s.figGrid}>
        <span className={s.figHead} data-legend="" aria-hidden="true">
          {FIGURE_HEADS.map((h, i) => <span key={h} className={s.fig} data-fig={FIG_KEYS[i]}>{h}</span>)}
        </span>
        <ul className={s.figList}>
          {figures.actors.map((a) => (
            <li key={a.actor} className={s.figRow} aria-label={figureWords(a)}>
              <span className={s.figName}><ActorName name={a.name} lane={a.lane} size="xs" /></span>
              <FigureCells f={a} />
            </li>
          ))}
        </ul>
        <div className={s.figFoot} aria-label={`All actors${partial ? ', on the loaded pages' : ''}: ${figureFacts(figures.total)}`}>
          <span className={s.figName}><Text size="xs" tone="tertiary">All actors{partial ? ', on the loaded pages' : ''}</Text></span>
          <FigureCells f={figures.total} />
        </div>
      </div>
    </div>
  );
}

const FIG_KEYS = ['busy', 'rate', 'counts', 'cost'] as const;

/** The full words of each figure, its cell's title and accessible name. */
export function figureTitles(f: FigureTotals): Record<(typeof FIG_KEYS)[number], string> {
  const rate = perMinute(f.steps, f.busyMs);
  return {
    busy: busyTitle(f.busyMs),
    rate: rate !== undefined ? `${rate} steps a minute while busy` : `${f.steps.toLocaleString('en-US')} ${f.steps === 1 ? 'step' : 'steps'}; too little busy time for a rate`,
    counts: COUNTS.map((c) => countWords(f[c.key], c)).join(', '),
    cost: f.cost > 0 ? `spent ${formatMoney(f.cost)}` : 'spent nothing',
  };
}

/** One line of figures, a cell a column: `48s 22.5/m 5/2/4 $0.0014`. */
function FigureCells({ f }: { f: FigureTotals }) {
  const rate = perMinute(f.steps, f.busyMs);
  const t = figureTitles(f);
  const cell = (k: (typeof FIG_KEYS)[number], text: string) => (
    <span className={s.fig} data-fig={k} title={t[k]} aria-label={t[k]} role="img">{text}</span>
  );
  return (
    <span className={s.figs} data-figures="">
      {cell('busy', durationShort(f.busyMs))}
      {cell('rate', rate !== undefined ? `${rate}/m` : dash)}
      {cell('counts', COUNTS.map((c) => formatNum(f[c.key])).join('/'))}
      {cell('cost', f.cost > 0 ? formatMoney(f.cost) : dash)}
    </span>
  );
}

/** An actor's figures in words (its row's name): never its activity count, the filter list's. */
export const figureWords = (f: Pick<ActorFigures, 'name'> & FigureFacts): string => `${f.name}: ${figureFacts(f)}`;

type FigureFacts = Pick<FigureTotals, 'busyMs' | 'steps' | 'modelCalls' | 'toolCalls' | 'actions' | 'cost'>;

/** The figures in words, after the name: `busy 48s, 22.5 steps a minute while busy, 5 model calls, 2 tool calls, 4 actions, $0.0014`. */
export function figureFacts(f: FigureFacts): string {
  const rate = perMinute(f.steps, f.busyMs);
  return `busy ${busyWords(f)}, ${rate !== undefined ? `${rate} steps a minute while busy` : `${f.steps.toLocaleString('en-US')} ${f.steps === 1 ? 'step' : 'steps'}`}, ${COUNTS.map((c) => countWords(f[c.key], c)).join(', ')}, ${formatMoney(f.cost)}`;
}

/* The act's drawer: the Ledger's Request and Response panes for a model call or a tool call. */

/** A model call as the Ledger's panes read one: its exchange's ref, its model, tokens, cost, what it said and chose. */
export function modelCallOf(x: Act): ModelCallRead {
  return {
    name: x.model ?? 'the model', ...(x.provider ? { provider: x.provider } : {}),
    tokens: { input: x.tokensIn ?? 0, output: x.tokensOut ?? 0 }, ...(x.tokensCached ? { tokensCached: x.tokensCached } : {}),
    cost: x.cost ?? 0, ...(x.durationMs !== undefined ? { latency: x.durationMs } : {}),
    ...(x.refs?.exchange ? { exchange: x.refs.exchange } : {}), ...(x.text ? { text: x.text } : {}),
    ...(x.calls?.length ? { toolCalls: x.calls.map((name) => ({ name })) } : {}),
  };
}

/** A tool call as the act tells it, until (or where) the step's read holds it whole. */
export function toolCallOf(x: Act): RecordedCallRead {
  const result = x.resultPreview ?? x.error;
  return {
    tool: x.tool ?? 'a tool', state: x.answer === 'denied' ? 'denied' : x.error ? 'failed' : result !== undefined ? 'done' : 'held',
    ...(x.callId ? { callId: x.callId } : {}), ...(x.argsPreview ? { arguments: jsonOrText(x.argsPreview) } : {}),
    ...(result !== undefined ? { result: jsonOrText(result) } : {}), ...(x.needs ? { open: true } : {}),
  };
}

function ActPeek({ ctx, a, x }: { ctx: Ctx; a: ActivityItem; x: Act }) {
  const first = firstStepOf(x);
  return (
    <>
      <DrawerHead kind={x.kind === 'said' ? 'Model call' : 'Tool call'} title={x.lead.verb}
        {...(first !== undefined ? { page: { href: href(routes.ledgerAt(ctx.app, ctx.session, first)), label: 'Open in the Ledger' } } : {})} />
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="sm">{actWords(x)}</Text>
          <Text as="p" size="xs" tone="tertiary">{a.name}&apos;s activity {a.n}{first !== undefined ? ` · ${stepsWords(x.steps)}` : ''}</Text>
        </DrawerSection>
        {x.kind === 'said' ? <ModelPanes app={ctx.app} session={ctx.session} m={modelCallOf(x)} index={0} /> : <ToolCallPanes ctx={ctx} x={x} />}
      </DrawerBody>
    </>
  );
}

/** A tool call's panes: the step's read where it holds the call (its arguments and result whole), else what the act carries in short. */
function ToolCallPanes({ ctx, x }: { ctx: Ctx; x: Act }) {
  const { navigate } = useQueryState();
  const step = firstStepOf(x)!;
  const q = useView(['session.ledger.step', ctx.app, ctx.session, step], stepLoaders(ctx.app, ctx.session, step));
  const calls = q.data ? (q.data.calls ?? (q.data.call ? [q.data.call] : [])) : [];
  const whole = calls.find((c) => x.callId !== undefined && c.callId === x.callId) ?? (calls.length === 1 && calls[0]!.tool === x.tool ? calls[0] : undefined);
  return (
    <>
      <ToolPanes c={whole ?? toolCallOf(x)} onOpenStep={(n) => navigate(routes.ledgerAt(ctx.app, ctx.session, n))} {...(x.durationMs !== undefined ? { durationMs: x.durationMs } : {})} />
      {!whole && <Text as="p" size="xs" tone="tertiary">{q.isPending ? `Reading step ${step}…` : 'In short, as the act tells it: the step in the Ledger holds the call whole.'}</Text>}
    </>
  );
}
