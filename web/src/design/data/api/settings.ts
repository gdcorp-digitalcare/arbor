// The API source for the Settings views: an app's view/settings (GET
// /v1/admin/apps/{app}/view/settings) and the environment's views/settings
// (GET /v1/admin/views/settings), operators' routes, read through the
// operator's door (infra/api.ts) and mapped to the pages' shapes (envWire.ts
// → settingsViews.ts). The keys are the app's environment document's, each
// read against what latest pinned; its setter is the document's last put
// (the view keeps no setter per key), and neither its schema type nor where
// the app's sessions are placed is in the view, so both are left absent.
import { api } from '../../../infra/api';
import type { KeyValue } from '../revisionsViews';
import type {
  AppCapability, AppSettingsKey, AppSettingsPage, EnvPriceRow, EnvProvider, EnvSettingsView, EnvTunable, ProviderApi, ServedSchedule,
} from '../settingsViews';
import type { WireAppSettings, WireCapabilityReading, WireEnvProvider, WireEnvSettings, WireEnvTunable, WireModelPrice, WireSchedule } from './envWire';
import { envHeadOf } from './env';
import { rev } from './words';

/** The schedules routes the Pause and Resume verbs name (httpapi's schedules.pause, schedules.resume). */
const SCHEDULE_ROUTES = { pause: 'POST /v1/admin/apps/{app}/schedules/{name}/pause', resume: 'POST /v1/admin/apps/{app}/schedules/{name}/resume' };

/**
 * A module as the app may use it. A declared one is granted when its check
 * is ok (an unset resource module is granted; a refused key, a module this
 * node lacks, `arbor:node` without its policy are not); one only the
 * settings name is granted unless its key refuses it. What a grant permits
 * is read off its policy.
 */
export function capabilityOf(c: WireCapabilityReading): AppCapability {
  const granted = c.declared ? c.check === 'ok' : c.state !== 'refused';
  const p = c.policy && typeof c.policy === 'object' ? c.policy : undefined;
  return {
    module: c.name,
    ...(c.kind ? { kind: c.kind } : {}),
    declared: c.declared,
    granted,
    ...(p?.hosts ? { hosts: p.hosts } : {}),
    ...(p?.scopes ? { scopes: p.scopes } : {}),
    ...(p?.apps ? { apps: p.apps } : {}),
    ...(c.detail ? { detail: c.detail } : {}),
  };
}

/** A spec as the page reads it: `every 15m` an interval, anything else a cron line. */
export function specOf(spec: string | undefined): ServedSchedule['spec'] {
  if (!spec) return undefined;
  const every = /^every\s+(.+)$/.exec(spec.trim());
  return every ? { every: every[1]! } : { cron: spec };
}

/** A schedule with its run: its last firing (a skip went through, not a failure) and the failures in a row before now. */
export function scheduleOf(s: WireSchedule): ServedSchedule {
  const spec = specOf(s.spec);
  let failing = 0;
  for (const f of s.firings) {
    if (f.outcome !== 'failed') break;
    failing++;
  }
  const last = s.last_run;
  return {
    name: s.name,
    ...(spec ? { spec } : {}),
    ...(s.ingress ? { ingress: s.ingress } : {}),
    ...(s.root ? { root: s.root } : {}),
    overlap: s.overlap,
    paused: s.paused,
    ...(s.next_run ? { next: s.next_run } : {}),
    ...(last ? { last: { at: last.at, outcome: last.outcome === 'failed' ? 'failed' : 'ok', ...(last.error ? { error: last.error } : {}) } } : {}),
    failing,
    // why it does not fire, when it is not armed (a pause says itself)
    ...(!s.armed && s.reason ? { reason: s.reason } : {}),
  };
}

function keyOf(k: WireAppSettings['keys'][number]): AppSettingsKey {
  return {
    key: k.key,
    value: k.value as KeyValue,
    ...(k.pinned !== undefined ? { pinned: k.pinned as KeyValue } : {}),
    ...(k.default !== undefined ? { default: k.default as KeyValue } : {}),
    ...(k.set_by ? { by: k.set_by } : {}),
    origin: k.origin,
    since: k.since,
  };
}

export function appSettingsOf(w: WireAppSettings): AppSettingsPage {
  return {
    asOf: w.as_of,
    head: {
      name: w.app,
      environment: w.env,
      state: w.state,
      ...(w.live ? { live: { ingress: w.live.ingress, revision: rev(w.live.revision), release: w.live.release } } : {}),
    },
    ...(w.latest ? { latest: { revision: rev(w.latest.revision), publishedAt: w.latest.published_at, ...(w.latest.published_by ? { publishedBy: w.latest.published_by } : {}) } } : {}),
    // none when the app has no environment document: nothing was put
    ...(w.document ? { document: { version: w.document.version, updatedAt: w.document.updated_at, ...(w.document.updated_by ? { updatedBy: w.document.updated_by } : {}) } } : {}),
    keys: w.keys.map(keyOf),
    ...(w.capabilities ? { capabilities: w.capabilities.capabilities.map(capabilityOf) } : {}),
    schedules: w.schedules.map(scheduleOf),
    routes: SCHEDULE_ROUTES,
  };
}

export async function appSettings(name: string): Promise<AppSettingsPage> {
  return appSettingsOf(await api<WireAppSettings>(`/v1/admin/apps/${encodeURIComponent(name)}/view/settings`));
}

/* views/settings: the environment's. */

/** An admin put's subject in words: `provider:cf` → `provider cf`, `price_sheet` → `the price sheet`, `tunable:loop.max_calls` → `tunable loop.max_calls`. */
export function putWords(what: string): string {
  if (what === 'price_sheet') return 'the price sheet';
  const [kind, ...rest] = what.split(':');
  return rest.length > 0 ? `${kind} ${rest.join(':')}` : what.replace(/_/g, ' ');
}

