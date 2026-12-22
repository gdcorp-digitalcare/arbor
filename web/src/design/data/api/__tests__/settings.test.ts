// The Settings views' mappers against bodies a real node sent (the design-kit
// node, 2026-11-09, `--env-name local`): care's view/settings and the
// environment's views/settings.
import { describe, expect, it } from 'vitest';
import { appSettingsOf, capabilityOf, envSettingsOf, providerOf, putWords, scheduleOf, specOf, tunableOf } from '../settings';
import type { WireAppSettings, WireEnvSettings } from '../envWire';
import careJson from '../__fixtures__/view-settings-care.json';
import envJson from '../__fixtures__/views-settings.json';

const CARE = careJson as unknown as WireAppSettings;
const ENV = envJson as unknown as WireEnvSettings;

describe("an app's view/settings on the page", () => {
  const v = appSettingsOf(CARE);

  it('heads the page with the app, the environment the node names, and latest\'s revision as the pages write it', () => {
    expect(v.head).toEqual({ name: 'care', environment: 'local', state: 'serving', live: { ingress: 'latest', revision: 'r3', release: '0.1.0-dev.2' } });
    expect(v.latest).toEqual({ revision: 'r3', publishedAt: CARE.latest!.published_at, publishedBy: 'arbor-node' });
    expect(v.document).toEqual({ version: 1, updatedAt: CARE.document!.updated_at, updatedBy: 'arbor-node' });
  });

  it('an app with no environment document has none (the node leaves it out), never a version-0 one', () => {
    const { document: _, ...bare } = CARE;
    expect(appSettingsOf(bare).document).toBeUndefined();
  });

  it('keeps the document\'s keys in the node\'s order with what latest pinned; the setter is the document\'s last put, and no type is invented', () => {
    expect(v.keys.map((k) => k.key)).toEqual(CARE.keys.map((k) => k.key));
    const model = v.keys.find((k) => k.key === 'app.model.model')!;
    expect(model).toEqual({ key: 'app.model.model', value: '@cf/qwen/qwen3-30b-a3b-fp8', pinned: '@cf/qwen/qwen3-30b-a3b-fp8', by: 'arbor-node', origin: 'environment', since: CARE.keys[0]!.since });
    expect(model.type).toBeUndefined();
    expect(model.setBy).toBeUndefined();
    // a credential stays its reference
    expect(v.keys.find((k) => k.key === 'app.model.headers.cf-aig-authorization')!.value).toBe('Bearer ${CLOUDFLARE_GW_API_TOKEN}');
  });

  it('reads the capabilities against the policy, and leaves out what the view does not carry', () => {
    expect(v.capabilities).toEqual([{ module: 'arbor:memory', kind: 'resource', declared: true, granted: true }]);
    expect(v.schedules).toEqual([]);
    expect(v.placement).toBeUndefined();
  });
});

describe('capabilities and schedules on the page', () => {
  it('a declared module is granted when its check is ok; a refused or absent one is not, with the node\'s words', () => {
    expect(capabilityOf({ name: 'arbor:http', kind: 'host', declared: true, state: 'granted', policy: { hosts: ['orders.example'] }, check: 'ok' }))
      .toEqual({ module: 'arbor:http', kind: 'host', declared: true, granted: true, hosts: ['orders.example'] });
    expect(capabilityOf({ name: 'arbor:node', kind: 'host', declared: true, state: 'unset', policy: null, check: 'refused', detail: 'arbor:node needs an environment policy' }))
      .toMatchObject({ granted: false, detail: 'arbor:node needs an environment policy' });
    expect(capabilityOf({ name: 'arbor:node', declared: false, state: 'granted', policy: { scopes: ['sessions:read'], apps: ['self'] } }))
      .toEqual({ module: 'arbor:node', declared: false, granted: true, scopes: ['sessions:read'], apps: ['self'] });
    expect(capabilityOf({ name: 'arbor:http', declared: false, state: 'refused', policy: false }).granted).toBe(false);
  });

  it('a spec is an interval or a cron line; none when the environment has not armed it', () => {
    expect(specOf('every 15m')).toEqual({ every: '15m' });
    expect(specOf('0 7 * * 1-5')).toEqual({ cron: '0 7 * * 1-5' });
    expect(specOf(undefined)).toBeUndefined();
  });

  it('a schedule\'s failures in a row are its newest firings that failed; a skip went through', () => {
    const s = scheduleOf({
      name: 'nightly', spec: 'every 1h', overlap: 'skip', paused: false, armed: true, ingress: 'latest', root: 'front', kind: 'tick', next_run: '2026-11-09T12:00:00Z',
      last_run: { tick: '2026-11-09T11:00:00Z', at: '2026-11-09T11:00:01Z', outcome: 'failed', error: 'boom' },
      firings: [
        { tick: '2026-11-09T11:00:00Z', at: '2026-11-09T11:00:01Z', outcome: 'failed', error: 'boom' },
        { tick: '2026-11-09T10:00:00Z', at: '2026-11-09T10:00:01Z', outcome: 'failed' },
        { tick: '2026-11-09T09:00:00Z', at: '2026-11-09T09:00:01Z', outcome: 'skipped' },
      ],
    });
    expect(s).toEqual({ name: 'nightly', spec: { every: '1h' }, ingress: 'latest', root: 'front', overlap: 'skip', paused: false, next: '2026-11-09T12:00:00Z', last: { at: '2026-11-09T11:00:01Z', outcome: 'failed', error: 'boom' }, failing: 2 });
    const unarmed = scheduleOf({ name: 'weekly', overlap: 'skip', paused: false, armed: false, reason: 'no spec in the settings', kind: 'tick', firings: [] });
    expect(unarmed).toEqual({ name: 'weekly', overlap: 'skip', paused: false, failing: 0, reason: 'no spec in the settings' });
  });
});

