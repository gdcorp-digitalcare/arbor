// A session as a participant holds it: send to its roots, follow what they
// send out, answer the calls waiting on you, run client tools, emit client
// events, manage participants, store and read artifacts, close it.

import { ArborError } from './errors.js';
import { seg, type Transport } from './http.js';
import { follow, followLedger, type FollowHost, type Reconnect } from './follow.js';
import type {
  Answer, Answered, MessageRead, ConnectionAuthorization, ConnectionStatus, FollowOptions, Frame, LedgerFollowOptions, LedgerFrame, OutboxPage, Participant, Posted, RootTarget, SessionView, StoredArtifact, ToolHandler, WaitingCall, Warning,
} from './types.js';
import {
  callOf, connectionStatusOf, entryOf, participantOf, rootTargetOf, sessionViewOf, type ActorWire, type CallWire, type EntryWire, type MessageWire, type ParticipantWire, type PostedWire,
  type ConnectionStatusWire, type RootWire, type SessionWire,
} from './wire.js';

/** Where a message goes: a root by name (the entry when neither is given), or an actor by its id. */
export interface Addressed {
  /** a root by name: an instanced root's is the caller's own instance, opened by its first message */
  root?: string;
  /** an actor by its id, as the session read lists it (an exposed root, another instance row) */
  to?: string;
  /**
   * The post's Idempotency-Key: one is minted per call when none is given. A post whose reply is lost is
   * repeated under it (a send, or a client event, lands once), and the node answers the repeat with the first
   * message, `repeated: true`. The same key with another body is `conflict.idempotency_key`.
   */
  idempotencyKey?: string;
  signal?: AbortSignal;
}

export interface SessionInit {
  id: string;
  /** the app the session runs: every session route is under it (/v1/apps/{app}/sessions/{id}/…) */
  app: string;
  externalId?: string;
  ingress?: string;
  roots?: Record<string, string>;
  me?: Participant;
  token?: string;
  existing?: boolean;
  warnings?: Warning[];
}

/** What a session handle shares with its client. */
export interface SessionDeps {
  /** the caller's own transport */
  transport: Transport;
  sleep: (ms: number, signal: AbortSignal) => Promise<void>;
  reconnect: Reconnect;
}

/** The session's console views the node serves (GET /v1/apps/{app}/sessions/{id}/view/{name}). */
export type SessionViewName = 'overview' | 'topology';

const postedOf = (p: PostedWire): Posted => ({ messageId: p.message_id, seq: p.seq, to: p.agent_id ?? '', ...(p.repeated ? { repeated: true } : {}) });

export class Session {
  readonly id: string;
  /** the app the session runs: its routes are under it (/v1/apps/{app}/sessions/{id}/…) */
  readonly app: string;
  /** the external id the open was given; kept for the opener, operators and read-all services only (the node serves it to no other participant) */
  readonly externalId?: string;
  /** the ingress the session was opened through, when the handle opened it (docs/2026-10-23-design-ingress.md §3.3) */
  readonly ingress?: string;
  /** the session token minted for an anonymous creator: this handle sends as it */
  readonly token?: string;
  /** the participant the caller joined as when it opened the session */
  readonly me?: Participant;
  /** true when the open answered a session the externalId named already */
  readonly existing: boolean;
  /** what the node said on open and did not refuse (a contract_drift) */
  readonly warnings: Warning[];
  /** client tools: answered while follow() runs */
  readonly tools: ClientTools;
  /** client events: messages of the app's own kinds, to a root */
  readonly events: ClientEvents;
  readonly participants: Participants;
  /** the session's stored artifacts (blobs by ref) */
  readonly artifacts: SessionArtifacts;

  private rootIds: Record<string, string>;
  private entryName?: string;
  private readonly heldBy = new Map<string, string>(); // call id -> the actor holding it
  private readonly answered = new Set<string>();
  private readonly t: Transport;
  private readonly deps: SessionDeps;

