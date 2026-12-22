/*
 * An app's Sessions (docs/2026-11-07-design-console-pages.md §3.7.2): Find in the app. Question:
 * which session? The one from Tuesday with that label; the ones stuck right
 * now; the ones in partition acme. It reads one view, the app's view/sessions
 * (docs/2026-11-08-design-console-views.md §4; data/sessionsViews.ts), from the current source,
 * filtered and paged; a further page is a further read of the same view after
 * the previous page's cursor.
 *
 * The page's own structure (the owner chose it, 2026-11-12, from three
 * layouts): a narrow filter column beside the list, so the table has every
 * other pixel of the width, and a histogram over the list (as Kibana draws
 * one over its documents) so when the sessions opened reads at a glance.
 *
 *   head        the kit's PageHead: the eyebrow `App · Sessions`, the title
 *               (the app's name and its state, a steady dot and word), one
 *               fact line in words (`environment local · ingress latest → r2 ·
 *               closed sessions archived after 7 days · never purged · since
 *               Oct 26`), the intro (what a session is, in a sentence). No
 *               verb: the card names none (Import a session is a recipe, not
 *               a button), and no drawing (the list is the page).
 *   the column  the filters, always present, stacked at the content's left:
 *               the search (label, an id's start, the caller's external id);
 *               the states as a list with their counts right-aligned (one
 *               click each, several at once; none chosen is every state but
 *               archived, which comes only when it is asked for); Show: needs
 *               me only (its count) and show replays (off: a replay is an
 *               eval's, not traffic); then ingress, revision, partition, when
 *               it opened and, while closed or archived is chosen, an ended
 *               session's outcome, each a labelled list of its options, one
 *               chosen; Clear the filters while any is set.
 *   the strip   over the list (SessionsStrip.tsx): the matched sessions by
 *               when they opened, read from the view's `opened` (the node's
 *               buckets, never the rows the list holds), a bar per bucket
 *               stacked by state; the sessions before its first bucket in
 *               words, buckets the node could not read in full drawn as
 *               incomplete; none on a read by id.
 *   the list    the dominant: a dense table in the rest of the width, rows
 *               ruled with a hairline, newest first (the card's order; the view
 *               never sorts by trouble, and a needs-me row carries its icon):
 *               the state (the needs-me icon before it; a closed session's
 *               word its outcome's), the session's label (the link, and nothing
 *               else in its cell), its id (plain mono, a column of its own; the
 *               drawer copies it), with replays shown a Kind column for the
 *               replay mark, the caller's external id (mono, quiet), the
 *               partition, the participants (up to three marks and the count),
 *               the ingress and the root it addresses, the revision, the
 *               placement (only past one placement), spent, steps, opened, last
 *               activity, and at the row's end the peek control. An archived row
 *               greyed. At its foot how many of how many are shown and More, the
 *               next page after the cursor. A row's default action opens the
 *               session's page (owner review 2026-11-10): its label is the link
 *               (a middle or a cmd-click opens a new tab), and a click anywhere
 *               else on the row goes there too (cmd-click: a new tab).
 *   the drawer  the peek control at the row's end (the panel glyph) opens the
 *               session's drawer (?peek=session:<id>): what the row does not
 *               carry, the release, the cap, how long it ran and how it ended,
 *               and needs me with its verbs (answer a held call without
 *               leaving the list), Open page to the session.
 *
 * No vitals block: the card's vitals are the app's (the shell's), and the
 * column puts the counts beside the states, so a CardGrid would repeat them.
 *
 * Responsive (the column collapses on the shell's own 768, where its rail
 * does; the table's columns drop by the list's own width, a container query on
 * it; the strip's tick labels by the strip's):
 *   1440  the column and, beside it (the list about 930 wide), every column
 *         but steps and opened (the strip says when they opened)
 *   1024  the column stays; the list (about 520) keeps the state, the session,
 *         the kind, spent, last activity and the peek control; the strip's
 *         axis keeps its middle tick only
 *   768   the column collapses into a `Filters · n` disclosure above the strip
 *         (?filters=shown opens it), its groups side by side in a wrapping
 *         row; the list (about 730) keeps the external id, the ingress and
 *         the revision too (the id goes: the session's name needs the room)
 *   390   the disclosure's groups stack; the list keeps the state, the
 *         session, last activity and the peek control; anything wider scrolls
 *         inside the list's own frame, never the page; the strip's legend wraps
 *         under its caption
 */
import { useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react';
import {
  Avatar, Button, Drawer, DrawerBody, DrawerFigures, DrawerHead, DrawerSection, EntityRef, Figure, Icon, IconButton, Id, Label, Money, Num, PageHead, Cyanotype, PageIntro, Status, Switch, Tag, Text, TextInput, Time, type IconGlyph, type StatusTone,
} from '../..';
import { Alert, Held, Pause, Peek, Search } from '../../icons';
import { cn } from '../../cn';
import { formatDuration, formatId, formatMoney, formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { appSessionsLoaders } from '../../data/app';
import { useView } from '../../data/useView';
import { waitingOn } from '../../data/views';
import { isAnswered, useAnsweredVersion } from '../../data/answered';
import {
  SESSIONS_STATES,
  type OpenedWithin, type OutcomeStatus, type SessionsQuery, type SessionsRow, type SessionsState, type SessionsView,
} from '../../data/sessionsViews';
import type { AppNeedsMeItem } from '../../data/appViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { OUTCOME } from '../session/SessionHead';
import { NeedsList } from './Operations';
import { SessionsStrip } from './SessionsStrip';
import s from './Sessions.module.css';

const PEEK = 'peek';

/** The query key that opens the collapsed filter column (at 768 and under). */
const FILTERS_SHOWN = 'filters';

/** The filters' state: '' is "any" for a choice. */
export interface SessionsFilters {
  states: SessionsState[];
  needsMe: boolean;
  replays: boolean;
  text: string;
  ingress: string;
  revision: string;
  partition: string;
  opened: '' | OpenedWithin;
  outcome: '' | OutcomeStatus;
}

export const NO_FILTERS: SessionsFilters = { states: [], needsMe: false, replays: false, text: '', ingress: '', revision: '', partition: '', opened: '', outcome: '' };

/** The query the filters ask for (an outcome only while an ended state is chosen). */
export function queryOf(f: SessionsFilters): SessionsQuery {
  const ended = f.states.includes('closed') || f.states.includes('archived');
  return {
    ...(f.states.length > 0 ? { states: [...f.states] } : {}),
    ...(f.needsMe ? { needsMe: true } : {}),
    ...(f.replays ? { replays: true } : {}),
    ...(f.text.trim() ? { text: f.text.trim() } : {}),
    ...(f.ingress ? { ingress: f.ingress } : {}),
    ...(f.revision ? { revision: f.revision } : {}),
    ...(f.partition ? { partition: f.partition } : {}),
    ...(f.opened ? { openedWithin: f.opened } : {}),
    ...(ended && f.outcome ? { outcome: f.outcome } : {}),
  };
}

/** The query a link opens the list with: `?needs=me`, the sessions that wait on someone (the environment's app rows link here). */
export const NEEDS_ME_QUERY = 'needs';

export function AppSessions({ name }: { name: string }) {
  const { get } = useQueryState();
  const [filters, setFilters] = useState<SessionsFilters>(() => (get(NEEDS_ME_QUERY) === 'me' ? { ...NO_FILTERS, needsMe: true } : NO_FILTERS));
  const query = queryOf(filters);
  const q = useView(['app.sessions', name, query], appSessionsLoaders(name, query));
  // the last view read stays on the page while a new filter's read is in flight, so the column keeps its focus
  const last = useRef<SessionsView | undefined>(undefined);
  if (q.data) last.current = q.data;
  const view = q.data ?? last.current;
  if (!view) {
    if (q.isError) return <ViewFailed what="The app's sessions" error={q.error} source={q.source} />;
    return <ViewLoading what="the sessions" />;
  }
  return <SessionsBody name={name} view={view} filters={filters} onFilters={setFilters} />;
}

interface BodyProps {
  name: string;
  view: SessionsView;
  filters: SessionsFilters;
  onFilters: (f: SessionsFilters) => void;
}

function SessionsBody({ name, view, filters, onFilters }: BodyProps) {
  const q = useQueryState();
  const peek = q.get(PEEK);
  const opening = peek?.startsWith('session:') ? peek.slice('session:'.length) : undefined;
  const shown = q.get(FILTERS_SHOWN) === 'shown';
  const query = queryOf(filters);
  const key = JSON.stringify(query);
  // how many further pages are shown, for this query (a new filter starts again at one page)
  const [more, setMore] = useState<{ key: string; n: number }>({ key, n: 0 });
  const extra = more.key === key ? more.n : 0;
  const set = refined(filters) + filters.states.length + (filters.needsMe ? 1 : 0) + (filters.replays ? 1 : 0) + (filters.text.trim() ? 1 : 0);
  const cols = 13 + (filters.replays ? 1 : 0) + (view.placements > 1 ? 1 : 0);
  const list: ListProps = {
    name, query, placements: view.placements, asOf: view.asOf, replays: filters.replays, cols,
    onOpen: (id) => q.set({ [PEEK]: `session:${id}` }),
    onMore: () => setMore({ key, n: extra + 1 }),
  };
  return (
    <div className={s.page}>
      <Head view={view} />
      <div className={s.columns}>
        <aside className={s.column} aria-label="Filters">
          <span className={s.disclose}>
            <Button
              size="sm"
              aria-expanded={shown}
              aria-controls="sessions-filters"
              onClick={() => q.set({ [FILTERS_SHOWN]: shown ? null : 'shown' }, { replace: true })}
            >{set > 0 ? `Filters · ${set}` : 'Filters'}</Button>
          </span>
          <div className={s.columnIn} id="sessions-filters" data-shown={shown || undefined}>
            <FilterColumn view={view} filters={filters} onFilters={onFilters} />
          </div>
        </aside>
        <div className={s.main}>
          <SessionsStrip opened={view.opened} asOf={view.asOf} />
          <section className={s.list} aria-label="Sessions list">
            <div className={s.frame}>
              <table className={s.table} aria-label="Sessions">
                <thead>
                  <tr>
                    <th scope="col"><Label>State</Label></th>
                    <th className={s.cSession} scope="col"><Label>Session</Label></th>
                    <th className={s.cId} scope="col"><Label>Id</Label></th>
                    {filters.replays && <th className={s.cKind} scope="col"><Label>Kind</Label></th>}
                    <th className={s.cExternal} scope="col"><Label>External id</Label></th>
                    <th className={s.cPartition} scope="col"><Label>Partition</Label></th>
                    <th className={s.cPeople} scope="col"><Label>Participants</Label></th>
                    <th className={s.cIngress} scope="col"><Label>Ingress · root</Label></th>
                    <th className={s.cRevision} scope="col"><Label>Revision</Label></th>
                    {view.placements > 1 && <th className={s.cPlacement} scope="col"><Label>Placement</Label></th>}
                    <th className={cn(s.cSpent, s.num)} scope="col"><Label>Spent</Label></th>
                    <th className={cn(s.cSteps, s.num)} scope="col"><Label>Steps</Label></th>
                    <th className={cn(s.cOpened, s.num)} scope="col"><Label>Opened</Label></th>
                    <th className={s.num} scope="col"><Label>Last activity</Label></th>
                    <th className={s.cPeek} scope="col"><span className={s.hidden}>Peek</span></th>
                  </tr>
                </thead>
                {view.rows.length === 0 ? <Empty cols={cols} onClear={() => onFilters(NO_FILTERS)} /> : (
                  <>
                    <Rows rows={view.rows} {...list} />
                    {extra > 0 && view.next
                      ? <PageChain {...list} after={view.next} left={extra} shown={view.rows.length} />
                      : <Foot shown={view.rows.length} total={view.total} next={view.next} onMore={list.onMore} cols={cols} />}
                  </>
                )}
              </table>
            </div>
          </section>
        </div>
      </div>
      <Drawer open={opening !== undefined} onClose={() => q.close(PEEK)}>
        {opening && <SessionPeek name={name} id={opening} />}
      </Drawer>
    </div>
  );
}

/* The head: the app's, with the page after its kind in the eyebrow. */

const APP_STATE: Record<SessionsView['head']['state'], { tone: StatusTone; word: string }> = {
  serving: { tone: 'ok', word: 'Serving' },
  paused: { tone: 'warn', word: 'Paused' },
  unpublished: { tone: 'neutral', word: 'Unpublished' },
};

/** A day in the fact line: `Oct 26`. */
const dayOf = (at: string) => new Date(at).toLocaleDateString('en-US', { month: 'short', day: 'numeric' });

/** The retention in words: `closed sessions archived after 7 days`, `never purged`. */
export function retentionWords(r: SessionsView['head']['retention']): string[] {
  const days = (n: number) => `${n} ${n === 1 ? 'day' : 'days'}`;
  return [
    r.archiveAfterDays !== undefined ? `closed sessions archived after ${days(r.archiveAfterDays)}` : 'closed sessions never archived',
    r.purgeAfterDays !== undefined ? `purged ${days(r.purgeAfterDays)} after` : 'never purged',
  ];
}

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'A session is one conversation with the app, opened through an ingress; it keeps the revision it was opened on until it closes. Open a row to see the session whole.';

function Head({ view }: { view: SessionsView }) {
  const h = view.head;
  const st = APP_STATE[h.state];
  const [archive, purge] = retentionWords(h.retention);
  return (
    <PageHead
      banner={<Cyanotype page="app.sessions" />}
      eyebrow="App · Sessions"
      title={h.name}
      state={<Status tone={st.tone}>{st.word}</Status>}
      intro={<PageIntro>{INTRO}</PageIntro>}
      facts={<Text as="p" tone="secondary">
        <Parts>
          <span>environment <Fact>{h.environment}</Fact></span>
          {h.live && <span>ingress <EntityRef kind="ingress" app={h.name} id={h.live.ingress} weight="medium" /> → <EntityRef kind="revision" app={h.name} id={h.live.revision} weight="medium" /></span>}
          <span>{archive}</span>
          <span>{purge}</span>
          {h.since && <span>since <Fact>{dayOf(h.since)}</Fact></span>}
        </Parts>
      </Text>}
    />
  );
}

function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/** A value's parts on one line with a middot between them; a part that starts a line has its middot clipped. */
function Parts({ children }: { children: ReactNode }) {
  return <span className={s.parts}><span className={s.partsIn}>{children}</span></span>;
}

/* The filter column. */

const STATE_WORD: Record<SessionsState, string> = {
  running: 'Running', waiting: 'Waiting', parked: 'Parked', idle: 'Idle', closed: 'Closed', archived: 'Archived',
};

/** How many of the choices (not the states, not the search) are set. */
const refined = (f: SessionsFilters) => [f.ingress, f.revision, f.partition, f.opened, f.outcome].filter(Boolean).length;

/** The filters with a state chosen or let go (kept in the states' order). */
const toggleState = (filters: SessionsFilters, st: SessionsState): SessionsFilters => ({
  ...filters,
  states: filters.states.includes(st) ? filters.states.filter((x) => x !== st) : SESSIONS_STATES.filter((x) => x === st || filters.states.includes(x)),
});

const OPENED: { value: '' | OpenedWithin; label: string }[] = [
  { value: '', label: 'Any time' }, { value: '24h', label: '24h' }, { value: '7d', label: '7d' }, { value: '30d', label: '30d' },
];
const OUTCOMES: { value: '' | OutcomeStatus; label: string }[] = [
  { value: '', label: 'Any' }, { value: 'succeeded', label: 'Succeeded' }, { value: 'failed', label: 'Failed' }, { value: 'cancelled', label: 'Cancelled' },
];

/** The column's groups: the search, the states with their counts, the view options, then each choice as a list of its options. */
function FilterColumn({ view, filters, onFilters }: { view: SessionsView; filters: SessionsFilters; onFilters: (f: SessionsFilters) => void }) {
  const ended = filters.states.includes('closed') || filters.states.includes('archived');
  const all = (values: string[]) => [{ value: '', label: 'All' }, ...values.map((x) => ({ value: x, label: x }))];
  const any = filters.states.length > 0 || filters.needsMe || filters.replays || filters.text.trim() !== '' || refined(filters) > 0;
  return (
    <>
      <div className={s.group}>
        <span className={s.search}>
          <TextInput
            size="sm"
            icon={Search}
            type="search"
            aria-label="Search sessions"
            placeholder="Label, id or external id"
            value={filters.text}
            onChange={(e) => onFilters({ ...filters, text: e.target.value })}
          />
        </span>
      </div>
      <div className={s.group} role="group" aria-label="States">
        <Label>State</Label>
        <ul className={s.options}>
          {SESSIONS_STATES.map((st) => (
            <li key={st}>
              <button type="button" className={s.option} aria-pressed={filters.states.includes(st)} data-state={st} onClick={() => onFilters(toggleState(filters, st))}>
                <span>{STATE_WORD[st]}</span>
                <span className={s.count}>{view.counts[st]}</span>
              </button>
            </li>
          ))}
        </ul>
      </div>
      <div className={s.group} role="group" aria-label="Show">
        <Label>Show</Label>
        <span className={s.switches}>
          <Switch checked={filters.needsMe} onChange={(x) => onFilters({ ...filters, needsMe: x })} label={<Text size="sm">Needs me only <Text size="sm" tone="tertiary" tnum>{view.counts.needsMe}</Text></Text>} />
          <Switch checked={filters.replays} onChange={(x) => onFilters({ ...filters, replays: x })} label={<Text size="sm">Show replays</Text>} />
        </span>
      </div>
      <OptionGroup label="Ingress" value={filters.ingress} options={all(view.facets.ingresses)} onChange={(x) => onFilters({ ...filters, ingress: x })} />
      <OptionGroup label="Revision" value={filters.revision} options={all(view.facets.revisions)} onChange={(x) => onFilters({ ...filters, revision: x })} />
      <OptionGroup label="Partition" value={filters.partition} options={all(view.facets.partitions)} onChange={(x) => onFilters({ ...filters, partition: x })} />
      <OptionGroup label="Opened" value={filters.opened} options={OPENED} onChange={(x) => onFilters({ ...filters, opened: x as SessionsFilters['opened'] })} />
      {ended && <OptionGroup label="Outcome" value={filters.outcome} options={OUTCOMES} onChange={(x) => onFilters({ ...filters, outcome: x as SessionsFilters['outcome'] })} />}
      {any && <span className={s.clear}><Button size="sm" variant="tertiary" onClick={() => onFilters(NO_FILTERS)}>Clear the filters</Button></span>}
    </>
  );
}

/** One choice as a labelled list of its options, one of them chosen: a radio group (arrow keys move the choice, as the kit's Segmented). */
function OptionGroup({ label, value, options, onChange }: { label: string; value: string; options: { value: string; label: string }[]; onChange: (x: string) => void }) {
  const refs = useRef<Array<HTMLButtonElement | null>>([]);
  const at = Math.max(0, options.findIndex((o) => o.value === value));
  const move = (e: KeyboardEvent) => {
    const step = e.key === 'ArrowDown' || e.key === 'ArrowRight' ? 1 : e.key === 'ArrowUp' || e.key === 'ArrowLeft' ? -1 : 0;
    if (!step || options.length === 0) return;
    e.preventDefault();
    const next = (at + step + options.length) % options.length;
    const option = options[next];
    if (!option) return;
    onChange(option.value);
    refs.current[next]?.focus();
  };
  return (
    <div className={s.group}>
      <Label>{label}</Label>
      <div className={s.options} role="radiogroup" aria-label={label} onKeyDown={move}>
        {options.map((o, i) => (
          <button
            key={o.value}
            ref={(el) => { refs.current[i] = el; }}
            type="button"
            role="radio"
            aria-checked={i === at}
            tabIndex={i === at ? 0 : -1}
            className={s.option}
            onClick={() => onChange(o.value)}
          ><span>{o.label}</span></button>
        ))}
      </div>
    </div>
  );
}

/* The list. */

const STATE: Record<Exclude<SessionsState, 'closed' | 'archived'>, { tone: StatusTone; word: string }> = {
  running: { tone: 'live', word: 'Running' },
  idle: { tone: 'neutral', word: 'Idle' },
  waiting: { tone: 'warn', word: 'Waiting' },
  parked: { tone: 'warn', word: 'Parked' },
};

/** A row's state as the list says it: an ended session's word is its outcome's status (Archived where it has none). */
export function rowState(r: Pick<SessionsRow, 'state' | 'outcome'>): { tone: StatusTone; word: string } {
  if (r.state === 'closed' || r.state === 'archived') {
    if (!r.outcome) return { tone: 'neutral', word: r.state === 'closed' ? 'Closed' : 'Archived' };
    return OUTCOME[r.outcome.status] ?? { tone: 'neutral', word: r.outcome.status.charAt(0).toUpperCase() + r.outcome.status.slice(1) };
  }
  return STATE[r.state];
}

/** Each needs-me kind's symbol, the Overview's. */
const NEED_ICON: Record<AppNeedsMeItem['kind'], IconGlyph> = { held: Held, failed: Alert, park: Pause };

interface ListProps {
  name: string;
  query: SessionsQuery;
  placements: number;
  asOf: string;
  /** Replays shown: the Kind column is drawn. */
  replays: boolean;
  /** How many columns the table has, for a row that spans them (the foot, the empty line). */
  cols: number;
  onOpen: (id: string) => void;
  onMore: () => void;
}

function Rows({ rows, ...props }: { rows: SessionsRow[] } & ListProps) {
  return <tbody>{rows.map((r) => <SessionRow key={r.id} row={r} {...props} />)}</tbody>;
}

function SessionRow({ row: r, name, placements, asOf, replays, onOpen }: { row: SessionsRow } & ListProps) {
  const { navigate } = useQueryState();
  const page = href(routes.session(name, r.id));
  // a click on the row is a click on its link: the session's page (a modifier, a new tab); the row's own links and buttons act for themselves
  const onRow = (e: MouseEvent) => {
    if ((e.target as HTMLElement).closest('a, button')) return;
    if (e.metaKey || e.ctrlKey) window.open(page, '_blank', 'noopener');
    else navigate(routes.session(name, r.id));
  };
  return (
    <tr className={s.row} data-archived={r.state === 'archived' || undefined} data-replay={r.kind === 'replay' || undefined} onClick={onRow}>
      <td><StateMark row={r} /></td>
      <td className={s.cSession}><span className={s.sessionIn}><a className={s.label} href={page}><Text weight="medium" truncate>{r.label || formatId(r.id)}</Text></a></span></td>
      <td className={s.cId}><Id id={r.id} size="xs" /></td>
      {replays && <td className={s.cKind}>{r.kind === 'replay' && <Tag>replay</Tag>}</td>}
      <td className={s.cExternal} title={r.externalId}>{r.externalId && <span className={s.externalIn}><Text size="xs" tone="tertiary" mono truncate>{r.externalId}</Text></span>}</td>
      <td className={s.cPartition}>{r.partition && <Text size="sm" tone="secondary"><EntityRef kind="partition" app={name} id={r.partition} /></Text>}</td>
      <td className={s.cPeople}><People row={r} /></td>
      <td className={s.cIngress}>
        <span className={s.ingressIn}>
          {r.ingress && <Text size="sm" tone="secondary"><EntityRef kind="ingress" app={name} id={r.ingress} /></Text>}
          <Text size="xs" tone="tertiary">{r.root}</Text>
        </span>
      </td>
      <td className={s.cRevision}><Text size="sm" tone="secondary"><EntityRef kind="revision" app={name} id={r.revision} /></Text></td>
      {placements > 1 && <td className={s.cPlacement}><Text size="sm" tone="secondary"><EntityRef kind="placement" id={r.placement} /></Text></td>}
      <td className={cn(s.cSpent, s.num)}><Money micros={r.spent} /></td>
      <td className={cn(s.cSteps, s.num)}><Num value={r.steps} /></td>
      <td className={cn(s.cOpened, s.num)}><Time form="relative" at={r.opened} now={asOf} size="xs" /></td>
      <td className={s.num}><Time form="relative" at={r.lastActivity} now={asOf} size="xs" /></td>
      <td className={s.cPeek}><IconButton size="sm" icon={Peek} label={`Peek at ${r.label || formatId(r.id)}`} onClick={() => onOpen(r.id)} /></td>
    </tr>
  );
}

/** The row's state: the needs-me mark (its room kept on every row, so the states line up), then the state's dot and word. */
function StateMark({ row: r }: { row: SessionsRow }) {
  const st = rowState(r);
  const need = waitingOn(r.needsMe)[0];
  const n = waitingOn(r.needsMe).length;
  return (
    <span className={s.stateIn}>
      <span className={cn(s.needIcon, need?.kind === 'failed' && s.needBad)} title={n > 0 ? `${n} waiting on a human` : undefined}>
        {need && <Icon icon={NEED_ICON[need.kind]} size="sm" />}
        {n > 0 && <span className={s.hidden}>{n} waiting on a human</span>}
      </span>
      <Status tone={st.tone} size="sm" pulse={r.state === 'running'}>{st.word}</Status>
    </span>
  );
}

/** Up to three participants' marks and the count. */
function People({ row: r }: { row: SessionsRow }) {
  const words = r.participants.count === 1 ? 'participant' : 'participants';
  return (
    <span className={s.people} title={`${r.participants.count} ${words}`}>
      <span className={s.stack}>{r.participants.first.map((p, i) => <Avatar key={`${p}${i}`} subject={p} />)}</span>
      <Text size="xs" tone="tertiary" tnum>{r.participants.count}</Text>
      <span className={s.hidden}>{words}</span>
    </span>
  );
}

/** The list's line when nothing matches. */
function Empty({ cols, onClear }: { cols: number; onClear: () => void }) {
  return (
    <tbody>
      <tr className={s.empty}>
        <td colSpan={cols}>
          <span className={s.emptyIn}>
            <Text tone="tertiary">No sessions match.</Text>
            <Button size="sm" variant="tertiary" onClick={onClear}>Clear the filters</Button>
          </span>
        </td>
      </tr>
    </tbody>
  );
}

/** The pages after the first, each read after the previous one's cursor (so a session that opens on top never drops one at a page's edge). */
function PageChain(props: ListProps & { after: string; left: number; shown: number }) {
  const { name, query, after, left, shown, onMore, cols } = props;
  const q = useView(['app.sessions', name, { ...query, after }], appSessionsLoaders(name, { ...query, after }));
  const last = useRef<SessionsView | undefined>(undefined);
  if (q.data) last.current = q.data;
  const v = q.data ?? last.current;
  if (!v) {
    return (
      <tbody className={s.foot}>
        <tr><td colSpan={cols}><Text size="sm" tone="tertiary">{q.isError ? 'The next page could not be read.' : 'Reading the next page…'}</Text></td></tr>
      </tbody>
    );
  }
  const now = shown + v.rows.length;
  return (
    <>
      <Rows {...props} rows={v.rows} />
      {left > 1 && v.next
        ? <PageChain {...props} after={v.next} left={left - 1} shown={now} />
        : <Foot shown={now} total={v.total} next={v.next} onMore={onMore} cols={cols} />}
    </>
  );
}

/** The list's foot: how many of how many are shown, and More while there is a next page. */
function Foot({ shown, total, next, onMore, cols }: { shown: number; total: number; next?: string; onMore: () => void; cols: number }) {
  return (
    <tbody className={s.foot}>
      <tr>
        <td colSpan={cols}>
          <span className={s.footIn}>
            <Text size="sm" tone="tertiary" tnum>{shown} of {total}</Text>
            {next && <Button size="sm" onClick={onMore}>More</Button>}
          </span>
        </td>
      </tr>
    </tbody>
  );
}

/* The session's drawer: the session Overview's above the fold, from the list's own row. */

/** An end reason in words: `max_lifetime` → `max lifetime`. */
const reasonWords = (r: string) => r.replace(/_/g, ' ');

function SessionPeek({ name, id }: { name: string; id: string }) {
  const q = useView(['app.sessions', name, { id }], appSessionsLoaders(name, { id }));
  const r = q.data?.rows[0];
  if (q.data && r) return <SessionPeekBody app={name} row={r} asOf={q.data.asOf} />;
  return (
    <>
      <DrawerHead kind="Session" title={formatId(id)} id={id} page={{ href: href(routes.session(name, id)), label: 'Open page' }} />
      <DrawerBody>
        {q.isPending ? <Text tone="tertiary">Reading the session…</Text>
          : q.isError ? <ViewFailed what="The session" error={q.error} source={q.source} />
          : <Text tone="tertiary">No session {formatId(id)} in {name}.</Text>}
      </DrawerBody>
    </>
  );
}

function SessionPeekBody({ app, row: r, asOf }: { app: string; row: SessionsRow; asOf: string }) {
  const st = rowState(r);
  const ended = r.closedAt !== undefined;
  const elapsed = (ended ? Date.parse(r.closedAt!) : Date.parse(asOf)) - Date.parse(r.opened);
  const ending = ended && r.outcome ? (r.outcome.summary ?? (r.outcome.reason ? `ended: ${reasonWords(r.outcome.reason)}` : undefined)) : undefined;
  const held = r.needsMe.filter((n): n is Extract<AppNeedsMeItem, { kind: 'held' }> => n.kind === 'held');
  useAnsweredVersion();
  const primary = held.find((h) => h.mayAnswer && h.state !== 'answered' && !isAnswered(app, r.id, h.callId))?.callId;
  const n = waitingOn(r.needsMe).length;
  return (
    <>
      <DrawerHead kind="Session" title={r.label || formatId(r.id)} id={r.id} state={<Status tone={st.tone} pulse={r.state === 'running'}>{st.word}</Status>} page={{ href: href(routes.session(app, r.id)), label: 'Open page' }} />
      <DrawerBody>
        <DrawerSection>
          <Text as="p" tone="secondary">
            <Parts>
              {r.externalId && <span>external id <Fact>{r.externalId}</Fact></span>}
              <span>revision <EntityRef kind="revision" app={app} id={r.revision} weight="medium" /></span>
              <span>release <EntityRef kind="release" app={app} id={r.release} weight="medium" /></span>
              {r.ingress && <span>ingress <EntityRef kind="ingress" app={app} id={r.ingress} weight="medium" />{r.root && <> → {r.root}</>}</span>}
              {r.partition && <span>partition <EntityRef kind="partition" app={app} id={r.partition} weight="medium" /></span>}
              <span>placed <EntityRef kind="placement" id={r.placement} weight="medium" /></span>
              <span>{ended ? 'was open' : 'open'} <Fact>{formatDuration(elapsed) ?? '—'}</Fact></span>
              {r.archivedAt && <span>archived <Fact>{formatRelative(new Date(r.archivedAt), new Date(asOf))}</Fact></span>}
            </Parts>
          </Text>
          {r.replayOf && <span><Tag name="replay">of {formatId(r.replayOf.session)}{r.replayOf.step !== undefined && <>@{r.replayOf.step}</>}</Tag></span>}
          {ending && <Text as="p" size="sm" tone="tertiary">{ending}</Text>}
        </DrawerSection>
        {/* the session Overview's figures, small and unboxed: a drawer is a peek, not a page of cards */}
        <DrawerFigures>
          <Figure size="sm" label="Spent" value={formatMoney(r.spent)} sub={r.cap !== undefined ? `of ${formatMoney(r.cap)}` : 'no cap'} />
          <Figure size="sm" label="Steps" value={String(r.steps)} sub={<>last activity <Time form="relative" at={r.lastActivity} now={asOf} size="xs" /></>} />
          <Figure size="sm" label="Participants" value={String(r.participants.count)} sub={r.participants.first.length > 0 ? r.participants.first.join(', ') : 'no one has joined'} />
        </DrawerFigures>
        {/* needs me's rows as the session's Overview draws them, each with its one-choice verbs (the card's) */}
        {/* nothing waiting: no section (a section with nothing to say is left out) */}
        {n > 0 && (
          <DrawerSection title="Needs me" aside={<Text size="sm" weight="medium" tone="warn" tnum>{n} waiting</Text>}>
            <NeedsList app={app} items={r.needsMe} now={asOf} primary={primary} />
          </DrawerSection>
        )}
      </DrawerBody>
    </>
  );
}
