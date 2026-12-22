// The mock source for the two Settings views (data/settingsViews.ts): local, at
// the session fixture's moment.
//
// The environment's (views/settings): four providers (cf, the gateway the
// Revisions mock's model keys name; anthropic, whose breaker is the one the
// environment mock's attention opens and closes, so the Providers section and
// the Home's needs-me agree; ollama on the box; local, an endpoint that cannot
// list its models), the price sheet over what they serve, the access the node
// maps with the built-in issuer's directory, the node's knobs as
// domain.TunableKeys lists them (three set, one boot-only and not yet picked up
// by the two nodes that have not restarted: the environment mock's local-3
// started 2 h ago, local-1 and local-2 days before), and the reference.
//
// The app's (view/settings): support's environment document is the Revisions
// mock's environment keys (mock/revisions.ts, r2's rows whose origin is the
// environment), so the Revision page's `environment` tags and this page name
// the same keys, with two differences that are the drift: model.smart.provider
// moved from cf to anthropic and the carrier endpoint to its v2, both put after
// r2 was published. The schedules are the Deployments mock's (mock/deployments.ts:
// daily-digest and stale-check, through latest); the Revisions mock names the
// digest nightly-digest (same spec, same root), so its keys are renamed here
// and stale-check's keys, which no Revisions row has, are taken as pinned at
// their values. The capabilities are r2's release's declarations
// (mock/revisions.ts releaseView) read against the document's capability keys.
//
// Nothing ticks but the schedules' next tick and the view's clock: tickAppSettings
// is pure (the clock is given); the loader gives it the wall clock.
import { SESSION } from '../../story/pages/session-fixture';
import { appOverviewView } from './app';
import { appDeploymentsView, tickAtOrBefore } from './deployments';
import { envAttention, envAttentionView, envHomeView } from './env';
import { releaseView, revisionView, revisionsView } from './revisions';
import type { EnvAttentionView } from '../envViews';
import type { KeyValue } from '../revisionsViews';
import type {
  AppCapability, AppSchedule, AppSettingsKey, AppSettingsView, EnvAccess, EnvPriceRow, EnvProvider, EnvReference, EnvSettingsView, EnvTunable,
} from '../settingsViews';

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const iso = (d: Date | number) => new Date(d).toISOString();
const ago = (ms: number) => iso(SESSION.now.getTime() - ms);

/** The nodes' oldest boot (the environment mock's local-1: up 4d 2h). */
const BOOTED = 4 * DAY + 2 * HOUR;

/* The environment's. */

