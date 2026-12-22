// connect(): a client of one node as one caller. Sessions are opened and
// held through it; the node-level reads (who am I, redeem an invite, what
// the node offers) and an app's resource-module routes hang off it.

import { ArborError, networkError } from './errors.js';
import type { RetryPolicy } from './keyed.js';
import { defaultSleep, type Reconnect } from './follow.js';
import { seg, Transport, type Query } from './http.js';
import { Session } from './session.js';
import type {
  ConnectionStatus,
  ArtifactVersion, ArtifactWrite, Capabilities, ConnectOptions, DeclaredConnection, Me, OpenOptions, Participant, PartitionMode, PartitionSendOptions, PartitionState, Posted,
  Redeemed, ScopeOptions, SearchHit,
} from './types.js';
import { participantOf, warningsOf, type ConnectionStatusWire, type CreatedWire, type PartitionPostedWire, type PartitionStateWire } from './wire.js';

const CONTRACT_HEADER = 'X-Arbor-Contract';

/**
 * The root a partition post names (docs/2026-11-06-design-exposure.md §3): the path always names it, so a call
 * naming none (a plain JS caller; TypeScript refuses it) is refused here, req.invalid.params on field
 * `root`, before any request.
 */
function rootOf(root: unknown, what: string): string {
  if (typeof root === 'string' && root !== '') return root;
  const message = `${what} names the root it goes to`;
  throw new ArborError({ code: 'req.invalid.params', reason: message, details: [{ field: 'root', code: 'required', message }], status: 0 });
}

export interface ModuleRequest {
  query?: Query;
  headers?: Record<string, string>;
  signal?: AbortSignal;
}

export class Arbor {
  readonly sessions: Sessions;
  /** the partition address: post to an app's partition, which reaches its running session or opens one */
  readonly partitions: Partitions;
  readonly modules: Modules;
  /** the artifacts module's routes: an app's named, versioned documents */
  readonly artifacts: Artifacts;
  /** an app's connections: the caller's status, a fresh authorize link, a revoke (docs/2026-11-10-design-connections.md §10 N2) */
  readonly connections: Connections;
  private readonly t: Transport;

  constructor(opts: ConnectOptions) {
    const policy: RetryPolicy = {
      attempts: opts.retry?.attempts ?? 3,
      minDelayMs: opts.retry?.minDelayMs ?? 250,
      maxDelayMs: opts.retry?.maxDelayMs ?? 2000,
      sleep: opts.sleep ?? defaultSleep,
    };
    this.t = new Transport(opts.url, opts.token, opts.fetch, policy);
    const reconnect: Reconnect = {
      attempts: opts.reconnect?.attempts ?? 8,
      minDelayMs: opts.reconnect?.minDelayMs ?? 250,
      maxDelayMs: opts.reconnect?.maxDelayMs ?? 8000,
    };
    this.sessions = new Sessions(this.t, opts.contract, { transport: this.t, sleep: opts.sleep ?? defaultSleep, reconnect });
    this.partitions = new Partitions(this.t, opts.contract, { transport: this.t, sleep: opts.sleep ?? defaultSleep, reconnect });
    this.modules = new Modules(this.t);
    this.artifacts = new Artifacts(this.modules);
    this.connections = new Connections(this.t);
  }

  /** The caller as the node knows them: subject, audience, scopes, and the partition claim when the token carries one. */
  me(opts: { signal?: AbortSignal } = {}): Promise<Me> {
    return this.t.json<Me>('GET', '/v1/me', { signal: opts.signal });
  }

  /** Redeems an invite code for a token (no credential needed: the code is one). */
  redeem(code: string, name?: string, opts: { signal?: AbortSignal } = {}): Promise<Redeemed> {
    return this.t.json<Redeemed>('POST', '/v1/auth/redeem', { json: { code, ...(name !== undefined ? { name } : {}) }, signal: opts.signal });
  }

  /** What the node offers: its features, how it authenticates, its modules. */
  capabilities(opts: { signal?: AbortSignal } = {}): Promise<Capabilities> {
    return this.t.json<Capabilities>('GET', '/v1/capabilities', { signal: opts.signal });
  }