/** A price as the page reads it: input and output both, or none. */
function priceOf(p: WireModelPrice | undefined): EnvPriceRow['price'] {
  if (!p || p.input === undefined || p.output === undefined) return undefined;
  return { input: p.input, output: p.output, ...(p.cache_read !== undefined ? { cacheRead: p.cache_read } : {}), ...(p.cache_write !== undefined ? { cacheWrite: p.cache_write } : {}) };
}

/**
 * A provider as the page reads it: its endpoint's host (a base URL that
 * carries a reference is the reference, its host beside it when the host is
 * plain), the key as its reference, the headers by name; its circuit open
 * while any model's is not closed, since the first.
 */
export function providerOf(p: WireEnvProvider): EnvProvider {
  const base = p.base_url;
  const host = base ? /^[a-z]+:\/\/([^/]+)/i.exec(base)?.[1] : undefined;
  const plainHost = host && !host.includes('${') ? host : undefined;
  const since = p.circuits.map((c) => c.since).sort()[0];
  return {
    name: p.name,
    // another API registered on the node keeps its own name (the page writes it as it is)
    api: p.api as ProviderApi,
    ...(plainHost ? { host: plainHost } : {}),
    ...(base && base.includes('${') ? { baseRef: base } : {}),
    ...(p.api_key ? { credential: p.api_key } : {}),
    headers: Object.keys(p.headers ?? {}),
    ...(p.note ? { note: p.note } : {}),
    models: p.models.map((m) => ({ id: m.id, offered: m.offered, ...(m.reasoning ? { reasoning: m.reasoning } : {}), ...(m.note ? { note: m.note } : {}) })),
    listing: p.listing === 'unavailable' ? 'unavailable' : 'listed',
    ...(p.listed_at ? { listedAt: p.listed_at } : {}),
    breaker: p.circuits.length > 0 ? { state: 'open', ...(since ? { since } : {}) } : { state: 'closed' },
    ...(p.updated_at ? { updated: { at: p.updated_at, ...(p.updated_by ? { by: p.updated_by } : {}) } } : {}),
  };
}

/** A knob: the value in effect (the set one, or the default), who set it, and the nodes still running another. */
export function tunableOf(t: WireEnvTunable): EnvTunable {
  const value = t.set ? t.value : t.default;
  return {
    key: t.key,
    type: t.type,
    value,
    default: t.default,
    description: t.description,
    ...(t.enum ? { enum: t.enum } : {}),
    live: t.live,
    ...(t.set ? { set: { ...(t.updated_at ? { at: t.updated_at } : {}), ...(t.by ? { by: t.by } : {}) } } : {}),
    drift: t.drift ? Object.keys(t.nodes).sort().filter((n) => t.nodes[n] !== value).map((node) => ({ node, value: t.nodes[node]! })) : [],
  };
}

export function envSettingsOf(w: WireEnvSettings): EnvSettingsView {
  const a = w.access;
  const changed = w.source.changed;
  return {
    asOf: w.as_of,
    head: envHeadOf(w.head),
    source: {
      files: w.source.files,
      ...(w.source.booted_at ? { bootedAt: w.source.booted_at } : {}),
      ...(changed ? { changed: { at: changed.at, ...(changed.by ? { by: changed.by } : {}), what: putWords(changed.what) } } : {}),
      ...(w.source.public_url ? { publicUrl: w.source.public_url } : {}),
    },
    providers: w.providers.map(providerOf),
    prices: {
      ...(w.prices.put ? { put: { at: w.prices.put.at, ...(w.prices.put.by ? { by: w.prices.put.by } : {}) } } : {}),
      rows: w.prices.rows.map((r) => {
        const price = priceOf(r.price);
        return { provider: r.provider, model: r.model, ...(price ? { price } : {}), from: r.from };
      }),
    },
    access: {
      operatorAudiences: a.operator_audiences,
      audiences: a.audiences.map((x) => ({ audience: x.audience, scopes: x.scopes, operator: x.operator, from: x.from })),
      issuer: { builtIn: a.issuer.built_in, chain: a.issuer.chain },
      identities: a.identities.map((i) => ({
        subject: i.subject,
        ...(i.name ? { name: i.name } : {}),
        audience: i.audience,
        ...(i.attributes ? { attributes: i.attributes } : {}),
        created: { at: i.created_at, ...(i.created_by ? { by: i.created_by } : {}) },
        ...(i.redeemed_at ? { redeemedAt: i.redeemed_at } : {}),
        ...(i.revoked_at ? { revokedAt: i.revoked_at } : {}),
      })),
      // the directory keeps no expiry: none is given
      invites: a.invites.map((i) => ({
        subject: i.subject,
        ...(i.name ? { name: i.name } : {}),
        audience: i.audience,
        created: { at: i.invited_at, ...(i.created_by ? { by: i.created_by } : {}) },
      })),
    },
    tunables: { writable: w.tunables.writable, rows: w.tunables.rows.map(tunableOf) },
    reference: {
      // domain.ModuleInfo lists the resource modules by name, with no sentence
      modules: w.reference.modules.map((m) => ({ name: m.name, kind: m.kind === 'host' ? 'host' : 'resource' })),
      // the node lists the features it has on
      features: w.reference.features.map((name) => ({ name, on: true })),
      httpAllow: w.reference.http_allow,
      schemaKeys: w.reference.schema_keys,
    },
  };
}

export async function envSettings(): Promise<EnvSettingsView> {
  return envSettingsOf(await api<WireEnvSettings>('/v1/admin/views/settings'));
}
