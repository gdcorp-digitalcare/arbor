/*
 * An app's Operations (docs/2026-11-07-design-console-pages.md §3.7.1): Handle the app. Question: does anything in it
 * need me, and how is it running right now? It is the operational half of what the Overview only summarises (the
 * Overview's thin bar links here). It reads the app's view/overview (docs/2026-11-08-design-console-views.md §4;
 * data/appViews.ts) from the current source, through the same loader the Overview and the shell use (one cached read).
 * Its pieces are exported for the Sessions page (NeedsList) and the Overview's bar (KIND, sinceOf).
 *
 *   head        the kit's PageHead: the eyebrow `App`, the title `Operations`, the app's name and its state in the fact
 *               line. No plate (a plate is an asset the owner picks), so the head's banner is empty.
 *   needs me    across the sessions, one anatomy with the session page's (icon, kind, what on two lines, verbs), each
 *               item naming its session (a link) and its actor; the heading says across how many sessions (the count
 *               is the needs-me card's). Answer... opens the session's own answer drawer (its ?peek=). With nothing
 *               waiting it is not drawn at all. The one primary is Approve on the first held call the operator may
 *               answer, as on the session's page; with none, nothing is primary.
 *   the band    left (2fr), borderless: the live sessions, the ones with something waiting first, then by last
 *               activity (the view's order), seven rows (state, label and id, participants, spent, last activity),
 *               the rest as +N to Sessions. Right (3fr), the CardGrid in the card's priority: spend today 2 x 2 (its
 *               hours as bars across the day), live sessions, needs me's count in the hazard's ink with the oldest
 *               named, the error rate, steps per second. An app with nothing live, nothing opened and nothing spent
 *               today has one quiet line instead of a band of zeros.
 *   the ways out  the recent deployments and the Revisions line.
 *
 * The verbs log for now, each naming its route (data/appViews.ts APP_OVERVIEW_ROUTES).
 *
 * Responsive (a container query on the page's root):
 *   1440  the band in one row, needs me's rows on one line each
 *   1024  the sessions, then the metrics under them at the full width
 *   768   as 1024
 *   390   one column; a session's row on two lines (state and name; its participants, spent and when); needs me's
 *         rows the icon and kind, then what, then the verbs; the deployments on two lines
 */
import {
  ActorName, Button, Card, CardGrid, Deadline, EntityRef, Figure, Icon, IdTag, Label, Money, PageHead, Panel, Status, Text, Time, Title, type IconGlyph, type StatusTone,
} from '../..';
import { Alert, ArrowRight, Coin, Held, Pause, People } from '../../icons';
import { cn } from '../../cn';
import { formatMoney, formatNum, formatPercent, formatRelative, sessionName } from '../../values/format';
import { useQueryState } from '../../console/query';
import { appOverviewLoaders } from '../../data/app';
import { useView } from '../../data/useView';
import { waitingOn } from '../../data/views';
import { isAnswered, useAnsweredVersion, useSettledApp } from '../../data/answered';
import type { AppNeedsMeItem, AppOverviewView, AppSessionRow, AppSessionState } from '../../data/appViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { HeldVerbs, heldWaits, heldWord, promptHead } from '../session/HeldVerbs';
import { answerPeek } from '../session/Overview';
import { Fact, STATE } from './AppFacts';
import s from './Operations.module.css';

export function AppOperations({ name }: { name: string }) {
  const q = useView(['app.overview', name], appOverviewLoaders(name));
  if (q.isPending) return <ViewLoading what="the app" />;
  if (q.isError) return <ViewFailed what="The app's operations" error={q.error} source={q.source} />;
  return <AppOperationsBody view={q.data} />;
}

export function AppOperationsBody({ view }: { view: AppOverviewView }) {
  const primary = usePrimaryCall(view);
  const st = STATE[view.head.state];
  return (
    <div className={s.page}>
      <PageHead
        banner={null}
        eyebrow="App"
        title="Operations"
        facts={<Text as="p" tone="secondary"><Fact>{view.head.name}</Fact>{' · '}<Status tone={st.tone}>{st.word}</Status></Text>}
      />
      <NeedsMe view={view} primary={primary} />
      {quietOf(view) ? <Quiet /> : <Band view={view} />}
      <div className={s.fold}>
        <Deployments view={view} />
        <RevisionsLine view={view} />
      </div>
    </div>
  );
}