  /**
   * The connections app declares (`uses.connections` of its latest release): each one's name, recipe,
   * holders in order, scopes and role, so a front end renders "connect Jira" before any call holds. No
   * holder is read: a session's `connections()` says where the caller stands, `connect()` starts one.
   */
  async declaredConnections(app: string, opts: { signal?: AbortSignal } = {}): Promise<DeclaredConnection[]> {
    const res = await this.t.json<{ connections?: DeclaredConnection[] }>('GET', `/v1/apps/${seg(app)}/connections/declared`, { signal: opts.signal });
    return (res.connections ?? []).map((c) => ({ name: c.name, provider: c.provider, as: c.as ?? [], scopes: c.scopes ?? [], ...(c.role ? { role: c.role } : {}) }));
  }
}

export class Sessions {
  constructor(
    private readonly t: Transport,
    private readonly contract: string | undefined,
    private readonly deps: ConstructorParameters<typeof Session>[1],
  ) {}

  /**
   * Opens a session of app as the caller, through an ingress (docs/2026-10-23-design-ingress.md §3.3), at the root
   * named (docs/2026-11-06-design-exposure.md D3): `ingress` defaults to latest, `root` to the first root the app
   * exposes. One request. The handle carries the ingress the session came through.
   */
  async open(app: string, opts: OpenOptions = {}): Promise<Session> {
    const body: Record<string, unknown> = {};
    if (opts.root !== undefined) body['root'] = opts.root;
    if (opts.inputs !== undefined) body['params'] = opts.inputs;
    if (opts.labels !== undefined) body['labels'] = opts.labels;
    if (opts.externalId !== undefined) body['external_id'] = opts.externalId;
    if (opts.budgetMicros !== undefined) body['budget_micros'] = opts.budgetMicros;
    if (opts.steps !== undefined) body['steps'] = opts.steps;
    const ingress = seg(opts.ingress ?? 'latest');
    const path = `/v1/apps/${seg(app)}/ingress/${ingress}/sessions`;
    // one key per call (or the caller's): a retry of an open whose reply was lost answers the first one's session
    return this.t.keyed({ key: opts.idempotencyKey, signal: opts.signal }, async (keyHeader) => {
      const res = await this.t.send('POST', path, {
        json: body, signal: opts.signal, headers: { ...keyHeader, ...(this.contract ? { [CONTRACT_HEADER]: this.contract } : {}) },
      });
      const c = (await res.json().catch((e: unknown) => { throw networkError(e); })) as CreatedWire;
      const creator = c.participants?.[0];
      return new Session({
        id: c.session_id, app: c.app, ...(c.external_id ? { externalId: c.external_id } : {}), roots: c.roots ?? {},
        ...(c.ingress ? { ingress: c.ingress } : {}),
        ...(creator ? { me: participantOf(creator) } : {}), ...(c.token ? { token: c.token } : {}),
        existing: res.status === 200, warnings: warningsOf(c.warnings),
      }, this.deps);
    });
  }

  /**
   * A handle on a session of app that exists (no request): as the caller, or with its own token. A
   * session's routes are under its app (/v1/apps/{app}/sessions/{id}/…): a session of another app
   * answers as one that does not exist (not_found.session).
   */
  get(app: string, id: string, opts: { token?: string } = {}): Session {
    return new Session({ id, app, ...(opts.token ? { token: opts.token } : {}) }, this.deps);
  }
}

/**
 * A post to a partition: the session it reached (opened says the post opened it), the partition and its
 * mode, the session it continues when it is a successor, and the message.
 */
export interface PartitionPosted {
  session: Session;
  opened: boolean;
  partition: string;
  mode?: PartitionMode;
  /** the session the reached one continues (docs/model.md §2.1 "The successor") */
  predecessor?: string;
  /** the participant the post seated: the caller had no seat in the running session and the root's open rule admitted them */
  joined?: Participant;
  /** the caller's own instance of an instanced root, by the root's mode; created when this post made it */
  instance?: { key: string; created: boolean };
  posted: Posted;
}

/**
 * The partition address (docs/model.md §2.1): a session is addressed by its id, and a partition is a
 * second address. Under one and once a post reaches the partition's running session or opens one; under
 * many every post opens a new session; under once, after its session ended, the post is refused
 * (`conflict.partition_closed`, naming it in the details).
 */
export class Partitions {
  constructor(
    private readonly t: Transport,
    private readonly contract: string | undefined,
    private readonly deps: ConstructorParameters<typeof Session>[1],
  ) {}