  constructor(init: SessionInit, deps: SessionDeps) {
    this.id = init.id;
    this.app = init.app;
    if (init.externalId) this.externalId = init.externalId;
    if (init.ingress) this.ingress = init.ingress;
    if (init.token) this.token = init.token;
    if (init.me) this.me = init.me;
    this.existing = init.existing ?? false;
    this.warnings = init.warnings ?? [];
    this.rootIds = { ...(init.roots ?? {}) };
    this.deps = deps;
    this.t = init.token ? deps.transport.withToken(init.token) : deps.transport;
    this.tools = new ClientTools();
    this.events = new ClientEvents(this);
    this.participants = new Participants(this.t, deps.transport, this.app, this.id, this.token);
    this.artifacts = new SessionArtifacts(this.t, this.app, this.id);
  }

  /**
   * The caller's connections in this session (`GET /v1/apps/{app}/connections?session=`): each
   * connection the app declares that a participant holds, as the caller's own stands (connected, the
   * scopes granted, expiry, whether expired, whether a refresh token is held). Never a token.
   */
  async connections(opts: { signal?: AbortSignal } = {}): Promise<ConnectionStatus[]> {
    const app = this.app;
    const res = await this.t.json<{ connections?: ConnectionStatusWire[] }>('GET', `/v1/apps/${seg(app)}/connections`, {
      query: { session: this.id }, signal: opts.signal,
    });
    return (res.connections ?? []).map(connectionStatusOf);
  }

  /**
   * Starts the caller's authorization of a declared connection from this session
   * (`POST /v1/apps/{app}/connections/{name}/authorize`): the provider's URL to send the person to,
   * good once for ten minutes. The provider sends the browser to the node's callback, which stores the
   * token and answers any call held for it, then to `returnTo` (an absolute URL) when given.
   */
  async connect(name: string, opts: { returnTo?: string; signal?: AbortSignal } = {}): Promise<ConnectionAuthorization> {
    const app = this.app;
    const body: Record<string, unknown> = { session: this.id };
    if (opts.returnTo !== undefined) body['return_to'] = opts.returnTo;
    const res = await this.t.json<{ url: string; expires_at: string }>('POST', `/v1/apps/${seg(app)}/connections/${seg(name)}/authorize`, {
      json: body, signal: opts.signal,
    });
    return { url: res.url, expiresAt: res.expires_at };
  }

  /** The singleton roots' ids by name, as last read. */
  get roots(): Record<string, string> {
    return { ...this.rootIds };
  }