/** A verb's stand-in until it is wired: logs what it would call. */
function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

/** The page's one primary: the first held call still waiting on this reader (one already answered is not). */
export function usePrimaryCall(view: AppOverviewView): string | undefined {
  const held = view.needsMe.filter((n): n is Extract<AppNeedsMeItem, { kind: 'held' }> => n.kind === 'held');
  useAnsweredVersion();
  useSettledApp(view.head.name, held.map((h) => [h.session.id, h.callId] as const));
  return held.find((h) => h.mayAnswer && h.state !== 'answered' && !isAnswered(view.head.name, h.session.id, h.callId))?.callId;
}

/* The band: the live sessions beside the metrics; for an app with nothing going on, one quiet line instead. */

/** Nothing live, nothing opened today, nothing spent, nothing waiting: a band of zeros would say nothing. */
export const quietOf = (v: AppOverviewView) =>
  v.sessions.count === 0 && v.sessions.openedToday === 0 && v.spendToday.spent === 0 && v.needsMe.length === 0;

export function Quiet() {
  return <Text as="p" tone="tertiary">No sessions today, so nothing spent.</Text>;
}

export function Band({ view }: { view: AppOverviewView }) {
  const { spendToday: spend, sessions, turnsToday: turns, steps } = view;
  const n = waitingOn(view.needsMe).length;
  const oldest = waitingOn(view.needsMe)[0];
  return (
    <section className={s.band} aria-label="Status">
      <Panel surface="none" label="Sessions">
        <SessionsCard view={view} />
      </Panel>
      <div className={s.metrics}>
        <CardGrid label="Metrics">
          <Card cols={2} rows={2}>
            <Panel surface="panel" padding="md" label="Spend today">
              <div className={cn(s.stat, s.cost)}>
                <Figure size="xl" label="Spend today" value={formatMoney(spend.spent)} sub={`yesterday ${formatMoney(spend.prior)} by now`} />
                <Hours hourly={spend.hourly} />
              </div>
            </Panel>
          </Card>
          <Card>
            <Panel surface="panel" padding="md" label="Live sessions">
              <div className={s.stat}>
                <Figure size="sm" label="Live sessions" value={String(sessions.count)} sub="open now" />
                <Text size="xs" tone="tertiary">{sessions.openedToday} opened today</Text>
              </div>
            </Panel>
          </Card>
          <Card>
            {/* named apart from the Needs me block below, which holds the items */}
            <Panel surface="panel" padding="md" label="Needs me count">
              <div className={s.stat}>
                {/* the count in the hazard's ink while anything waits */}
                <Figure size="sm" label="Needs me" value={n > 0 ? <span className={s.warnInk}>{n}</span> : '0'} sub="waiting" />
                {oldest
                  ? <Text size="xs" tone="tertiary">oldest: {KIND[oldest.kind].word.toLowerCase()} in {sessionName(oldest.session)}, {formatRelative(new Date(sinceOf(oldest)), new Date(view.asOf))}</Text>
                  : <Text size="xs" tone="tertiary">nothing waiting</Text>}
              </div>
            </Panel>
          </Card>
          <Card>
            <Panel surface="panel" padding="md" label="Error rate">
              <div className={s.stat}>
                <Figure size="sm" label="Error rate" value={turns.turns > 0 ? formatPercent(turns.failed / turns.turns) : '—'} sub="of turns" />
                <Text size="xs" tone="tertiary">{turns.failed} failed of {formatNum(turns.turns)} today</Text>
              </div>
            </Panel>
          </Card>
          <Card>
            <Panel surface="panel" padding="md" label="Steps per second">
              <div className={s.stat}>
                <Figure size="sm" label="Steps per second" value={steps.perSecond.toFixed(1)} sub="last minute" />
                <Text size="xs" tone="tertiary">{formatNum(steps.today)} steps today</Text>
              </div>
            </Panel>
          </Card>
        </CardGrid>
      </div>
    </section>
  );
}

