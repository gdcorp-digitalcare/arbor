/*
 * The environment's Nodes (docs/2026-11-07-design-console-pages.md §3.4): Watch the nodes.
 * Question: are the nodes healthy, and how loaded is each? It reads one view,
 * views/nodes (docs/2026-11-08-design-console-views.md §3; data/envViews.ts), from the current
 * source; a node's drawer reads the same view.
 *
 * The page template (the kit's PageHead):
 *
 *   head        the eyebrow `Environment`, the title `Nodes` (the page's
 *               name; the environment's name and health are the breadcrumb's
 *               first crumb, so the title carries no state), one fact line
 *               in words (`version 0.1.0-dev.1 · 3 nodes · up 4d 2h`), the
 *               page's intro with what to look for. No action bar: the card
 *               names no verb (a node is run and stopped from its own machine).
 *               The view is read again every few seconds (data/useView.ts), so
 *               heard, CPU, memory and uptime advance on the page.
 *   trouble     a node that has gone quiet, been lost or lost leases, named
 *               first in a line above the list in the hazard's ink: the one
 *               place the list's order bends (the list itself stays by id).
 *   the list    the dominant: the nodes whole (there are few), one table at
 *               the full width, rows ruled with a hairline: the state (up a
 *               steady pale dot; not reporting or lost pulses); the id in plain
 *               text
 *               over the version, a node's warnings as tags beside the id (the
 *               dev secret); last heard; residents (in a turn, idle, held) over
 *               its sessions; steps per second; CPU; memory; storage (database
 *               and blobs, a dash where the node cannot measure it); up since
 *               its start; the placements its sessions are in; the stores as
 *               it reaches them (ok, unknown, unreachable since). A row opens
 *               the node's drawer (?peek=node:<id>).
 *   below       Stores (kind, backend, the address with its credential
 *               redacted, health, size), the Stream backlog while the newest
 *               sweep found one (once for the fleet: the coordination
 *               store's; how many messages, the oldest, whose sweep and when,
 *               then its sessions; absent, nothing: never a zero), Model provider health (the models
 *               whose calls a node's breaker has stopped or slowed, from the
 *               nodes' circuits; none: a line saying calls go through),
 *               Placements (name, the store, live sessions, the placer's rule
 *               in words), then Activity: the nodes' runtime events merged,
 *               newest first, each with its node's name, what it did in words
 *               (eventWords), the idle polls folded into a count unless shown;
 *               a kind the console has no words for by its own name, in the
 *               mono, with its fields as the node sent them.
 *   the drawer  the node's details (host, version, commit, build, platform,
 *               up, heard), its warnings with their reasons, its figures (its
 *               open follows among them, where the node counts them), its
 *               last reports (CPU and memory over them), the stores as
 *               it reaches them, its placements and its own events. No Open
 *               page: the node's own page is not built.
 *
 * Responsive (a container query on the page's root):
 *   1440  every column
 *   1100  placements, uptime and storage go (the drawer has them)
 *   860   (the card's 768) the row keeps state, id, heard, residents, steps/s
 *         and the stores; CPU and memory go
 *   520   (390) a node on two lines: the id and the state; heard, steps/s
 */