const ENV_ONLY = {
  file: '/etc/arbor/local.settings.yaml',
  providers: [
    {
      name: 'cf', api: 'responses' as const, baseRef: '${CF_GATEWAY_URL}', host: 'gateway.ai.cloudflare.com', credential: '${CF_AIG_TOKEN}', headers: ['cf-aig-metadata'],
      note: 'the AI gateway: unified billing, no provider key',
      models: [
        { id: 'claude-sonnet-5', offered: true, note: 'the smart role' },
        { id: 'llama-3.3-70b', offered: false, note: 'thrashes on tool calls' },
        { id: 'qwen3-30b', offered: true, note: 'cheap, fast' },
      ],
      listedAt: 9 * DAY, updated: { ago: 12 * DAY + 6 * HOUR, by: 'local' },
    },
    {
      name: 'anthropic', api: 'anthropic' as const, credential: 'secret:anthropic-key', headers: [],
      models: [
        { id: 'claude-haiku-5', offered: true },
        { id: 'claude-opus-5', offered: false, note: 'for the supervisor only' },
        { id: 'claude-sonnet-5', offered: true, reasoning: 'medium' },
      ],
      listedAt: 2 * DAY + 3 * HOUR, updated: { ago: 2 * DAY + 3 * HOUR, by: 'richard' },
    },
    {
      name: 'ollama', api: 'responses' as const, host: 'localhost:11434', headers: [],
      note: 'on the box',
      models: [{ id: 'gemma4:26b', offered: true }, { id: 'qwen3.8:27b', offered: true }],
      listedAt: 6 * HOUR, updated: { ago: 12 * DAY + 6 * HOUR, by: 'local' },
    },
    {
      name: 'local', api: 'chat' as const, baseRef: '${LOCAL_LLM_URL}', credential: '[redacted]', headers: [],
      note: 'a llama.cpp server; it cannot list its models',
      models: [{ id: 'bonsai-27b', offered: true }],
      listing: 'unavailable' as const, updated: { ago: 5 * DAY, by: 'richard' },
    },
  ],
  /** The live sheet, per million tokens: put 6 d ago by richard. Ollama's models are priced by their provider records (zero); local's by nothing. */
  sheet: { ago: 6 * DAY + 4 * HOUR, by: 'richard' },
  prices: {
    'cf/claude-sonnet-5': { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 },
    'cf/qwen3-30b': { input: 0.1, output: 0.3 },
    'cf/llama-3.3-70b': { input: 0.29, output: 2.25 },
    'anthropic/claude-haiku-5': { input: 1, output: 5, cacheRead: 0.1 },
    'anthropic/claude-opus-5': { input: 15, output: 75, cacheRead: 1.5 },
    'anthropic/claude-sonnet-5': { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 },
  } as Record<string, { input: number; output: number; cacheRead?: number; cacheWrite?: number }>,
  providerPriced: { 'ollama/gemma4:26b': { input: 0, output: 0 }, 'ollama/qwen3.8:27b': { input: 0, output: 0 } } as Record<string, { input: number; output: number }>,
  /** domain.TunableKeys, in its order; three set. */
  tunables: [
    { key: 'runtime.idle_hibernate', type: 'duration', default: '5m0s', live: true, description: 'how long a resident holds its lease idle after a turn before hibernating; scaled down as the node fills', set: { value: '10m0s', ago: 3 * DAY, by: 'richard' } },
    { key: 'runtime.max_residents', type: 'int', default: '256', live: true, description: 'the most leases one node holds at once' },
    { key: 'runtime.stall_timeout', type: 'duration', default: '2m0s', live: true, description: 'how long a turn may go without activity before the watchdog cancels it' },
    { key: 'runtime.max_turn_duration', type: 'duration', default: '15m0s', live: true, description: 'the absolute budget of one turn' },
    { key: 'runtime.poll_interval', type: 'duration', default: '1s', live: false, description: 'the ClaimDue fallback tick' },
    { key: 'runtime.lease_ttl', type: 'duration', default: '30s', live: false, description: "an agent lease's time to live; renewed every third of it", set: { value: '45s', ago: 2 * DAY + 5 * HOUR, by: 'richard' }, drift: ['local-1', 'local-2'] },
    { key: 'runtime.reflect_interval', type: 'duration', default: '2s', live: false, description: "how often the node writes its reflection and reads the fleet's settings" },
    { key: 'loop.max_parallel_tools', type: 'int', default: '8', live: true, description: "how many of one model response's tool calls run at once" },
    { key: 'loop.max_calls', type: 'int', default: '25', live: true, description: 'the most model calls one turn makes', set: { value: '40', ago: 5 * HOUR, by: 'richard' } },
    { key: 'node.events', type: 'enum', default: 'stream', live: true, enum: ['stream', 'off'], description: "the node's rolling event window (the node page's activity)" },
    { key: 'exchanges', type: 'enum', default: 'artifacts', live: true, enum: ['artifacts', 'off'], description: "record every model call's request and response as a session artifact" },
  ] as { key: string; type: EnvTunable['type']; default: string; live: boolean; description: string; enum?: string[]; set?: { value: string; ago: number; by: string }; drift?: string[] }[],
  access: {
    operatorAudiences: ['employee', 'service'],
    audiences: [
      { audience: 'employee', scopes: ['sessions:create', 'sessions:read', 'sessions:write', 'sessions:read_all', 'admin:read', 'admin:write'], operator: true, from: 'default' as const },
      { audience: 'service', scopes: ['sessions:create', 'sessions:read', 'sessions:write', 'sessions:read_all', 'admin:read'], operator: true, from: 'default' as const },
      { audience: 'customer', scopes: ['sessions:create', 'sessions:read', 'sessions:write'], operator: false, from: 'default' as const },
      { audience: 'partner', scopes: ['sessions:create', 'sessions:write'], operator: false, from: 'flag' as const },
      { audience: 'anonymous', scopes: ['sessions:create'], operator: false, from: 'reserved' as const },
    ],
    chain: ['built-in issuer', 'dev tokens'],
    identities: [
      { subject: 'u_carrier', name: 'carrier agent', audience: 'partner', attributes: { org: 'carrier' }, created: { ago: 9 * DAY, by: 'richard' }, redeemedAt: 9 * DAY - 20 * MINUTE },
      { subject: 'u_sam', name: 'Sam', audience: 'employee', created: { ago: 8 * DAY, by: 'richard' }, redeemedAt: 8 * DAY - 2 * HOUR, revokedAt: 5 * DAY },
      { subject: 'local', name: 'local', audience: 'service', created: { ago: 12 * DAY + 6 * HOUR, by: 'bootstrap' }, redeemedAt: 12 * DAY + 6 * HOUR },
      { subject: 'u_richard', name: 'Richard', audience: 'employee', created: { ago: 12 * DAY + 6 * HOUR, by: 'bootstrap' }, redeemedAt: 12 * DAY + 5 * HOUR },
    ],
    invites: [
      { subject: 'u_dana', name: 'Dana', audience: 'employee', created: { ago: 6 * DAY + 4 * HOUR, by: 'richard' }, expiresIn: 20 * HOUR },
      { subject: 'u_qa', name: 'QA bot', audience: 'service', created: { ago: 2 * DAY, by: 'richard' }, expiresIn: 5 * DAY },
    ],
  },
  reference: {
    modules: [
      { name: 'artifacts', kind: 'resource' as const, what: 'named, versioned documents an app declares by kind' },
      { name: 'evals', kind: 'resource' as const, what: "the operator's cases, runs and judges; never declared by an app", operator: true },
      { name: 'memory', kind: 'resource' as const, what: 'notes across sessions and actors, and working memory' },
      { name: 'outbound', kind: 'resource' as const, what: "pushes an ingress's replies to a webhook" },
      { name: 'schedules', kind: 'resource' as const, what: 'posts to a partition on a cron or an interval' },
      { name: 'arbor:http', kind: 'host' as const, what: 'outbound HTTP from actor code, to the hosts an app is granted' },
      { name: 'arbor:node', kind: 'host' as const, what: "Arbor's own API from actor code, under the scopes an app is granted" },
    ],
    features: [
      { name: 'users', on: true }, { name: 'dev', on: true }, { name: 'fork', on: true }, { name: 'prompts', on: true },
      { name: 'metrics', on: true }, { name: 'participants', on: true }, { name: 'exchanges', on: true }, { name: 'supervisor', on: false }, { name: 'seed', on: false },
    ],
    httpAllow: ['10.20.0.0/16', 'orders.internal:8443'],
    schemaKeys: 214,
  },
};

