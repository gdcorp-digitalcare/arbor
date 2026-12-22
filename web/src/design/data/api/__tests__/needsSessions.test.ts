// Sessions that need someone, and the labels that name them, against the bodies a real node serves
// (testdata/views/*.interrupted.operator.json; docs/console-handoff.md 2026-11-13, console asks E3 and A1):
// an app's row counts sessions as well as items, and a needs-me item and a costliest session carry the
// session's labels, whose `name` the session list uses to name it (words.ts handleOf).
import { describe, expect, it } from 'vitest';
import { envAppsOf, envHomeOf } from '../env';
import { appOverviewOf } from '../app';
import { appSpendOf } from '../spend';
import type { WireAppOverview } from '../wire';
import type { WireAppSpend, WireEnvApps, WireEnvHomeServed } from '../envWire';
import home from '../../../../../../testdata/views/views.home.interrupted.operator.json';
import apps from '../../../../../../testdata/views/views.apps.interrupted.operator.json';
import app from '../../../../../../testdata/views/view.app.overview.interrupted.operator.json';
import spend from '../../../../../../testdata/views/view.app.spend.interrupted.operator.json';

const clone = <T>(x: T): T => JSON.parse(JSON.stringify(x)) as T;
const named = { id: 'till.00000000-0000-4000-8000-000000000015', label: 'the coffee' };

describe('the sessions an app has that need someone', () => {
  it('views/home: an app\'s row carries the sessions count beside the items count', () => {
    const w = home as unknown as WireEnvHomeServed;
    const till = envHomeOf(w).apps.find((a) => a.name === 'till')!;
    expect(till).toMatchObject({ needsMe: 1, needsMeSessions: 1 });
  });

  it('views/home: a session with two held calls is two items and one session', () => {
    const w = clone(home) as unknown as WireEnvHomeServed;
    w.needs_me.push({ ...w.needs_me[0]!, call_id: 'call-9-2' });
    w.apps.find((a) => a.name === 'till')!.needs_me = 2;
    const till = envHomeOf(w).apps.find((a) => a.name === 'till')!;
    expect(till).toMatchObject({ needsMe: 2, needsMeSessions: 1 });
  });

  it('views/apps: the tally keeps its items and carries the sessions beside them', () => {
    const w = apps as unknown as WireEnvApps;
    const till = envAppsOf(w).apps.find((a) => a.name === 'till')!;
    expect(till.needsMe).toEqual({ held: 1, failed: 0, parked: 0, webhook: 0, schedule: 0, sessions: 1 });
  });
});

describe('a session that needs someone is named by its labels', () => {
  it('views/home: the need names its session by the name label', () => {
    const v = envHomeOf(home as unknown as WireEnvHomeServed);
    expect(v.needsMe[0]!.session).toEqual(named);
  });

  it('view/overview: the app\'s need names its session by the name label', () => {
    const v = appOverviewOf(app as unknown as WireAppOverview);
    expect(v.needsMe[0]!.session).toEqual(named);
  });

  it('views/apps: an item behind the tally names its session by the name label', () => {
    const till = envAppsOf(apps as unknown as WireEnvApps).apps.find((a) => a.name === 'till')!;
    expect(till.items?.sessions[0]?.session).toEqual(named);
  });

  it('a session with no name label keeps the id alone, the ingress label never naming it', () => {
    const w = clone(home) as unknown as WireEnvHomeServed;
    (w.needs_me[0] as { labels?: unknown }).labels = [{ key: 'arbor.ingress', value: 'latest' }];
    expect(envHomeOf(w).needsMe[0]!.session).toEqual({ id: named.id });
  });

  it('view/spend: a costliest session is named by its name label', () => {
    const v = appSpendOf(spend as unknown as WireAppSpend);
    expect(v.top[0]).toMatchObject({ id: named.id, label: 'the coffee' });
  });

  it('view/spend: an archived session carrying only its ingress keeps its id', () => {
    const w = clone(spend) as unknown as WireAppSpend;
    w.top[0]!.labels = [{ key: 'arbor.ingress', value: 'latest' }];
    expect(appSpendOf(w).top[0]!.label).toBeUndefined();
  });
});
