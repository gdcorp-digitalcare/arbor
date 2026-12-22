// The environment's API mappers against bodies a real node sent (the
// design-kit node, 2026-11-09, with the seeded sessions: a held refund on
// seed-held-calls, a steps-cap park on seed-labels, a crash-loop park on
// seed-supervisor).
import { describe, expect, it } from 'vitest';
import { backlogOf, envAppsOf, envAttentionOf, envHomeOf, envNodesOf } from '../env';
import type { WireEnvAttention } from '../wire';
import type { WireEnvApps, WireEnvHomeServed, WireEnvNodes, WireNodeBacklog } from '../envWire';
import home from '../__fixtures__/views-home.json';
import attention from '../__fixtures__/views-attention.json';
import apps from '../__fixtures__/views-apps.json';
import appsCare from '../__fixtures__/views-apps-care.json';
import appsHeld from '../__fixtures__/views-apps-held.json';
import nodes from '../__fixtures__/views-nodes.json';

const HOME = home as unknown as WireEnvHomeServed;
const ATTENTION = attention as unknown as WireEnvAttention;
const APPS = apps as unknown as WireEnvApps;
const APPS_CARE = appsCare as unknown as WireEnvApps;
const APPS_HELD = appsHeld as unknown as WireEnvApps;
const NODES = nodes as unknown as WireEnvNodes;

describe('views/home on the page', () => {
  const v = envHomeOf(HOME);

  it('keeps the node\'s figures as they are: micro-dollars, ISO instants, counts', () => {
    expect(v.asOf).toBe(HOME.as_of);
    expect(v.spendToday).toEqual({ spent: HOME.spend_today.spent_micros, prior: HOME.spend_today.prior_micros, hourly: HOME.spend_today.hourly });
    expect(v.turnsToday).toEqual(HOME.turns_today);
    expect(v.steps).toEqual({ today: HOME.steps.today, perSecond: HOME.steps.per_second });
    expect(v.sessions).toMatchObject({ live: HOME.sessions.live, openedToday: HOME.sessions.opened_today });
    expect(v.isNew).toBe(false);
  });

  it('heads the environment with the node\'s name, version, health and stores; the console\'s own host only where the node names none', () => {
    expect(v.head).toMatchObject({ version: HOME.head.version, health: 'healthy', startedAt: HOME.head.started_at });
    expect(v.head.stores.map((s) => [s.kind, s.backend, s.reachable])).toEqual([['coordination', 'sqlite', true], ['ephemeral', 'memory', true], ['artifact', 'localfs', true]]);
    expect(v.head.name).toBe('local');
    const { name: _name, ...nameless } = HOME.head;
    expect(envHomeOf({ ...HOME, head: nameless }).head.name).toBe(window.location.host);
  });

  it('writes a revision as the pages do (r2), and an app\'s spend in micro-dollars', () => {
    const care = v.apps.find((a) => a.name === 'care')!;
    const wire = HOME.apps.find((a) => a.name === 'care')!;
    expect(care).toEqual({ name: 'care', state: 'serving', live: wire.live, needsMe: wire.needs_me, spentToday: wire.spent_today_micros, ingress: 'latest', revision: `r${wire.revision}` });
  });

  it('maps the needs across apps: the held call with its tool, arguments and addressee in words; the parks with their reason in words', () => {
    expect(v.needsMe.map((n) => [n.kind, n.app])).toEqual([['held', 'seed-held-calls'], ['park', 'seed-labels'], ['park', 'seed-supervisor']]);
    const held = v.needsMe[0]!;
    if (held.kind !== 'held') throw new Error('not held');
    expect(held).toMatchObject({ actor: 'front', call: 'refund', args: { order: '8', amount: 250 }, reason: 'approval', to: 'the operators', prompt: 'a refund of $250 is over $100', routes: { answer: 'call.answer' } });
    // judged against its session as the session's view judges it: this operator may answer
    expect(HOME.needs_me[0]!.may_answer).toBe(true);
    expect(held.mayAnswer).toBe(true);
    expect(held.since).toBe(HOME.needs_me[0]!.requested_at);
    // the node's held call carries no step and no external id: neither is invented
    expect(held.step).toBeUndefined();
    expect(held.session).toEqual({ id: HOME.needs_me[0]!.session });
    const park = v.needsMe[1]!;
    expect(park).toMatchObject({ kind: 'park', reason: 'cap reached: the session cap on steps was reached', routes: { unpark: 'agent.unpark', caps: 'caps.set' } });
  });

  it('lists the nodes with the node\'s own state word, and the recent changes with a label move in words', () => {
    expect(v.nodes).toHaveLength(1);
    expect(v.nodes[0]).toMatchObject({ state: 'up', sessions: HOME.nodes[0]!.sessions });
    const labelMove = v.recent.find((r) => r.kind === 'deploy')!;
    expect(labelMove).toMatchObject({ ingress: 'latest', revision: 'label latest', by: 'richard' });
    expect(labelMove.release).toBeUndefined();
    const publish = v.recent.find((r) => r.kind === 'publish')!;
    expect(publish.revision).toMatch(/^r\d+$/);
  });
});