  /**
   * A user message to the partition's session through an ingress (docs/2026-10-23-design-ingress.md §3.5), to the root
   * named (docs/2026-11-06-design-exposure.md §3): its running one (`conflict.partition_root` when the running session's
   * revision has no such root), or one the post opens. `ingress` defaults to latest; `root` is required, as
   * the path always names it (a call naming none is `req.invalid.params` before any request).
   */
  async send(app: string, partition: string, text: string, opts: PartitionSendOptions): Promise<PartitionPosted> {
    const root = rootOf(opts?.root, 'a post to a partition');
    const body: Record<string, unknown> = { kind: 'user_msg', payload: opts.artifacts?.length ? { text, artifacts: opts.artifacts } : { text } };
    if (opts.inputs !== undefined) body['params'] = opts.inputs;
    if (opts.labels !== undefined) body['labels'] = opts.labels;
    if (opts.steps !== undefined) body['steps'] = opts.steps;
    const ingress = seg(opts.ingress ?? 'latest');
    const path = `/v1/apps/${seg(app)}/ingress/${ingress}/partitions/${seg(partition)}/roots/${seg(root)}/messages`;
    // one key per call (or the caller's): the node opens the session once and stores the message once for it
    return this.t.keyed({ key: opts.idempotencyKey, signal: opts.signal }, async (keyHeader) => {
      const res = await this.t.json<PartitionPostedWire>('POST', path, {
        json: body, signal: opts.signal, headers: { ...keyHeader, ...(this.contract ? { [CONTRACT_HEADER]: this.contract } : {}) },
      });
      const creator = res.joined ?? res.participants?.[0];
      const session = new Session({
        id: res.session_id, app: res.app, roots: res.roots ?? {}, ...(creator ? { me: participantOf(creator) } : {}),
        ...(res.ingress ? { ingress: res.ingress } : {}),
        ...(res.token ? { token: res.token } : {}), warnings: warningsOf(res.warnings),
      }, this.deps);
      return {
        session, opened: res.opened, partition: res.partition, ...(res.partition_mode ? { mode: res.partition_mode } : {}),
        ...(res.predecessor ? { predecessor: res.predecessor } : {}),
        ...(res.joined ? { joined: participantOf(res.joined) } : {}),
        ...(res.instance ? { instance: { key: res.instance.key, created: res.instance.created } } : {}),
        posted: { messageId: res.message_id, seq: res.seq, to: res.agent_id ?? '', ...(res.repeated ? { repeated: true } : {}) },
      };
    });
  }

  /** The partition's mode, its running session and its counts (an operator's, or a caller's in it). */
  async get(app: string, partition: string, opts: { signal?: AbortSignal } = {}): Promise<PartitionState> {
    const s = await this.t.json<PartitionStateWire>('GET', `/v1/apps/${seg(app)}/partitions/${seg(partition)}`, { signal: opts.signal });
    return {
      app: s.app, partition: s.partition, mode: s.mode, ...(s.running_session ? { runningSession: s.running_session } : {}),
      ...(s.running_revision ? { runningRevision: s.running_revision } : {}), ...(s.roots?.length ? { roots: s.roots } : {}),
      sessions: s.sessions, ended: s.ended,
    };
  }
}

/**
 * The node's callback a provider sends the browser to after an authorize (public): what an admin registers at
 * the provider, after the node's public URL. The client never calls it; the provider does.
 */
export const CONNECTIONS_CALLBACK_PATH = '/v1/connections/callback';

/** Whose connection: the caller's own (the default), the app's (an operator's), or a session's partition's. */
export type ConnectionHolderKind = 'participant' | 'app' | 'partition';

/** A holder's connections of an app, by name. */
export interface ConnectionsList {
  app: string;
  holder: string;
  connections: ConnectionStatus[];
}

/** A fresh authorize link: open `url`; the node's callback answers `302` to `return_to`. Valid until `expiresAt`. */
export interface ConnectionAuthorize {
  url: string;
  state: string;
  expiresAt: string;
}

/** What a revoke did: whether the provider was told too. */
export interface ConnectionRevoked {
  name: string;
  holder: string;
  atProvider: boolean;
}

/** Which holder a call is about: the holder kind (the caller's own by default) and, for a partition's, the session. */
export interface ConnectionHolderOptions {
  holder?: ConnectionHolderKind;
  session?: string;
  signal?: AbortSignal;
}

/**
 * An app's connections (docs/2026-11-10-design-connections.md §4, §10 N2): a holder's status, a fresh
 * authorize link, a revoke. The caller's own by default; `holder: 'app'` is an operator's.
 */
export class Connections {
  constructor(private readonly t: Transport) {}