const priceKey = (provider: string, model: string) => `${provider}/${model}`;

/** The environment's Settings over the environment's attention (an open breaker is a provider's): pure. */
export function composeEnvSettings(attention: EnvAttentionView): EnvSettingsView {
  const home = envHomeView();
  const asOf = attention.asOf;
  const open = (name: string) => attention.items.find((i) => i.kind === 'provider' && i.routes.open === `/settings/providers/${name}`);
  const providers: EnvProvider[] = ENV_ONLY.providers.map((p) => {
    const breaker = open(p.name);
    return {
      name: p.name, api: p.api,
      ...('host' in p && p.host ? { host: p.host } : {}),
      ...('baseRef' in p && p.baseRef ? { baseRef: p.baseRef } : {}),
      ...('credential' in p && p.credential ? { credential: p.credential } : {}),
      headers: [...p.headers],
      ...('note' in p && p.note ? { note: p.note } : {}),
      models: p.models.map((m) => ({ ...m })),
      listing: 'listing' in p && p.listing ? p.listing : 'listed',
      ...('listedAt' in p && p.listedAt ? { listedAt: ago(p.listedAt) } : {}),
      breaker: breaker ? { state: 'open', since: breaker.since } : { state: 'closed' },
      updated: { at: ago(p.updated.ago), by: p.updated.by },
    };
  });
  const sheetAt = ago(ENV_ONLY.sheet.ago);
  const rows: EnvPriceRow[] = ENV_ONLY.providers.flatMap((p) => p.models.map((m): EnvPriceRow => {
    const k = priceKey(p.name, m.id);
    const sheet = ENV_ONLY.prices[k];
    if (sheet) return { provider: p.name, model: m.id, price: { ...sheet }, from: 'sheet', since: sheetAt };
    const own = ENV_ONLY.providerPriced[k];
    if (own) return { provider: p.name, model: m.id, price: { ...own }, from: 'provider', since: ago(p.updated.ago) };
    return { provider: p.name, model: m.id, from: 'unpriced' };
  }));
  const a = ENV_ONLY.access;
  const access: EnvAccess = {
    operatorAudiences: [...a.operatorAudiences],
    audiences: a.audiences.map((x) => ({ ...x, scopes: [...x.scopes] })),
    issuer: { builtIn: true, chain: [...a.chain] },
    identities: a.identities.map((i) => ({
      subject: i.subject, name: i.name, audience: i.audience,
      ...(i.attributes ? { attributes: { ...i.attributes } } : {}),
      created: { at: ago(i.created.ago), by: i.created.by },
      ...(i.redeemedAt !== undefined ? { redeemedAt: ago(i.redeemedAt) } : {}),
      ...(i.revokedAt !== undefined ? { revokedAt: ago(i.revokedAt) } : {}),
    })),
    invites: a.invites.map((i) => ({
      subject: i.subject, name: i.name, audience: i.audience,
      created: { at: ago(i.created.ago), by: i.created.by },
      expiresAt: iso(SESSION.now.getTime() + i.expiresIn),
    })),
  };
  const tunables: EnvTunable[] = ENV_ONLY.tunables.map((t) => ({
    key: t.key, type: t.type, value: t.set?.value ?? t.default, default: t.default, description: t.description,
    ...(t.enum ? { enum: [...t.enum] } : {}), live: t.live,
    ...(t.set ? { set: { at: ago(t.set.ago), by: t.set.by } } : {}),
    drift: (t.drift ?? []).map((node) => ({ node, value: t.default })),
  }));
  const reference: EnvReference = {
    modules: ENV_ONLY.reference.modules.map((m) => ({ ...m })),
    features: ENV_ONLY.reference.features.map((f) => ({ ...f })),
    httpAllow: [...ENV_ONLY.reference.httpAllow],
    schemaKeys: ENV_ONLY.reference.schemaKeys,
  };
  // the newest put across providers, the sheet and the tunables
  const puts = [
    ...ENV_ONLY.providers.map((p) => ({ ago: p.updated.ago, by: p.updated.by, what: `the provider ${p.name}` })),
    { ago: ENV_ONLY.sheet.ago, by: ENV_ONLY.sheet.by, what: 'the price sheet' },
    ...ENV_ONLY.tunables.flatMap((t) => (t.set ? [{ ago: t.set.ago, by: t.set.by, what: `the tunable ${t.key}` }] : [])),
  ].filter((x) => x.ago < BOOTED);
  const newest = puts.reduce<(typeof puts)[number] | undefined>((n, x) => (n === undefined || x.ago < n.ago ? x : n), undefined);
  return {
    asOf,
    head: { name: home.head.name, health: home.head.health, version: home.head.version },
    source: {
      file: ENV_ONLY.file,
      bootedAt: ago(BOOTED),
      publicUrl: 'https://arbor.example',
      ...(newest ? { changed: { at: ago(newest.ago), by: newest.by, what: newest.what } } : {}),
    },
    providers,
    prices: { put: { at: sheetAt, by: ENV_ONLY.sheet.by }, rows },
    access,
    tunables: { writable: true, rows: tunables },
    reference,
  };
}