  /** The session as the caller reads it: status, roots, participants, roles, the actors it may see, what the caller may do. */
  async describe(opts: { signal?: AbortSignal } = {}): Promise<SessionView> {
    const res = await this.t.json<{ session: SessionWire; agents?: ActorWire[] }>('GET', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}`, { signal: opts.signal });
    const view = sessionViewOf(res.session, res.agents ?? []);
    this.rootIds = { ...view.roots };
    this.entryName = view.entry ?? '';
    return view;
  }

  /**
   * A console page's view of the session as the node composes it (docs/console-handoff.md
   * "Console views of 2026-11-09"): `overview` (the head, labels, needs-me, participants, the
   * mini topology, the activity tail) or `topology` (the tree, its edges and flows). The body is
   * the node's own, snake_case and unmapped (a page maps it to its shape); a ledger reader (an
   * operator, a role granted ledger.read) sees the spend and steps a participant does not.
   */
  async view(name: SessionViewName, opts: { signal?: AbortSignal } = {}): Promise<unknown> {
    const path = name === 'overview' ? `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/view/overview` : `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/view/topology`;
    return this.t.json<unknown>('GET', path, { signal: opts.signal });
  }

  /**
   * The actor's page as the node composes it (`GET /v1/apps/{app}/sessions/{id}/view/topology/actors/{name}`,
   * docs/console-handoff.md "Console views, third pass"): the actor as the tree's row and what only
   * its page shows, by its id or its display name, with every actor's name by id (`names`). The
   * node's own body, unmapped; the journal's parts (its spend series, inbox and outbox, state,
   * claim, ledger, and who it sent to and heard from: `correspondents`) are a ledger reader's.
   */
  async actorView(name: string, opts: { signal?: AbortSignal } = {}): Promise<unknown> {
    return this.t.json<unknown>('GET', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/view/topology/actors/${seg(name)}`, { signal: opts.signal });
  }

  /**
   * A user message: to the entry root, to the root named, or to the actor `to` names. `artifacts`
   * names the session's stored artifacts it references (refs `artifacts.put` returned); the node
   * refuses a ref the caller may not read (`not_found.artifact`).
   */
  async send(text: string, opts: Addressed & { artifacts?: string[] } = {}): Promise<Posted> {
    const { artifacts, ...where } = opts;
    return this.post(where, 'user_msg', artifacts?.length ? { text, artifacts } : { text });
  }

  /** @internal a message of kind to a root (the entry when none is named) or an actor */
  async post(where: Addressed, kind: string, payload: Record<string, unknown>): Promise<Posted> {
    const { signal } = where;
    const path = where.to !== undefined
      ? `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/agents/${seg(where.to)}/messages`
      : `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/roots/${seg(where.root ?? (await this.entry()))}/messages`;
    return this.t.keyed({ key: where.idempotencyKey, signal }, async (headers) => {
      const res = await this.t.json<PostedWire>('POST', path, { json: { kind, payload }, signal, headers });
      return postedOf(res);
    });
  }

  /**
   * A message the caller sent (an operator reads any), by the id its post answered with
   * (`GET /v1/apps/{app}/sessions/{id}/messages/{mid}`): where it went, and `consumedPos`, the position
   * of the step that consumed it (undefined until a turn has). `to` asks for it as one sent to that
   * actor (`not_found.message` otherwise). The reply to a message is the root's first final reply
   * past `consumedPos`, never an earlier turn's. Anyone else is refused (`auth.forbidden`).
   */
  async message(id: string, opts: { to?: string; signal?: AbortSignal } = {}): Promise<MessageRead> {
    const path = `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/messages/${seg(id)}`;
    const m = await this.t.json<MessageWire>('GET', opts.to !== undefined ? `${path}?agent=${encodeURIComponent(opts.to)}` : path, { signal: opts.signal });
    return {
      messageId: m.message_id, seq: m.seq, to: m.agent_id, kind: m.kind, at: m.at,
      ...(m.consumed_pos ? { consumedPos: m.consumed_pos } : {}), ...(m.withdrawn ? { withdrawn: true } : {}),
    };
  }

  /** The row the caller reaches by a root's name (an instanced root's: its own); undefined while it has none yet. */
  async root(name: string, opts: { signal?: AbortSignal } = {}): Promise<RootTarget | undefined> {
    try {
      return rootTargetOf(await this.t.json<RootWire>('GET', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/roots/${seg(name)}`, { signal: opts.signal }));
    } catch (e) {
      if (e instanceof ArborError && e.hasCode('not_found.instance')) return undefined;
      throw e;
    }
  }

  private async entry(): Promise<string> {
    const names = Object.keys(this.rootIds);
    if (names.length === 1) return names[0] as string;
    if (this.entryName === undefined) await this.describe();
    if (!this.entryName) throw new ArborError({ code: 'client.no_entry', reason: 'the session names no entry root: send to a root by name' });
    return this.entryName;
  }

  /**
   * Answers a waiting call: a client tool's {result} or {error}, or an
   * approval's {approved, note}. `from` names the actor holding it when the
   * caller knows it from elsewhere; otherwise the calls the caller saw, or
   * may answer, say.
   */
  async answer(callId: string, answer: Answer, opts: { from?: string; signal?: AbortSignal } = {}): Promise<Answered> {
    if (opts.from) return this.answerAt(opts.from, callId, answer, opts.signal);
    let holder = this.heldBy.get(callId);
    if (holder === undefined) {
      await this.calls(opts);
      holder = this.heldBy.get(callId);
    }
    if (holder === undefined) throw new ArborError({ code: 'client.unknown_call', reason: `no call ${callId} waits on you in this session` });
    return this.answerAt(holder, callId, answer, opts.signal);
  }

  private async answerAt(holder: string, callId: string, answer: Answer, signal?: AbortSignal): Promise<Answered> {
    const body: Record<string, unknown> = {};
    if ('result' in answer) body['result'] = answer.result ?? null;
    if ('error' in answer) body['error'] = answer.error;
    if ('approved' in answer) body['approved'] = answer.approved;
    if ('note' in answer && answer.note !== undefined) body['note'] = answer.note;
    if ('token' in answer && answer.token !== undefined) body['token'] = answer.token;
    const res = await this.t.json<{ message_id: string; seq: number }>('POST', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/agents/${seg(holder)}/calls/${seg(callId)}`, { json: body, signal });
    return { messageId: res.message_id, seq: res.seq };
  }

  /** The calls waiting on the caller now (a client that reconnects finds what waits on it). */
  async calls(opts: { signal?: AbortSignal } = {}): Promise<WaitingCall[]> {
    const res = await this.t.json<{ calls: CallWire[] }>('GET', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/calls`, { signal: opts.signal });
    const out = (res.calls ?? []).map((c) => callOf(c, this.names));
    for (const c of out) this.heldBy.set(c.callId, c.from);
    return out;
  }

  /** One page of the outbox: what the caller may read of the session, from a position. */
  async outbox(opts: { after?: number; limit?: number; signal?: AbortSignal } = {}): Promise<OutboxPage> {
    const res = await this.t.json<{ entries: EntryWire[]; next: { after: number }; more: boolean }>('GET', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/outbox`, {
      query: { after: opts.after, limit: opts.limit }, signal: opts.signal,
    });
    return { entries: (res.entries ?? []).map((e) => entryOf(e, this.names)), next: res.next?.after ?? opts.after ?? 0, more: !!res.more };
  }

  /**
   * What the session sends out, as it happens: the whole outbox (from its
   * start, or `from`), or one root's tail. Neither has an end of its own:
   * a stream that ends, cleanly or dropped, is resumed where it was, with a
   * backoff. It ends when the signal aborts or the loop breaks off, and
   * throws on a refusal (the session gone, the grant lost) or after its
   * reconnect attempts in a row with nothing delivered. Client tools
   * registered on `tools` are answered while it runs.
   */
  follow(opts: FollowOptions = {}): AsyncGenerator<Frame, void, undefined> {
    return follow(this.followHost(), opts);
  }

  private followHost(): FollowHost {
    return {
      app: this.app, id: this.id, transport: this.t, sleep: this.deps.sleep, reconnect: this.deps.reconnect, names: this.names,
      seen: (call) => { if (call.from) this.heldBy.set(call.callId, call.from); },
      answer: (call) => this.autoAnswer(call),
    };
  }

  /**
   * The session's ledger as it happens, for a caller who reads it (an operator, a role granted
   * `ledger.read`; anyone else's follow throws `auth.forbidden`): the session and actor rows when
   * they change, every ledger row and committed step, and the live text of exposed actors. Ends and
   * resumes as `follow()` does, from the last ledger row it saw.
   */
  followLedger(opts: LedgerFollowOptions = {}): AsyncGenerator<LedgerFrame, void, undefined> {
    return followLedger(this.followHost(), opts);
  }

  private autoAnswer(call: WaitingCall): Promise<void> | undefined {
    if (call.reason !== 'client' || call.arguments === undefined || !call.from) return undefined;
    const handler = this.tools.handler(call.tool);
    if (!handler || this.answered.has(call.callId)) return undefined;
    this.answered.add(call.callId);
    return (async () => {
      let answer: Answer;
      try {
        answer = { result: await handler(call.arguments, call) };
      } catch (e) {
        answer = { error: e instanceof Error ? e.message : String(e) };
      }
      await this.answerAt(call.from, call.callId, answer);
    })();
  }

  /** Ends the session as the caller (it must hold the grant to). */
  async close(opts: { signal?: AbortSignal } = {}): Promise<{ terminated: number }> {
    return this.t.json<{ terminated: number }>('DELETE', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}`, { signal: opts.signal });
  }

  private readonly names = (id: string | undefined): string | undefined => {
    if (!id) return undefined;
    for (const [name, rid] of Object.entries(this.rootIds)) if (rid === id) return name;
    return undefined;
  };
}

/** Client tools: a handler per tool name, run when a call to it waits on the caller. */
export class ClientTools {
  private readonly handlers = new Map<string, ToolHandler>();

  /** Registers the handler for a tool; returns its removal. */
  on(tool: string, handler: ToolHandler): () => void {
    this.handlers.set(tool, handler);
    return () => { if (this.handlers.get(tool) === handler) this.handlers.delete(tool); };
  }

  off(tool: string): void {
    this.handlers.delete(tool);
  }

  /** @internal */
  handler(tool: string): ToolHandler | undefined {
    return this.handlers.get(tool);
  }
}

/** Client events: a client_event whose subtype is the event's name. */
export class ClientEvents {
  constructor(private readonly session: Session) {}

  /** Emits name with data's fields to a root (the entry unless named) or an actor. */
  emit(name: string, data: Record<string, unknown> = {}, opts: Addressed = {}): Promise<Posted> {
    return this.session.post(opts, 'client_event', { ...data, subtype: name });
  }
}

export interface JoinRequest {
  role: string;
  /** invite this subject (needs the grant); the caller joins itself when absent */
  subject?: string;
  audience?: string;
  name?: string;
}

export class Participants {
  constructor(
    private readonly t: Transport,
    private readonly caller: Transport,
    private readonly app: string,
    private readonly id: string,
    private readonly sessionToken: string | undefined,
  ) {}

  async list(opts: { signal?: AbortSignal } = {}): Promise<Participant[]> {
    const res = await this.t.json<{ participants: ParticipantWire[] }>('GET', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/participants`, { signal: opts.signal });
    return (res.participants ?? []).map(participantOf);
  }

  async join(req: JoinRequest, opts: { signal?: AbortSignal } = {}): Promise<Participant> {
    const res = await this.t.json<{ participant: ParticipantWire }>('POST', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/participants`, { json: req, signal: opts.signal });
    return participantOf(res.participant);
  }

  async leave(participantId: string, opts: { signal?: AbortSignal } = {}): Promise<Participant> {
    const res = await this.t.json<{ participant: ParticipantWire }>('DELETE', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/participants/${seg(participantId)}`, { signal: opts.signal });
    return participantOf(res.participant);
  }

  /**
   * An anonymous participant signed in: the caller's own credential
   * identifies them, proving the participant by its session token (this
   * handle's, unless given); or a grant holder names the subject.
   */
  async identify(participantId: string, req: { subject?: string; audience?: string; sessionToken?: string } = {}, opts: { signal?: AbortSignal } = {}): Promise<Participant> {
    const { sessionToken = this.sessionToken, ...body } = req;
    const res = await this.caller.json<{ participant: ParticipantWire }>('POST', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/participants/${seg(participantId)}/identify`, {
      json: body, signal: opts.signal, ...(sessionToken ? { headers: { 'X-Arbor-Session-Token': sessionToken } } : {}),
    });
    return participantOf(res.participant);
  }
}

/** A session's stored artifacts: bytes in, a content-addressed ref out. */
export class SessionArtifacts {
  constructor(private readonly t: Transport, private readonly app: string, private readonly id: string) {}

  async put(data: string | Uint8Array | ArrayBuffer | Blob, opts: { mime: string; signal?: AbortSignal }): Promise<StoredArtifact> {
    return this.t.json<StoredArtifact>('POST', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/artifacts`, { body: data, contentType: opts.mime, signal: opts.signal });
  }

  async get(ref: string, opts: { signal?: AbortSignal } = {}): Promise<{ mime: string; data: Uint8Array }> {
    const res = await this.t.send('GET', `/v1/apps/${seg(this.app)}/sessions/${seg(this.id)}/artifacts/${seg(ref)}`, { accept: '*/*', signal: opts.signal });
    return { mime: res.headers.get('Content-Type') ?? '', data: new Uint8Array(await res.arrayBuffer()) };
  }
}
