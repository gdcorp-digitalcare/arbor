// The two Settings views, under docs/2026-11-08-design-console-views.md §1's conventions
// (instants as ISO strings, lists in their natural order with trouble as a
// count beside them, the structure given and the sentence the console's):
//
//   views/settings     the environment's Settings (§3; the card,
//                      docs/2026-11-07-design-console-pages.md §3.6): how this environment is
//                      configured, read-only, each section with its count.
//   view/settings      an app's Settings (§4; the card, §3.7.7): what this
//                      environment supplies the app, the keys whose home is
//                      the environment (the per-app document the API calls of
//                      kind `environment`; the console never names the kind).
//
// The §3 and §4 rows name the sections; what the cards or the model
// (docs/2026-11-09-proposal-console-model.md §2.17, §3.9, §3.13, §3.14, §4, §5) ask beyond them is
// marked "added" below, each with the line in 2026-11-08-design-console-views.md that records it.
import type { Iso } from './views';
import type { AppState } from './appViews';
import type { EnvHealth } from './envViews';
import type { KeyValue } from './revisionsViews';

/* views/settings: the environment's. */

/** views/settings (docs/2026-11-08-design-console-views.md §3). */
export interface EnvSettingsView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  head: {
    name: string;
    health: EnvHealth;
    version: string;
  };
  /**
   * Added (the head's fact line): where the configuration came from. A node
   * boots from its flags and its `--settings` file; providers, the price sheet
   * and tunables are then put live through the admin routes. The newest of
   * those puts is the last change.
   */
  source: {
    /** The `--settings` file the nodes booted with, as its path; none: flags only. */
    file?: string;
    /** The `--settings` files the nodes booted with (the node's own list, in its order); empty: flags only. */
    files?: string[];
    /** The nodes' oldest boot (the file and the flags were read then); none: no fresh node says. */
    bootedAt?: Iso;
    /** The newest admin put across providers, the price sheet and tunables, `what` in words. */
    changed?: { at: Iso; by?: string; what: string };
    /** The node's public origin (--public-url), what addresses and the connections' callback begin with; none: unset (the request's own host is used). */
    publicUrl?: string;
  };
  providers: EnvProvider[];
  /** The price sheet as the gateway bills by (catalog.PriceSheet), every row resolved. */
  prices: EnvPriceSheet;
  access: EnvAccess;
  tunables: EnvTunables;
  reference: EnvReference;
}

/** A provider's wire API (catalog.Provider.API). */
export type ProviderApi = 'responses' | 'chat' | 'anthropic';

/** One model endpoint (catalog.Provider). */
export interface EnvProvider {
  name: string;
  api: ProviderApi;
  /** The endpoint's host only (a path may carry an account id); none: the API's home. */
  host?: string;
  /** The base URL when it is a reference (`${CF_GATEWAY_URL}`): the reference, never its value. */
  baseRef?: string;
  /** The credential as its reference (`secret:<ref>`, `${NAME}`) or `[redacted]` for a literal; none: no key. */
  credential?: string;
  /** The headers' names; their values are credentials and never shown. */
  headers: string[];
  note?: string;
  /** What it serves as last listed, with the operator's curation (ProviderModel), by id. */
  models: EnvProviderModel[];
  /** How the last listing went: listed, or the endpoint cannot list (the ids are the operator's own). */
  listing: 'listed' | 'unavailable';
  listedAt?: Iso;
  /** Added (the model gateway's breaker, `arbor.breaker.transitions`; 2026-11-09-proposal-console-model.md §7): open while its calls fail over or wait, with since. */
  breaker: { state: 'closed' | 'open'; since?: Iso };
  updated?: { at: Iso; by?: string };
}

export interface EnvProviderModel {
  id: string;
  /** The operator's curation: apps may pick it. */
  offered: boolean;
  /** The default reasoning level an app gets for it; none: the provider's own. */
  reasoning?: string;
  note?: string;
}

/** The price sheet (catalog.PriceSheet) with every model a provider serves priced from it, its fallback or nothing. */
export interface EnvPriceSheet {
  /** When the live sheet was put, and by whom (the node may not know who); none: the built-in sheet shipped in the binary prices every call. */
  put?: { at: Iso; by?: string };
  rows: EnvPriceRow[];
}