/** views/settings at the fixture's moment (no breaker open). */
export function envSettingsView(): EnvSettingsView {
  return composeEnvSettings(envAttentionView());
}

/** The loader of views/settings: over the live environment's attention, so a breaker opens here when it opens on the Home. */
export async function envSettings(now: number = Date.now(), rnd: () => number = Math.random): Promise<EnvSettingsView> {
  return composeEnvSettings(await envAttention(now, rnd));
}

/* The app's. */

/** The Revisions mock names the digest nightly-digest; the Deployments mock (and so this page) daily-digest. */
const renameDigest = (key: string) => key.replace(/^schedule\.nightly-digest\./, 'schedule.daily-digest.');

const APP_ONLY = {
  /** stale-check's keys, which no Revisions row has; pinned at these values. */
  staleCheck: [
    ['schedule.stale-check.spec', 'string', 'every 15m', 'when it fires, in UTC: a cron expression or "every <duration>"'],
    ['schedule.stale-check.overlap', 'enum', 'skip', 'skip drops a firing while the partition has a running session'],
    ['schedule.stale-check.paused', 'bool', false, 'computes the next run but fires nothing'],
  ] as [string, string, KeyValue, string][],
  /** The drift: what was put after r2 was published, and when. */
  puts: {
    'model.smart.provider': { value: 'anthropic', ago: 3 * HOUR + 12 * MINUTE, by: 'richard' },
    'http.carrier.url': { value: 'https://track.example/v2', ago: 26 * HOUR, by: 'richard' },
  } as Record<string, { value: KeyValue; ago: number; by: string }>,
  version: 7,
  /** Where support's sessions are placed (the environment mock's placements). */
  placement: { placer: 'custom' as const, at: 'store-east' },
};