/** When an item started waiting. */
export const sinceOf = (n: AppNeedsMeItem) => (n.kind === 'failed' ? n.at : n.since);

/**
 * Today's spend by the hour as bars across the whole day (00:00 to 24:00), so
 * the hours still to come read as the day not yet spent; the hour now filling
 * in the accent ink. Against its own peak.
 */
export function Hours({ hourly }: { hourly: readonly number[] }) {
  const peak = Math.max(...hourly, 1);
  const now = hourly.length - 1;
  return (
    <div className={s.hours}>
      <svg className={s.bars} viewBox="0 0 240 48" preserveAspectRatio="none" role="img" aria-label={`spend by the hour, ${hourly.length} hours so far today`}>
        {hourly.map((v, i) => {
          const h = Math.max(0.5, (v / peak) * 46);
          return <rect key={i} x={i * 10 + 1.5} y={48 - h} width={7} height={h} data-now={i === now || undefined} />;
        })}
        <line x1="0" x2="240" y1="47.75" y2="47.75" vectorEffect="non-scaling-stroke" />
      </svg>
      <span className={s.axis} aria-hidden="true">
        <Text size="2xs" tone="tertiary" tnum>00:00</Text>
        <Text size="2xs" tone="tertiary" tnum>12:00</Text>
        <Text size="2xs" tone="tertiary" tnum>24:00</Text>
      </span>
    </div>
  );
}

/** How many sessions the card shows as rows; the rest are +N, to Sessions. */
const SHOWN = 7;

export const SESSION_STATE: Record<AppSessionState, { tone: StatusTone; word: string }> = {
  running: { tone: 'live', word: 'Running' },
  idle: { tone: 'neutral', word: 'Idle' },
  waiting: { tone: 'warn', word: 'Waiting' },
  parked: { tone: 'warn', word: 'Parked' },
};

/** The ones with something waiting first, each group in the view's order (by last activity). */
export function sessionsInOrder(rows: readonly AppSessionRow[]): AppSessionRow[] {
  return [...rows.filter((r) => r.waiting > 0), ...rows.filter((r) => r.waiting === 0)];
}

/**
 * The live sessions, borderless (a short list, not a figure), a row each on
 * one line: the state (its dot and word), the label as a link to the
 * session's Overview, its id tag, the participants (the people mark and
 * their count), spent, last activity at the right. Then +N to Sessions.
 */
function SessionsCard({ view }: { view: AppOverviewView }) {
  const rows = sessionsInOrder(view.sessions.rows).slice(0, SHOWN);
  const rest = view.sessions.count - rows.length;
  return (
    <div className={s.sessionsCard}>
      <span className={s.cardHead}><Label as="h2">Sessions</Label></span>
      {rows.length === 0 ? <Text tone="tertiary">no live sessions</Text> : (
        <ul className={s.sessions}>
          {rows.map((r) => {
            const st = SESSION_STATE[r.state];
            return (
              <li key={r.id} className={s.srow}>
                <span className={s.sstate}><Status tone={st.tone} size="sm" pulse={r.state === 'running'}>{st.word}</Status></span>
                <a className={s.slink} href={href(routes.session(view.head.name, r.id))}><Text weight="medium" truncate>{sessionName(r)}</Text></a>
                <span className={s.sid}><IdTag id={r.id} copy={false} /></span>
                {/* the participants as the people mark and their count: a stack of initials would take the label's room */}
                <span className={s.speople} title={`${r.participants} ${r.participants === 1 ? 'participant' : 'participants'}`}>
                  <Icon icon={People} size="sm" />
                  <Text size="xs" tone="tertiary" tnum>{r.participants}</Text>
                  <span className={s.hidden}>{r.participants === 1 ? 'participant' : 'participants'}</span>
                </span>
                <span className={s.sspent}><Money micros={r.spent} /></span>
                <span className={s.swhen}><Time form="relative" at={r.lastActivity} now={view.asOf} size="xs" /></span>
              </li>
            );
          })}
        </ul>
      )}
      {rest > 0 && (
        <a className={s.more} href={href(routes.appPage(view.head.name, 'sessions'))} aria-label={`${rest} more live sessions, in Sessions`}>+{rest} more</a>
      )}
    </div>
  );
}

