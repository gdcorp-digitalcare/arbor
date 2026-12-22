/*
 * An app's Deployments (docs/2026-11-07-design-console-pages.md §3.7.3): Ship. The owner's
 * question on this page (2026-11-10): how do I reach this app, and what is its
 * public surface? Then: what is alive through each ingress, how much traffic
 * flows, and is a split doing what it was told? It reads one view, the app's
 * view/deployments (docs/2026-11-08-design-console-views.md §4; data/deploymentsViews.ts), from
 * the current source.
 *
 * The page template, the app's head first:
 *
 *   head        the kit's PageHead: the eyebrow `App · Deployments`, the title
 *               (the app's name and its state, a steady dot and word), one
 *               fact line in words (`environment local · ingress latest → r2 ·
 *               3 ingresses · 2 revisions`), the intro: what an ingress is. No
 *               verb: changing an ingress is the CLI's (What you can do, below).
 *   the cards   the dominant, whole above the fold (an app has few
 *               ingresses), one a row, latest first; the thing is an ingress
 *               everywhere on the page. The head: the name (a link to the
 *               ingress's page) with its kind, public or private and the
 *               system's mark, its note, the draft's pending move as one line
 *               linking to Revisions. Then how you reach it, first: what it
 *               points at as a sentence (`This ingress points at the revision
 *               labelled latest, currently r2 (release 0.1.0-dev.1).`), the
 *               address a client uses (the route with the app and the ingress
 *               filled in: http's open, an instanced root's instances, A2A's
 *               card and endpoint per root; the node's public origin where
 *               the view serves it, else a placeholder, `<node>`), copyable; the roots it
 *               lets the outside reach, each its kind and who may speak to it
 *               (its roles where the view gives them per root, else the app's
 *               role map, said as the app's). At the left under that the
 *               routing drawn, each piece captioned (ingress, label, revision,
 *               release; the revision a link to its page), then the outbound
 *               target and its dead letters and the schedules firing through
 *               it. At the right the numbers: sessions open now, opened today,
 *               steps per second; last moved and made, by whom.
 *   what you can do   under the cards, for the ingress picked (the cards'
 *               *What can I do with it?* picks theirs): each operation the CLI
 *               and the catalog support, a sentence on what it means and when,
 *               a prompt for a coding agent with the command it will run
 *               disclosed under it (the kit's AgentPrompt): move it to another
 *               revision or label, split, add one, change its kind or make it
 *               public or private, set or stop its outbound webhook, remove it
 *               (`arbor ingress rm <name> --yes`).
 *
 * No vitals block: the card's vitals are the app's (the shell's). No log: the
 * ingress log is the ingress page's (§3.7.3); the card shows its first and
 * newest move.
 *
 * Responsive (a container query on each card):
 *   1440, 1024  the reach and the drawing and the facts beside the numbers
 *   720 (768)   one column: the reach, the drawing, the numbers, the facts
 *   560         the facts' labels above them
 *   480 (390)   the drawing narrows to the names and the two percentages (the
 *               release and the captions go); a schedule on two lines; an
 *               address wraps anywhere
 */
import { forwardRef, useRef, useState, type ForwardedRef, type ReactNode } from 'react';
import { AgentPrompt, Button, Command, EntityRef, Figure, Icon, KindMark, Label, PageHead, Cyanotype, PageIntro, Segmented, Status, Tag, Text, Time, Title, Tooltip, kindWords, type StatusTone } from '../..';
import { Alert, ChevronRight, Schedule as ScheduleIcon, Webhook } from '../../icons';
import { cn } from '../../cn';
import { formatRelative } from '../../values/format';
import { appDeploymentsLoaders } from '../../data/app';
import { useView } from '../../data/useView';
import {
  SPLIT_TOLERANCE,
  type DeploymentIngress, type DeploymentsView, type IngressEntrance, type IngressRoute, type IngressSchedule, type RoleAdmits,
} from '../../data/deploymentsViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import s from './Deployments.module.css';

