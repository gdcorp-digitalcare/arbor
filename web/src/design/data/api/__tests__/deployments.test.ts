// The app Deployments mapper against a body a real node sent (the design-kit
// node, 2026-11-09): care, its one ingress latest (the system's) following the
// label latest to r3, made by the node and never moved, one role.
import { describe, expect, it } from 'vitest';
import { appDeploymentsOf } from '../deployments';
import type { WireAppDeployments, WireDeployIngress } from '../appWire';
import careJson from '../__fixtures__/view-app-deployments-care.json';

const CARE = careJson as unknown as WireAppDeployments;
const LATEST = CARE.ingresses[0]!;

describe('an app\'s view/deployments on the page', () => {
  const v = appDeploymentsOf(CARE);

  it('heads the app on the environment the view names and what latest runs', () => {
    expect(v.asOf).toBe(CARE.as_of);
    expect(v.head).toEqual({ name: 'care', environment: 'local', state: 'serving', live: { ingress: 'latest', revision: 'r3' }, revisions: 3 });
    expect(v.window).toBe('24h');
  });

  it('an ingress following a label: one route through it to the revision and its release, no note, no observed share', () => {
    const i = v.ingresses[0]!;
    expect(i).toMatchObject({ name: 'latest', note: '', kind: 'http', public: true, system: true });
    expect(i.target).toEqual({ kind: 'label', routes: [{ via: 'latest', revision: 'r3', release: '0.1.0-dev.2' }] });
    expect(i.traffic).toEqual({ open: 3, openedToday: 1, stepsPerSecond: 0.15 });
  });

  it('the entrances name their roots, each with the roles its gate takes and whom they admit; no origin: the node has no public URL', () => {
    const i = v.ingresses[0]!;
    const user = { role: 'user', admits: [{ audience: 'anonymous' }, { audience: 'customer' }, { audience: 'employee' }] };
    expect(i.entrances).toEqual({ all: true, roots: [{ root: 'front', kind: 'agent', roles: [user] }] });
    expect(v.roles).toEqual([user]);
    expect(v.origin).toBeUndefined();
  });

  it('a root its revision does not have takes no role; a node with a public URL gives its origin, without a trailing slash', () => {
    const root = { name: 'front', kind: 'agent', instanced: false, roles: [] };
    const w = appDeploymentsOf({ ...CARE, origin: 'https://arbor.example.com/', ingresses: [{ ...LATEST, entrances: { all: false, roots: [root] } }] });
    expect(w.ingresses[0]!.entrances.roots).toEqual([{ root: 'front', kind: 'agent', roles: [] }]);
    expect(w.origin).toBe('https://arbor.example.com');
    // an older node's root names no roles: none, so the page says the app's role map instead
    const old = appDeploymentsOf({ ...CARE, ingresses: [{ ...LATEST, entrances: { all: true, roots: [{ name: 'front', kind: 'agent', instanced: false }] } }] });
    expect(old.ingresses[0]!.entrances.roots[0]!.roles).toBeUndefined();
  });

  it('made by the node and never moved: created, no move, its log in words', () => {
    const i = v.ingresses[0]!;
    expect(i.created).toEqual({ at: LATEST.created!.at, by: 'arbor-node' });
    expect(i.moved).toBeUndefined();
    expect(i.log).toEqual([{ seq: 1, at: LATEST.log[0]!.at, by: 'arbor-node', after: 'latest' }]);
    expect(i.outbound).toBeUndefined();
    expect(i.pending).toBeUndefined();
    expect(i.schedules).toEqual([]);
  });

  it('a split: each route its weight as a fraction; a move from a revision; a staged move; armed schedules only', () => {
    const split: WireDeployIngress = {
      ...LATEST, name: 'canary', system: false, note: 'the canary',
      target: { kind: 'split', routes: [{ revision: 2, release: '0.1.0-dev.1', weight: 90 }, { revision: 3, release: '0.1.0-dev.2', weight: 10 }] },
      moved: { at: '2026-11-09T23:00:00Z', by: 'richard', from: { kind: 'revision', revision: 2 }, to: { kind: 'split', split: [{ revision: 2, weight: 90 }, { revision: 3, weight: 10 }] } },
      outbound: { kind: 'webhook', host: 'hooks.example', dead_letters: 2, since: '2026-11-09T22:00:00Z' },
      pending: { to: { kind: 'revision', revision: 3 }, staged_at: '2026-11-09T23:30:00Z' },
      schedules: [
        { name: 'nightly', spec: '0 6 * * *', root: 'front', overlap: 'skip', paused: false, armed: true, next_at: '2026-11-10T06:00:00Z', last: { tick: 't', at: '2026-11-09T06:00:01Z', outcome: 'failed', error: 'boom' }, failing: 1 },
        { name: 'poll', spec: 'every 15m', root: 'front', overlap: 'skip', paused: true, armed: true, failing: 0 },
        { name: 'off', overlap: 'skip', paused: false, armed: false, failing: 0 },
      ],
    };
    const i = appDeploymentsOf({ ...CARE, ingresses: [split] }).ingresses[0]!;
    expect(i.target.routes.map((r) => r.weight)).toEqual([0.9, 0.1]);
    expect(i.target.routes.every((r) => r.observed === undefined)).toBe(true);
    expect(i.moved).toEqual({ at: '2026-11-09T23:00:00Z', by: 'richard', from: 'r2', to: 'r2 90% · r3 10%' });
    expect(i.outbound).toEqual({ kind: 'webhook', host: 'hooks.example', deadLetters: 2, since: '2026-11-09T22:00:00Z' });
    expect(i.pending).toEqual({ to: 'r3', stagedAt: '2026-11-09T23:30:00Z' });
    expect(i.schedules).toEqual([
      { name: 'nightly', spec: { cron: '0 6 * * *' }, root: 'front', paused: false, next: '2026-11-10T06:00:00Z', last: { at: '2026-11-09T06:00:01Z', outcome: 'failed', error: 'boom' }, failing: 1 },
      { name: 'poll', spec: { every: '15m' }, root: 'front', paused: true, failing: 0 },
    ]);
  });

  it('an unpublished app has no live revision; a draft removing an ingress says so', () => {
    const u = appDeploymentsOf({ ...CARE, head: { name: 'fresh', state: 'unpublished', revisions: 0 }, ingresses: [{ ...LATEST, pending: { removed: true, staged_by: 'richard', staged_at: 'x' } }] });
    expect(u.head.live).toBeUndefined();
    expect(u.head.environment).toBe(window.location.host);
    expect(u.ingresses[0]!.pending).toEqual({ removed: true, stagedBy: 'richard', stagedAt: 'x' });
  });
});