/* Needs me, across the app's sessions. */

export const KIND: Record<AppNeedsMeItem['kind'], { icon: IconGlyph; word: string }> = {
  held: { icon: Held, word: 'Held call' },
  failed: { icon: Alert, word: 'Failed' },
  park: { icon: Pause, word: 'Parked' },
};

const needKey = (n: AppNeedsMeItem) => (n.kind === 'held' ? `held:${n.callId}` : `${n.kind}:${n.session.id}:${n.actor}`);

export function NeedsMe({ view, primary }: { view: AppOverviewView; primary?: string }) {
  // nothing waits: no heading, no "nothing waiting" (the needs-me card and the bar's vitals say 0)
  if (view.needsMe.length === 0) return null;
  const across = new Set(waitingOn(view.needsMe).map((i) => i.session.id)).size;
  return (
    <section className={cn(s.needs, s.waiting)} aria-labelledby="app-needs" data-waiting>
      <div className={s.blockHeadStart}>
        <Title level="section" id="app-needs">Needs me</Title>
        {across > 0 && <Text size="sm" weight="medium" tone="warn" tnum>in {across} {across === 1 ? 'session' : 'sessions'}</Text>}
      </div>
      <NeedsList app={view.head.name} items={view.needsMe} now={view.asOf} primary={primary} />
    </section>
  );
}

/** The items of one app as one list of the session page's anatomy, ruled between them; the Sessions page's drawer draws a session's with it. */
export function NeedsList({ app, items, now, primary }: { app: string; items: readonly AppNeedsMeItem[]; now: string; primary?: string }) {
  return (
    // its own container, so the rows stack by the list's width (a drawer's, a phone's), not the page's
    <div className={s.needsHost}>
      <ul className={s.needsList}>
        {items.map((item) => (
          <li key={needKey(item)} className={cn(s.need, s[item.kind])}>
            <NeedItem app={app} item={item} now={now} primary={item.kind === 'held' && item.callId === primary} />
          </li>
        ))}
      </ul>
    </div>
  );
}

/** The session an item is in, as a link to its Overview. */
function SessionLink({ app, session }: { app: string; session: AppNeedsMeItem['session'] }) {
  return <a className={s.inlineLink} href={href(routes.session(app, session.id))}>{sessionName(session)}</a>;
}

/**
 * An item, the session page's anatomy (a subgrid of the list): the kind's
 * icon, the kind as a word, what on two lines (the subject over where it is:
 * the session, the actor, the step, how long), the verbs at the right.
 */
