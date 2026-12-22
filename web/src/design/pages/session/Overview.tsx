/*
 * A session's Overview (docs/2026-11-07-design-console-pages.md §3.8.3): Watch the session.
 * Question: what is going on in this session, and who is it happening to? It
 * reads one view, view/overview (docs/2026-11-08-design-console-views.md §5), from the current
 * source.
 *
 * The page template (the owner, 2026-11-08: "if we can nail this page
 * template, it will be the pattern for many pages"). A page of the console is
 * four blocks, top to bottom, in three tiers:
 *
 *   head            tier 1. The eyebrow: a label naming the kind (`Session`), --space-1 above the title row, as every entity page names its kind above its name. The title row: the name, its id tag (a copy control), its state,
 *                   nothing else. Under it one fact line in
 *                   words, secondary (`support · revision r2 · release … ·
 *                   ingress latest · partition default (many) · placed
 *                   store-east · open 1m25s`: each value after its word, so
 *                   nothing is a guess, set in the sentence's own face at
 *                   medium weight, not the mono, since it is read as prose;
 *                   it wraps, no line starting with a middot), then the
 *                   labels as quiet tags (`channel: web`), then the action
 *                   bar under them, flush with their edge: the session's
 *                   verbs as one hairline toolbar (ActionBar: Terminate,
 *                   danger, until its confirmation takes the bar's place;
 *                   Archive once closed; room for more).
 *                   Right of them, the page's cyanotype plate (Cyanotype,
 *                   figure/plates.ts; decorative, never a link), on a grid of
 *                   the band's proportions: its slot the metrics' right two
 *                   thirds, its right edge the band's, as tall as the text
 *                   and adding no height. No border, no card.
 *   band            tier 2. Two blocks across the content width, both from
 *                   the top, nothing stretched. Left (2fr), the thing's own
 *                   card, borderless: what an operator comes to see that the
 *                   head does not say, here the participants (the count by
 *                   the title; the seven most recently active, a row each: the
 *                   mark, its ring the presence, the name, the audience as a quiet
 *                   word, → the seat (its KindMark and plain name), how long ago; then the rest as a stack
 *                   and +N, to Chat). Right (3fr), the metrics: a CardGrid
 *                   (the kit's: bordered cards in --card-col by --card-row
 *                   increments, packed dense, the page's order the priority).
 *                   Cost is 2 × 2, the xl figure (lg where the grid is one
 *                   column), its spend so far as a line pinned to the card's
 *                   foot; steps and the turn 1 × 1 (its foot: where the turn
 *                   is, the last activity); errors 1 × 1 (its foot: the evals
 *                   that graded it, to the quality page). A figure appears
 *                   once on the page. A list in the band shows
 *                   at most seven rows, in the page's priority order (needs me
 *                   first where that is the rule), then one quiet line, +N
 *                   more, linking to the list's own page; the band never
 *                   grows with the data.
 *   the action      tier 1. Needs me, full width under the band: while anything
 *                   waits, on the soft paper with the hazard's edge at its start
 *                   and its count in the hazard's tone beside the heading, the
 *                   one block lifted off the page; with nothing waiting, not
 *                   drawn at all (a section with nothing to say is left out,
 *                   owner review 2026-11-10; the bar's vitals say 0). An item a row of one
 *                   anatomy, four columns: the kind's icon in its tone (held
 *                   call a raised hand, failed a warning triangle, parked a
 *                   pause), the kind as a word, what it is on two lines, the
 *                   verbs at the right edge (a held call: approve, deny,
 *                   answer; a failure: open its step; a park: unpark, raise
 *                   cap). Ruled between items.
 *   the lists       tier 3. Full width, flat, under section headings: the mini
 *                   topology (a row an actor: name, state, inclusive spend, last
 *                   step, as one table), recent activity (each to its step),
 *                   then memory and documents as lines. Rows ruled with a
 *                   hairline between them, never above the first or under the
 *                   last; space, not rules, sets the blocks apart.
 *
 * The rail holds the level's nav and its three vitals, nothing of the page's.
 *
 * The one primary action is Approve on the first held call the operator may
 * answer: a session that holds a call is waiting on exactly that. With nothing
 * held, no button is primary (Watch is hands off). A held call's verbs answer
 * it (HeldVerbs.tsx: `call.answer` through @arbor/client, as whoever the
 * console is); unpark and raise cap only log for now, each naming its route
 * (data/views.ts OVERVIEW_ROUTES).
 *
 * On a development node (console/identity.ts) each participant's row ends in
 * Act as: the console mints their token and acts as them, so a post or an
 * answer is theirs. The page itself stays the operator's read (infra/client.ts
 * `operatorSession`): a participant's own view has no spend or steps to draw.
 *
 * Responsive (a container query on the page's root, so the shell's rail and a
 * narrow frame both count):
 *   1440  the band in one row, the participants 2fr beside the metrics 3fr
 *         (four card columns: cost 2 × 2 at xl, steps and errors beside it); the head's
 *         drawing --figure-head (150) tall, about as tall as the text with
 *         its action bar
 *   1024  the participants, then the metrics grid under them at the full
 *         width; the head on three columns, its drawing in the last,
 *         --figure-head-sm (90) tall; the fact line may wrap
 *   768   as 1024; the rail is a drawer and the drawing is hidden, the head
 *         as tall as its text
 *   600   the CardGrid packs what fits (cost 2 × 2 and the others beside or
 *         under it); under two card columns, every card one wide
 *   390   one column: the action bar under the labels; the participants,
 *         then each metric card under it;
 *         needs me's rows keep the icon and the kind on the first line, what
 *         under them and the verbs under that; the mini topology becomes its
 *         line of counts; the tail's rows on two lines
 */