import { useMemo, useState, type ReactNode } from 'react';
import {
  Bytes, Button, Drawer, DrawerBody, DrawerFigures, DrawerHead, DrawerSection, Figure, Label, PageHead, Cyanotype, PageIntro, Status, Tag, Text, Time, Title, Tooltip, type StatusTone,
} from '../..';
import { cn } from '../../cn';
import { formatBytes, formatDuration, formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { envNodesLoaders } from '../../data/env';
import { useView } from '../../data/useView';
import type {
  EnvBacklog, EnvNodeEvent, EnvNodeRead as EnvNodeDetail, EnvNodeState, EnvNodesRead as EnvNodesView, EnvPlacement, StoreHealth, StoreKind, StoreReach,
} from '../../data/envViews';
import { circuitStateWords } from '../../data/api/words';
import { href, routes } from '../../console/paths';
import { nodeSessionsWords } from './Overview';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import s from './Nodes.module.css';

const PEEK = 'peek';

export function EnvNodes() {
  const q = useView(['env.nodes'], envNodesLoaders);
  if (q.isPending) return <ViewLoading what="the nodes" />;
  if (q.isError) return <ViewFailed what="The environment's nodes" error={q.error} source={q.source} />;
  return <EnvNodesBody view={q.data} />;
}

export function EnvNodesBody({ view }: { view: EnvNodesView }) {
  const q = useQueryState();
  const peek = q.get(PEEK);
  const opening = peek?.startsWith('node:') ? peek.slice('node:'.length) : undefined;
  const node = opening ? view.nodes.find((n) => n.id === opening) : undefined;
  return (
    <div className={s.page}>
      <Head view={view} />
      <section className={s.block} aria-label="Nodes list">
        <Trouble view={view} />
        <NodesTable view={view} onOpen={(id) => q.set({ [PEEK]: `node:${id}` })} />
      </section>
      <Stores view={view} />
      {view.backlog && <Backlog backlog={view.backlog} asOf={view.asOf} />}
      <ProviderHealth view={view} />
      <Placements view={view} />
      <Activity view={view} />
      <Drawer open={opening !== undefined} onClose={() => q.close(PEEK)}>
        {opening && (node ? <NodePeekBody node={node} view={view} /> : (
          <>
            <DrawerHead kind="Node" title={opening} />
            <DrawerBody><Text tone="tertiary">No node {opening} heard in {view.head.name}.</Text></DrawerBody>
          </>
        ))}
      </Drawer>
    </div>
  );
}

/* The head: the environment's, with the page after its kind in the eyebrow. */


/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'A node is one running Arbor process; this page shows each node\'s health and load, and the stores they share. A node that stops reporting, or cannot reach a store, is marked in its row.';

function Head({ view }: { view: EnvNodesView }) {
  const oldest = view.nodes.reduce<string | undefined>((a, n) => (a === undefined || n.startedAt < a ? n.startedAt : a), undefined);
  const up = oldest ? formatDuration(Date.parse(view.asOf) - Date.parse(oldest)) : null;
  const n = view.nodes.length;
  return (
    <PageHead
      banner={<Cyanotype page="env.nodes" />}
      eyebrow="Environment"
      title="Nodes"
      facts={(
        <Text as="p" tone="secondary">
          <Parts>
            <span>version <Fact>{view.head.version}</Fact></span>
            <span><Fact>{n}</Fact> {n === 1 ? 'node' : 'nodes'}</span>
            {up && <span>up <Fact>{up}</Fact></span>}
          </Parts>
        </Text>
      )}
      intro={<PageIntro>{INTRO}</PageIntro>}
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

/* Trouble: the nodes gone quiet, lost or losing leases, named first. */

/** Each node in trouble with its sentence, lost before quiet before losing leases, each group by id. */
export function troubleOf(view: Pick<EnvNodesView, 'nodes' | 'asOf'>): { id: string; words: string }[] {
  const now = new Date(view.asOf);
  const rank = (n: EnvNodeDetail) => (n.state === 'lost' ? 0 : n.state === 'quiet' ? 1 : n.leasesLost > 0 ? 2 : 3);
  return view.nodes
    .filter((n) => rank(n) < 3)
    .sort((a, b) => rank(a) - rank(b) || a.id.localeCompare(b.id))
    .map((n) => {
      const heard = formatRelative(new Date(n.seen), now);
      if (n.state === 'lost') return { id: n.id, words: `${n.id} is lost: another node took over its work, last heard ${heard}` };
      if (n.state === 'quiet') return { id: n.id, words: `${n.id} stopped reporting: last heard ${heard}` };
      return { id: n.id, words: `${n.id} lost ${n.leasesLost} ${n.leasesLost === 1 ? 'lease' : 'leases'} in the last hour` };
    });
}

function Trouble({ view }: { view: EnvNodesView }) {
  const t = troubleOf(view);
  if (t.length === 0) return null;
  return (
    <p className={s.trouble} role="status">
      <Text tone="warn" weight="medium">{t.map((x) => x.words).join(' · ')}</Text>
    </p>
  );
}

/* The list. */

/** A node's state: up is a steady pale dot; one that stopped reporting, or was lost, pulses (the exception, changing now). */
const NODE_STATE: Record<EnvNodeState, { tone: StatusTone; word: string; title?: string }> = {
  up: { tone: 'ok', word: 'Up' },
  stale: { tone: 'warn', word: 'Not reporting', title: 'stale: its last report is late' },
  quiet: { tone: 'warn', word: 'Not reporting', title: 'quiet: its last report is late' },
  lost: { tone: 'bad', word: 'Lost', title: 'its leases were taken by another node' },
};

const STORE_KIND: Record<StoreKind, string> = { coordination: 'coordination', ephemeral: 'ephemeral', artifact: 'artifact' };

const STORE_HEALTH: Record<StoreHealth, { tone: StatusTone; word: string }> = {
  ok: { tone: 'ok', word: 'Ok' },
  unknown: { tone: 'neutral', word: 'Unknown' },
  unreachable: { tone: 'bad', word: 'Unreachable' },
};

/** A warning's code as a tag's words: `dev_secret` → `dev secret`. */
export const warningWords = (code: string) => code.replace(/_/g, ' ');

/** The words of a session view's folded-again counts, only the non-zero parts: `1 restarted, 3 inconsistent`. */
function rebuiltParts(b: NonNullable<EnvNodeDetail['books']>): { total: number; words: string } {
  const parts: [number, string][] = [[b.restarts ?? 0, 'restarted'], [b.rebuilds?.late ?? 0, 'late'], [b.rebuilds?.inconsistent ?? 0, 'inconsistent']];
  return { total: parts.reduce((t, [n]) => t + n, 0), words: parts.filter(([n]) => n > 0).map(([n, w]) => `${n} ${w}`).join(', ') };
}

/** What the page warns of a node: the node's own warnings, its views too large to keep (the books' `oversized`) and its views folded again from the first row (`restarts`, `rebuilds`); none when zero or not said. */
export function warningsOf(n: Pick<EnvNodeDetail, 'warnings' | 'books'>): { code: string; reason: string }[] {
  const out = [...n.warnings];
  const o = n.books?.oversized ?? 0;
  if (o > 0) out.push({ code: 'views_too_large', reason: `${o} ${o === 1 ? 'session' : 'sessions'} too large to keep: assembled again on every read` });
  const r = n.books ? rebuiltParts(n.books) : undefined;
  if (r && r.total > 0) out.push({ code: 'views_rebuilt', reason: `folded ${r.total} session ${r.total === 1 ? 'view' : 'views'} again from the first row since it started (${r.words}); this should be zero` });
  return out;
}

const SLOW_CAUSES: [keyof NonNullable<NonNullable<EnvNodeDetail['books']>['reference']>, string][] = [
  ['grades', 'graded sessions'], ['oversized', 'sessions too large to keep'], ['filtered', 'filtered reads'],
  ['openWrite', 'a write in progress'], ['olderHead', 'an older position asked for'], ['broken', 'a fold that failed'],
];

/** The reads a node assembled whole, by cause: the sum and its non-zero causes, largest first; none when the node says nothing or the sum is zero. */
export function slowReadsOf(b: NonNullable<EnvNodeDetail['books']>): { total: number; causes: string } | undefined {
  if (!b.reference) return undefined;
  const ref = b.reference;
  const total = SLOW_CAUSES.reduce((t, [k]) => t + ref[k], 0);
  if (total === 0) return undefined;
  const causes = SLOW_CAUSES.filter(([k]) => ref[k] > 0).sort((a, c) => ref[c[0]] - ref[a[0]]).map(([k, w]) => `${w}: ${ref[k]}`).join(', ');
  return { total, causes };
}

/** The sessions' views a node keeps in words: `12 · 46 MB of 256 MB`. */
export const booksWords = (b: NonNullable<EnvNodeDetail['books']>) => `${b.held} · ${formatBytes(b.bytes)} of ${formatBytes(b.budget)}`;

/** The residents (the actors whose lease the node holds) in words: `1 running · 11 idle · 1 waiting`, the kinds with a count only; `none` for none. A node not reporting has them as last reported: `last reported 1 running`. */
export function residentWords(r: EnvNodeDetail['residents'], reporting = true): string {
  const parts = [r.turn > 0 && `${r.turn} running`, r.idle > 0 && `${r.idle} idle`, r.held > 0 && `${r.held} waiting`].filter(Boolean);
  const words = parts.length > 0 ? parts.join(' · ') : 'none';
  return reporting ? words : `last reported ${words}`;
}

/** A node not up is not up: how long it ran, to its last report (`ran 1m50s to its last report`). */
export const ranWords = (n: Pick<EnvNodeDetail, 'startedAt' | 'seen'>) => `ran ${formatDuration(Date.parse(n.seen) - Date.parse(n.startedAt)) ?? '—'} to its last report`;

/** The placements a node's sessions are in; a node not reporting has them as last reported: `last reported bookshop-team`. */
export function nodePlacementWords(placements: readonly string[], reporting = true): string {
  if (placements.length === 0) return '—';
  return reporting ? placements.join(', ') : `last reported ${placements.join(', ')}`;
}

/** The residents' words glossed: what each count is, with the runtime's term. */
const RESIDENTS_TIP = 'The actors this node holds a lease on now: running a turn (turn), holding the lease between turns (idle), or kept without a turn because its wake policy is waiting for more messages (held).';

/** CPU as a share of one core: `7%`. */
export const cpuWords = (cpu: number) => `${Math.round(cpu * 100)}%`;

/**
 * The stores as a node reaches them, in one cell: the worst first. An
 * unreachable store is named with its since; all ok is `ok`; anything else
 * not known is `unknown` (no probe exists yet).
 */
export function reachWords(stores: readonly StoreReach[], asOf: string): { tone: 'bad' | 'ok' | 'tertiary'; words: string } {
  const down = stores.filter((x) => x.health === 'unreachable');
  if (down.length > 0) {
    return {
      tone: 'bad',
      words: down.map((x) => `${STORE_KIND[x.kind]} unreachable${x.since ? ` since ${formatRelative(new Date(x.since), new Date(asOf))}` : ''}`).join(' · '),
    };
  }
  if (stores.length > 0 && stores.every((x) => x.health === 'ok')) return { tone: 'ok', words: 'ok' };
  return { tone: 'tertiary', words: 'unknown' };
}

function NodesTable({ view, onOpen }: { view: EnvNodesView; onOpen: (id: string) => void }) {
  if (view.nodes.length === 0) return <Text tone="tertiary">No node heard.</Text>;
  return (
    <table className={s.table} aria-label="Nodes">
      <thead>
        <tr>
          <th className={s.cState} scope="col"><Label>State</Label></th>
          <th className={s.cNode} scope="col"><Label>Node</Label></th>
          <th className={cn(s.cHeard, s.num)} scope="col"><Label>Heard</Label></th>
          <th className={s.cResidents} scope="col"><Tooltip label={RESIDENTS_TIP}><span tabIndex={0}><Label>Actors on it</Label></span></Tooltip></th>
          <th className={cn(s.cSteps, s.num)} scope="col"><Label>Steps/s</Label></th>
          <th className={cn(s.cCpu, s.num)} scope="col"><Label>CPU</Label></th>
          <th className={cn(s.cMemory, s.num)} scope="col"><Label>Memory</Label></th>
          <th className={s.cStorage} scope="col"><Label>Storage</Label></th>
          <th className={cn(s.cUp, s.num)} scope="col"><Label>Up</Label></th>
          <th className={s.cPlacements} scope="col"><Label>Placements</Label></th>
          <th className={s.cStores} scope="col"><Label>Stores</Label></th>
        </tr>
      </thead>
      <tbody>{view.nodes.map((n) => <NodeRow key={n.id} node={n} asOf={view.asOf} onOpen={() => onOpen(n.id)} />)}</tbody>
    </table>
  );
}

function NodeRow({ node: n, asOf, onOpen }: { node: EnvNodeDetail; asOf: string; onOpen: () => void }) {
  const st = NODE_STATE[n.state];
  // a node not reporting keeps its last report in the view: its counts say so, never "now"
  const reporting = n.state === 'up';
  const reach = reachWords(n.stores, asOf);
  return (
    <tr className={s.row} onClick={onOpen} data-state={n.state}>
      <td className={s.cState} title={st.title}><Status tone={st.tone} size="sm" pulse={n.state !== 'up'}>{st.word}</Status></td>
      <td className={s.cNode}>
        <span className={s.stack}>
          <span className={s.nodeLine}>
            <button type="button" className={s.id} onClick={(e) => { e.stopPropagation(); onOpen(); }}><Text weight="medium">{n.id}</Text></button>
            {warningsOf(n).map((w) => <Tooltip key={w.code} label={w.reason}><span><Tag tone="warn">{warningWords(w.code)}</Tag></span></Tooltip>)}
          </span>
          <span className={s.version}><Text size="xs" tone="tertiary" mono>{n.version.version}</Text></span>
        </span>
      </td>
      <td className={cn(s.cHeard, s.num)}><span className={s.unit}><Text size="xs" tone="tertiary">heard </Text></span><Time form="relative" at={n.seen} now={asOf} size="xs" /></td>
      <td className={s.cResidents}>
        <span className={s.stack}>
          <Text size="sm" tone={reporting ? 'secondary' : 'tertiary'}>{residentWords(n.residents, reporting)}</Text>
          <span title="the sessions whose actors this node holds a lease on, as of its last report"><Text size="xs" tone="tertiary" tnum>{nodeSessionsWords(n.sessions, reporting)}</Text></span>
        </span>
      </td>
      <td className={cn(s.cSteps, s.num)} title={reporting ? undefined : 'as of its last report'}><Text size="sm" tone={reporting ? undefined : 'tertiary'} tnum>{n.stepsPerSecond.toFixed(1)}</Text><span className={s.unit}><Text size="xs" tone="tertiary"> steps/s</Text></span></td>
      <td className={cn(s.cCpu, s.num)} title={reporting ? undefined : 'as of its last report'}><Text size="sm" tone={reporting ? undefined : 'tertiary'} tnum>{cpuWords(n.process.cpu)}</Text></td>
      <td className={cn(s.cMemory, s.num)} title={reporting ? undefined : 'as of its last report'}><Memory process={n.process} /></td>
      <td className={s.cStorage}><StorageCell storage={n.storage} /></td>
      <td className={cn(s.cUp, s.num)} title={reporting ? undefined : ranWords(n)}><Text size="sm" tone={reporting ? 'secondary' : 'tertiary'} tnum>{reporting ? formatDuration(Date.parse(asOf) - Date.parse(n.startedAt)) ?? '—' : '—'}</Text></td>
      <td className={s.cPlacements} title={reporting ? undefined : 'as of its last report'}><Text size="sm" tone={reporting ? 'secondary' : 'tertiary'}>{nodePlacementWords(n.placements, reporting)}</Text></td>
      <td className={s.cStores}>
        <Tooltip label={n.stores.map((x) => `${STORE_KIND[x.kind]}: ${STORE_HEALTH[x.health].word.toLowerCase()}`).join(' · ') + (reach.words === 'unknown' ? ' (no probe exists yet)' : '')}>
          <span className={s.reach}><Text size="sm" tone={reach.tone}>{reach.words}</Text></span>
        </Tooltip>
      </td>
    </tr>
  );
}

/** What a node keeps: `db — · blobs 1.8 GB`, a dash where it cannot measure. */
function StorageCell({ storage }: { storage: EnvNodeDetail['storage'] }) {
  return (
    <span className={s.storage}>
      {storage.map((x) => (
        <span key={x.kind} title={x.bytes === undefined ? `${x.backend}: the node cannot measure it` : x.backend}>
          <Text size="xs" tone="tertiary">{x.kind === 'database' ? 'db' : 'blobs'} </Text>
          <Text size="sm" tone="secondary" tnum>{x.bytes === undefined ? '—' : formatBytes(x.bytes)}</Text>
        </span>
      ))}
    </span>
  );
}

/* Below the list: the stores, the placements, the activity. */

function Stores({ view }: { view: EnvNodesView }) {
  const allUnknown = view.stores.length > 0 && view.stores.every((x) => x.health === 'unknown');
  return (
    <section className={s.block} aria-labelledby="nodes-stores">
      <div className={s.blockHead}>
        <Title level="section" id="nodes-stores">Stores</Title>
        {allUnknown && <Text size="sm" tone="tertiary">no probe reaches the stores yet, so their health is unknown</Text>}
      </div>
      <table className={s.table} aria-label="Stores">
        <thead>
          <tr>
            <th scope="col"><Label>Kind</Label></th>
            <th scope="col"><Label>Backend</Label></th>
            <th className={s.cAddress} scope="col"><Label>Address</Label></th>
            <th scope="col"><Label>Health</Label></th>
            <th className={s.num} scope="col"><Label>Size</Label></th>
          </tr>
        </thead>
        <tbody>
          {view.stores.map((x) => {
            const h = STORE_HEALTH[x.health];
            return (
              <tr key={`${x.kind}:${x.address ?? x.backend}`} data-health={x.health}>
                <td><Text size="sm" weight="medium">{STORE_KIND[x.kind]}</Text></td>
                <td><Text size="sm" tone="secondary">{x.backend}</Text></td>
                <td className={s.cAddress}><Text size="xs" tone="tertiary" mono truncate title={x.address}>{x.address ?? '—'}</Text></td>
                <td>
                  <span className={s.health}>
                    <Status tone={h.tone} size="sm">{h.word}</Status>
                    {x.health === 'unreachable' && x.since && <Text size="xs" tone="bad">since <Time form="relative" at={x.since} now={view.asOf} size="xs" /></Text>}
                  </span>
                </td>
                <td className={s.num}>{x.bytes === undefined ? <Text size="sm" tone="tertiary">—</Text> : <Bytes bytes={x.bytes} />}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </section>
  );
}

/** A sweep's time in words: `just now` under a second, else `12s ago`. */
const sweptWhen = (rel: string) => (rel === 'now' ? 'just now' : rel);

/**
 * The stream backlog, once for the fleet (the coordination store's: every node
 * reads the same rows), as the newest sweep read it: how many messages, in how
 * many sessions, the oldest, whose sweep and when; then the sessions, the
 * oldest first. Shown only while a sweep found some: its absence is no zero.
 */
export function backlogWords(b: EnvBacklog, asOf: string): string {
  const now = new Date(asOf);
  const sessions = b.sessions.length + b.sessionsLeftOut;
  return [
    `${count(String(b.rows), 'message', 'messages')} in ${count(String(sessions), 'session', 'sessions')}`,
    `the oldest from ${formatRelative(new Date(b.oldestAt), now)}`,
    `as ${b.from}'s sweep read it ${sweptWhen(formatRelative(new Date(b.sweptAt), now))}`,
    ...(b.capped ? ['the read was full: more may wait'] : []),
  ].join(' · ');
}

function Backlog({ backlog: b, asOf }: { backlog: EnvBacklog; asOf: string }) {
  return (
    <section className={s.block} aria-labelledby="nodes-backlog">
      <div className={s.blockHead}>
        <Title level="section" id="nodes-backlog">Stream backlog</Title>
        <Text size="sm" tone="tertiary">messages committed but not yet on their session&apos;s stream, so a follower has not been sent them; the sweep sends them again</Text>
      </div>
      <Text size="sm" tone="secondary">{backlogWords(b, asOf)}</Text>
      <table className={s.table} aria-label="Stream backlog">
        <thead>
          <tr>
            <th className={s.cSession} scope="col"><Label>Session</Label></th>
            <th className={s.num} scope="col"><Label>Messages</Label></th>
            <th className={s.num} scope="col"><Label>Oldest</Label></th>
          </tr>
        </thead>
        <tbody>
          {b.sessions.map((x) => (
            <tr key={x.id}>
              <td className={s.cSession}><Text size="sm" mono truncate title={x.id}>{x.id}</Text></td>
              <td className={s.num}><Text size="sm" tnum>{x.rows}</Text></td>
              <td className={s.num}><Time form="relative" at={x.oldestAt} now={asOf} size="xs" /></td>
            </tr>
          ))}
        </tbody>
      </table>
      {b.sessionsLeftOut > 0 && <Text size="xs" tone="tertiary">and {count(String(b.sessionsLeftOut), 'more session', 'more sessions')}</Text>}
    </section>
  );
}

/** A node's open follows in words: `2 outbox · 1 ledger · 3 tails`, the kinds with a count only; `none` for none. */
export function followerWords(f: NonNullable<EnvNodeDetail['followers']>): string {
  const parts = [
    f.outbox > 0 ? `${f.outbox} outbox` : '',
    f.ledger > 0 ? `${f.ledger} ledger` : '',
    f.tail > 0 ? count(String(f.tail), 'tail', 'tails') : '',
  ].filter(Boolean);
  return parts.join(' · ') || 'none';
}

/** The placer's rule in words: who places a session here (the default by app, or the deployment's own) and whose sessions it holds; whose alone when the view does not say which placer. */
export function placementWords(p: Pick<EnvPlacement, 'placer' | 'apps'>): string {
  const whose = p.apps.length === 0 ? 'no sessions yet' : `the sessions of ${p.apps.join(', ')}`;
  if (!p.placer) return whose;
  return p.placer === 'by-app' ? `by app: ${whose}` : `the deployment's own placer: ${whose}`;
}

/** A process's memory: its resident set, else its peak (marked: a Mac node reads no current one), else its Go heap (marked), else nothing to say. */
function Memory({ process: pr }: { process: EnvNodeDetail['process'] }) {
  if (pr.rss !== undefined) return <Bytes bytes={pr.rss} />;
  if (pr.maxRss !== undefined) return <span title="the peak resident set: the node cannot read its current one"><Bytes bytes={pr.maxRss} /><Text size="xs" tone="tertiary"> peak</Text></span>;
  if (pr.heap !== undefined) return <span title="the Go heap: the node cannot read its resident set"><Bytes bytes={pr.heap} /><Text size="xs" tone="tertiary"> heap</Text></span>;
  return <Text size="sm" tone="tertiary">—</Text>;
}

function Placements({ view }: { view: EnvNodesView }) {
  if (view.placements.length === 0) return null;
  return (
    <section className={s.block} aria-labelledby="nodes-placements">
      <div className={s.blockHead}>
        <Title level="section" id="nodes-placements">Placements</Title>
      </div>
      <table className={s.table} aria-label="Placements">
        <thead>
          <tr>
            <th scope="col"><Label>Placement</Label></th>
            <th scope="col"><Label>Store</Label></th>
            <th className={s.num} scope="col"><Label>Sessions</Label></th>
            <th className={s.cRule} scope="col"><Label>Rule</Label></th>
          </tr>
        </thead>
        <tbody>
          {view.placements.map((p) => {
            const store = p.store && view.stores.find((x) => x.kind === p.store!.kind && x.address === p.store!.address);
            return (
              <tr key={p.name}>
                <td><Text size="sm" weight="medium">{p.name}</Text></td>
                <td><Text size="sm" tone="secondary">{p.store ? `${STORE_KIND[p.store.kind]}${store ? ` · ${store.backend}` : ''}` : '—'}</Text></td>
                <td className={s.num}><Text size="sm" tnum>{p.sessions}</Text></td>
                <td className={s.cRule}><Text size="sm" tone="secondary">{placementWords(p)}</Text></td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </section>
  );
}

/**
 * Each kind the console knows, its word: what the node did, in plain words;
 * the runtime's own kind is the row's title. A kind not here (a newer node's)
 * is shown by its own name with its fields (knownKind, eventWords).
 */
const EVENT_WORD = {
  poll: 'looked for work', claim: 'took an actor', held: 'kept an actor waiting', turn_start: 'started a turn', turn_final: 'finished a turn',
  hibernate: 'let an actor go', lease_lost: 'lost an actor', evicted: 'handed over an actor', sweep: 'tidied up', pump: 'delivered messages',
  node_start: 'started', node_stop: 'stopped', supervisor: 'supervisor',
  tail_healed: 'caught a follower up', tail_gap: 'could not catch a follower up', pump_failed: 'could not deliver messages',
  store_wait: 'waited for the store', watch_lost: 'lost its watch on the store', watch_restored: 'watches the store again',
} as const satisfies Record<string, string>;

type KnownKind = keyof typeof EVENT_WORD;

/** Whether the console has words for the event's kind. */
export const knownKind = (kind: string): kind is KnownKind => Object.hasOwn(EVENT_WORD, kind);

/** The kinds in the bad ink: an actor or messages the node could not keep. */
const BAD_KINDS: ReadonlySet<string> = new Set<KnownKind>(['lease_lost', 'evicted', 'tail_gap', 'pump_failed']);

/** An idle poll: one that found nothing, only the coalesced count of idle ticks. */
export const isIdlePoll = (e: EnvNodeEvent) => e.kind === 'poll' && !e.fields.due && !e.fields.found && !e.fields.claimed;

const n0 = (v: string | undefined) => (v ? Number(v) : 0);
const count = (v: string | undefined, one: string, many: string) => `${v} ${v === '1' ? one : many}`;

/**
 * An event in words: where (the app and the actor), then what it did with its
 * counts, by kind (docs: domain.NodeEvent's kinds and fields): a poll's due,
 * claimed and held back, or its idle ticks; a turn's steps and how it ended; a
 * hibernation's idle time; why a hold or an eviction; a sweep's work; a pump's
 * messages; a supervisor's action.
 */
export function eventWords(e: EnvNodeEvent): string {
  if (!knownKind(e.kind)) return fieldWords(e.fields);
  const f = e.fields;
  const parts: string[] = [];
  const where = [f['bundle.app'], f['agent.id']].filter(Boolean).join(' › ');
  if (where) parts.push(where);
  switch (e.kind) {
    case 'poll':
      if (isIdlePoll(e)) parts.push(f.idle_ticks ? `nothing to do, ${count(f.idle_ticks, 'check', 'checks')}` : 'nothing to do');
      else {
        if (f.due) parts.push(`${count(f.due, 'message', 'messages')} due`);
        if (n0(f.claimed) > 0) parts.push(`${f.claimed} taken`);
        if (n0(f.held) > 0) parts.push(`${f.held} kept waiting`);
        if (n0(f.skipped) > 0) parts.push(`${f.skipped} handed back`);
        if (f.found) parts.push(`${f.found} found`);
        if (f.idle_ticks) parts.push(`after ${count(f.idle_ticks, 'idle check', 'idle checks')}`);
      }
      break;
    case 'claim':
      if (f.due) parts.push(`${count(f.due, 'message', 'messages')} due`);
      break;
    case 'held':
      parts.push(f.reason ? `its wake policy waits (${f.reason.replace(/_/g, ' ')})` : 'its wake policy waits for more');
      break;
    case 'turn_final':
      if (f.steps) parts.push(count(f.steps, 'step', 'steps'));
      if (f.exit && f.exit !== 'ok' && f.exit !== 'final') parts.push(`ended: ${f.exit.replace(/_/g, ' ')}`);
      break;
    case 'hibernate':
      if (f.idle_for) parts.push(`idle ${f.idle_for}`);
      break;
    case 'evicted':
      parts.push(f.reason === 'newer_epoch' || !f.reason ? 'another node runs it now' : f.reason.replace(/_/g, ' '));
      break;
    case 'lease_lost':
      if (f.cause) parts.push(LEASE_LOST[f.cause] ?? f.cause.replace(/_/g, ' '));
      if (f.cause === 'lapsed' && f.lease_end) {
        // the margin it gave the resident up at: from the event (the cancel) to the lease's end by the node's clock
        const margin = formatDuration(Date.parse(f.lease_end) - Date.parse(e.at));
        if (margin) parts.push(`${margin} before its lease's end`);
      }
      break;
    case 'tail_healed':
      if (f.cause) parts.push(TAIL_HEALED[f.cause] ?? f.cause.replace(/_/g, ' '));
      if (f.count) parts.push(f.count === '0' ? 'nothing to send: it was up to date' : `${count(f.count, 'entry', 'entries')} sent from the store`);
      if (f.cursor) parts.push(`from ${f.cursor}`);
      break;
    case 'tail_gap':
      parts.push('the store no longer holds what it missed (the session was archived or purged): it was told of the gap');
      if (f.cursor && f.stream_first) parts.push(`${f.cursor} to ${f.stream_first}`);
      break;
    case 'pump_failed':
      parts.push(f.stage === 'mark' ? 'marking a message delivered failed' : 'appending a message to its stream failed');
      if (f.code) parts.push(f.code);
      if (f.position) parts.push(`at ${f.position}`);
      parts.push('the sweep sends it again');
      break;
    case 'store_wait':
      parts.push(`${f.method ?? 'a call'} waited ${f.waited ?? ''}`.trim());
      if (f.holder) parts.push(`behind ${f.holder}${f.held ? `, which had held it ${f.held}` : ''}`);
      break;
    case 'watch_lost':
      parts.push(`${WATCH[f.watch ?? ''] ?? 'a watch'} ended: reopening it`);
      break;
    case 'watch_restored':
      parts.push(WATCH[f.watch ?? ''] ?? 'a watch');
      if (f.attempts) parts.push(`after ${count(f.attempts, 'attempt', 'attempts')}`);
      break;
    case 'sweep':
      if (f.swept) parts.push(`${f.swept} swept`);
      if (n0(f.terminated) > 0) parts.push(`${f.terminated} ended`);
      if (n0(f.repumped) > 0) parts.push(`${count(f.repumped, 'message', 'messages')} sent again`);
      if (f.rows) parts.push(count(f.rows, 'row', 'rows'));
      break;
    case 'pump':
      // the outbox rows appended to the session's stream: the messages it sent out
      if (f.events ?? f.rows) parts.push(count(f.events ?? f.rows, 'message', 'messages'));
      break;
    case 'supervisor':
      // a supervisor's diagnosis or action: what it did, to whom, why
      if (f.action) parts.push([f.action, f.target, f.cause].filter(Boolean).join(' '));
      break;
    default:
      if (f.steps) parts.push(count(f.steps, 'step', 'steps'));
  }
  // like ones in a row are one event (pump_failed, store_wait): how many
  if (n0(f.count) > 1 && (e.kind === 'pump_failed' || e.kind === 'store_wait')) parts.push(`${f.count} times`);
  return parts.join(' · ');
}

/** Why a lease was lost (lease_lost's cause). */
const LEASE_LOST: Record<string, string> = {
  not_kept: 'another node took its lease',
  lapsed: 'renewals failed, so the node gave it up before its lease ran out',
};

/** Why a follower was sent entries from the store (tail_healed's cause). */
const TAIL_HEALED: Record<string, string> = {
  behind: 'it was behind its stream',
  empty: 'its stream was empty or expired',
  hole: 'its stream had missed entries',
};

/** Which watch on the store (watch_lost, watch_restored). */
const WATCH: Record<string, string> = { work: 'the work watch', evict: 'the eviction watch' };

/** An event of a kind the console has no words for: its fields as the node sent them, each its name and its value. */
export const fieldWords = (fields: Record<string, string>): string => Object.entries(fields).map(([k, v]) => `${k} ${v}`).join(' · ');

function EventList({ events, asOf, tagged }: { events: readonly EnvNodeEvent[]; asOf: string; tagged: boolean }) {
  return (
    <ol className={s.events}>
      {events.map((e, i) => (
        <li key={`${e.at}:${e.node}:${e.kind}:${i}`} className={s.event} data-kind={e.kind} title={`${e.kind} on ${e.node}`}>
          <span className={s.eWhen}><Time form="relative" at={e.at} now={asOf} size="xs" /></span>
          {tagged && <span className={s.eNode}><Text size="sm" tone="secondary">{e.node}</Text></span>}
          <span className={s.eKind}>
            {knownKind(e.kind)
              ? <Text size="sm" weight="medium" tone={BAD_KINDS.has(e.kind) ? 'bad' : 'primary'}>{EVENT_WORD[e.kind]}</Text>
              // a kind with no words yet: the node's own name for it, as an identifier
              : <Text size="sm" mono>{e.kind}</Text>}
          </span>
          <span className={s.eWhat}><Text size="sm" tone="secondary" truncate>{eventWords(e)}</Text></span>
        </li>
      ))}
    </ol>
  );
}

/** How many of the window's events the page shows. */
const ACTIVITY_SHOWN = 20;

function Activity({ view }: { view: EnvNodesView }) {
  const [idle, setIdle] = useState(false);
  const quiet = view.events.filter(isIdlePoll).length;
  const shown = idle ? view.events : view.events.filter((e) => !isIdlePoll(e));
  return (
    <section className={s.block} aria-labelledby="nodes-activity">
      <div className={s.blockHead}>
        <Title level="section" id="nodes-activity">Activity</Title>
        <Text size="sm" tone="tertiary">what the nodes did, newest first; the last few minutes only</Text>
        {quiet > 0 && (
          <Button size="sm" variant="tertiary" onClick={() => setIdle((v) => !v)}>
            {idle ? 'Hide the idle checks' : `Show ${quiet} idle ${quiet === 1 ? 'check' : 'checks'}`}
          </Button>
        )}
      </div>
      {shown.length === 0
        ? <Text tone="tertiary">{quiet > 0 ? 'nothing but idle checks in the window: the nodes are waiting for work' : 'nothing in the window'}</Text>
        : <EventList events={shown.slice(0, ACTIVITY_SHOWN)} asOf={view.asOf} tagged />}
    </section>
  );
}

/* Model provider health: the circuits the nodes' breakers hold other than closed. */

/** The nodes' circuits grouped by key: the model, the state, since the earliest, which nodes. */
export function circuitsOf(view: Pick<EnvNodesView, 'nodes'>): { key: string; model: string; state: string; since: string; nodes: string[] }[] {
  const by = new Map<string, { key: string; model: string; state: string; since: string; nodes: string[] }>();
  for (const n of view.nodes) {
    for (const c of n.circuits ?? []) {
      const had = by.get(c.key);
      if (had) {
        had.nodes.push(n.id);
        if (c.since < had.since) had.since = c.since;
      } else by.set(c.key, { key: c.key, model: c.model, state: c.state, since: c.since, nodes: [n.id] });
    }
  }
  return [...by.values()].sort((a, b) => a.since.localeCompare(b.since));
}

function ProviderHealth({ view }: { view: EnvNodesView }) {
  const open = circuitsOf(view);
  return (
    <section className={s.block} aria-labelledby="nodes-providers">
      <div className={s.blockHead}>
        <Title level="section" id="nodes-providers">Model provider health</Title>
        <Text size="sm" tone="tertiary">when a model's calls keep failing, a node stops them for a while and tries again (its circuit breaker)</Text>
      </div>
      {open.length === 0 ? (
        <Text size="sm" tone="secondary">Every model's calls are going through: no node has stopped calls to a model.</Text>
      ) : (
        <ul className={s.circuits} aria-label="Models with calls stopped">
          {open.map((c) => (
            <li key={c.key} className={s.circuit} title={c.key}>
              <Status tone={c.state === 'open' ? 'bad' : 'warn'} size="sm" pulse>{c.model}</Status>
              <Text size="sm" tone={c.state === 'open' ? 'bad' : 'warn'}>{circuitStateWords(c.state)}</Text>
              <Text size="xs" tone="tertiary">on {c.nodes.join(', ')} · since <Time form="relative" at={c.since} now={view.asOf} size="xs" /></Text>
            </li>
          ))}
        </ul>
      )}
      <Text size="xs" tone="tertiary">
        The providers and their models are in <a className={s.inlineLink} href={href(`${routes.envPage('settings')}?tab=providers`)}>Settings, Model providers</a>. The breaker's history (each time a circuit opened and closed) is recorded as the arbor.breaker.transitions metric; it is not drawn here yet.
      </Text>
    </section>
  );
}

/* The node's drawer. */

/** How many of its own events the drawer shows. */
const PEEK_EVENTS = 8;

export function NodePeekBody({ node: n, view }: { node: EnvNodeDetail; view: EnvNodesView }) {
  const st = NODE_STATE[n.state];
  const events = useMemo(() => view.events.filter((e) => e.node === n.id).slice(0, PEEK_EVENTS), [view.events, n.id]);
  const v = n.version;
  return (
    <>
      <DrawerHead kind="Node" title={n.id} state={<Status tone={st.tone} pulse={n.state !== 'up'}>{st.word}</Status>} />
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="sm" tone="secondary">
            <Parts>
              <span>version <Fact>{v.version}</Fact></span>
              {v.commit && <span>commit <Fact>{v.commit}</Fact></span>}
              {v.builtAt && <span>built <Fact>{formatRelative(new Date(v.builtAt), new Date(view.asOf))}</Fact></span>}
              {v.provider && <span>on <Fact>{v.provider}</Fact></span>}
              <span>host <Fact>{n.hostname}</Fact></span>
              {n.state === 'up' ? <span>up <Fact>{formatDuration(Date.parse(view.asOf) - Date.parse(n.startedAt)) ?? '—'}</Fact></span> : <span>{ranWords(n)}</span>}
              <span>heard <Fact>{formatRelative(new Date(n.seen), new Date(view.asOf))}</Fact></span>
            </Parts>
          </Text>
        </DrawerSection>
        {warningsOf(n).length > 0 && (
          <DrawerSection title="Warnings">
            <div className={s.warnings}>
              {warningsOf(n).map((w) => (
                <span key={w.code} className={s.warning}>
                  <Tag tone="warn">{warningWords(w.code)}</Tag>
                  <Text size="sm">{n.id} {w.reason}</Text>
                </span>
              ))}
            </div>
          </DrawerSection>
        )}
        <DrawerFigures>
          <Figure size="sm" label={n.state === 'up' ? 'Actors on it' : 'Actors on it, last reported'} value={String(n.residents.turn + n.residents.idle + n.residents.held)} sub={residentWords(n.residents)} />
          <Figure size="sm" label={n.state === 'up' ? 'Sessions on it now' : 'Sessions on it, last reported'} value={String(n.sessions)} sub={n.placements.join(', ') || 'none placed'} />
          <Figure size="sm" label="Steps per second" value={n.stepsPerSecond.toFixed(1)} sub={n.state === 'up' ? 'last minute' : 'the minute before its last report'} />
          <Figure size="sm" label="Goroutines" value={String(n.process.goroutines)} sub={n.state === 'up' ? 'now' : 'at its last report'} />
          {n.books && <Figure size="sm" label="Session views held" value={booksWords(n.books)} sub={`${n.books.evictions} evicted since the node started`} />}
          {n.books && slowReadsOf(n.books) && (
            <div title="Reads of Ledger and Activity the node assembled whole, since it started.">
              <Figure size="sm" label="Slow reads" value={String(slowReadsOf(n.books)!.total)} sub={slowReadsOf(n.books)!.causes} />
            </div>
          )}
          {n.followers && <Figure size="sm" label="Follows open" value={String(n.followers.outbox + n.followers.ledger + n.followers.tail)} sub={followerWords(n.followers)} />}
          {n.process.maxRss !== undefined && <Figure size="sm" label="Memory peak" value={formatBytes(n.process.maxRss)} sub={n.process.rss !== undefined ? `${formatBytes(n.process.rss)} now` : 'resident, since it started'} />}
        </DrawerFigures>
        {n.series && (
          <DrawerSection title="Its last reports">
            <div className={s.series}>
              <Series label="CPU" values={n.series.map((x) => x.cpu)} now={cpuWords(n.process.cpu)} words={cpuWords} />
              <Series label="Memory" values={n.series.map((x) => x.rss)} now={n.process.rss !== undefined ? formatBytes(n.process.rss) : '—'} words={formatBytes} />
            </div>
          </DrawerSection>
        )}
        <DrawerSection title="Stores it reaches">
          <ul className={s.reachList}>
            {n.stores.map((x) => {
              const h = STORE_HEALTH[x.health];
              return (
                <li key={x.kind} className={s.reachItem}>
                  <Text size="sm">{STORE_KIND[x.kind]}</Text>
                  <Status tone={h.tone} size="sm">{h.word}</Status>
                  {x.since && <Text size="xs" tone="tertiary">since <Time form="relative" at={x.since} now={view.asOf} size="xs" /></Text>}
                </li>
              );
            })}
          </ul>
          <span className={s.storageLine}><StorageCell storage={n.storage} /></span>
        </DrawerSection>
        <DrawerSection title="Its events">
          <div className={s.peekEvents}>
            {events.length === 0 ? <Text size="sm" tone="tertiary">nothing in the window</Text> : <EventList events={events} asOf={view.asOf} tagged={false} />}
          </div>
        </DrawerSection>
      </DrawerBody>
    </>
  );
}

/** A value over the node's last reports (its reflections), oldest at the left, the newest marked: a line against its own range, its range in words. */
function Series({ label, values, now, words }: { label: string; values: readonly number[]; now: string; words: (v: number) => string }) {
  const lo = Math.min(...values);
  const hi = Math.max(...values);
  const span = hi - lo || 1;
  const step = values.length > 1 ? 120 / (values.length - 1) : 0;
  const points = values.map((v, i) => `${(i * step).toFixed(1)},${(30 - ((v - lo) / span) * 28).toFixed(1)}`).join(' ');
  const last = values.length - 1;
  return (
    <div className={s.seriesOne}>
      <span className={s.seriesHead}>
        <Label>{label}</Label>
        <Text size="sm" weight="medium" tnum>{now}</Text>
      </span>
      <svg className={s.spark} viewBox="-2 -2 124 34" preserveAspectRatio="none" role="img" aria-label={`${label} over its last ${values.length} reports, from ${words(lo)} to ${words(hi)}`}>
        <polyline points={points} vectorEffect="non-scaling-stroke" />
        {last >= 0 && <circle cx={(last * step).toFixed(1)} cy={(30 - ((values[last]! - lo) / span) * 28).toFixed(1)} r="2" />}
      </svg>
      <Text size="2xs" tone="tertiary" tnum>{words(lo)} – {words(hi)}</Text>
    </div>
  );
}
