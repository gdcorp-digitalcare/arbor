/*
 * The environment's Overview (docs/2026-11-07-design-console-pages.md §3.1): Watch the
 * environment, the hub. Question: is the system healthy and active, and what
 * should I be dealing with right now? It reads two views (docs/2026-11-08-design-console-views.md
 * §3; data/envViews.ts): views/home, the numbers, and views/attention, what
 * fails outside any session.
 *
 * The page template (the kit's PageHead; pages/session/Overview.tsx has the
 * long form): head, band, the action, the lists.
 *
 *   head        the eyebrow `Overview`, the title `Environment` (the page's
 *               name: the environment's own name, with its health as a steady
 *               dot and word, is the breadcrumb's first crumb), one fact line in the
 *               sentence's face (`version 0.1.0-dev.1 · 2 apps · 3 nodes ·
 *               stores postgres, redis, fs · up 4d 2h`), the page's intro. No
 *               action bar: the hub has no verbs. No figure: the band sits
 *               right under the head.
 *   band        left (2fr), borderless: the apps, a row each in the Apps
 *               page's vocabulary and order of columns, a shorter cut of it
 *               (state as a steady dot, the name to its Overview with what
 *               waits in its sessions as "N need you", a link to its sessions
 *               filtered to those, what is live `latest → r2`, live sessions,
 *               spend today), the ones that need me first, each group in the
 *               view's order. Right (3fr), the CardGrid: spend today 2 × 2 (its
 *               hours across apps), live sessions, needs me (the hazard's ink,
 *               the oldest named), the error rate, steps per second.
 *   the action  Needs me, the environment's own (not drawn at all while nothing
 *               waits anywhere: a section with nothing to say is left out): what fails outside every app
 *               (a model provider's circuit open, a node's warning, a store
 *               unreachable), oldest first, in one anatomy (icon, kind, what on
 *               two lines, one way out: Open, to the page that owns it). What
 *               waits in a session, and a webhook's or a schedule's failure, is
 *               an app's: it is counted on the app's row, never listed here
 *               (there can be hundreds).
 *   the lists   the nodes (node, state, version, the sessions it holds now,
 *               last seen; to Nodes), then the recent publishes and deploys
 *               across apps (each to its app's Deployments).
 *
 * Responsive (a container query on the page's root), as the app's Overview:
 *   1440  the band in one row
 *   1024  the apps, then the metrics under them
 *   768   as 1024
 *   390   one column; an app's row on two lines; needs me's rows the icon and
 *         kind, then what, then the action; a node on two lines
 */
import { useMemo, type ReactNode } from 'react';
import { Button, Card, CardGrid, EntityRef, Figure, Icon, Label, PageHead, Cyanotype, PageIntro, Panel, Status, Text, Time, Title, Money, type IconGlyph, type StatusTone } from '../..';
import { Alert, ArrowRight, Coin, Database, ProviderDown, Schedule, Server, TryChange, Webhook } from '../../icons';
import { cn } from '../../cn';
import { formatDuration, formatMoney, formatNum, formatPercent, formatRelative, sessionName } from '../../values/format';
import { useQueryState } from '../../console/query';
import { envAttentionLoaders, envHomeLoaders } from '../../data/env';
import { useView } from '../../data/useView';
import { waitingOn } from '../../data/views';
import type { AttentionItem, AttentionKind, EnvAppRow, EnvAttentionView, EnvHomeView, EnvNeedsMeItem, EnvNodeState, KnownAttentionKind } from '../../data/envViews';
import { NEEDS_ME_QUERY } from '../app/Sessions';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { heldWord } from '../session/HeldVerbs';
import s from './Overview.module.css';

export function EnvOverview() {
  const home = useView(['env.home'], envHomeLoaders);
  const attention = useView(['env.attention'], envAttentionLoaders);
  if (home.isPending || attention.isPending) return <ViewLoading what="the environment" />;
  if (home.isError) return <ViewFailed what="The environment's overview" error={home.error} source={home.source} />;
  if (attention.isError) return <ViewFailed what="The environment's attention" error={attention.error} source={attention.source} />;
  return <EnvOverviewBody home={home.data} attention={attention.data} />;
}