/** One model's price, dollars per million tokens (domain.ModelPrice, the sheet's `per_million`). */
export interface EnvPriceRow {
  provider: string;
  model: string;
  /** Absent: nothing prices it, so its calls count as unpriced (`arbor.llm.unpriced`). */
  price?: { input: number; output: number; cacheRead?: number; cacheWrite?: number };
  /** Where the price comes from: the live sheet, the built-in sheet, the provider record's own (ProviderModel.Price), or nowhere. */
  from: 'sheet' | 'built-in' | 'provider' | 'unpriced';
  /** When the row's price took effect (the sheet's put, or the provider's update). */
  since?: Iso;
}

/** Who may call (docs/2026-11-07-design-console-pages.md §3.5): the audience → scopes mapping in effect, and the directory when the built-in issuer is on. */
export interface EnvAccess {
  /** `--operator-audiences` (default employee,service). */
  operatorAudiences: string[];
  /** Every audience the node maps, with its scopes and where the row came from: the defaults or an `--audience-scopes` row. */
  audiences: { audience: string; scopes: string[]; operator: boolean; from: 'default' | 'flag' | 'reserved' }[];
  /** domain.Capabilities.Auth: the authenticator chain; the built-in issuer on means the directory below is this environment's. */
  issuer: { builtIn: boolean; chain: string[] };
  /** directory.ManagedIdentity, newest first; empty when the issuer is off. */
  identities: EnvIdentity[];
  /** directory.Invite not yet redeemed, soonest to lapse first. */
  invites: EnvInvite[];
}

export interface EnvIdentity {
  subject: string;
  name?: string;
  audience: string;
  attributes?: Record<string, string>;
  created: { at: Iso; by?: string };
  /** When its invite was redeemed: its first sign-in. The directory keeps no later sign-in (2026-11-09-proposal-console-model.md §4.2). */
  redeemedAt?: Iso;
  /** Tokens refused from then. */
  revokedAt?: Iso;
}

export interface EnvInvite {
  subject: string;
  name?: string;
  audience: string;
  created: { at: Iso; by?: string };
  /** Added (2026-11-09-proposal-console-model.md §4.2's GAP): when the code lapses; an invite about to lapse is why someone cannot sign in. None: the directory keeps no expiry. */
  expiresAt?: Iso;
}

/** The node's knobs (domain.TunableKeys) and what the environment set (domain.TunableValue). */
export interface EnvTunables {
  /** The fleet's settings store takes puts (`--tunables fleet`); false: static, each node runs its flags. */
  writable: boolean;
  rows: EnvTunable[];
}

export interface EnvTunable {
  key: string;
  type: 'duration' | 'int' | 'bool' | 'string' | 'enum';
  /** The value in effect: the set one, or the default. */
  value: string;
  default: string;
  description: string;
  enum?: string[];
  /** Applied while a node runs; false: read at boot only. */
  live: boolean;
  /** Who set it and when (either may be unknown); none: the default holds. */
  set?: { at?: Iso; by?: string };
  /** Added (NodeReflection.Config against the set value; 2026-11-09-proposal-console-model.md §3.15's GAP): the nodes still running another value, a boot-only knob set but not yet restarted. */
  drift: { node: string; value: string }[];
}

/** What the node offers (domain.Capabilities, `GET /v1/capabilities`): the modules compiled in, the features on, the outbound HTTP guard. */
export interface EnvReference {
  /** The resource modules and host modules compiled in (Capabilities.Modules), by name. */
  modules: { name: string; kind: 'resource' | 'host'; what?: string; operator?: boolean }[];
  /** Capabilities.Features, in their order. */
  features: { name: string; on: boolean }[];
  /** `--http-allow`: what arbor:http may reach beyond the public internet (CIDRs, host:port); empty: the public internet over https only. */
  httpAllow: string[];
  /** The settings schema's key count (`arbor settings schema`). */
  schemaKeys: number;
}

/* view/settings: an app's. */

/** What set a key of the app's environment document: the node's `--settings` at boot, an operator's put, a schedule's pause. */
export type SettingsSetBy = 'boot' | 'put' | 'pause';