describe('views/attention on the page', () => {
  it('writes each item\'s sentence and the page that owns it: the dev secret to Nodes', () => {
    const v = envAttentionOf(ATTENTION);
    expect(v.items).toEqual([{
      kind: 'node',
      since: ATTENTION.items[0]!.since,
      what: `${ATTENTION.items[0]!.nodes![0]}: ${ATTENTION.items[0]!.reason}`,
      routes: { open: '/nodes' },
    }]);
  });

  it('words the other kinds from their structure', () => {
    const v = envAttentionOf({
      as_of: '2026-11-09T12:00:00Z',
      items: [
        { kind: 'webhook', app: 'support', ingress: 'latest', count: 3, sessions: 2, since: '2026-11-09T10:00:00Z', last_status: 500 },
        { kind: 'schedule', app: 'rpg', schedule: 'nightly', count: 4, since: '2026-11-09T08:00:00Z', last_error: 'boom' },
        { kind: 'provider', circuit: 'anthropic/claude', state: 'half_open', since: '2026-11-09T11:00:00Z', nodes: ['n1'] },
        { kind: 'store', store: 'ephemeral', backend: 'redis', since: '2026-11-09T11:30:00Z', count: 7, nodes: ['n1', 'n2'] },
      ],
    });
    expect(v.items.map((i) => [i.what, i.routes.open])).toEqual([
      ["3 deliveries to latest's webhook failed and were given up on (dead-lettered), the last answered 500", '/apps/support/deployments'],
      ['schedule nightly failed 4 ticks in a row: boom', '/apps/rpg/settings'],
      ['calls to anthropic/claude have been failing; on n1 they are being tried again (circuit half open)', '/settings/providers'],
      ['the ephemeral store (redis) is unreachable from n1, n2', '/nodes'],
    ]);
    // the breaker's own key is an endpoint and a model: the sentence names the model
    expect(envAttentionOf({ as_of: '2026-11-09T12:00:00Z', items: [{ kind: 'provider', circuit: '9f3a1c|claude-sonnet-5', state: 'open', since: '2026-11-09T11:00:00Z', nodes: ['n1', 'n2'] }] }).items[0]!.what)
      .toBe('calls to claude-sonnet-5 have been failing; on n1, n2 they are stopped for a while (circuit open)');
  });
});

describe('views/apps on the page', () => {
  const v = envAppsOf(APPS);

  it('heads the page with the environment\'s name the node gives, its health and version', () => {
    expect(v.head).toEqual({ name: 'local', health: 'healthy', version: APPS.head.version });
  });

  it('keeps the catalog\'s order and writes each revision as the pages do', () => {
    expect(v.apps.map((a) => a.name)).toEqual(APPS.apps.map((a) => a.name));
    const care = v.apps.find((a) => a.name === 'care')!;
    expect(care).toMatchObject({
      state: 'serving',
      live: { ingress: 'latest', revision: 'r3', release: '0.1.0-dev.2', publishedBy: 'arbor-node' },
      ingresses: [{ name: 'latest', kind: 'http', public: true, revision: 'r3' }],
      roots: [{ name: 'front', kind: 'agent' }],
      sessions: { live: 3, openedToday: 1 },
      stepsPerSecond: 0.15,
      spentToday: 219,
      turnsToday: { turns: 8, failed: 0 },
    });
    // the last deploy was a move to a label: it names no revision, and none is made up
    expect(care.lastDeploy).toEqual({ ingress: 'latest', at: APPS.apps[1]!.last_deploy!.at, by: 'arbor-node' });
    // the list's rows carry no items (only ?app= does)
    expect(care.items).toBeUndefined();
  });

  it('reads the root kinds and the instanced mark, the sheet\'s line, and the tally as counts', () => {
    expect(v.apps.find((a) => a.name === 'seed-a2a')!.roots).toEqual([{ name: 'concierge', kind: 'actor' }, { name: 'trip', kind: 'actor', instanced: true }]);
    expect(v.apps.find((a) => a.name === 'seed-relay')!.roots.map((r) => r.kind)).toEqual(['relay', 'agent']);
    expect(v.apps[0]!.summary).toBe(APPS.apps[0]!.summary);
    expect(v.apps.find((a) => a.name === 'seed-labels')!.needsMe).toEqual({ held: 0, failed: 0, parked: 1, webhook: 0, schedule: 0 });
  });

  it('asked for one app, the one row with the items behind its tally: none for care, the held refund for seed-held-calls', () => {
    const care = envAppsOf(APPS_CARE);
    expect(care.apps.map((a) => a.name)).toEqual(['care']);
    expect(care.apps[0]!.items).toEqual({ sessions: [], outside: [] });
    const held = envAppsOf(APPS_HELD).apps[0]!;
    expect(held.items!.sessions).toHaveLength(1);
    const item = held.items!.sessions[0]!;
    if (item.kind !== 'held') throw new Error('not held');
    expect(item).toMatchObject({ actor: 'front', call: 'refund', mayAnswer: true, to: 'the operators', session: { id: APPS_HELD.apps[0]!.items!.sessions[0]!.session } });
  });
});