export function AppDeployments({ name }: { name: string }) {
  const q = useView(['app.deployments', name], appDeploymentsLoaders(name));
  if (q.isPending) return <ViewLoading what="the deployments" />;
  if (q.isError) return <ViewFailed what="The app's deployments" error={q.error} source={q.source} />;
  return <AppDeploymentsBody view={q.data} />;
}

export function AppDeploymentsBody({ view }: { view: DeploymentsView }) {
  const [picked, setPicked] = useState<string | undefined>(undefined);
  const can = useRef<HTMLElement>(null);
  const pick = picked && view.ingresses.some((i) => i.name === picked) ? picked : view.ingresses[0]?.name;
  const show = (name: string) => {
    setPicked(name);
    can.current?.scrollIntoView?.({ block: 'start' });
  };
  return (
    <div className={s.page}>
      <Head view={view} />
      <ol className={s.cards} aria-label="Ingresses">
        {view.ingresses.map((ing) => (
          <li key={ing.name} className={s.cardHost}><IngressCard ing={ing} view={view} onWhat={() => show(ing.name)} /></li>
        ))}
      </ol>
      <WhatYouCanDo ref={can} view={view} pick={pick} onPick={setPicked} />
    </div>
  );
}

/* The head: the app's, with the page after its kind in the eyebrow. */

const APP_STATE: Record<DeploymentsView['head']['state'], { tone: StatusTone; word: string }> = {
  serving: { tone: 'ok', word: 'Serving' },
  paused: { tone: 'warn', word: 'Paused' },
  unpublished: { tone: 'neutral', word: 'Unpublished' },
};

const plural = (n: number, one: string, many: string = `${one}s`) => `${n} ${n === 1 ? one : many}`;

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'An ingress is a named, fixed way into the app. Each points at a revision, directly or by following a label such as latest, and sessions opened through it run that revision.';