import { useState } from 'react';
import {
  ActorName, Avatar, Button, Card, Field, TextInput, CardGrid, Count, Deadline, Drawer, DrawerBody, DrawerDocument, DrawerFoot, DrawerForm, DrawerHead, DrawerSection, EntityRef, Figure, Icon, KindMark, Label, Panel, Retry, Stack, Status, Text, Time, Title, Tooltip, TreeBranch, JsonInput, Money,
  type IconGlyph,
} from '../..';
import { Alert, ArrowRight, Check, Coin, Held, Pause, X } from '../../icons';
import { cn } from '../../cn';
import { formatMoney, formatNum } from '../../values/format';
import { useQueryState } from '../../console/query';
import { overviewLoaders } from '../../data/session';
import { useView } from '../../data/useView';
import { waitingOn, type NeedsMeItem, type SessionOverviewView, type SpendCap, type TopologyNode } from '../../data/views';
import { isAnswered, useAnsweredVersion, useSettledSession } from '../../data/answered';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import type { JsonError } from '../../editor/jsonErrors';
import { SessionHead, SessionLifecycle } from './SessionHead';
import { ConnectVerbs, holdOf, holdWords } from './Connect';
import { AnsweredNote, HeldVerbs, heldWaits, heldWord, INTERRUPTED_WORD, promptHead, useAnsweredCall } from './HeldVerbs';
import { alreadyWords, approval, useSessionWrites, useWrite } from '../../data/sessionWrites';
import { ActAsButton } from '../../console/ActAs';
import { useMe } from '../../console/identity';
import { inTreeOrder, tallyLine } from './tree';
import s from './Overview.module.css';

export function Overview({ app, id }: { app: string; id: string }) {
  const q = useView(['session.overview', app, id], overviewLoaders(app, id));
  if (q.isPending) return <ViewLoading what="the session" />;
  if (q.isError) return <ViewFailed what="The session's overview" error={q.error} source={q.source} />;
  return <OverviewBody view={q.data} />;
}

/** A verb's stand-in until it is wired: logs what it would call. */
function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

const PEEK = 'peek';

export function OverviewBody({ view }: { view: SessionOverviewView }) {
  const q = useQueryState();
  const peek = q.get(PEEK);
  const held = view.needsMe.filter((n): n is Extract<NeedsMeItem, { kind: 'held' }> => n.kind === 'held');
  useAnsweredVersion();
  useSettledSession(view.head.app, view.head.id, held.map((h) => h.callId));
  // the page's one primary is the first call still waiting on this reader: one already answered is not
  const primary = held.find((h) => h.mayAnswer && h.state !== 'answered' && !isAnswered(view.head.app, view.head.id, h.callId))?.callId;
  const answering = answeringOf(held, peek);

  return (
    <div className={s.page}>
      <Head view={view} />
      <Band view={view} />
      <NeedsMe view={view} primary={primary} onAnswer={(callId, mode) => q.set({ [PEEK]: answerPeek(callId, mode) })} />
      <MiniTopology view={view} />
      <div className={s.fold}>
        <RecentActivity view={view} />
        <Lines view={view} />
      </div>
      <AnswerDrawer app={view.head.app} session={view.head.id} call={answering?.call} mode={answering?.mode} now={view.asOf} onClose={() => q.close(PEEK)} />
    </div>
  );
}

/* The head: the session's (SessionHead.tsx), shared with its child pages, with the Overview's plate. */

function Head({ view }: { view: SessionOverviewView }) {
  const h = view.head;
  return (
    <SessionHead
      head={h}
      labels={view.labels}
      // the session's lifecycle verbs are the Overview's bar alone; a child page's bar holds its own verbs
      actions={<SessionLifecycle head={h} actors={view.miniTopology.length} held={waitingOn(view.needsMe).filter((n) => n.kind === 'held').length} />}
      plate="session.overview"
    />
  );
}

/*
 * The band: the participants' card beside the metrics grid, both from the top. The grid holds N metric cards, each as
 * tall as its own content; cost is the one exaggerated (two columns, the xl figure, its spend line under it).
 */