  /** The declared connections the holder holds, with whether each is connected (never a token). */
  async list(app: string, opts: ConnectionHolderOptions = {}): Promise<ConnectionsList> {
    const w = await this.t.json<{ app: string; holder: string; connections?: ConnectionStatusWire[] | null }>('GET', `/v1/apps/${seg(app)}/connections`, {
      query: { holder: opts.holder, session: opts.session }, signal: opts.signal,
    });
    return {
      app: w.app, holder: w.holder,
      connections: (w.connections ?? []).map((c) => ({
        name: c.name, provider: c.provider, holder: c.holder, connected: c.connected, scopes: c.scopes ?? [],
        ...(c.obtained_at ? { obtainedAt: c.obtained_at } : {}), ...(c.expires_at ? { expiresAt: c.expires_at } : {}), expired: c.expired, ...(c.refresh !== undefined ? { refresh: c.refresh } : {}),
      })),
    };
  }

  /** A fresh authorize link for the connection; `returnTo` (absolute) is where the callback sends the browser back. */
  async authorize(app: string, name: string, returnTo: string, opts: ConnectionHolderOptions = {}): Promise<ConnectionAuthorize> {
    const body: Record<string, unknown> = { return_to: returnTo };
    if (opts.holder !== undefined) body['holder'] = opts.holder;
    if (opts.session !== undefined) body['session'] = opts.session;
    const w = await this.t.json<{ url: string; state: string; expires_at: string }>('POST', `/v1/apps/${seg(app)}/connections/${seg(name)}/authorize`, { json: body, signal: opts.signal });
    return { url: w.url, state: w.state, expiresAt: w.expires_at };
  }

  /** Forgets the holder's tokens for the connection (and tells the provider where its recipe can). */
  async revoke(app: string, name: string, opts: ConnectionHolderOptions = {}): Promise<ConnectionRevoked> {
    const w = await this.t.json<{ name: string; holder: string; at_provider: boolean }>('DELETE', `/v1/apps/${seg(app)}/connections/${seg(name)}`, {
      query: { holder: opts.holder, session: opts.session }, signal: opts.signal,
    });
    return { name: w.name, holder: w.holder, atProvider: w.at_provider };
  }
}

/** An app's resource-module routes: /v1/apps/{app}/m/{module}/{path}, answered as JSON. */
export class Modules {
  constructor(private readonly t: Transport) {}

  private path(app: string, module: string, path: string): string {
    return `/v1/apps/${seg(app)}/m/${seg(module)}/${path.replace(/^\/+/, '')}`;
  }

  get<T = unknown>(app: string, module: string, path: string, req: ModuleRequest = {}): Promise<T> {
    return this.t.json<T>('GET', this.path(app, module, path), req);
  }

  post<T = unknown>(app: string, module: string, path: string, body?: unknown, req: ModuleRequest = {}): Promise<T> {
    return this.t.json<T>('POST', this.path(app, module, path), { ...req, json: body ?? {} });
  }

  put<T = unknown>(app: string, module: string, path: string, body?: unknown, req: ModuleRequest = {}): Promise<T> {
    return this.t.json<T>('PUT', this.path(app, module, path), { ...req, json: body ?? {} });
  }

  patch<T = unknown>(app: string, module: string, path: string, body?: unknown, req: ModuleRequest = {}): Promise<T> {
    return this.t.json<T>('PATCH', this.path(app, module, path), { ...req, json: body ?? {} });
  }

  delete<T = unknown>(app: string, module: string, path: string, req: ModuleRequest = {}): Promise<T> {
    return this.t.json<T>('DELETE', this.path(app, module, path), req);
  }

  /** @internal a write under a key, repeated while its outcome is unknown (src/keyed.ts) */
  keyed<T>(opts: { key?: string; signal?: AbortSignal }, attempt: (headers: Record<string, string>) => Promise<T>): Promise<T> {
    return this.t.keyed(opts, attempt);
  }

  /** @internal a raw-bodied request (a text artifact's content) */
  send<T>(method: string, app: string, module: string, path: string, req: ModuleRequest & { body: string; contentType: string }): Promise<T> {
    return this.t.json<T>(method, this.path(app, module, path), req);
  }
}