describe("the environment's views/settings on the page", () => {
  const v = envSettingsOf(ENV);

  it('heads the page with the environment\'s name and says where the configuration came from', () => {
    expect(v.head).toEqual({ name: 'local', health: 'healthy', version: ENV.head.version });
    expect(v.source).toEqual({ files: ['examples/settings/cloudflare-ai-gateway.yaml'], bootedAt: ENV.source.booted_at });
    expect(v.providers).toEqual([]);
    expect(v.prices).toEqual({ rows: [] });
  });

  it('the node\'s public URL where it has one (this node had none)', () => {
    expect(v.source.publicUrl).toBeUndefined();
    expect(envSettingsOf({ ...ENV, source: { ...ENV.source, public_url: 'https://arbor.example' } }).source.publicUrl).toBe('https://arbor.example');
  });

  it('reads access as the node maps it: the audiences with their rows\' origin, the issuer\'s chain, an invite with no expiry the directory does not keep', () => {
    expect(v.access.operatorAudiences).toEqual(['employee', 'service']);
    expect(v.access.audiences.map((a) => [a.audience, a.operator, a.from])).toEqual([['anonymous', false, 'reserved'], ['customer', false, 'default'], ['employee', true, 'default'], ['service', true, 'reserved']]);
    expect(v.access.issuer).toEqual({ builtIn: true, chain: ['users', 'local', 'jwt'] });
    expect(v.access.invites).toEqual([{ subject: 'u_559a760e8f3f462e', audience: 'employee', created: { at: ENV.access.invites[0]!.invited_at, by: 'arbor:bootstrap' } }]);
    expect(v.access.invites[0]!.expiresAt).toBeUndefined();
  });

  it('a knob unset runs its default; the reference lists the modules by name and the features on', () => {
    const calls = v.tunables.rows.find((t) => t.key === 'loop.max_calls')!;
    expect(calls).toEqual({ key: 'loop.max_calls', type: 'int', value: '25', default: '25', description: ENV.tunables.rows.find((t) => t.key === 'loop.max_calls')!.description, live: true, drift: [] });
    expect(calls.set).toBeUndefined();
    expect(v.tunables.writable).toBe(true);
    expect(v.reference.modules[0]).toEqual({ name: 'artifacts', kind: 'resource' });
    expect(v.reference.features.map((f) => [f.name, f.on])[0]).toEqual(['users', true]);
    expect(v.reference.schemaKeys).toBe(181);
  });
});

describe('a provider, a knob and a put on the page', () => {
  it('a base URL with a reference is the reference with its plain host beside it; the key a reference; the headers by name; a circuit open since the first', () => {
    const p = providerOf({
      name: 'cf', api: 'chat', base_url: 'https://gateway.ai.cloudflare.com/v1/${ACCOUNT}/gw/workers-ai/v1', api_key: 'secret:cf-key',
      headers: { 'cf-aig-authorization': '[redacted]' }, models: [{ id: 'qwen', offered: true, reasoning: 'low' }], listed_at: '2026-11-09T10:00:00Z',
      circuits: [{ key: 'h|qwen', model: 'qwen', state: 'open', since: '2026-11-09T11:00:00Z', nodes: ['n1'] }, { key: 'h|llama', model: 'llama', state: 'half_open', since: '2026-11-09T10:30:00Z', nodes: ['n1'] }],
    });
    expect(p).toEqual({
      name: 'cf', api: 'chat', host: 'gateway.ai.cloudflare.com', baseRef: 'https://gateway.ai.cloudflare.com/v1/${ACCOUNT}/gw/workers-ai/v1', credential: 'secret:cf-key',
      headers: ['cf-aig-authorization'], models: [{ id: 'qwen', offered: true, reasoning: 'low' }], listing: 'listed', listedAt: '2026-11-09T10:00:00Z',
      breaker: { state: 'open', since: '2026-11-09T10:30:00Z' },
    });
    expect(providerOf({ name: 'local', api: 'responses', models: [], listing: 'unavailable', circuits: [] })).toMatchObject({ headers: [], listing: 'unavailable', breaker: { state: 'closed' } });
  });

  it('a knob set runs its value, with the nodes still on another', () => {
    const t = tunableOf({ key: 'loop.max_calls', type: 'int', default: '25', description: 'd', live: false, value: '40', set: true, updated_at: '2026-11-09T12:00:00Z', by: 'richard', nodes: { n2: '25', n1: '40' }, drift: true });
    expect(t).toMatchObject({ value: '40', set: { at: '2026-11-09T12:00:00Z', by: 'richard' }, drift: [{ node: 'n2', value: '25' }] });
  });

  it('a put\'s subject in words', () => {
    expect(putWords('provider:cf')).toBe('provider cf');
    expect(putWords('price_sheet')).toBe('the price sheet');
    expect(putWords('tunable:loop.max_calls')).toBe('tunable loop.max_calls');
  });
});