function Band({ view }: { view: SessionOverviewView }) {
  const { spend, steps } = view;
  return (
    <section className={s.band} aria-label="Status">
      <Panel surface="none" label="Participants">
        <ParticipantsCard view={view} />
      </Panel>
      <div className={s.metrics}>
        <CardGrid label="Metrics">
          <Card cols={2} rows={2}>
            <Panel surface="panel" padding="md" label="Spent of cap">
              <div className={cn(s.stat, s.cost)}>
                <Figure size="xl" label="Spent of cap" value={formatMoney(spend.spent)} sub={<CapSub spend={spend} />} />
                <Spark series={spend.series} label={`spend so far over ${spend.series.length} steps`} />
                <ModeLine spend={spend} />
              </div>
            </Panel>
          </Card>
          <Card>
            <Panel surface="panel" padding="md" label="Steps">
              <div className={s.stat}>
                <Figure size="sm" label="Steps" value={String(steps.count)} sub={steps.turn ? `turn ${steps.turn.number}` : undefined} />
                <Text size="xs" tone="tertiary">
                  {steps.turn && `${steps.turn.actor} at step ${steps.turn.step} · `}last activity <Time form="relative" at={view.head.lastActivity} now={view.asOf} size="xs" />
                </Text>
              </div>
            </Panel>
          </Card>
          <Card>
            <Panel surface="panel" padding="md" label="Errors">
              <div className={s.stat}>
                <Figure size="sm" label="Errors" value={String(view.errors)} sub="in the window" />
                {view.gradedBy !== undefined && view.gradedBy > 0 && (
                  <a className={s.footLink} href={href(routes.sessionPage(view.head.app, view.head.id, 'quality'))}>graded by {view.gradedBy} {view.gradedBy === 1 ? 'eval' : 'evals'}</a>
                )}
              </div>
            </Panel>
          </Card>
        </CardGrid>
      </div>
    </section>
  );
}

/** How many participants the card shows as rows; the rest are a stack of marks and a count. */
const SHOWN = 7;
/** How many marks the stack under the rows draws. */
const STACKED = 5;

/**
 * The participants' card, borderless (a short list, not a figure): the seven
 * most recently active, a row each on one line (the mark, its ring live while
 * active; the name, `you` after the operator's; the audience as a quiet word; → the
 * actor they are joined at, its kind mark and plain name; how long since they were last active,
 * at the right), spaced, not ruled. Under them, when there are more, the next
 * marks, initials and all, in a stack and `+N` for everyone not in the rows, the line
 * a link to the Chat page, where the people are (no participants page yet).
 */