export interface WriteOptions extends ScopeOptions {
  /** the version last read (0: the name must be new) */
  ifMatch?: number;
  /**
   * The write's key (one per call is minted when none is given): a write repeated with the same key stores
   * nothing, and the client repeats a write whose outcome it cannot tell under it (ArborError.retry).
   */
  idempotencyKey?: string;
  /** a string's media type (text/markdown, text/plain); any other content is sent as JSON */
  contentType?: string;
  /** the instance scope to write, when the caller may name one */
  scope?: string;
}

const scopeQuery = (o: ScopeOptions): Query => ({ session: o.session, partition: o.partition });

/** The artifacts module's routes (/v1/apps/{app}/m/artifacts/…): named, versioned documents. */
export class Artifacts {
  constructor(private readonly m: Modules) {}

  async list(app: string, opts: ScopeOptions & { kind?: string; prefix?: string; mine?: boolean } = {}): Promise<ArtifactVersion[]> {
    const res = await this.m.get<{ items: ArtifactVersion[] }>(app, 'artifacts', 'items', {
      query: { ...scopeQuery(opts), kind: opts.kind, prefix: opts.prefix, mine: opts.mine ? true : undefined }, signal: opts.signal,
    });
    return res.items ?? [];
  }

  get(app: string, kind: string, name: string, opts: ScopeOptions & { version?: number; scope?: string } = {}): Promise<{ artifact: ArtifactVersion; content?: unknown }> {
    return this.m.get(app, 'artifacts', `items/${seg(kind)}/${seg(name)}`, {
      query: { ...scopeQuery(opts), version: opts.version, scope: opts.scope }, signal: opts.signal,
    });
  }

  async versions(app: string, kind: string, name: string, opts: ScopeOptions & { scope?: string } = {}): Promise<ArtifactVersion[]> {
    const res = await this.m.get<{ versions: ArtifactVersion[] }>(app, 'artifacts', `items/${seg(kind)}/${seg(name)}/versions`, {
      query: { ...scopeQuery(opts), scope: opts.scope }, signal: opts.signal,
    });
    return res.versions ?? [];
  }

  /** Writes the whole content: a string with its contentType, anything else as JSON. */
  write(app: string, kind: string, name: string, content: unknown, opts: WriteOptions = {}): Promise<ArtifactWrite> {
    const path = `items/${seg(kind)}/${seg(name)}`;
    return this.keyed(opts, (req) => {
      if (typeof content === 'string' && opts.contentType) {
        return this.m.send<ArtifactWrite>('PUT', app, 'artifacts', path, { ...req, body: content, contentType: opts.contentType });
      }
      return this.m.put<ArtifactWrite>(app, 'artifacts', path, content, req);
    });
  }

  /** A JSON merge patch on a structured artifact. */
  patch(app: string, kind: string, name: string, patch: unknown, opts: WriteOptions = {}): Promise<ArtifactWrite> {
    return this.keyed(opts, (req) => this.m.patch<ArtifactWrite>(app, 'artifacts', `items/${seg(kind)}/${seg(name)}`, patch, req));
  }

  /** Deletes the artifact (its history is kept). */
  delete(app: string, kind: string, name: string, opts: WriteOptions = {}): Promise<ArtifactWrite> {
    return this.keyed(opts, (req) => this.m.delete<ArtifactWrite>(app, 'artifacts', `items/${seg(kind)}/${seg(name)}`, req));
  }

  async search(app: string, q: string, opts: ScopeOptions & { kinds?: string[]; limit?: number } = {}): Promise<SearchHit[]> {
    const res = await this.m.get<{ results: SearchHit[] }>(app, 'artifacts', 'search', {
      query: { ...scopeQuery(opts), q, kinds: opts.kinds?.length ? opts.kinds.join(',') : undefined, limit: opts.limit }, signal: opts.signal,
    });
    return res.results ?? [];
  }

  /** A write under one key per call, repeated while its outcome is unknown (src/keyed.ts). */
  private keyed<T>(opts: WriteOptions, run: (req: ModuleRequest) => Promise<T>): Promise<T> {
    return this.m.keyed({ key: opts.idempotencyKey, signal: opts.signal }, (keyHeader) => {
      const headers: Record<string, string> = { ...keyHeader };
      if (opts.ifMatch !== undefined) headers['If-Match'] = `"${opts.ifMatch}"`;
      return run({ query: { ...scopeQuery(opts), scope: opts.scope }, headers, signal: opts.signal });
    });
  }
}

/** A client of the node at url, as the caller the token names (anonymous without one). */
export function connect(opts: ConnectOptions): Arbor {
  return new Arbor(opts);
}