export function EnvOverviewBody({ home, attention }: { home: EnvHomeView; attention: EnvAttentionView }) {
  const needs = useMemo(() => needsOf(home, attention), [home, attention]);
  const own = useMemo(() => envNeedsOf(attention), [attention]);
  return (
    <div className={s.page}>
      <Head view={home} />
      <Band home={home} attention={attention} needs={needs} />
      <NeedsMe needs={own} inApps={needs.length - own.length} now={home.asOf} />
      <div className={s.fold}>
        <Nodes view={home} />
        <Recent view={home} />
      </div>
    </div>
  );
}

/* The head: the page's name, its health, the fact line, the intro. No verbs, so no bar. */


/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'Your Arbor environment at a glance: the apps running here, what they have spent today, and the nodes that run them. Anything that needs a person is listed under Needs me.';

function Head({ view }: { view: EnvHomeView }) {
  const h = view.head;
  const up = h.startedAt ? formatDuration(Date.parse(view.asOf) - Date.parse(h.startedAt)) : null;
  return (
    <PageHead
      banner={<Cyanotype page="env.overview" />}
      eyebrow="Overview"
      title="Environment"
      facts={(
        <Text as="p" tone="secondary">
          <Parts>
            <span>version <Fact>{h.version}</Fact></span>
            <span><Fact>{view.apps.length}</Fact> {view.apps.length === 1 ? 'app' : 'apps'}</span>
            <span><Fact>{view.nodes.length}</Fact> {view.nodes.length === 1 ? 'node' : 'nodes'}</span>
            <span>stores <Fact>{h.stores.map((x) => x.backend).join(', ')}</Fact></span>
            {up && <span>up <Fact>{up}</Fact></span>}
          </Parts>
        </Text>
      )}
      intro={<PageIntro>{INTRO}</PageIntro>}
    />
  );
}

/** A value inside the fact line's sentence: its own face and ink at medium weight, never the mono. */
function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/** A value's parts on one line with a middot between them; a part that starts a line has its middot clipped. */
function Parts({ children }: { children: ReactNode }) {
  return <span className={s.parts}><span className={s.partsIn}>{children}</span></span>;
}

/* Needs me: the sessions' items and the attention items, as one count; the environment's own as the list. */

type Need =
  | { from: 'session'; item: EnvNeedsMeItem; since: string }
  | { from: 'attention'; item: AttentionItem; since: string };

/** When a session's item started waiting. */
const sinceOfItem = (n: EnvNeedsMeItem) => (n.kind === 'failed' ? n.at : n.since);

/** The sessions' items and the attention items together, oldest first: what the band's count counts. */
export function needsOf(home: EnvHomeView, attention: EnvAttentionView): Need[] {
  return [
    ...waitingOn(home.needsMe).map((item): Need => ({ from: 'session', item, since: sinceOfItem(item) })),
    ...attention.items.map((item): Need => ({ from: 'attention', item, since: item.since })),
  ].sort((a, b) => a.since.localeCompare(b.since));
}

/**
 * What Needs me lists at this level: the environment's own, the attention
 * items that name no app (a model provider, a node, a store), oldest first. A
 * session's item and an app's webhook or schedule are the app's: counted on
 * its row (appsInOrder), never listed one by one here.
 */
export function envNeedsOf(attention: EnvAttentionView): AttentionItem[] {
  return attention.items.filter((i) => !i.app).sort((a, b) => a.since.localeCompare(b.since));
}

const SESSION_WORD: Record<EnvNeedsMeItem['kind'], string> = { held: 'Held call', failed: 'Failed', park: 'Stopped' };

/** Each kind outside sessions, its established icon and its word; down (a provider, a store) in the bad ink. */
const KNOWN_KIND: Record<KnownAttentionKind, { icon: IconGlyph; word: string; down?: boolean }> = {
  webhook: { icon: Webhook, word: 'Webhook' },
  schedule: { icon: Schedule, word: 'Schedule' },
  provider: { icon: ProviderDown, word: 'Model provider', down: true },
  node: { icon: Server, word: 'Node' },
  store: { icon: Database, word: 'Store', down: true },
  tunable_drift: { icon: TryChange, word: 'Tunable' },
  unpriced: { icon: Coin, word: 'No price' },
};

/** A kind's icon and word; one the console does not know is a plain row named by the kind itself. */
export function attentionKind(kind: AttentionKind): { icon: IconGlyph; word: string; down?: boolean } {
  return (KNOWN_KIND as Record<string, { icon: IconGlyph; word: string; down?: boolean }>)[kind] ?? { icon: Alert, word: kind };
}

