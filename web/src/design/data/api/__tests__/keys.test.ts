// An actor's key (words.ts keysOf) through every session view's mapper, on market-day's bodies (devops's run of
// 2026-11-21, the copy run-paid1-ui, captured by `ui` the same day and cut to what these tests read): eight cases
// under the desk, each with a `stock` and a `shipping` lookup, so sixteen actors share two names. Each page must
// tell them apart (one actor's history never mixed with another's) and a link to one must open that one.
import { afterEach, describe, expect, it, vi } from 'vitest';
import topologyJson from '../__fixtures__/market-day-topology.json';
import overviewJson from '../__fixtures__/market-day-overview.json';
import ledgerJson from '../__fixtures__/market-day-ledger.json';
import activityJson from '../__fixtures__/market-day-activity.json';
import chatJson from '../__fixtures__/market-day-chat.json';
import diagnosticsJson from '../__fixtures__/market-day-diagnostics.json';
import actorJson from '../__fixtures__/market-day-actor-stock.json';
import type { WireSessionOverview, WireSessionTopology } from '../wire';
import type { WireSessionActivity, WireSessionActorView, WireSessionChat, WireSessionDiagnostics, WireSessionLedger } from '../journalWire';
import { bareName, isQualified, keysOf, needOf, nodeRefOf } from '../words';
import { sessionTopologyOf } from '../topology';
import { sessionOverviewOf } from '../session';
import { sessionLedgerOf } from '../ledger';
import { sessionActivityOf } from '../activity';
import { sessionChatOf } from '../chat';
import { sessionDiagnosticsOf } from '../diagnostics';
import { sessionActor, sessionActorOf } from '../actor';

const TOPOLOGY = topologyJson as unknown as WireSessionTopology;
const ACTOR = actorJson as unknown as WireSessionActorView;
const keys = keysOf(TOPOLOGY.actors);
const idOf = (key: string) => [...keys].find(([, k]) => k === key)![0];
const STOCKS = Array.from({ length: 8 }, (_, i) => `stock (case-p${i + 1})`);

describe('keysOf on market-day', () => {
  it('a name the session has once is its key; a repeated one is qualified by its parent\'s', () => {
    expect(keys.get(idOf('desk'))).toBe('desk');
    expect(keys.get(idOf('case-p4'))).toBe('case-p4');
    expect(TOPOLOGY.actors.filter((a) => a.name === 'stock').map((a) => keys.get(a.id)).sort()).toEqual(STOCKS);
    // forty actors, forty keys, none another actor's name
    expect(new Set(keys.values()).size).toBe(40);
    for (const k of keys.values()) if (isQualified(k)) expect(TOPOLOGY.actors.some((a) => a.name === k)).toBe(false);
    expect(bareName('stock (case-p4)')).toBe('stock');
    expect(nodeRefOf('stock (case-p4)', 'id-1')).toBe('id-1');
    expect(nodeRefOf('desk', 'id-2')).toBe('desk');
  });

  it('two siblings sharing a name (unnamed actors shown by their definition\'s) add their id\'s head to the parent\'s key', () => {
    const k = keysOf([
      { id: 'm.c8000000-0', name: 'case-p8' }, { id: 'm.c4000000-0', name: 'case-p4' },
      { id: 'm.aaaaaaaa-0', name: 'stock', parent_id: 'm.c8000000-0' }, { id: 'm.bbbbbbbb-0', name: 'stock', parent_id: 'm.c8000000-0' },
      { id: 'm.cccccccc-0', name: 'stock', parent_id: 'm.c4000000-0' }, { id: 'm.dddddddd-0', name: 'probe', parent_id: 'm.bbbbbbbb-0' },
      { id: 'm.eeeeeeee-0', name: 'probe', parent_id: 'm.cccccccc-0' },
    ]);
    expect([...k.values()]).toEqual(['case-p8', 'case-p4', 'stock (case-p8, aaaaaaaa)', 'stock (case-p8, bbbbbbbb)', 'stock (case-p4)', 'probe (stock (case-p8, bbbbbbbb))', 'probe (stock (case-p4))']);
    expect(new Set(k.values()).size).toBe(7);
  });

  it('a list with no parents qualifies a repeated name by its id\'s head', () => {
    const k = keysOf([{ id: 'market-day.39f17e7d-0000', name: 'stock' }, { id: 'market-day.0b0da5a1-0000', name: 'stock' }, { id: 'x', name: 'desk' }]);
    expect([...k.values()]).toEqual(['stock (39f17e7d)', 'stock (0b0da5a1)', 'desk']);
  });
});