describe('views/nodes on the page', () => {
  const v = envNodesOf(NODES);
  const wire = NODES.nodes[0]!;

  it('heads the page with the environment\'s name the node gives', () => {
    expect(v.head).toEqual({ name: 'local', health: 'healthy', version: NODES.head.version });
  });

  it('a Mac node\'s process: its peak resident set (max_rss_bytes), never a current one it cannot read', () => {
    const n = v.nodes[0]!;
    expect(n.process.maxRss).toBe(wire.process.max_rss_bytes);
    expect(n.process.rss).toBeUndefined();
    const linux = envNodesOf({ ...NODES, nodes: [{ ...wire, process: { ...wire.process, rss_bytes: 90_000_000 } }] }).nodes[0]!;
    expect(linux.process).toMatchObject({ rss: 90_000_000, maxRss: wire.process.max_rss_bytes });
  });

  it('reads a node from its reflection: its state word, version, residents, the process with its heap and no resident set the node did not read', () => {
    const n = v.nodes[0]!;
    expect(n).toMatchObject({
      id: wire.id, state: 'up', hostname: wire.hostname, startedAt: wire.started_at, seen: wire.seen,
      version: { version: wire.version.version, commit: wire.version.commit, builtAt: wire.version.built_at, provider: 'env' },
      residents: { turn: 0, idle: 13, held: 0 }, sessions: 7, placements: wire.placements, leasesLost: 17,
      process: { cpu: wire.process.cpu, heap: wire.process.heap_bytes, goroutines: 56 },
    });
    expect(n.process.rss).toBeUndefined();
    // a reflection holds the latest numbers: no series is made up
    expect(n.series).toBeUndefined();
    expect(n.stores.map((x) => [x.kind, x.health])).toEqual([['coordination', 'ok'], ['ephemeral', 'ok'], ['artifact', 'ok']]);
    expect(n.warnings).toEqual([{ code: 'dev_secret', reason: wire.warnings[0]!.reason }]);
    expect(n.storage).toEqual([{ kind: 'blobs', backend: 'localfs', bytes: 669076 }, { kind: 'database', backend: 'sqlite', bytes: 12992568 }]);
  });

  it('lists the stores once, without an address the view does not give, and the placements without a store or placer', () => {
    expect(v.stores).toEqual([
      { kind: 'coordination', backend: 'sqlite', health: 'ok', since: NODES.stores[0]!.since, bytes: 12992568 },
      { kind: 'ephemeral', backend: 'memory', health: 'ok', since: NODES.stores[1]!.since },
      { kind: 'artifact', backend: 'localfs', health: 'ok', since: NODES.stores[2]!.since, bytes: 669076 },
    ]);
    expect(v.placements[0]).toEqual({ name: 'care', sessions: 1, apps: ['care'], nodes: [wire.id] });
  });

  it('keeps the merged events newest first, the supervisor\'s among them, and a kind it has no word for with its fields', () => {
    expect(v.events).toHaveLength(NODES.events.length);
    expect(v.events[0]).toEqual({ at: NODES.events[0]!.at, node: wire.id, kind: 'poll', fields: { idle_ticks: '11' } });
    // a newer node's kind is kept as it came, so the page shows it by its name the day it is sent
    const odd = envNodesOf({ ...NODES, events: [{ id: '1', at: NODES.as_of, node: 'n1', kind: 'teleport', fields: { 'agent.id': 'a1', distance: '3' } }] });
    expect(odd.events).toEqual([{ at: NODES.as_of, node: 'n1', kind: 'teleport', fields: { 'agent.id': 'a1', distance: '3' } }]);
  });

  // views/nodes carries each node's backlog and followers (docs/console-handoff.md 2026-11-13)
  const backlog = (swept: string, rows: number): WireNodeBacklog => ({
    swept_at: swept, older_than: '2026-11-12T09:00:10Z', rows, oldest_at: '2026-11-12T08:58:41Z',
    sessions: [{ session_id: 'care.0b6f', rows, oldest_at: '2026-11-12T08:58:41Z' }], sessions_left_out: 0,
  });
  const bare = (({ backlog: _b, followers: _f, ...r }) => r)(wire);

  it('takes the stream backlog once for the fleet, from the node whose sweep is newest', () => {
    const r = envNodesOf({ ...NODES, nodes: [
      { ...bare, id: 'n1', backlog: backlog('2026-11-12T09:01:10Z', 3) },
      { ...bare, id: 'n2', backlog: { ...backlog('2026-11-12T09:01:40Z', 2), capped: true, sessions_left_out: 4 } },
      { ...bare, id: 'n3' },
    ] });
    expect(r.backlog).toEqual({
      from: 'n2', sweptAt: '2026-11-12T09:01:40Z', olderThan: '2026-11-12T09:00:10Z', rows: 2, capped: true, oldestAt: '2026-11-12T08:58:41Z',
      sessions: [{ id: 'care.0b6f', rows: 2, oldestAt: '2026-11-12T08:58:41Z' }], sessionsLeftOut: 4,
    });
    expect(backlogOf([{ id: 'n1', backlog: backlog('2026-11-12T09:01:10Z', 3) }, { id: 'n2', backlog: backlog('2026-11-12T09:00:40Z', 1) }])!.from).toBe('n1');
  });

  it('a backlog no node carries stays absent, never a zero; so does a node\'s follows', () => {
    const none = envNodesOf({ ...NODES, nodes: [{ ...bare }] });
    expect('backlog' in none).toBe(false);
    expect(backlogOf([])).toBeUndefined();
    expect('followers' in none.nodes[0]!).toBe(false);
  });

  it('reads each node\'s open follows from its own row', () => {
    const r = envNodesOf({ ...NODES, nodes: [{ ...bare, id: 'other', followers: { outbox: 9, ledger: 9, tail: 9 } }, { ...bare, id: wire.id, followers: { outbox: 2, ledger: 1, tail: 3 } }] });
    expect(r.nodes[1]!.followers).toEqual({ outbox: 2, ledger: 1, tail: 3 });
    expect(r.nodes[0]!.followers).toEqual({ outbox: 9, ledger: 9, tail: 9 });
  });

  it('reads each node\'s held session views (`books`) from its own row; a node that says none shows none, never a zero', () => {
    const books = { held: 12, bytes: 48_230_400, evictions: 3, oversized: 1, budget: 268_435_456 };
    const r = envNodesOf({ ...NODES, nodes: [{ ...bare, id: 'a', books }, { ...bare, id: 'b' }] });
    expect(r.nodes[0]!.books).toEqual(books);
    expect('books' in r.nodes[1]!).toBe(false);
  });

  it('reads the books\' restarts, rebuilds and reference (the handoff\'s example body); each part absent shows nothing, never a zero', () => {
    const books = { held: 12, bytes: 48_230_400, evictions: 3, oversized: 0, budget: 268_435_456, restarts: 0,
      rebuilds: { late: 0, inconsistent: 2 }, reference: { open_write: 0, older_head: 0, broken: 0, filtered: 0, grades: 41, oversized: 3 } };
    const r = envNodesOf({ ...NODES, nodes: [{ ...bare, id: 'a', books }] });
    expect(r.nodes[0]!.books).toEqual({ held: 12, bytes: 48_230_400, evictions: 3, oversized: 0, budget: 268_435_456, restarts: 0,
      rebuilds: { late: 0, inconsistent: 2 }, reference: { openWrite: 0, olderHead: 0, broken: 0, filtered: 0, grades: 41, oversized: 3 } });
    const { restarts: _a, ...noRestarts } = books;
    const { rebuilds: _b, ...noRebuilds } = books;
    const { reference: _c, ...noReference } = books;
    const m = envNodesOf({ ...NODES, nodes: [{ ...bare, id: 'a', books: noRestarts }, { ...bare, id: 'b', books: noRebuilds }, { ...bare, id: 'c', books: noReference }] });
    expect('restarts' in m.nodes[0]!.books!).toBe(false);
    expect('rebuilds' in m.nodes[1]!.books!).toBe(false);
    expect('reference' in m.nodes[2]!.books!).toBe(false);
    expect(m.nodes[0]!.books!.rebuilds).toBeDefined();
  });
});
