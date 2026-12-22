// The attention list's newer kinds, tunable_drift and unpriced, and a kind this console does not know, against
// the body a real node serves (testdata/views/views.attention.drift.operator.json) and the example body of
// docs/console-handoff.md (2026-11-13, console asks E1 and E2). An absent item says nothing about none: a
// view without them draws no sentence about drift or prices.
import { describe, expect, it } from 'vitest';
import { envAttentionOf, envAppsOf } from '../env';
import { attentionOf } from '../words';
import type { WireEnvAttention, WireAttentionItem } from '../wire';
import type { WireEnvApps } from '../envWire';
import drift from '../../../../../../testdata/views/views.attention.drift.operator.json';
import apps from '../__fixtures__/views-apps.json';

const unpriced: WireAttentionItem = {
  kind: 'unpriced', since: '2026-11-09T06:00:00Z', last_at: '2026-11-09T11:35:00Z', count: 5, app: 'care',
  models: [{ provider: 'local', model: 'qwen', count: 5 }],
};

describe('a tunable that drifts', () => {
  const v = envAttentionOf(drift as unknown as WireEnvAttention);

  it('is one item for the key, opening its row in Settings › Tunables, with what the fleet says and what the node runs', () => {
    expect(v.items).toHaveLength(1);
    const i = v.items[0]!;
    expect(i).toMatchObject({ kind: 'tunable_drift', since: '2026-10-04T12:00:15Z', routes: { open: '/settings/tunables/runtime.lease_ttl' } });
    expect(i.app).toBeUndefined();
    expect(i.what).toContain('runtime.lease_ttl is set to 45s by ops');
    expect(i.what).toContain('node-arbortest runs 30s');
  });

  it('says when nothing is set and the nodes disagree, and that a boot-only key waits for a restart', () => {
    const i = attentionOf({ kind: 'tunable_drift', since: 'x', key: 'a.b', nodes: ['n1', 'n2'], values: { n1: '1', n2: '2' } });
    expect(i.what).toContain('a.b is not set and the nodes disagree: n1 runs 1, n2 runs 2');
    expect(i.what).toContain('changes when its nodes restart');
  });
});

describe('model calls with no price', () => {
  it('is an item that opens Spend, counted by the nodes, naming each model on its provider', () => {
    const i = attentionOf(unpriced);
    expect(i).toMatchObject({ kind: 'unpriced', app: 'care', since: '2026-11-09T06:00:00Z', count: 5, routes: { open: '/spend' } });
    expect(i.what).toBe('the nodes counted 5 model calls with no price (qwen on local, 5); add the price in Settings › Prices');
  });

  it('rides an app\'s outside items on views/apps', () => {
    const w = JSON.parse(JSON.stringify(apps)) as WireEnvApps;
    w.apps[0]!.items = { sessions: [], outside: [unpriced] };
    expect(envAppsOf(w).apps[0]!.items?.outside[0]).toMatchObject({ kind: 'unpriced', routes: { open: '/spend' } });
  });

  it('is not invented from an absent item', () => {
    expect(envAttentionOf({ as_of: 'x', items: [] }).items).toEqual([]);
  });
});

describe('a kind the console does not know', () => {
  it('is a plain row with the kind\'s name and its since, going nowhere, never nothing', () => {
    const w: WireEnvAttention = { as_of: 'x', items: [{ kind: 'disk_full', since: '2026-11-13T10:00:00Z' }] };
    const v = envAttentionOf(w);
    expect(v.items).toEqual([{ kind: 'disk_full', since: '2026-11-13T10:00:00Z', what: 'disk_full', routes: { open: '' } }]);
  });
});