const wordOf = (n: Need) => (n.from === 'session' ? (n.item.kind === 'held' ? heldWord(n.item, SESSION_WORD.held) : SESSION_WORD[n.item.kind]) : attentionKind(n.item.kind).word);

/* The band: the apps beside the metrics. */

/** The band's lists show at most seven rows, then +N more to the list's page (the template's rule). */
export const APPS_SHOWN = 7;

/**
 * The ones that need me first, each group in the view's order. `needs` is an
 * app's count with its attention items; `inSessions` what waits in its
 * sessions, `outside` its own attention items (a webhook, a schedule).
 */
export function appsInOrder(rows: readonly EnvAppRow[], attention: readonly AttentionItem[]): { row: EnvAppRow; needs: number; inSessions: number; outside: AttentionItem[] }[] {
  const all = rows.map((row) => {
    const outside = attention.filter((i) => i.app === row.name);
    return { row, needs: row.needsMe + outside.length, inSessions: row.needsMeSessions, outside };
  });
  return [...all.filter((a) => a.needs > 0), ...all.filter((a) => a.needs === 0)];
}

function Band({ home, attention, needs }: { home: EnvHomeView; attention: EnvAttentionView; needs: Need[] }) {
  const { spendToday: spend, sessions, turnsToday: turns, steps } = home;
  const n = needs.length;
  const oldest = needs[0];
  return (
    <section className={s.band} aria-label="Status">
      <Panel surface="none" label="Apps">
        <AppsCard home={home} attention={attention} />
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
                <Figure size="sm" label="Live sessions" value={String(sessions.live)} sub="open now" />
                <Text size="xs" tone="tertiary">{sessions.openedToday} opened today</Text>
              </div>
            </Panel>
          </Card>
          <Card>
            {/* named apart from the Needs me block below, which holds the items */}
            <Panel surface="panel" padding="md" label="Needs me count">
              <div className={s.stat}>
                <Figure size="sm" label="Needs me" value={n > 0 ? <span className={s.warnInk}>{n}</span> : '0'} sub="waiting" />
                {oldest
                  ? <Text size="xs" tone="tertiary">oldest: {wordOf(oldest).toLowerCase()}{oldestWhere(oldest)}, {formatRelative(new Date(oldest.since), new Date(home.asOf))}</Text>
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

/** Where the oldest item is, for the card's foot: its session, or its app, or nothing (the environment's). */
function oldestWhere(n: Need): string {
  if (n.from === 'session') return ` in ${sessionName(n.item.session)}`;
  return n.item.app ? ` in ${n.item.app}` : '';
}

/**
 * Today's spend across apps by the hour as bars across the whole day (00:00 to
 * 24:00), the hour now filling in the accent ink; against its own peak.
 */
function Hours({ hourly }: { hourly: readonly number[] }) {
  const peak = Math.max(...hourly, 1);
  const now = hourly.length - 1;
  return (
    <div className={s.hours}>
      <svg className={s.bars} viewBox="0 0 240 48" preserveAspectRatio="none" role="img" aria-label={`spend by the hour across apps, ${hourly.length} hours so far today`}>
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

/** An app's state as the Apps page words it: a steady dot (serving is the healthy steady state), the word. */
export const APP_STATE: Record<EnvAppRow['state'], { tone: StatusTone; word: string }> = {
  serving: { tone: 'ok', word: 'Serving' },
  paused: { tone: 'warn', word: 'Paused' },
  unpublished: { tone: 'neutral', word: 'Unpublished' },
};

/** "1 needs you", "3 need you": what waits on a person in an app's sessions. */
export const needsYouWords = (n: number) => `${n} ${n === 1 ? 'needs' : 'need'} you`;

/** What fails in an app outside its sessions, in words: `1 webhook failing`, `2 schedules failing`. */
function outsideWords(items: readonly AttentionItem[]): string {
  const by = (k: AttentionKind) => items.filter((i) => i.kind === k).length;
  const w = by('webhook');
  const sc = by('schedule');
  const up = by('unpriced');
  return [up > 0 && 'calls without a price', w > 0 && `${w} ${w === 1 ? 'webhook' : 'webhooks'} failing`, sc > 0 && `${sc} ${sc === 1 ? 'schedule' : 'schedules'} failing`].filter(Boolean).join(' · ');
}

/**
 * The apps, borderless, a row each on one line, in the Apps page's columns
 * (a shorter cut): the state, the name as a link to the app's Overview with
 * what waits on someone beside it (its sessions' count, a link to its sessions
 * filtered to those; a webhook's or a schedule's failure, a link to the page
 * that owns it), what is live (the ingress → revision), live sessions, spend
 * today.
 */
function AppsCard({ home, attention }: { home: EnvHomeView; attention: EnvAttentionView }) {
  const all = appsInOrder(home.apps, attention.items);
  const rows = all.slice(0, APPS_SHOWN);
  const rest = all.length - rows.length;
  return (
    <div className={s.appsCard}>
      <span className={s.cardHead}>
        <Label as="h2">Apps</Label>
        <a className={s.link} href={href(routes.envPage('apps'))}>All apps</a>
      </span>
      {rows.length === 0 ? <Text tone="tertiary">no apps yet</Text> : (
        <ul className={s.apps}>
          {rows.map(({ row: r, inSessions, outside }) => {
            const st = APP_STATE[r.state];
            const out = outsideWords(outside);
            return (
              <li key={r.name} className={s.arow}>
                <span className={s.astate}><Status tone={st.tone} size="sm">{st.word}</Status></span>
                <span className={s.aname}>
                  <a className={s.alink} href={href(routes.app(r.name))}><Text weight="medium" truncate>{r.name}</Text></a>
                  {inSessions > 0 && (
                    <a className={s.needsLink} href={`${href(routes.appPage(r.name, 'sessions'))}?${NEEDS_ME_QUERY}=me`} title={`${r.name}'s sessions that wait on someone`}>
                      <Text size="xs" tone="warn" weight="medium" tnum>{needsYouWords(inSessions)}</Text>
                    </a>
                  )}
                  {out && (
                    <a className={s.needsLink} href={href(routes.page(outside.find((i) => i.routes.open)?.routes.open ?? '/'))} title={outside.map((i) => i.what).join(' · ')}>
                      <Text size="xs" tone="warn" weight="medium" tnum>{out}</Text>
                    </a>
                  )}
                </span>
                <span className={s.aingress}><Text size="xs" tone="secondary"><EntityRef kind="ingress" app={r.name} id={r.ingress} /> → <EntityRef kind="revision" app={r.name} id={r.revision} /></Text></span>
                <span className={s.alive}><Text size="xs" tone="tertiary" tnum>{r.live} live</Text></span>
                <span className={s.aspent}><Money micros={r.spentToday} /></span>
              </li>
            );
          })}
        </ul>
      )}
      {rest > 0 && (
        <a className={s.more} href={href(routes.envPage('apps'))} aria-label={`${rest} more apps, in Apps`}>+{rest} more</a>
      )}
    </div>
  );
}

/* Needs me: the environment's own. */

function NeedsMe({ needs, inApps, now }: { needs: AttentionItem[]; inApps: number; now: string }) {
  const n = needs.length;
  // nothing waits anywhere: no heading and no "nothing" line (the band's count already says 0)
  if (n === 0 && inApps === 0) return null;
  return (
    <section className={cn(s.needs, n > 0 && s.waiting)} aria-labelledby="env-needs" data-waiting={n > 0 || undefined}>
      <div className={s.blockHeadStart}>
        <Title level="section" id="env-needs">Needs me</Title>
        <Text size="sm" weight={n > 0 ? 'medium' : 'normal'} tone={n > 0 ? 'warn' : 'tertiary'} tnum>
          {n === 0 ? 'nothing in the environment' : `${n} in the environment`}
        </Text>
        {inApps > 0 && <Text size="sm" tone="tertiary" tnum>{inApps} more in apps: on their rows above</Text>}
      </div>
      {n > 0 && (
        <ul className={s.needsList}>
          {needs.map((item) => (
            <li key={`${item.kind}:${item.what}:${item.since}`} className={cn(s.need, attentionKind(item.kind).down && s.bad)} data-from="attention">
              <AttentionNeed item={item} now={now} />
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function Lead({ icon, word }: { icon: IconGlyph; word: string }) {
  return (
    <>
      <span className={s.needIcon}><Icon icon={icon} size="md" /></span>
      <Text weight="medium">{word}</Text>
    </>
  );
}

/** An item outside sessions: the view's sentence; the environment; since when; Open, to the page that owns it. */
function AttentionNeed({ item, now }: { item: AttentionItem; now: string }) {
  const { navigate } = useQueryState();
  const kind = attentionKind(item.kind);
  return (
    <>
      <Lead icon={kind.icon} word={kind.word} />
      <span className={s.needText}>
        <span className={s.needLine}><Text tone={kind.down ? 'bad' : 'primary'}>{item.what}</Text></span>
        <span className={s.needLine}>
          <Text size="xs" tone="tertiary">the environment · since <Time form="relative" at={item.since} now={now} size="xs" /></Text>
        </span>
      </span>
      <span className={s.verbs}>
        {item.routes.open && <Button size="sm" icon={ArrowRight} onClick={() => navigate(routes.page(item.routes.open))}>Open</Button>}
      </span>
    </>
  );
}

/* The lists: the nodes, then the recent changes across apps. */

/** A node's state: up is a steady pale dot; one that stopped reporting pulses (it changed, and it is the exception). */
const NODE_STATE: Record<EnvNodeState, { tone: StatusTone; word: string; title?: string }> = {
  up: { tone: 'ok', word: 'Up' },
  stale: { tone: 'warn', word: 'Not reporting', title: 'stale: its last report is late' },
  quiet: { tone: 'warn', word: 'Not reporting', title: 'quiet: its last report is late' },
  lost: { tone: 'bad', word: 'Lost', title: 'its leases were taken by another node' },
};

/** What a node's session count is: the distinct sessions among the actors it holds a lease on, as of its last report; a node not reporting has its count as last reported, never as now. */
export const nodeSessionsWords = (n: number, reporting = true) => `${n} ${n === 1 ? 'session' : 'sessions'} ${reporting ? 'on it now' : 'when last reported'}`;

function Nodes({ view }: { view: EnvHomeView }) {
  return (
    <section className={s.block} aria-labelledby="env-nodes">
      <div className={s.blockHead}>
        <Title level="section" id="env-nodes">Nodes</Title>
        <a className={s.link} href={href(routes.envPage('nodes'))}>Nodes</a>
      </div>
      {view.nodes.length === 0 ? <Text tone="tertiary">no node heard</Text> : (
        <ul className={s.nodes}>
          {view.nodes.map((n) => {
            const st = NODE_STATE[n.state];
            return (
              <li key={n.id} className={s.node}>
                <span className={s.nid}><Text weight="medium"><EntityRef kind="node" id={n.id} weight="medium" /></Text></span>
                <span className={s.nstate} title={st.title}><Status tone={st.tone} size="sm" pulse={n.state !== 'up'}>{st.word}</Status></span>
                <span className={s.nversion}><Text size="xs" tone="tertiary" mono>{n.version}</Text></span>
                <span className={s.nsessions} title="the sessions whose actors this node holds a lease on, as of its last report"><Text size="xs" tone="secondary" tnum>{nodeSessionsWords(n.sessions, n.state === 'up')}</Text></span>
                <span className={s.nseen}><Text size="xs" tone="tertiary">seen <Time form="relative" at={n.seen} now={view.asOf} size="xs" /></Text></span>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

function Recent({ view }: { view: EnvHomeView }) {
  return (
    <section className={s.block} aria-labelledby="env-recent">
      <div className={s.blockHead}>
        <Title level="section" id="env-recent">Recent</Title>
      </div>
      {view.recent.length === 0 ? <Text tone="tertiary">nothing published yet</Text> : (
        <ol className={s.deploys}>
          {view.recent.map((d) => (
            <li key={`${d.app}:${d.kind}:${d.ingress ?? ''}:${d.at}`} className={s.deploy}>
              <span className={s.dwhat}>
                <a className={s.inlineLink} href={href(routes.appPage(d.app, 'deployments'))}>{d.app}</a>
                {d.kind === 'deploy'
                  ? <><Text weight="medium"><EntityRef kind="ingress" app={d.app} id={d.ingress} weight="medium" /></Text><Text tone="secondary">→ <EntityRef kind="revision" app={d.app} id={d.revision} /></Text></>
                  : <Text tone="secondary">published <EntityRef kind="revision" app={d.app} id={d.revision} /></Text>}
                {d.release && <Text size="xs" tone="tertiary">release <EntityRef kind="release" app={d.app} id={d.release} /></Text>}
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
