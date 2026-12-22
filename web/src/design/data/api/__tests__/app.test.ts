// The app Overview's mapper against a body a real node sent (the design-kit
// node, 2026-11-09, recaptured with the head's env and the sheet): seed-labels,
// two live sessions, one parked on its steps cap, latest following its label.
import { describe, expect, it } from 'vitest';
import { appOverviewOf } from '../app';
import type { WireAppOverviewS as WireAppOverview } from '../appWire';
import labelsJson from '../__fixtures__/app-overview-seed-labels.json';

const W = labelsJson as unknown as WireAppOverview;

describe('an app\'s view/overview on the page', () => {
  const v = appOverviewOf(W);

  it('heads the app on the environment the view names, with what is live (r2, its publish and who), its counts and its first publish', () => {
    expect(v.head).toEqual({
      name: 'seed-labels', environment: 'local', state: 'serving',
      live: { ingress: 'latest', revision: 'r2', release: W.head.live!.release, publishedAt: W.head.live!.published_at, publishedBy: 'richard' },
      revisions: 2, releases: 1, since: W.head.since, summary: 'The first agent, and a label.',
    });
  });

  it('carries the capability sheet of what latest runs, with its release and revision', () => {
    // its actors as the sheet lists them; front declares no description
    expect(v.sheet).toEqual({ markdown: W.sheet!.markdown, release: '0.1.0-dev.1', revision: 'r2', actors: [{ name: 'front', kind: 'agent', place: 'exposed root' }] });
    expect(v.sheet!.markdown).toMatch(/^# Capability sheet: seed-labels/);
    expect(v.sheetUnread).toBeUndefined();
    // none to read: no sheet, and not said to be unread
    const none = appOverviewOf({ ...W, sheet: undefined });
    expect(none.sheet).toBeUndefined();
    expect(none.sheetUnread).toBeUndefined();
  });

  it('words an ingress\'s target, and keeps the roots for Open a session', () => {
    expect(v.ingresses).toEqual([{ name: 'latest', kind: 'http', target: 'label latest', public: true }]);
    expect(v.roots).toEqual(['front']);
  });

  it('lists the live sessions with no label where the node has no external id, the spend in micro-dollars', () => {
    expect(v.sessions).toMatchObject({ count: 2, openedToday: 2 });
    expect(v.sessions.rows).toEqual(W.sessions.rows.map((r) => ({
      id: r.id, state: r.state, waiting: r.waiting, participants: r.participants, spent: r.spent_micros, lastActivity: r.last_activity_at,
    })));
  });

  it('names a live session by its name label when it has one (the band carries the labels)', () => {
    const named = appOverviewOf({ ...W, sessions: { ...W.sessions, rows: [{ ...W.sessions.rows[0]!, labels: [{ key: 'name', value: 'Ana, late parcel' }] }] } });
    expect(named.sessions.rows[0]).toMatchObject({ label: 'Ana, late parcel' });
    const plain = appOverviewOf({ ...W, sessions: { ...W.sessions, rows: [{ ...W.sessions.rows[0]!, labels: [{ key: 'tier', value: 'gold' }] }] } });
    expect(plain.sessions.rows[0]).not.toHaveProperty('label');
  });

  it('carries the needs with their session, and the day\'s figures as they are', () => {
    expect(v.needsMe).toEqual([expect.objectContaining({ kind: 'park', actor: 'front', session: { id: W.needs_me[0]!.session }, reason: 'cap reached: the session cap on steps was reached' })]);
    expect(v.spendToday).toEqual({ spent: 714, prior: 0, hourly: W.spend_today.hourly });
    expect(v.turnsToday).toEqual({ turns: 14, failed: 1 });
    expect(v.steps).toEqual({ today: 26, perSecond: 0 });
  });

  it('a move to a label names no revision or release: the target in words, and no release', () => {
    expect(v.deployments).toEqual([{ ingress: 'latest', revision: 'label latest', at: W.deployments[0]!.at, by: 'richard' }]);
    expect(v.draft).toBeUndefined();
  });

  it('an unpublished app has no live revision and no first publish', () => {
    const u = appOverviewOf({ ...W, head: { name: 'fresh', state: 'unpublished', revisions: 0, releases: 0 } });
    expect(u.head.environment).toBe(window.location.host);
    expect(u.head.live).toBeUndefined();
    expect(u.head.since).toBeUndefined();
    expect(u.head.state).toBe('unpublished');
  });
});