/** view/settings for an app (docs/2026-11-08-design-console-views.md §4). */
export interface AppSettingsView {
  asOf: Iso;
  head: {
    name: string;
    environment: string;
    state: AppState;
    /** The default ingress and the revision it resolves to; none: nothing is published. */
    live?: { ingress: string; revision: string; release?: string };
  };
  /** Added (the drift line's other side): the revision `latest` names, whose pinned values the keys are read against; none: nothing is published. */
  latest?: { revision: string; publishedAt: Iso; publishedBy?: string };
  /** Added (SettingsDoc.Version / UpdatedAt / UpdatedBy): the document's version and its last change. */
  document: { version: number; updatedAt: Iso; updatedBy?: string };
  /** The document's keys, in the schema's order; the drift is read off them (`pinned` differs). */
  keys: AppSettingsKey[];
  /** Each module the newest release declares (`uses`, `arbor:*` imports) read against `capability.*`, and those granted but not declared; none: not read (nothing is published). */
  capabilities?: AppCapability[];
  /** The schedules the release declares, each armed by its `schedule.<name>.*` keys, with its run. */
  schedules: AppSchedule[];
  /** Added (read-only, the Go main's): where the app's sessions are placed; none: the view does not say. */
  placement?: { placer: 'by-app' | 'custom'; at: string };
  /** The light verb's routes, `{name}` in each. */
  routes: { pause: string; resume: string };
}

/** One key of the app's environment document. */
export interface AppSettingsKey {
  key: string;
  /** The schema field's type: string, int, bool, enum, duration, list, secret; none: the view does not say. */
  type?: string;
  /** Its value now; a credential as its reference (`secret:<ref>`, `${NAME}`) or `[redacted]`. */
  value: KeyValue;
  /** What `latest` pinned for it; absent: latest pinned no such key (a key put since). */
  pinned?: KeyValue;
  /** The deploy's default for it, when the bundle's defaults set one (rare: these keys are the environment's). */
  default?: KeyValue;
  /** What set it; none: the view names only who (`by`). */
  setBy?: SettingsSetBy;
  /** Who put the document last (the view's setter is the document's last put, not the key's own). */
  by?: string;
  /** The environment document's, or an override that replaces it. */
  origin?: 'environment' | 'override';
  since: Iso;
  /** The schema's sentence (catalog.SchemaField.Description). */
  description?: string;
}

/** A module as the app may use it: declared by the release, granted (or refused) by the environment. */
export interface AppCapability {
  module: string;
  /** None: the release does not declare it, so its kind is not read. */
  kind?: 'resource' | 'host';
  /** The newest release declares it (`uses` for a resource module, an import for a host module). */
  declared: boolean;
  /** CapabilityPolicy.Allow; a resource module with no `capability.<module>` key is granted. */
  granted: boolean;
  /** What the grant permits, as structure: `arbor:http`'s hosts, `arbor:node`'s scopes and apps. */
  hosts?: string[];
  scopes?: string[];
  apps?: string[];
  /** Why it is refused or absent, as the node words it. */
  detail?: string;
}

/** A schedule (the schedules module's run, read with its `schedule.<name>.*` keys). */
export interface AppSchedule {
  name: string;
  /** In UTC: a cron line or an interval. */
  spec: { cron: string } | { every: string };
  /** The ingress and the root its post goes through. */
  ingress: string;
  root: string;
  overlap: 'skip' | 'allow';
  paused: boolean;
  /** The next tick; none while paused. */
  next?: Iso;
  last?: { at: Iso; outcome: 'ok' | 'failed'; error?: string };
  /** Ticks in a row that failed, the last among them. */
  failing: number;
}

/**
 * A schedule as the node serves it (the schedules module's ScheduleView): one
 * the environment has not armed has no spec, and the view names its ingress
 * and root only where the declaration does; why it is not armed, in the
 * node's words. AppSchedule (the mock's, every part present) is one of these.
 */
export type ServedSchedule = Omit<AppSchedule, 'spec' | 'ingress' | 'root'> & {
  spec?: AppSchedule['spec'];
  ingress?: string;
  root?: string;
  reason?: string;
};

/**
 * The page's view: view/settings with its schedules as served, and no
 * document when the app has no environment document (the node leaves it out
 * since the fix pass). The mock's AppSettingsView is one of these.
 */
export type AppSettingsPage = Omit<AppSettingsView, 'schedules' | 'document'> & { schedules: ServedSchedule[]; document?: AppSettingsView['document'] };

/** The drift: the keys whose value differs from what latest pinned (a key latest did not pin counts). */
export const driftOf = (keys: readonly AppSettingsKey[]): AppSettingsKey[] =>
  keys.filter((k) => JSON.stringify(k.value) !== JSON.stringify(k.pinned));

/** The modules the release declares and the environment refuses: sessions cannot open while one is. */
export const refusedOf = (caps: readonly AppCapability[]): AppCapability[] => caps.filter((c) => c.declared && !c.granted);
