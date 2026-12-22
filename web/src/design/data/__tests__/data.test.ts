// The console's data layer: where a view is read from (the query beats the
// storage beats the mock, and a storage that is off is no failure), the mock's
// overview as the fixture's session, and the API source's refusal until the
// node has the view.
import { afterEach, describe, expect, it, vi } from 'vitest';
import heldOverviewJson from '../api/__fixtures__/session-overview-held.json';
import type { WireSessionOverview } from '../api/wire';

const heldOverview = heldOverviewJson as unknown as WireSessionOverview;
import { DEFAULT_SOURCE, SOURCE_KEY, defaultSource, resolveSource, showsSwitch, storeSource, storedSource } from '../source';
import { sessionOverviewView } from '../mock/session';
import { sessionOverview as apiOverview } from '../api/session';
import { envelopeOf } from '../errors';
import { SESSION } from '../../story/pages/session-fixture';

const storage = (v: string | null) => ({ getItem: (k: string) => (k === SOURCE_KEY ? v : null) });
const broken = { getItem: (): string | null => { throw new Error('storage is off'); }, setItem: (): void => { throw new Error('storage is off'); } };

describe('the source', () => {
  it('the query beats the storage', () => {
    expect(resolveSource('?source=api', storage('mock'))).toBe('api');
    expect(resolveSource('?source=mock', storage('api'))).toBe('mock');
  });

  it('the storage beats the default', () => {
    expect(resolveSource('', storage('api'))).toBe('api');
  });

  it('the default is the mock in development and the node in a build, and a value that is not a source is ignored', () => {
    expect(defaultSource(true)).toBe('mock');
    expect(defaultSource(false)).toBe('api');
    expect(DEFAULT_SOURCE).toBe('mock'); // the tests run in development
    expect(resolveSource('', storage(null))).toBe('mock');
    expect(resolveSource('?source=prod', storage('nonsense'))).toBe('mock');
    expect(resolveSource('', undefined)).toBe('mock');
  });

  it('a storage that throws is tolerated on read and on write', () => {
    expect(storedSource(broken)).toBeUndefined();
    expect(resolveSource('', broken)).toBe('mock');
    expect(resolveSource('?source=api', broken)).toBe('api');
    expect(() => storeSource('api', broken)).not.toThrow();
  });

  it('the switch shows in development, or when the link names a source', () => {
    expect(showsSwitch('', true)).toBe(true);
    expect(showsSwitch('', false)).toBe(false);
    expect(showsSwitch('?source=mock', false)).toBe(true);
  });
});

describe('the mock overview', () => {
  const view = sessionOverviewView();

  it('is the fixture session: its head, spent of cap and steps', () => {
    expect(view.head).toMatchObject({ id: SESSION.id, label: 'support-main', app: 'support', revision: 'r2', ingress: 'latest', placement: 'store-east', state: 'running' });
    expect(view.spend).toMatchObject({ spent: SESSION.spent, cap: SESSION.cap });
    expect(view.spend.series).toHaveLength(SESSION.costs.length);
    expect(view.spend.series.at(-1)).toBe(SESSION.spent);
    expect(view.steps).toMatchObject({ count: 36, turn: { actor: 'front', number: 5, step: 36 } });
  });

  it('needs me: the held call at step 20 and the failure at step 32', () => {
    expect(view.needsMe).toHaveLength(2);
    expect(view.needsMe[0]).toMatchObject({ kind: 'held', actor: 'lookup-order', call: 'lookup_order', step: 20, args: { order: 'A-20481' }, mayAnswer: true, routes: { answer: 'call.answer' } });
    expect(view.needsMe[1]).toMatchObject({ kind: 'failed', actor: 'draft-reply', step: 32, reason: 'model returned no tool call' });
    expect(view.errors).toBe(1);
  });

  it('the mini topology is the tree: front over its three children, archivist a root', () => {
    expect(view.miniTopology.map((n) => [n.name, n.parent])).toEqual([
      ['front', undefined], ['triage', 'front'], ['lookup-order', 'front'], ['draft-reply', 'front'], ['archivist', undefined],
    ]);
    expect(view.miniTopology.find((n) => n.name === 'front')).toMatchObject({ lastStep: 36, inclusive: 2300 });
    expect(view.miniTopology.find((n) => n.name === 'archivist')?.lastStep).toBeUndefined();
  });

  it('who is participating, the tail, memory and documents', () => {
    // fifteen, most recently active first; active only within the mock's live window (under 15 minutes)
    expect(view.participants).toHaveLength(15);
    expect(view.participants[0]).toEqual(expect.objectContaining({ identity: 'Richard', audience: 'customer', seat: 'front', active: true }));
    expect(view.participants.filter((p) => p.active).map((p) => p.identity)).toEqual(['Richard']);
    expect(view.participants).toContainEqual(expect.objectContaining({ identity: 'Ana', audience: 'customer' }));
    expect(new Date(view.asOf).getTime() - new Date(view.participants[0]!.lastActiveAt!).getTime()).toBe(10 * 60_000);
    expect(view.recentActivity).toHaveLength(6);
    expect(view.memory!.notes).toBe(1);
  });

  it('any other id answers the same session under that id', () => {
    const other = sessionOverviewView('1234');
    expect(other.head.id).toBe('1234');
    expect(other.needsMe).toEqual(view.needsMe);
  });
});

describe('the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the session\'s view/overview through the client and maps it (a body a real node sent)', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(heldOverview), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    const view = await apiOverview(heldOverview.head.app, heldOverview.head.id);
    // the session's own view, through the client (a participant route: never named here, ui/ui_test.go)
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname.endsWith(`apps/${heldOverview.head.app}/sessions/${heldOverview.head.id}/view/overview`)).toBe(true);
    expect(view.head).toMatchObject({ id: heldOverview.head.id, state: 'waiting', revision: 'r2' });
    expect(view.needsMe.map((n) => n.kind)).toEqual(['held']);
  });

  it('a node that refuses the caller answers its envelope', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify({ code: 'auth.unauthenticated', reason: 'no credentials' }), { status: 401, headers: { 'Content-Type': 'application/json' } }));
    const err = await apiOverview(SESSION.app, SESSION.id).catch((e: unknown) => e);
    expect(envelopeOf(err)).toEqual({ code: 'auth.unauthenticated', reason: 'no credentials' });
  });
});