function NeedItem({ app, item, now, primary }: { app: string; item: AppNeedsMeItem; now: string; primary: boolean }) {
  const { navigate } = useQueryState();
  const kind = KIND[item.kind];
  const session = item.session.id;
  const lead = (
    <>
      <span className={s.needIcon}><Icon icon={kind.icon} size="md" /></span>
      <Text weight="medium">{item.kind === 'held' ? heldWord(item, kind.word) : kind.word}</Text>
    </>
  );
  const where = (
    <>
      <SessionLink app={app} session={item.session} />
      <Text size="xs" tone="tertiary">·</Text>
      {/* by its id where the node gave one: across sessions the console has no list of the session's actors to tell a repeated name apart (market-day's eight `stock`), and the actor route takes an id */}
      <EntityRef kind="actor" app={app} session={session} id={item.agent ?? item.actor}><ActorName name={item.actor} lane={item.lane} size="xs" /></EntityRef>
    </>
  );
  if (item.kind === 'held') {
    return (
      <>
        {lead}
        <span className={s.needText}>
          <span className={s.needLine}>
            <Text mono weight="medium">{item.call}</Text>
            <Text tone="secondary">{heldWaits(item)}</Text>
          </span>
          {/* what the tool asked, in its own words, as on the session's Overview */}
          {/* a row that can be answered opens the session's drawer, which has the whole prompt: its first line here; otherwise the whole, its line breaks kept */}
          {item.prompt && <span className={cn(s.needLine, s.prompt)}><Text tone="secondary">{item.mayAnswer ? promptHead(item.prompt) : item.prompt}</Text></span>}
          <span className={s.needLine}>
            {where}
            <Text size="xs" tone="tertiary">step {item.step} · <Time form="relative" at={item.since} now={now} size="xs" />{item.to && ` · asked of ${item.to}`}</Text>
            {item.expiresAt && <span className={s.deadline}><Deadline at={item.expiresAt} now={now} /></span>}
          </span>
        </span>
        {item.mayAnswer ? (
          <span className={s.verbs}>
            {/* call.answer through @arbor/client (HeldVerbs.tsx); Answer… is the session's own answer drawer, by its ?peek= */}
            <HeldVerbs app={app} session={session} item={item} primary={primary} onAnswer={(mode) => navigate(`${routes.session(app, session)}?peek=${encodeURIComponent(answerPeek(item.callId, mode))}`)} />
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
            <ActorName name={item.actor} lane={item.lane} emphasis />
            <Text tone="bad">{item.reason}</Text>
          </span>
          <span className={s.needLine}>
            <SessionLink app={app} session={item.session} />
            <Text size="xs" tone="tertiary">· at step {item.step} · <Time form="relative" at={item.at} now={now} size="xs" /></Text>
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
          <ActorName name={item.actor} lane={item.lane} emphasis />
          <Text tone="secondary">{item.reason}</Text>
        </span>
        <span className={s.needLine}>
          <SessionLink app={app} session={item.session} />
          <Text size="xs" tone="tertiary">· <Time form="relative" at={item.since} now={now} size="xs" /></Text>
        </span>
      </span>
      <span className={s.verbs}>
        {/* TODO: agent.unpark; caps.set (operators') */}
        <Button size="sm" onClick={() => would(item.routes.unpark, 'unpark', { session, actor: item.actor })}>Unpark</Button>
        <Button size="sm" icon={Coin} onClick={() => would(item.routes.caps, 'raise cap', { session })}>Raise cap</Button>
      </span>
    </>
  );
}

/* The ways out. */

export function Deployments({ view }: { view: AppOverviewView }) {
  return (
    <section className={s.block} aria-labelledby="app-deployments">
      <div className={s.blockHead}>
        <Title level="section" id="app-deployments">Recent deployments</Title>
        <a className={s.link} href={href(routes.appPage(view.head.name, 'deployments'))}>Deployments</a>
      </div>
      {view.deployments.length === 0 ? <Text tone="tertiary">nothing deployed yet</Text> : (
        <ol className={s.deploys}>
          {view.deployments.map((d) => (
            <li key={`${d.ingress}:${d.at}`} className={s.deploy}>
              <span className={s.dwhat}>
                <Text weight="medium"><EntityRef kind="ingress" app={view.head.name} id={d.ingress} weight="medium" /></Text>
                <Text tone="secondary">→ <EntityRef kind="revision" app={view.head.name} id={d.revision} /></Text>
                {d.release && <Text size="xs" tone="tertiary">release <EntityRef kind="release" app={view.head.name} id={d.release} /></Text>}
              </span>
              <span className={s.dby}>{d.by && <Text size="xs" tone="tertiary">by {d.by}</Text>}</span>
              <span className={s.dwhen}><Time form="relative" at={d.at} now={view.asOf} size="xs" /></span>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

export function RevisionsLine({ view }: { view: AppOverviewView }) {
  const d = view.draft;
  return (
    <Text as="p" tone="secondary">
      <Label>Revisions</Label>{' '}
      <a className={s.inlineLink} href={href(routes.appPage(view.head.name, 'revisions'))}>
        {d ? `the draft has ${d.changes} ${d.changes === 1 ? 'change' : 'changes'}` : 'no draft'}
      </a>
      {d && <>, staged{d.stagedBy && ` by ${d.stagedBy}`} {formatRelative(new Date(d.stagedAt), new Date(view.asOf))}</>}
    </Text>
  );
}