/** The app's Settings at the fixture's moment. Pure. */
export function appSettingsView(name: string = 'support'): AppSettingsView {
  const app = appOverviewView(name);
  const r2 = revisionView(name, 'r2')!;
  const latest = revisionsView(name).revisions.find((r) => r.number === app.head.live!.revision) ?? revisionsView(name).revisions[0]!;
  const boot = ago(BOOTED);
  const pinned: AppSettingsKey[] = [
    ...r2.keys.filter((k) => k.origin === 'environment' && k.effective !== undefined).map((k): AppSettingsKey => ({
      key: renameDigest(k.key), type: k.type!, value: k.effective!, pinned: k.effective!, setBy: 'boot', since: boot,
      ...(k.description ? { description: k.description } : {}),
    })),
    ...APP_ONLY.staleCheck.map(([key, type, value, description]): AppSettingsKey => ({ key, type, value, pinned: value, setBy: 'boot', since: boot, description })),
  ];
  // the schema's order: the stale-check keys after the digest's
  const order = (k: string) => (k.startsWith('schedule.stale-check.') ? pinned.findIndex((x) => x.key === 'schedule.daily-digest.paused') + 0.5 : pinned.findIndex((x) => x.key === k));
  const keys = [...pinned].sort((x, y) => order(x.key) - order(y.key)).map((k) => {
    const put = APP_ONLY.puts[k.key];
    return put ? { ...k, value: put.value, setBy: 'put' as const, since: ago(put.ago) } : k;
  });
  const newestPut = Object.values(APP_ONLY.puts).reduce((n, p) => (p.ago < n.ago ? p : n));

  const release = releaseView(name, latest.release)!;
  const value = (key: string) => keys.find((k) => k.key === key)?.value;
  const list = (v: KeyValue | undefined) => (Array.isArray(v) ? v.map(String) : undefined);
  const declared = new Set([...release.manifest!.uses, ...release.manifest!.imports]);
  const granted = new Set(keys.filter((k) => k.key.startsWith('capability.')).map((k) => /^capability\.([^.]+)\./.exec(k.key)![1]!));
  const modules = [...new Set([...declared, ...granted])];
  const capabilities: AppCapability[] = modules.map((m): AppCapability => {
    const host = m.startsWith('arbor:');
    const hosts = list(value(`capability.${m}.hosts`));
    const scopes = list(value(`capability.${m}.scopes`));
    const apps = list(value(`capability.${m}.apps`));
    const allow = value(`capability.${m}.allow`);
    return {
      module: m, kind: host ? 'host' : 'resource', declared: declared.has(m),
      // a host module is granted by its capability keys; a resource module unless capability.<m>.allow is false
      granted: host ? granted.has(m) && allow !== false : allow !== false,
      ...(hosts ? { hosts } : {}), ...(scopes ? { scopes } : {}), ...(apps ? { apps } : {}),
    };
  }).sort((a, b) => Number(b.declared) - Number(a.declared) || a.module.localeCompare(b.module));

  const dep = appDeploymentsView(name);
  const schedules: AppSchedule[] = dep.ingresses.flatMap((ing) => ing.schedules.map((s): AppSchedule => ({
    name: s.name, spec: s.spec, ingress: ing.name, root: s.root,
    overlap: value(`schedule.${s.name}.overlap`) === 'allow' ? 'allow' : 'skip',
    paused: value(`schedule.${s.name}.paused`) === true || s.paused,
    ...(s.next ? { next: s.next } : {}),
    ...(s.last ? { last: { ...s.last } } : {}),
    failing: s.failing,
  })));

  return {
    asOf: app.asOf,
    head: { name: app.head.name, environment: app.head.environment, state: app.head.state, live: { ingress: app.head.live!.ingress, revision: app.head.live!.revision } },
    latest: { revision: latest.number, publishedAt: latest.publishedAt, publishedBy: latest.publishedBy },
    document: { version: APP_ONLY.version, updatedAt: ago(newestPut.ago), updatedBy: newestPut.by },
    keys,
    capabilities,
    schedules,
    placement: { ...APP_ONLY.placement },
    routes: { pause: 'POST /v1/admin/apps/{app}/schedules/{name}/pause', resume: 'POST /v1/admin/apps/{app}/schedules/{name}/resume' },
  };
}