describe('every session view tells the eight stocks apart', () => {
  it('Topology: each its own row, under its own case', () => {
    const v = sessionTopologyOf(TOPOLOGY);
    const stocks = v.actors.filter((a) => bareName(a.name) === 'stock');
    expect(stocks.map((a) => a.name).sort()).toEqual(STOCKS);
    for (const a of stocks) expect(a.parent).toBe(a.name.slice('stock ('.length, -1));
  });

  it('Overview: the mini topology and the needs by key', () => {
    const v = sessionOverviewOf(overviewJson as unknown as WireSessionOverview);
    expect(v.miniTopology.filter((a) => bareName(a.name) === 'stock').map((a) => a.name).sort()).toEqual(STOCKS);
  });

  it('Ledger: the lanes, and each row by the stock that stepped (five on this page)', () => {
    const w = ledgerJson as unknown as WireSessionLedger;
    const v = sessionLedgerOf(w);
    expect(v.actors.filter((a) => bareName(a.name) === 'stock').map((a) => a.name).sort()).toEqual(STOCKS);
    const ledgerKeys = keysOf(w.actors);
    for (const [i, r] of v.rows.entries()) expect(r.actor).toBe(ledgerKeys.get(w.rows[i]!.agent));
    const stocks = new Set(v.rows.filter((r) => bareName(r.actor) === 'stock').map((r) => r.actor));
    expect(stocks.size).toBe(5);
  });

  it('Activity: each activity by its own stock, the band\'s filter by the stock\'s id', () => {
    const w = activityJson as unknown as WireSessionActivity;
    const v = sessionActivityOf(w);
    const names = v.activities.filter((a) => bareName(a.name) === 'stock').map((a) => a.name);
    expect(names.length).toBe(5);
    expect(new Set(names).size).toBe(5);
    for (const a of v.activities) expect(a.name).toBe(keysOf(w.actors).get(a.actor));
    expect(v.actors.filter((a) => bareName(a.name) === 'stock').map((a) => a.name).sort()).toEqual(STOCKS);
    // the parts of a sentence naming an actor by id name it by its key
    for (const a of v.activities) for (const act of a.acts) for (const p of [act.lead, ...act.rest].flatMap((c) => c.parts)) {
      if (p.k === 'actor' && p.id && keysOf(w.actors).has(p.id)) expect(p.v).toBe(keysOf(w.actors).get(p.id));
    }
  });

  it('Chat and Diagnostics, whose lists give no parents: each stock its own, told by its id\'s head', () => {
    const chat = sessionChatOf(chatJson as unknown as WireSessionChat);
    const c = chat.actors.filter((a) => bareName(a.name) === 'stock').map((a) => a.name);
    expect(new Set(c).size).toBe(8);
    for (const st of chat.streams) expect(chat.actors.some((a) => a.name === st.actor)).toBe(true);
    const diag = sessionDiagnosticsOf(diagnosticsJson as unknown as WireSessionDiagnostics);
    expect(new Set(diag.actors.filter((a) => bareName(a.name) === 'stock').map((a) => a.name)).size).toBe(8);
  });
});

describe('a link to one stock opens that one', () => {
  afterEach(() => vi.restoreAllMocks());
  const asked: string[] = [];
  const stub = (byRef: (ref: string) => unknown) => vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = String(input instanceof Request ? input.url : input);
    const ref = decodeURIComponent(url.slice(url.lastIndexOf('/') + 1).split('?')[0]!);
    asked.push(ref);
    return new Response(JSON.stringify(byRef(ref)), { status: 200, headers: { 'Content-Type': 'application/json' } });
  });
  // the node answers the bare name with whichever stock it finds first (the fixture's), an id with that actor
  const answer = (ref: string) => (ref === 'stock' ? ACTOR : { ...ACTOR, actor: { ...ACTOR.actor, id: ref } });

  it('the actor\'s page reads the key\'s own actor: by name, then by id where the name answered another', async () => {
    const first = keysOf(ACTOR.roster!).get(ACTOR.actor.id)!;
    const other = STOCKS.find((k) => k !== first)!;
    const target = ACTOR.roster!.find((a) => keysOf(ACTOR.roster!).get(a.id) === other)!.id;
    asked.length = 0;
    stub(answer);
    const read = await sessionActor('market-day', 's', other);
    expect(asked).toEqual(['stock', target]);
    expect(read.id).toBe(target);
    expect(read.actor.name).toBe(other);

    asked.length = 0;
    expect((await sessionActor('market-day', 's', first)).id).toBe(ACTOR.actor.id);
    expect(asked).toEqual(['stock']);
  });

  it('a key from a list without parents (its id\'s head) finds its actor too; a key no actor has is not found', async () => {
    const target = ACTOR.roster!.find((a) => a.name === 'stock' && a.id !== ACTOR.actor.id)!.id;
    const head = target.slice(target.indexOf('.') + 1, target.indexOf('.') + 9);
    asked.length = 0;
    stub(answer);
    expect((await sessionActor('market-day', 's', `stock (${head})`)).id).toBe(target);
    await expect(sessionActor('market-day', 's', 'stock (case-p99)')).rejects.toMatchObject({ code: 'not_found.actor' });
  });

  it('a need names its actor by its key where the view lists the actors, and keeps its id for a link from across sessions', () => {
    const id = idOf('stock (case-p4)');
    const park = { kind: 'park', agent: id, actor: 'stock', reason: 'crash_retries_exhausted', at: '2026-11-21T00:00:00Z', routes: {} } as unknown as Parameters<typeof needOf>[0];
    expect(needOf(park, undefined, keys)).toMatchObject({ kind: 'park', actor: 'stock (case-p4)', agent: id });
    // the app's Operations has no list of the session's actors: the bare name, and the id its link takes
    expect(needOf(park)).toMatchObject({ actor: 'stock', agent: id });
  });

  it('the actor\'s page names the others by their keys', () => {
    const v = sessionActorOf(ACTOR);
    expect(STOCKS).toContain(v.actor.name);
    expect(v.bindings.parent?.name).toBe(v.actor.name.slice('stock ('.length, -1));
  });
});