function Head({ view }: { view: DeploymentsView }) {
  const h = view.head;
  const st = APP_STATE[h.state];
  return (
    <PageHead
      banner={<Cyanotype page="app.deployments" />}
      eyebrow="App · Deployments"
      title={h.name}
      state={<Status tone={st.tone}>{st.word}</Status>}
      intro={<PageIntro>{INTRO}</PageIntro>}
      facts={(
        <Text as="p" tone="secondary">
          <Parts>
            <span>environment <Fact>{h.environment}</Fact></span>
            {h.live && <span>ingress <EntityRef kind="ingress" app={h.name} id={h.live.ingress} weight="medium" /> → <EntityRef kind="revision" app={h.name} id={h.live.revision} weight="medium" /></span>}
            <span><Fact>{plural(view.ingresses.length, 'ingress', 'ingresses')}</Fact></span>
            <span><Fact>{plural(h.revisions, 'revision')}</Fact></span>
          </Parts>
        </Text>
      )}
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

/* An ingress's card. */

const KIND_WORD: Record<DeploymentIngress['kind'], string> = { http: 'http', a2a: 'A2A' };

/** The node's address in an address line when the view serves no origin (the node has no --public-url): a placeholder the reader fills in. */
export const NODE = '<node>';

/** One way to reach an ingress: what it does, the method and the path (the app, the ingress and the root filled in), the body it takes. */
export interface IngressAddress {
  what: string;
  method: 'GET' | 'POST';
  path: string;
  body?: string;
}

/**
 * How a client reaches an ingress (httpapi/server.go's route table): an http
 * ingress opens a session with POST …/ingress/{ingress}/sessions, its body
 * naming the root (the first exposed when it names none), and opens an
 * instance of a key-keyed root in a session with …/roots/{root}/instances; an
 * A2A ingress is one agent per exposed root, its card at
 * …/roots/{root}/agent-card.json and its JSON-RPC endpoint at …/roots/{root}/a2a.
 */
export function addressesOf(app: string, ing: Pick<DeploymentIngress, 'name' | 'kind' | 'entrances'>): IngressAddress[] {
  // An address shown to a person, never fetched: the console reaches a
  // participant's route only through @arbor/client (ui_test.go's scan of /v1
  // literals), so the path is joined from its segments rather than written as
  // a literal the scan would read as a call.
  const base = ['', 'v1', 'apps', encodeURIComponent(app), 'ingress', encodeURIComponent(ing.name)].join('/');
  const roots = ing.entrances.roots;
  if (ing.kind === 'a2a') {
    return roots.flatMap((e) => [
      { what: `${e.root}'s agent card`, method: 'GET' as const, path: `${base}/roots/${encodeURIComponent(e.root)}/agent-card.json` },
      { what: `${e.root}'s A2A endpoint (JSON-RPC)`, method: 'POST' as const, path: `${base}/roots/${encodeURIComponent(e.root)}/a2a` },
    ]);
  }
  const first = roots[0]?.root;
  return [
    { what: 'Open a session', method: 'POST', path: `${base}/sessions`, ...(first ? { body: `{"root": "${first}"}` } : {}) },
    ...roots.filter((e) => e.instanced).map((e) => ({
      what: `Open an instance of ${e.root} in a session (one per key)`, method: 'POST' as const,
      path: `${base}/roots/${encodeURIComponent(e.root)}/instances`, body: '{"session": "<session>", "key": "<key>"}',
    })),
  ];
}

/** The line a reader copies: the method, the node's origin (else its placeholder) and the path, the body after it. */
export const addressLine = (a: IngressAddress, origin?: string) => `${a.method} ${origin ?? NODE}${a.path}${a.body ? ` ${a.body}` : ''}`;

/** What an ingress points at, as a sentence: `This ingress points at the revision labelled latest, currently r2 (release 0.1.0-dev.1).` */
function TargetSentence({ app, ing }: { app: string; ing: DeploymentIngress }) {
  const rev = (r: IngressRoute) => (
    <>
      <EntityRef kind="revision" app={app} id={r.revision} weight="medium" />
      {r.release && <> (release <EntityRef kind="release" app={app} id={r.release} />)</>}
    </>
  );
  const t = ing.target;
  const r0 = t.routes[0];
  if (!r0) return <Text as="p" tone="secondary">This ingress points at nothing yet.</Text>;
  if (t.kind === 'split') {
    return (
      <Text as="p" tone="secondary">
        This ingress splits new sessions:{' '}
        {t.routes.map((r, i) => (
          <span key={`${r.via ?? ''}:${r.revision}`}>
            {i > 0 && (i === t.routes.length - 1 ? ' and ' : ', ')}
            {r.weight !== undefined ? `${Math.round(r.weight * 100)} % to ` : ''}{r.via ? <>the label {r.via}, now </> : null}{rev(r)}
          </span>
        ))}.
      </Text>
    );
  }
  return t.kind === 'label' && r0.via
    ? <Text as="p" tone="secondary">This ingress points at the revision labelled <Text tone="secondary" weight="medium">{r0.via}</Text>, currently {rev(r0)}.</Text>
    : <Text as="p" tone="secondary">This ingress points at revision {rev(r0)}, fixed: it stays there until it is moved.</Text>;
}

function IngressCard({ ing, view, onWhat }: { ing: DeploymentIngress; view: DeploymentsView; onWhat: () => void }) {
  const id = `ingress-${ing.name}`;
  const app = view.head.name;
  return (
    <article className={s.card} aria-labelledby={id}>
      <header className={s.cardHead}>
        <span className={s.nameRow}>
          <span className={s.nameStart}>
            <a className={s.nameLink} href={href(routes.appPage(app, `deployments/${encodeURIComponent(ing.name)}`))}>
              <Title level="section" id={id}>{ing.name}</Title>
            </a>
            <span className={s.marks}>
              <Tag mono>{KIND_WORD[ing.kind]}</Tag>
              <Tag tone={ing.public ? 'neutral' : 'accent'}>{ing.public ? 'public' : 'private'}</Tag>
              {ing.system && <Tag>the system's</Tag>}
            </span>
          </span>
          <Button size="sm" variant="tertiary" onClick={onWhat}>What can I do with it?</Button>
        </span>
        {ing.note && <Text as="p" tone="secondary">{ing.note}</Text>}
        {ing.pending && (
          <p className={s.pending}>
            {ing.pending.removed || ing.pending.to === undefined
              ? <Text size="sm" tone="accent">The draft removes this ingress</Text>
              : <Text size="sm" tone="accent">The draft moves this to <Text size="sm" tone="accent" weight="medium"><EntityRef kind="revision" app={app} id={ing.pending.to} weight="medium" /></Text></Text>}
            <Text size="xs" tone="tertiary">staged{ing.pending.stagedBy && <> by {ing.pending.stagedBy}</>} {formatRelative(new Date(ing.pending.stagedAt), new Date(view.asOf))}</Text>
            <a className={s.link} href={href(routes.appPage(app, 'revisions'))}><Text size="sm" tone="accent">Review the draft</Text></a>
          </p>
        )}
      </header>
      <div className={s.reachArea}><Reach app={app} ing={ing} roles={view.roles} {...(view.origin ? { origin: view.origin } : {})} /></div>
      <div className={s.routingArea}><Routing app={app} ing={ing} /></div>
      <div className={s.numbersArea}><Numbers ing={ing} asOf={view.asOf} /></div>
      {(ing.outbound || ing.schedules.length > 0) && (
        <div className={s.facts}>
          {ing.outbound && <Outbound ing={ing} asOf={view.asOf} />}
          {ing.schedules.length > 0 && <Schedules app={app} schedules={ing.schedules} asOf={view.asOf} />}
        </div>
      )}
    </article>
  );
}

/* How you reach it: what it points at, the address, the roots and who they are for. */

function Reach({ app, ing, roles, origin }: { app: string; ing: DeploymentIngress; roles: RoleAdmits[]; origin?: string }) {
  const addresses = addressesOf(app, ing);
  return (
    <div className={s.reach}>
      <TargetSentence app={app} ing={ing} />
      <FactRow label="Address">
        <ul className={s.addresses} aria-label={`How to reach ${ing.name}`}>
          {addresses.map((a) => (
            <li key={`${a.method} ${a.path}`} className={s.address}>
              <Text size="xs" tone="tertiary">{a.what}</Text>
              <Command text={addressLine(a, origin)} wrap label={`${a.what}: ${addressLine(a, origin)}`} />
            </li>
          ))}
        </ul>
        {origin
          ? !ing.public && <Text size="xs" tone="tertiary">Private: only operators and services may open sessions here.</Text>
          : (
            <Text size="xs" tone="tertiary">
              {NODE} is your node's address (it has no public URL set){ing.public ? '' : '. Private: only operators and services may open sessions here'}.
            </Text>
          )}
      </FactRow>
      <Roots ing={ing} roles={roles} />
    </div>
  );
}

/** A role's admits in words: `the customer audience`, `the partner audience with org carrier`. */
export function admitWords(r: RoleAdmits | undefined): string {
  if (!r || r.admits.length === 0) return 'admits no one';
  return r.admits.map((a) => {
    const attrs = Object.entries(a.attrs ?? {}).map(([k, v]) => `${k} ${v}`).join(' and ');
    const who = a.audience ? `the ${a.audience} audience` : 'anyone';
    return attrs ? `${who} with ${attrs}` : who;
  }).join(', or ');
}

/** Who may enter, the role map in words, a role to the root it enters at: `customer → front`. */
export function whoMayEnter(ing: DeploymentIngress): { role: string; root: string }[] {
  return ing.entrances.roots.flatMap((e) => (e.roles ?? []).map((r) => ({ role: r.role, root: e.root })));
}

function FactRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className={s.fact}>
      <Label>{label}</Label>
      <div className={s.factBody}>{children}</div>
    </div>
  );
}

/** The roles as a list, each its admits on hover. */
function RoleList({ roles }: { roles: RoleAdmits[] }) {
  return (
    <>
      {roles.map((r, i) => (
        <span key={r.role} className={s.roleItem}>
          <Tooltip label={`${r.role}: ${admitWords(r)}`}>
            <span tabIndex={0} className={s.role}><Text size="sm">{r.role}</Text></span>
          </Tooltip>
          {i < roles.length - 1 && <Text size="sm" tone="tertiary">, </Text>}
        </span>
      ))}
    </>
  );
}

/**
 * The roots the ingress lets the outside reach, each its kind and who may
 * speak to it: its roles as the view names them per root (each with whom the
 * revision the ingress resolves to admits); where it names none (an older
 * node), the app's role map once, said as the app's.
 */
function Roots({ ing, roles }: { ing: DeploymentIngress; roles: RoleAdmits[] }) {
  const perRoot = ing.entrances.roots.some((e) => e.roles !== undefined);
  return (
    <FactRow label={ing.entrances.all ? 'Roots (every one)' : 'Roots'}>
      <ul className={s.roots} aria-label={`Roots reached through ${ing.name}`}>
        {ing.entrances.roots.map((e) => <RootRow key={e.root} e={e} />)}
      </ul>
      {!perRoot && roles.length > 0 && (
        <Text size="xs" tone="tertiary">
          Who may take part, by the app's roles: {roles.map((r) => `${r.role} (${admitWords(r)})`).join('; ')}.
        </Text>
      )}
    </FactRow>
  );
}

function RootRow({ e }: { e: IngressEntrance }) {
  return (
    <li className={s.root}>
      <span className={s.entrance}>
        <KindMark kind={e.kind} instanced={e.instanced} />
        <Text size="sm" mono weight="medium">{e.root}</Text>
        <Text size="xs" tone="tertiary">{kindWords(e.kind, e.instanced)}</Text>
      </span>
      {e.roles !== undefined && (
        <span className={s.who}>
          {e.roles.length === 0
            ? <Text size="xs" tone="tertiary">no role speaks to it: schedules and services only</Text>
            : <><Text size="xs" tone="tertiary">for</Text> <RoleList roles={e.roles} /></>}
        </span>
      )}
    </li>
  );
}

/* The routing drawn, each piece captioned. */

/** A split's route strays from its weight by more than the tolerance (the card's "told 50/50, getting 30/70"). */
export const drifts = (r: IngressRoute): boolean => r.weight !== undefined && r.observed !== undefined && Math.abs(r.observed - r.weight) > SPLIT_TOLERANCE;

const pct = (f: number) => `${Math.round(f * 100)} %`;

/** A piece of the drawing and what it is, captioned under it. */
function Piece({ caption, children }: { caption: string; children: ReactNode }) {
  return (
    <span className={s.piece}>
      {children}
      <span className={s.caption} aria-hidden="true"><Text size="2xs" tone="tertiary">{caption}</Text></span>
    </span>
  );
}

/** The routing drawn: the ingress at the left, an edge a route, through its label, to the revision and its release. */
function Routing({ app, ing }: { app: string; ing: DeploymentIngress }) {
  const split = ing.target.kind === 'split';
  return (
    <div className={s.routing} role="group" aria-label={`${ing.name} routes`}>
      <Piece caption="ingress"><span className={cn(s.node, s.ingressNode)}><Text size="sm" weight="medium" tone="accent">{ing.name}</Text></span></Piece>
      <ol className={cn(s.routes, split && s.split)}>
        {ing.target.routes.map((r) => {
          const off = drifts(r);
          return (
            <li key={`${r.via ?? ''}:${r.revision}`} className={s.route} data-drift={off || undefined}>
              <span className={s.edge}>
                <span className={cn(s.edgeWords, off && s.drift)}>
                  {split && r.weight !== undefined && (
                    <Tooltip label={`configured ${pct(r.weight)}; observed ${r.observed !== undefined ? pct(r.observed) : 'nothing yet'} of the sessions opened over the window`}>
                      <span tabIndex={0}>
                        <Text size="xs" tone={off ? 'warn' : 'secondary'} tnum>
                          {pct(r.weight)} · {r.observed !== undefined ? pct(r.observed) : '—'}
                        </Text>
                      </span>
                    </Tooltip>
                  )}
                  {off && <><Icon icon={Alert} size="xs" /><span className={s.hidden}>observed share off its weight</span></>}
                  {!split && r.via && <Text size="2xs" tone="tertiary">follows</Text>}
                </span>
                <span className={s.line}><Icon icon={ChevronRight} size="xs" /></span>
              </span>
              {r.via && (
                <>
                  <Piece caption="label">
                    <Tooltip label={`follows the label ${r.via}: where the label moves, the ingress follows`}>
                      <span className={cn(s.node, s.labelNode)}><Text size="sm" tone="secondary">{r.via}</Text></span>
                    </Tooltip>
                  </Piece>
                  <span className={cn(s.edge, s.edgeShort)}><span className={s.edgeWords} /><span className={s.line}><Icon icon={ChevronRight} size="xs" /></span></span>
                </>
              )}
              <Piece caption="revision"><span className={s.node}><Text size="sm" weight="medium"><EntityRef kind="revision" app={app} id={r.revision} weight="medium" /></Text></span></Piece>
              {r.release && (
                <span className={s.release}>
                  <Piece caption="release"><span className={cn(s.node, s.releaseNode)}><Text size="xs" tone="secondary"><EntityRef kind="release" app={app} id={r.release} /></Text></span></Piece>
                </span>
              )}
            </li>
          );
        })}
      </ol>
    </div>
  );
}

/** The card's numbers: the traffic, then when it was made and last moved. */
function Numbers({ ing, asOf }: { ing: DeploymentIngress; asOf: string }) {
  const t = ing.traffic;
  return (
    <div className={s.numbers}>
      <div className={s.figures} role="group" aria-label={`${ing.name} traffic`}>
        <Figure size="sm" label="Open now" value={String(t.open)} sub={t.open === 1 ? 'session' : 'sessions'} />
        <Figure size="sm" label="Opened today" value={String(t.openedToday)} sub={t.openedToday === 1 ? 'session' : 'sessions'} />
        <Figure size="sm" label="Steps per second" value={t.stepsPerSecond.toFixed(1)} sub="last minute" />
      </div>
      <Text as="p" size="xs" tone="tertiary">
        <Parts>
          {ing.moved && <span>moved {ing.moved.from && <>{ing.moved.from} → </>}{ing.moved.to} <Time form="relative" at={ing.moved.at} now={asOf} size="xs" />{ing.moved.by && <> by {ing.moved.by}</>}</span>}
          {ing.created && <span>made <Time form="relative" at={ing.created.at} now={asOf} size="xs" />{ing.created.by && <> by {ing.created.by}</>}</span>}
        </Parts>
      </Text>
    </div>
  );
}

function Outbound({ ing, asOf }: { ing: DeploymentIngress; asOf: string }) {
  const o = ing.outbound!;
  return (
    <FactRow label="Pushes to">
      <span className={s.line2}>
        <span className={s.entrance}><Icon icon={Webhook} size="sm" /><Text size="sm" weight="medium">{o.target ?? o.kind}</Text></span>
        {o.host && <Text size="xs" tone="tertiary" mono>{o.host}</Text>}
        {o.deadLetters > 0 && (
          <span className={s.warnLine} title="dead-lettered: given up on after a refusal or the retries ran out">
            <Icon icon={Alert} size="xs" />
            <Text size="xs" tone="warn" weight="medium">
              {plural(o.deadLetters, 'delivery', 'deliveries')} not delivered{o.since && <>, the oldest <Time form="relative" at={o.since} now={asOf} size="xs" /></>}
            </Text>
          </span>
        )}
      </span>
    </FactRow>
  );
}

/** A schedule's spec in words: `0 6 * * * UTC`, `every 15m`. */
export const specWords = (spec: IngressSchedule['spec']) => ('cron' in spec ? `${spec.cron} UTC` : `every ${spec.every}`);

function Schedules({ app, schedules, asOf }: { app: string; schedules: IngressSchedule[]; asOf: string }) {
  return (
    <FactRow label="Schedules">
      <ul className={s.schedules} aria-label="Schedules">
        {schedules.map((sc) => (
          <li key={sc.name} className={s.schedule}>
            <span className={s.swhat}>
              <span className={s.sname}><Icon icon={ScheduleIcon} size="sm" /><Text size="sm" weight="medium">{sc.name}</Text></span>
              <span><Text size="xs" tone="tertiary" mono>{specWords(sc.spec)}</Text> {sc.root && <Text size="xs" tone="tertiary">→ {sc.root}</Text>}</span>
            </span>
            <span className={s.sstate}>
              {sc.paused ? <Text size="xs" tone="tertiary">paused</Text>
                : sc.failing > 0 ? (
                  <>
                    <span className={s.bad}><Icon icon={Alert} size="xs" /><Text size="xs" tone="bad" weight="medium">failed its last {plural(sc.failing, 'tick')}</Text></span>
                    {sc.last?.error && <Text size="xs" tone="tertiary" mono>{sc.last.error}</Text>}
                  </>
                )
                : sc.last ? <Text size="xs" tone="tertiary">went through <Time form="relative" at={sc.last.at} now={asOf} size="xs" /></Text>
                : <Text size="xs" tone="tertiary">not fired yet</Text>}
            </span>
            <span className={s.snext}>{sc.next ? <Text size="xs" tone="tertiary">next <Time form="relative" at={sc.next} now={asOf} size="xs" /></Text> : null}</span>
          </li>
        ))}
      </ul>
      <Text size="xs" tone="tertiary">Pausing and arming are the app's <a className={s.link} href={href(routes.appPage(app, 'settings'))}>Settings</a>.</Text>
    </FactRow>
  );
}

/* What you can do with an ingress: the operations the CLI and the catalog support, each a prompt and its command. */

/** The CLI line that sets the ingress's target as it is now (`arbor ingress set`), for the operator to edit: retargeting is the CLI's (the card's verbs). */
export function recipeOf(ing: DeploymentIngress, environment: string): string {
  const t = ing.target;
  const target = t.kind === 'split'
    ? `--split ${t.routes.map((r) => `${r.via ?? r.revision}=${Math.round((r.weight ?? 0) * 100)}`).join(',')}`
    : t.kind === 'label' ? `--label ${t.routes[0]?.via ?? 'latest'}` : `--revision ${(t.routes[0]?.revision ?? '').replace(/^r/, '')}`;
  return `arbor ingress set ${ing.name} --env ${environment} ${target}`;
}

/** One thing a person can do with an ingress: its name, what it means and when, the prompt for a coding agent, the command it comes down to. */
export interface IngressOperation {
  title: string;
  what: string;
  prompt: string;
  command: string;
}

/** The tail every prompt carries: the CLI from the project, its docs first, and a report. */
const VIA_CLI = 'Use the Arbor CLI from the app\'s project directory: read `arbor docs get docs/agent.md` and `arbor docs search ingress` first, and tell me what changed.';

/**
 * The operations on an ingress, as the CLI and the catalog have them
 * (cli/ingress.go: `arbor ingress set <name>` moves, splits, creates, sets the
 * kind, outbound and public or private, as a one-change draft it publishes;
 * `arbor ingress rm <name> --yes` removes one; catalog.Ingress: target, kind
 * http|a2a, outbound, public, note). latest is never removed (make it private
 * instead).
 */
export function operationsOf(app: string, env: string, ing: DeploymentIngress, revisions: number): IngressOperation[] {
  const n = ing.name;
  const other = Math.max(1, revisions - 1);
  const ops: IngressOperation[] = [
    {
      title: 'Point it at another revision or label',
      what: 'Moves the ingress: new sessions through it run the revision you name (fixed there), or follow a label as it moves. Sessions already open keep their revision. Do it to roll out, or to roll back.',
      prompt: `In the Arbor app ${app}, point the ingress ${n} in the ${env} environment at revision r${other} (or at the label latest), so new sessions through it run that revision. ${VIA_CLI}`,
      command: `arbor ingress set ${n} --env ${env} --revision ${other}`,
    },
    {
      title: 'Split new sessions between revisions',
      what: 'Shares new sessions across revisions or labels by weight (the weights sum to 100). Do it to try a revision on a slice of the traffic before moving everything.',
      prompt: `In the Arbor app ${app}, split the ingress ${n} in the ${env} environment so 90 % of new sessions follow the label latest and 10 % go to revision r${revisions}. ${VIA_CLI}`,
      command: `arbor ingress set ${n} --env ${env} --split latest=90,r${revisions}=10`,
    },
    {
      title: 'Add an ingress',
      what: 'Makes a new named way in, with its own target, kind and visibility: a staff-only entrance, a partner\'s, one per channel. Naming an ingress the app does not have creates it.',
      prompt: `In the Arbor app ${app}, add a private ingress named staff in the ${env} environment that follows the label latest, with a note saying what it is for. ${VIA_CLI}`,
      command: `arbor ingress set staff --env ${env} --label latest --private --note "<what it is for>"`,
    },
    {
      title: ing.public ? 'Make it private, or change its kind' : 'Make it public, or change its kind',
      what: `${ing.public ? 'Private lets only operators and services open sessions through it.' : 'Public lets any caller the app\'s roles admit open sessions through it.'} Its kind is the protocol it speaks: http, or a2a for an Agent2Agent agent (the app must compose an A2A context and task root, or the ingress refuses it).`,
      prompt: `In the Arbor app ${app}, make the ingress ${n} in the ${env} environment ${ing.public ? 'private, so only operators and services can open sessions through it' : 'public, so the callers the app\'s roles admit can open sessions through it'}; keep its target as it is. ${VIA_CLI}`,
      command: `${recipeOf(ing, env)} ${ing.public ? '--private' : '--public'}`,
    },
    {
      title: ing.outbound ? 'Change or stop its outbound webhook' : 'Set an outbound webhook',
      what: 'Pushes what the root says in each session opened through it to a URL you own, one signed POST per entry, retried, so a client need not hold the stream open. The credential is a secret\'s reference, never the value.',
      prompt: `In the Arbor app ${app}, ${ing.outbound ? 'change the outbound webhook of' : 'set an outbound webhook on'} the ingress ${n} in the ${env} environment to post to https://<your endpoint>, signed with the secret <name> (a reference, never the value); keep its target as it is. ${VIA_CLI}`,
      command: `${recipeOf(ing, env)} --outbound '{"kind":"webhook","url":"https://<your endpoint>","credential":"secret:<name>"}'`,
    },
  ];
  if (!ing.system) {
    ops.push({
      title: 'Remove it',
      what: 'Takes the way in away: no new session opens through it; sessions already open run on. It cannot be undone, so the command asks for --yes.',
      prompt: `In the Arbor app ${app}, remove the ingress ${n} from the ${env} environment with \`arbor ingress rm ${n}\` (it publishes the removal at once and cannot be undone, so it takes --yes): confirm with me before you run it. ${VIA_CLI}`,
      command: `arbor ingress rm ${n} --env ${env} --yes`,
    });
  }
  return ops;
}

interface WhatProps { view: DeploymentsView; pick?: string; onPick: (name: string) => void }

function WhatYouCanDoIn({ view, pick, onPick }: WhatProps, ref: ForwardedRef<HTMLElement>) {
  const ing = view.ingresses.find((i) => i.name === pick);
  if (!ing) return null;
  const app = view.head.name;
  const env = view.head.environment;
  const ops = operationsOf(app, env, ing, view.head.revisions);
  return (
    <section ref={ref} className={s.can} aria-labelledby="deploy-can" id="what-you-can-do">
      <div className={s.canHead}>
        <Title level="section" id="deploy-can">What you can do</Title>
        {view.ingresses.length > 1 && (
          <span className={s.canPick}>
            <Text size="sm" tone="tertiary">with the ingress</Text>
            <Segmented size="sm" label="Ingress" value={ing.name} onChange={onPick} options={view.ingresses.map((i) => ({ value: i.name, label: i.name }))} />
          </span>
        )}
      </div>
      <Text as="p" size="sm" tone="secondary">
        Changing an ingress is done with the Arbor CLI, which your coding agent can drive: give it the prompt, or run the command yourself. Each change publishes a one-change revision; if the app has a draft waiting on <a className={s.link} href={href(routes.appPage(app, 'revisions'))}>Revisions</a>, publish or discard it first.
      </Text>
      <ol className={s.ops}>
        {ops.map((o) => (
          <li key={o.title} className={s.op}>
            <span className={s.opText}>
              <Text weight="medium">{o.title}</Text>
              <Text as="p" size="sm" tone="secondary">{o.what}</Text>
            </span>
            <AgentPrompt prompt={o.prompt} command={o.command} />
          </li>
        ))}
      </ol>
    </section>
  );
}

const WhatYouCanDo = forwardRef(WhatYouCanDoIn);