/** A schedule's period and phase in ms (UTC), from its spec: an interval from the epoch, or a daily cron line. */
export function cadenceOf(spec: AppSchedule['spec']): { period: number; phase: number } | undefined {
  if ('every' in spec) {
    const m = /^(\d+)(s|m|h)$/.exec(spec.every);
    if (!m) return undefined;
    return { period: Number(m[1]) * (m[2] === 's' ? SECOND : m[2] === 'm' ? MINUTE : HOUR), phase: 0 };
  }
  const c = /^(\d{1,2}) (\d{1,2}) \* \* \*$/.exec(spec.cron);
  return c ? { period: DAY, phase: Number(c[2]) * HOUR + Number(c[1]) * MINUTE } : undefined;
}

/**
 * The view at `now` (ms): its clock moved on and each schedule's ticks with it.
 * A schedule failing keeps failing, a tick more for each that passed; a paused
 * one has no next tick. Pure.
 */
export function tickAppSettings(base: AppSettingsView, now: number): AppSettingsView {
  return {
    ...base,
    asOf: iso(now),
    schedules: base.schedules.map((s) => {
      const c = cadenceOf(s.spec);
      if (!c) return s;
      const last = tickAtOrBefore(now, c.period, c.phase);
      const baseLast = s.last ? Date.parse(s.last.at) : last;
      const passed = Math.max(0, Math.round((last - baseLast) / c.period));
      const failing = s.failing > 0 ? s.failing + passed : 0;
      const { next: _next, ...rest } = s;
      return {
        ...rest,
        ...(s.paused ? {} : { next: iso(last + c.period) }),
        last: failing > 0 ? { at: iso(last), outcome: 'failed' as const, ...(s.last?.error ? { error: s.last.error } : {}) } : { at: iso(last), outcome: 'ok' as const },
        failing,
      };
    }),
  };
}

/** The wall time of the first read: the view's clock starts at the fixture's moment then. */
let startedAt: number | undefined;

/** The loader of view/settings: the fixture's view, its clock moved on by the wall time since the first read. */
export async function appSettings(name: string, now: number = Date.now()): Promise<AppSettingsView> {
  startedAt ??= now;
  return tickAppSettings(appSettingsView(name), SESSION.now.getTime() + (now - startedAt));
}

/** Forgets the first read, so the next starts at the fixture's moment again (tests). */
export function resetLiveSettingsMock(): void {
  startedAt = undefined;
}