function ParticipantsCard({ view }: { view: SessionOverviewView }) {
  const people = [...view.participants].sort((a, b) => (b.lastActiveAt ?? b.joinedAt).localeCompare(a.lastActiveAt ?? a.joinedAt));
  // a development node's Act as: the column is drawn only there
  const me = useMe();
  const dev = me.dev === 'on';
  const rows = people.slice(0, SHOWN);
  const rest = people.slice(SHOWN);
  /** The seat's kind, from the topology by name: the same mark the topology's rows carry. */
  const seatKind = (seat: string) => {
    const node = view.miniTopology.find((n) => n.name === seat);
    return node ? <KindMark kind={node.kind} instanced={node.instanced} /> : null;
  };
  return (
    <div className={s.peopleCard}>
      <span className={s.peopleHead}>
        <Label as="h2">Participants</Label>
        <Count>{people.length}</Count>
      </span>
      {people.length === 0 ? <Text tone="tertiary">no one has joined</Text> : (
        <ul className={s.people} data-dev={dev || undefined}>
          {rows.map((p) => (
            <li key={p.identity + p.seat} className={s.person} data-active={p.active || undefined}>
              <Avatar subject={p.identity} presence={p.active ? 'active' : 'idle'} />
              <span className={s.hidden}>{p.active ? 'active' : 'idle'}</span>
              <span className={s.personName}>
                <Text weight="medium">{p.identity}</Text>
                {p.you && <Text tone="tertiary">you</Text>}
                {/* the audience, quiet: a word after the name, not a tag */}
                <Text size="xs" tone="tertiary">{p.audience}</Text>
              </span>
              <span className={s.personSeat}>
                <Text tone="tertiary">→</Text>
                {seatKind(p.seat)}
                {/* the plain name: a lane's dot means something in the topology and the ledger, not beside a seat */}
                <ActorName name={p.seat} />
              </span>
              <span className={s.personWhen}><Time form="relative" at={p.lastActiveAt ?? p.joinedAt} now={view.asOf} size="xs" /></span>
              {dev && (
                <span className={s.personAct}>
                  {/* not for you (you are them already), nor for someone who left */}
                  {!p.you && !p.leftAt && me.acting?.subject !== p.identity && <ActAsButton as={{ audience: p.audience, subject: p.identity }} label="Act as" name={`Act as ${p.identity}, ${p.audience}`} />}
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      {rest.length > 0 && (
        <a className={s.crowd} href={href(routes.sessionPage(view.head.app, view.head.id, 'chat'))} aria-label={`${rest.length} more participants, in Chat`}>
          {/* the next marks with their initials, overlapped by a quarter, the paper between them */}
          <span className={s.stack}>{rest.slice(0, STACKED).map((p) => <Avatar key={p.identity + p.seat} subject={p.identity} />)}</span>
          <Text size="sm" tone="tertiary" tnum>+{rest.length}</Text>
        </a>
      )}
    </div>
  );
}

type Spend = SessionOverviewView['spend'];

/** The cap nearest its limit, by the share of it used; the money cap where there is no other (none: no cap). */
export function nearestCap(spend: Spend): SpendCap | undefined {
  const caps = spend.caps.length > 0 ? spend.caps : spend.cap !== undefined ? [{ kind: 'money' as const, limit: spend.cap, used: spend.spent }] : [];
  const share = (c: SpendCap) => (c.limit > 0 ? c.used / c.limit : 0);
  return caps.reduce<SpendCap | undefined>((best, c) => (best === undefined || share(c) > share(best) ? c : best), undefined);
}

/** A cap after the spend: `of $0.1000`, `of 500 steps`, `of lookup-order's $0.0200`. */
function capWords(c: SpendCap): string {
  if (c.kind === 'steps') return `of ${formatNum(c.limit)} steps`;
  if (c.kind === 'money') return `of ${formatMoney(c.limit)}`;
  return `of ${c.scope ?? 'an actor'}'s ${formatMoney(c.limit)}`;
}

/**
 * The figure's sub: the nearest cap by share used. Where that is not the money
 * cap, the money cap is its tooltip, so the spend is still read against it.
 */
function CapSub({ spend }: { spend: Spend }) {
  const near = nearestCap(spend);
  if (!near) return <>no cap</>;
  const money = spend.caps.find((c) => c.kind === 'money') ?? (spend.cap !== undefined ? { kind: 'money' as const, limit: spend.cap, used: spend.spent } : undefined);
  if (near.kind === 'money' || !money) return <>{capWords(near)}</>;
  return (
    <Tooltip label={`${formatMoney(spend.spent)} ${capWords(money)}`}>
      <span className={s.capSub} tabIndex={0} data-cap={near.kind}>{capWords(near)}</span>
    </Tooltip>
  );
}

/**
 * The spend card's foot: how the loop is behaving because of money, when that
 * is not normal (conserving, wrapping up, exhausted with what a new message
 * meets), in the state's ink.
 */
function ModeLine({ spend }: { spend: Spend }) {
  const money = spend.caps.find((c) => c.kind === 'money');
  const words = modeWords(spend.mode, spend.onExhausted, money);
  if (!words) return null;
  return <Text size="xs" weight="medium" tone={spend.mode === 'exhausted' ? 'bad' : 'warn'}>{words}</Text>;
}

export function modeWords(mode: Spend['mode'], onExhausted: Spend['onExhausted'], money?: SpendCap): string | undefined {
  switch (mode) {
    case 'conserve': return money?.wrapUp !== undefined ? `conserving · wraps up at ${formatMoney(money.wrapUp)}` : 'conserving';
    case 'wrap_up': return money ? `wrapping up · exhausted at ${formatMoney(money.limit)}` : 'wrapping up';
    case 'exhausted': return onExhausted === 'refuse' ? 'exhausted · new messages are refused' : 'exhausted · a new message gets one last reply';
    default: return undefined;
  }
}

/** The spend so far as a small line: the series' shape against its own peak (a share of the cap would be flat). */
function Spark({ series, label }: { series: readonly number[]; label: string }) {
  if (series.length < 2) return null;
  const peak = Math.max(...series, 1);
  const pts = series.map((v, i) => `${((i / (series.length - 1)) * 100).toFixed(2)},${(23 - (v / peak) * 22).toFixed(2)}`).join(' ');
  return (
    <svg className={s.spark} viewBox="0 0 100 24" preserveAspectRatio="none" role="img" aria-label={label}>
      <polyline points={pts} fill="none" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

/**
 * Needs me, the action: while anything waits, lifted onto the soft paper with
 * the hazard's edge at its start and the count beside the heading in the
 * hazard's tone; with nothing waiting, nothing at all.
 */
function NeedsMe({ view, primary, onAnswer }: { view: SessionOverviewView; primary?: string; onAnswer: (callId: string, mode?: 'result') => void }) {
  if (view.needsMe.length === 0) return null;
  const n = waitingOn(view.needsMe).length;
  return (
    <section className={cn(s.needs, s.waiting)} aria-labelledby="overview-needs" data-waiting>
      <div className={s.blockHeadStart}>
        <Title level="section" id="overview-needs">Needs me</Title>
        <Text size="sm" weight="medium" tone="warn" tnum>{n} waiting</Text>
      </div>
      <ul className={s.needsList}>
        {view.needsMe.map((item) => (
          <li key={needKey(item)} className={cn(s.need, s[item.kind])}>
            <NeedItem app={view.head.app} session={view.head.id} item={item} now={view.asOf} primary={item.kind === 'held' && item.callId === primary} onAnswer={onAnswer} />
          </li>
        ))}
      </ul>
    </section>
  );
}

const needKey = (n: NeedsMeItem) => (n.kind === 'held' ? `held:${n.callId}` : `${n.kind}:${n.actor}:${'step' in n ? n.step : n.since}`);

/** Each kind's symbol and word, one thing wherever it appears (the recent activity's held mark is the same icon). */
const KIND: Record<NeedsMeItem['kind'], { icon: IconGlyph; word: string }> = {
  held: { icon: Held, word: 'Held call' },
  failed: { icon: Alert, word: 'Failed' },
  park: { icon: Pause, word: 'Parked' },
};

/**
 * An item, one anatomy for every kind (the row is a subgrid of the list, so the
 * columns line up): the kind's icon in its tone, the kind as a word, what it is
 * on two lines (its subject over its detail), its verbs at the right.
 */
function NeedItem({ app, session, item, now, primary, onAnswer }: { app: string; session: string; item: NeedsMeItem; now: string; primary: boolean; onAnswer: (callId: string, mode?: 'result') => void }) {
  const { navigate } = useQueryState();
  const kind = KIND[item.kind];
  const lead = (
    <>
      <span className={s.needIcon}><Icon icon={kind.icon} size="md" /></span>
      <Text weight="medium">{item.kind === 'held' ? heldWord(item, kind.word) : kind.word}</Text>
    </>
  );
  const hold = holdOf(item);
  if (item.kind === 'held') {
    return (
      <>
        {lead}
        <span className={s.needText}>
          <span className={s.needLine}>
            <Text mono weight="medium">{item.call}</Text>
            <Text tone="secondary">{hold ? holdWords(hold) : heldWaits(item)}</Text>
          </span>
          {/* what the tool asked (or, for an interrupted call, the runtime: why it waits), in its own words: the sentence the approver needs, in place of the arguments (the drawer has them) */}
          {/* a row that opens the drawer (an answer, a connection's details) shows the prompt's first line; one that cannot shows it whole, its line breaks kept */}
          {item.prompt && <span className={cn(s.needLine, s.prompt)}><Text tone="secondary">{hold || item.mayAnswer ? promptHead(item.prompt) : item.prompt}</Text></span>}
          <span className={s.needLine}>
            <EntityRef kind="actor" app={app} session={session} id={item.actor}><ActorName name={item.actor} lane={item.lane} size="xs" /></EntityRef>
            <Text size="xs" tone="tertiary">{item.step !== undefined && `step ${item.step} · `}<Time form="relative" at={item.since} now={now} size="xs" />{item.to && ` · asked of ${item.to}`}</Text>
            {!item.prompt && <Text size="xs" tone="tertiary" mono truncate>{argsLine(item.args)}</Text>}
            {item.expiresAt && <span className={s.deadline}><Deadline at={item.expiresAt} now={now} /></span>}
          </span>
        </span>
        {hold ? (
          // a connection's hold is answered by the node's callback, never here: Connect opens its link; no link, no verb
          <span className={s.verbs}>
            {hold.url ? <ConnectVerbs app={app} session={session} hold={hold} now={now} primary={primary} /> : <Text size="xs" tone="tertiary">{item.to ? `waiting on ${item.to} to connect` : 'you may not connect it'}</Text>}
            <Button size="sm" variant="tertiary" onClick={() => onAnswer(item.callId)}>Details…</Button>
          </span>
        ) : item.mayAnswer ? (
          <span className={s.verbs}>
            <HeldVerbs app={app} session={session} item={item} primary={primary} onAnswer={(mode) => onAnswer(item.callId, mode)} />
          </span>
        ) : (
          <span className={s.verbs}><Text size="xs" tone="tertiary">you may not answer it</Text></span>
        )}
      </>
    );
  }
  if (item.kind === 'failed') {
    return (
      <>
        {lead}
        <span className={s.needText}>
          <span className={s.needLine}>
            <EntityRef kind="actor" app={app} session={session} id={item.actor}><ActorName name={item.actor} lane={item.lane} emphasis /></EntityRef>
            <Text tone="bad">{item.reason}</Text>
          </span>
          <span className={s.needLine}>
            <Text size="xs" tone="tertiary">at step {item.step} · <Time form="relative" at={item.at} now={now} size="xs" /></Text>
          </span>
        </span>
        <span className={s.verbs}>
          <Button size="sm" icon={ArrowRight} onClick={() => navigate(routes.step(app, session, item.step))}>Open step {item.step}</Button>
        </span>
      </>
    );
  }
  return (
    <>
      {lead}
      <span className={s.needText}>
        <span className={s.needLine}>
          <EntityRef kind="actor" app={app} session={session} id={item.actor}><ActorName name={item.actor} lane={item.lane} emphasis /></EntityRef>
          <Text tone="secondary">{item.reason}</Text>
        </span>
        <span className={s.needLine}>
          <Time form="relative" at={item.since} now={now} size="xs" />
        </span>
      </span>
      <span className={s.verbs}>
        {/* TODO: agent.unpark (POST /v1/apps/{app}/sessions/{id}/agents/{agent}/unpark); caps.set (PUT /v1/apps/{app}/sessions/{id}/caps) */}
        <Button size="sm" onClick={() => would(item.routes.unpark, 'unpark', { session, actor: item.actor })}>Unpark</Button>
        <Button size="sm" icon={Coin} onClick={() => would(item.routes.caps, 'raise cap', { session })}>Raise cap</Button>
      </span>
    </>
  );
}

/** A call's arguments on one line: `order: A-20481`. */
function argsLine(args: Record<string, unknown>): string {
  return Object.entries(args).map(([k, v]) => `${k}: ${typeof v === 'string' ? v : JSON.stringify(v)}`).join(', ');
}

/* The mini topology: the tree in miniature, a row an actor; at 390 a line of counts. */

function MiniTopology({ view }: { view: SessionOverviewView }) {
  const { app, id } = view.head;
  const rows = inTreeOrder<TopologyNode>(view.miniTopology);
  return (
    <section className={s.topology} aria-labelledby="overview-topology">
      <div className={s.blockHead}>
        <Title level="section" id="overview-topology">Topology</Title>
        <a className={s.link} href={href(routes.sessionPage(app, id, 'topology'))}>{tallyLine(view.miniTopology)}</a>
      </div>
      <ul className={s.tree}>
        {rows.map(({ node, depth, last, ancestors }) => (
          <li key={node.name} className={s.node}>
            <span className={s.nodeName}>
              {depth > 0 && <TreeBranch ancestors={ancestors} last={last} />}
              <KindMark kind={node.kind} instanced={node.instanced} /><EntityRef kind="actor" app={app} session={id} id={node.name}><ActorName name={node.name} lane={node.lane} /></EntityRef>
            </span>
            <span className={s.nodeState}>
              {node.retry ? <Retry retry={node.retry} now={view.asOf} size="sm" /> : <Status tone={node.tone} size="sm" pulse={node.tone === 'live'}>{node.state}</Status>}
              {/* the agent's own status line, quiet: what it says it is doing */}
              {node.says?.status && <Text size="xs" tone="tertiary" truncate>{node.says.status}</Text>}
            </span>
            <span className={s.nodeSpend}><Money micros={node.inclusive} /></span>
            <span className={s.nodeLast}>
              {node.lastStep !== undefined
                ? <Text size="xs" tone="tertiary" tnum>step {node.lastStep}{node.lastAt && <> · <Time at={node.lastAt} now={view.asOf} size="xs" /></>}</Text>
                // the node names a step within its tail alone: an actor whose steps are older says when its last turn ran
                : node.lastTurnAt
                  ? <span title="its steps are older than the newest steps this view reads"><Text size="xs" tone="tertiary">last turn <Time at={node.lastTurnAt} now={view.asOf} size="xs" /></Text></span>
                  : <Text size="xs" tone="tertiary">no steps</Text>}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

/* Below: the ledger's tail across actors, and memory and documents as lines. */

function RecentActivity({ view }: { view: SessionOverviewView }) {
  return (
    <section className={s.activity} aria-labelledby="overview-activity">
      <div className={s.blockHead}>
        <Title level="section" id="overview-activity">Recent activity</Title>
        <a className={s.link} href={href(routes.sessionPage(view.head.app, view.head.id, 'ledger'))}>Ledger</a>
      </div>
      <ol className={s.events}>
        {view.recentActivity.map((e) => (
          <li key={`${e.pos ?? e.step}:${e.at}:${e.actor}`} className={s.event}>
            <span className={s.when}>
              <Time form="precise" at={e.at} now={view.asOf} size="xs" />
              <EntityRef kind="actor" app={view.head.app} session={view.head.id} id={e.actor}><ActorName name={e.actor} lane={e.lane} size="xs" /></EntityRef>
            </span>
            <span className={s.what}>
              {e.held && <span className={s.heldMark}><Icon icon={Held} size="sm" /></span>}
              <Text tone={e.bad ? 'bad' : 'primary'}>{e.head}</Text> <Text tone={e.bad ? 'bad' : 'secondary'}>{e.detail}</Text>
            </span>
            {e.step !== undefined && <a className={s.stepLink} href={href(routes.step(view.head.app, view.head.id, e.step))}>step {e.step}</a>}
          </li>
        ))}
      </ol>
    </section>
  );
}

function Lines({ view }: { view: SessionOverviewView }) {
  // the node's view carries neither (the memory and artifacts modules' views own them): no lines
  if (!view.memory && !view.documents) return null;
  const notes = view.memory?.notes;
  const docs = view.documents?.count;
  return (
    <Stack gap="2" as="section" aria-label="Memory and documents">
      {notes !== undefined && <Text tone="secondary"><Label>Memory</Label> {notes === 0 ? 'no notes' : `${notes} ${notes === 1 ? 'note' : 'notes'}`}</Text>}
      {docs !== undefined && <Text tone="secondary"><Label>Documents</Label> {docs === 0 ? 'none' : `${docs} ${docs === 1 ? 'document' : 'documents'}`}</Text>}
    </Stack>
  );
}

/* The answer drawer: the call as recorded, and the answer's form (the actor's page opens the same drawer for the call it holds). */

type HeldCall = Extract<NeedsMeItem, { kind: 'held' }>;

/** The answer drawer's peek: `call:<id>`, or `result:<id>` for an interrupted call opened at its result (It already ran…). */
export const answerPeek = (callId: string, mode?: 'result'): string => `${mode ?? 'call'}:${callId}`;

/** The held call a peek opens the answer drawer on, and whether at an interrupted call's result. */
export function answeringOf(held: readonly HeldCall[], peek: string | null): { call: HeldCall; mode?: 'result' } | undefined {
  const call = held.find((h) => peek === answerPeek(h.callId) || (h.interrupted && peek === answerPeek(h.callId, 'result')));
  if (!call) return undefined;
  return peek === answerPeek(call.callId, 'result') ? { call, mode: 'result' } : { call };
}

/** The answer drawer, open while a held call is being answered (`?peek=call:<id>`; an interrupted call's at its result, `?peek=result:<id>`). */
export function AnswerDrawer({ app, session, call, mode, now, onClose }: { app: string; session: string; call?: HeldCall; mode?: 'result'; now: string; onClose: () => void }) {
  const hold = call ? holdOf(call) : undefined;
  return (
    <Drawer open={call !== undefined} onClose={onClose}>
      {call && (hold
        ? <ConnectionPeek app={app} session={session} call={call} now={now} />
        : <AnswerForm key={`${call.callId}:${mode ?? ''}`} app={app} session={session} call={call} now={now} onDone={onClose} {...(mode ? { mode } : {})} />)}
    </Drawer>
  );
}

/**
 * A connection's hold in the drawer: nothing to type, since the node's callback
 * answers it. The call as recorded and its arguments, Connect and Decline in
 * the foot (no link on the hold: no verbs, and the foot says who may connect).
 */
export function ConnectionPeek({ app, session, call, now }: { app: string; session: string; call: HeldCall; now: string }) {
  const hold = holdOf(call)!;
  const args = JSON.stringify(call.args, null, 2);
  return (
    <>
      <DrawerHead
        kind="Held call"
        title={`Connect ${hold.connection}`}
        state={<Status tone="warn">Waiting to connect</Status>}
        page={call.step !== undefined ? { href: href(routes.step(app, session, call.step)), label: `Open step ${call.step}` } : undefined}
      />
      <DrawerBody>
        <DrawerSection>
          <Text size="xs" tone="tertiary">
            <EntityRef kind="actor" app={app} session={session} id={call.actor}><ActorName name={call.actor} lane={call.lane} size="xs" /></EntityRef>{call.step !== undefined && ` · step ${call.step}`} · held <Time form="relative" at={call.since} now={now} size="xs" />
            {call.to && ` · asked of ${call.to}`}
            {call.expiresAt && <> · <Deadline at={call.expiresAt} now={now} /></>}
          </Text>
        </DrawerSection>
        <DrawerSection title="It waits on">
          <Text as="p" size="base">{call.call} needs {hold.connection} connected: the person opens the provider&apos;s page, signs in and allows it; the node then answers the call itself.</Text>
        </DrawerSection>
        <DrawerDocument label="Arguments" value={args} lines={Math.min(6, args.split('\n').length)} />
      </DrawerBody>
      <DrawerFoot label="Connection actions" note={hold.url ? 'The link opens in a new tab; one older than ten minutes is renewed first.' : `Only ${call.to ?? 'the holder'} may connect it.`}>
        <ConnectVerbs app={app} session={session} hold={hold} now={now} primary size="md" />
      </DrawerFoot>
    </>
  );
}

/**
 * The drawer's parts: the head (the held call, its step's page), the call as
 * recorded (who, when, what it asks), the arguments as a read-only document,
 * then the answer the call waits for (domain.CheckCallAnswer): an approval's
 * note with Approve and Deny in the foot; a client call's result, checked
 * against its schema as it is typed, with Send answer. An interrupted call
 * (the runtime asks after a restart; its prompt is why) is an approval with a
 * third answer: Run again, Don't run, and It already ran…, which opens its
 * result (JSON, null when not known), sent as {result} with no approved; the
 * drawer opens there when `mode` is `result`. Sent through `call.answer` as
 * whoever the console is; the drawer closes when the node takes it, and says
 * the node's reason when it does not.
 */
export function AnswerForm({ app, session, call, now, onDone, mode }: { app: string; session: string; call: HeldCall; now: string; onDone?: () => void; mode?: 'result' }) {
  // the answer starts from the call's own arguments, so the schema says at once what is still missing
  const [value, setValue] = useState(() => JSON.stringify(call.args, null, 2));
  const [note, setNote] = useState('');
  const [errors, setErrors] = useState<JsonError[]>([]);
  const interrupted = call.interrupted === true;
  // an interrupted call's third answer: it already ran, and the person gives its result (null: it ran, its result not known)
  const [ran, setRan] = useState(interrupted && mode === 'result');
  const [result, setResult] = useState('null');
  const [resultErrors, setResultErrors] = useState<JsonError[]>([]);
  const writes = useSessionWrites();
  const w = useWrite();
  // answered already (by the viewer, or the node says so): the foot says so in place of its verbs
  const answered = useAnsweredCall(app, session, call);
  const args = JSON.stringify(call.args, null, 2);
  const isApproval = call.reason === 'approval';
  const send = async (answer: Parameters<typeof writes.answer>[3]) => {
    if (await w.run(() => writes.answer(app, session, call.callId, answer, call.agent))) onDone?.();
  };
  // a call that is no longer waiting closes the drawer as an answer does (the reads are made again, so its row goes); the words are for a drawer that stays open
  const refused = w.already
    ? <span role="status"><Text size="sm" tone="tertiary">{alreadyWords(w.said, call.call)}</Text></span>
    : w.error ? <Text size="sm" tone="bad">{`The node did not take the answer: ${w.error}`}</Text> : undefined;
  return (
    <>
      <DrawerHead
        kind="Held call"
        title={interrupted ? `Run ${call.call} again?` : `Answer ${call.call}`}
        state={<Status tone="warn">{interrupted ? INTERRUPTED_WORD : isApproval ? 'Held for approval' : 'Waiting'}</Status>}
        page={call.step !== undefined ? { href: href(routes.step(app, session, call.step)), label: `Open step ${call.step}` } : undefined}
      />
      <DrawerForm label="Answer" onSubmit={(e) => {
        e.preventDefault();
        if (answered) return;
        if (ran) {
          if (resultErrors.length > 0) return;
          void send({ result: JSON.parse(result) as unknown });
          return;
        }
        if (isApproval) { void send(approval(true, note)); return; }
        if (errors.length > 0) return;
        void send({ result: JSON.parse(value) as unknown });
      }}>
        <DrawerBody>
          <DrawerSection>
            <Text size="xs" tone="tertiary">
              <EntityRef kind="actor" app={app} session={session} id={call.actor}><ActorName name={call.actor} lane={call.lane} size="xs" /></EntityRef>{call.step !== undefined && ` · step ${call.step}`} · held <Time form="relative" at={call.since} now={now} size="xs" />
              {call.to && ` · asked of ${call.to}`}
              {call.expiresAt && <> · <Deadline at={call.expiresAt} now={now} /></>}
            </Text>
          </DrawerSection>
          {call.prompt && (
            // an interrupted call's prompt is the runtime's, not the tool's: why it waits
            <DrawerSection title={interrupted ? 'Why it waits' : 'It asks'}>
              {/* the whole prompt, its line breaks and indents kept, long paths wrapping */}
              <div className={s.promptWhole}><Text as="p" size="base">{call.prompt}</Text></div>
            </DrawerSection>
          )}
          <DrawerDocument label="Arguments" value={args} lines={Math.min(6, args.split('\n').length)} />
          {ran ? (
            <JsonInput
              label="Its result"
              value={result}
              onChange={setResult}
              onValidate={setResultErrors}
              hint={`What ${call.call} returned, as JSON; null when it ran but its result is not known.`}
              lines={6}
            />
          ) : isApproval ? (
            <DrawerSection title="Your answer">
              <Field label="Note" hint="Optional: why, for whoever reads the call later.">
                <TextInput name="note" value={note} onChange={(e) => setNote(e.target.value)} disabled={w.busy} />
              </Field>
            </DrawerSection>
          ) : (
            <JsonInput
              label="The answer"
              value={value}
              onChange={setValue}
              schema={call.schema}
              onValidate={setErrors}
              hint={call.schema ? `Checked against ${call.call}'s declared result.` : undefined}
              lines={10}
            />
          )}
        </DrawerBody>
        <DrawerFoot label="Answer actions" note={answered ? undefined : refused}>
          {answered ? (
            <AnsweredNote />
          ) : ran ? (
            <>
              <Button type="submit" variant="primary" disabled={resultErrors.length > 0 || w.busy}>Send its result</Button>
              <Button variant="tertiary" disabled={w.busy} onClick={() => setRan(false)}>Back</Button>
            </>
          ) : interrupted ? (
            <>
              <Button type="submit" variant="primary" icon={Check} disabled={w.busy}>Run again</Button>
              <Button icon={X} disabled={w.busy} onClick={() => void send(approval(false, note))}>Don&apos;t run</Button>
              <Button disabled={w.busy} onClick={() => setRan(true)}>It already ran: give its result</Button>
            </>
          ) : isApproval ? (
            <>
              <Button type="submit" variant="primary" icon={Check} disabled={w.busy}>Approve</Button>
              <Button icon={X} disabled={w.busy} onClick={() => void send(approval(false, note))}>Deny</Button>
            </>
          ) : (
            <Button type="submit" variant="primary" disabled={errors.length > 0 || w.busy}>Send answer</Button>
          )}
        </DrawerFoot>
      </DrawerForm>
    </>
  );
}
