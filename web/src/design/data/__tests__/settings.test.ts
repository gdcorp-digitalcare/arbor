// The Settings mocks agree with the mocks beside them and tick as they say: the
// app's document is the Revisions mock's environment keys with two put since
// r2 (the drift); its schedules are the Deployments mock's; a breaker the
// environment's attention opens is the provider's on the environment's page;
// tickAppSettings is pure and moves only the clock and the schedules.
import { describe, expect, it } from 'vitest';
import { appSettings, appSettingsView, cadenceOf, composeEnvSettings, envSettingsView, resetLiveSettingsMock, tickAppSettings } from '../mock/settings';
import { appDeploymentsView } from '../mock/deployments';
import { envAttentionView } from '../mock/env';
import { revisionView } from '../mock/revisions';
import { driftOf, refusedOf } from '../settingsViews';
import { SESSION } from '../../story/pages/session-fixture';

const MINUTE = 60_000;

describe('the app Settings mock', () => {
  it('holds the Revisions mock\'s environment keys, the digest under the Deployments mock\'s name', () => {
    const v = appSettingsView();
    const r2 = revisionView('support', 'r2')!.keys.filter((k) => k.origin === 'environment').map((k) => k.key.replace('nightly-digest', 'daily-digest'));
    for (const k of r2) expect(v.keys.map((x) => x.key)).toContain(k);
    expect(v.keys.every((k) => !k.key.includes('nightly-digest'))).toBe(true);
    expect(v.keys.filter((k) => k.key.startsWith('schedule.stale-check.')).map((k) => k.key)).toEqual(['schedule.stale-check.spec', 'schedule.stale-check.overlap', 'schedule.stale-check.paused']);
  });

  it('drifts on the two keys put since r2, each with what r2 pinned', () => {
    const v = appSettingsView();
    const d = driftOf(v.keys);
    expect(d.map((k) => [k.key, k.pinned, k.value, k.setBy])).toEqual([
      ['model.smart.provider', 'cf', 'anthropic', 'put'],
      ['http.carrier.url', 'https://track.example/v1', 'https://track.example/v2', 'put'],
    ]);
    expect(v.latest!.revision).toBe('r2');
  });

  it('reads r2\'s release\'s declarations against the capability keys: none refused, arbor:node granted unused', () => {
    const v = appSettingsView();
    expect(refusedOf(v.capabilities!)).toEqual([]);
    expect(v.capabilities!.map((c) => [c.module, c.declared, c.granted])).toEqual([
      ['arbor:http', true, true], ['artifacts', true, true], ['memory', true, true], ['schedules', true, true], ['arbor:node', false, true],
    ]);
    expect(v.capabilities![0]!.hosts).toEqual(['orders.example', 'track.example']);
  });

  it('has the Deployments mock\'s schedules, each with its ingress', () => {
    const v = appSettingsView();
    const dep = appDeploymentsView().ingresses.flatMap((i) => i.schedules.map((s) => ({ ingress: i.name, s })));
    expect(v.schedules.map((s) => [s.name, s.ingress, s.root, s.failing, s.next])).toEqual(dep.map(({ ingress, s }) => [s.name, ingress, s.root, s.failing, s.next]));
  });

  it('reads a cadence from a spec', () => {
    expect(cadenceOf({ every: '15m' })).toEqual({ period: 15 * MINUTE, phase: 0 });
    expect(cadenceOf({ cron: '0 6 * * *' })).toEqual({ period: 24 * 60 * MINUTE, phase: 6 * 60 * MINUTE });
    expect(cadenceOf({ cron: '*/5 * * * *' })).toBeUndefined();
  });

  it('ticks: the clock and the schedules move, a failing one fails a tick more per tick passed; pure', () => {
    const base = appSettingsView();
    const frozen = JSON.stringify(base);
    const at = SESSION.now.getTime() + 31 * MINUTE;
    const t = tickAppSettings(base, at);
    expect(JSON.stringify(base)).toBe(frozen);
    expect(t.asOf).toBe(new Date(at).toISOString());
    const was = base.schedules.find((s) => s.name === 'stale-check')!;
    const now = t.schedules.find((s) => s.name === 'stale-check')!;
    expect(now.failing).toBe(was.failing + 2);
    expect(Date.parse(now.next!)).toBeGreaterThan(at);
    expect(Date.parse(now.next!) - at).toBeLessThanOrEqual(15 * MINUTE);
    expect(t.keys).toEqual(base.keys);
    const paused = tickAppSettings({ ...base, schedules: base.schedules.map((s) => ({ ...s, paused: true })) }, at);
    expect(paused.schedules.every((s) => s.next === undefined)).toBe(true);
  });

  it('the loader starts at the fixture\'s moment and follows the wall clock', async () => {
    resetLiveSettingsMock();
    const first = await appSettings('support', 1_000_000);
    const later = await appSettings('support', 1_000_000 + 5 * MINUTE);
    expect(first.asOf).toBe(SESSION.now.toISOString());
    expect(Date.parse(later.asOf) - Date.parse(first.asOf)).toBe(5 * MINUTE);
    resetLiveSettingsMock();
  });
});

describe('the environment Settings mock', () => {
  it('four providers, every model priced but local\'s, three knobs set, one drifting', () => {
    const v = envSettingsView();
    expect(v.providers.map((p) => p.name)).toEqual(['cf', 'anthropic', 'ollama', 'local']);
    expect(v.providers.every((p) => p.breaker.state === 'closed')).toBe(true);
    expect(v.prices.rows.filter((r) => r.from === 'unpriced').map((r) => r.model)).toEqual(['bonsai-27b']);
    expect(v.tunables.rows.filter((t) => t.set).map((t) => t.key)).toEqual(['runtime.idle_hibernate', 'runtime.lease_ttl', 'loop.max_calls']);
    expect(v.tunables.rows.find((t) => t.key === 'runtime.lease_ttl')!.drift.map((d) => d.node)).toEqual(['local-1', 'local-2']);
    expect(v.source.changed).toMatchObject({ by: 'richard', what: 'the tunable loop.max_calls' });
  });

  it('opens a provider\'s breaker when the environment\'s attention does', () => {
    const a = envAttentionView();
    const since = new Date(SESSION.now.getTime() - 10_000).toISOString();
    const v = composeEnvSettings({ ...a, items: [...a.items, { kind: 'provider', what: "anthropic's circuit is open", since, routes: { open: '/settings/providers/anthropic' } }] });
    expect(v.providers.find((p) => p.name === 'anthropic')!.breaker).toEqual({ state: 'open', since });
    expect(v.providers.filter((p) => p.breaker.state === 'open')).toHaveLength(1);
  });
});
