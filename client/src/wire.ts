// The node's wire shapes (httpapi, snake_case) and their reading into the
// client's own. Only what a participant reads is read; anything else the
// node sends (an operator's fields) is dropped here.

import type { ErrorDetail } from './errors.js';
import type {
  Actor, CallerView, ConnectionHolder, ConnectionStatus, Frame, LedgerEntry, LedgerFrame, OutboxEntry, Participant, Role, RootInstance, RootTarget, SessionView, WaitingCall, Warning,
} from './types.js';

export interface ParticipantWire {
  id: string;
  role: string;
  subject: string;
  audience: string;
  name?: string;
  joined_at: string;
  left_at?: string;
}

export interface CreatedWire {
  session_id: string;
  external_id?: string;
  app: string;
  ingress?: string;
  roots?: Record<string, string>;
  token?: string;
  participants?: ParticipantWire[];
  warnings?: { code: string; reason: string; details?: ErrorDetail[] }[];
}

export interface SessionWire {
  id: string;
  app: string;
  status: string;
  external_id?: string;
  entry_agent?: string;
  labels?: Record<string, string>;
  created_at: string;
  closed_at?: string;
  roots?: Record<string, string>;
  instances?: Record<string, { key: string; agent_id: string; status: string }[]>;
  participants?: ParticipantWire[];
  me?: {
    participant?: { id: string; role: string } | null; may?: { post?: boolean; tail?: boolean; grant?: boolean }; join?: { role: string; how: string }[];
    instances?: Record<string, string>;
  };
  roles?: Record<string, { max: number; principal?: boolean; join: string; admits?: Role['admits'] }>;
  partition?: string;
  partition_mode?: string;
  successor?: string;
  predecessor?: string;
}

/** A post to a partition's answer (httpapi partitionPostResponse). */
export interface PartitionPostedWire extends PostedWire {
  session_id: string;
  opened: boolean;
  app: string;
  ingress?: string;
  partition: string;
  partition_mode?: string;
  predecessor?: string;
  roots?: Record<string, string>;
  token?: string;
  participants?: ParticipantWire[];
  warnings?: CreatedWire['warnings'];
  /** the participant the post seated in the running session (the root's open rule admitted the caller) */
  joined?: ParticipantWire;
  /** the caller's own instance of an instanced root the post reached; absent for a singleton root */
  instance?: { key: string; created: boolean };
}

/** GET /v1/apps/{app}/partitions/{key} (usecase.PartitionState). */
export interface PartitionStateWire {
  app: string;
  partition: string;
  mode: string;
  running_session?: string;
  running_revision?: number;
  roots?: string[];
  sessions: number;
  ended: number;
}

/** An actor row of the session read (httpapi agentJSON); an operator's fields (spend, lease, epoch) are not read. */
export interface ActorWire {
  id: string;
  parent_id?: string;
  definition?: string;
  definition_urn: string;
  name?: string;
  instance_key?: string;
  status: string;
  phase?: string;
  modules?: string[];
  summary?: string;
  projection?: unknown;
  created_at: string;
  closed_at?: string;
}

export interface RootWire {
  name: string;
  instance: string;
  key?: string;
  agent: ActorWire;
}

export interface CallWire {
  agent_id?: string;
  call_id: string;
  tool: string;
  reason: string;
  arguments?: unknown;
  prompt?: string;
  interrupted?: boolean;
  to?: { participant?: string; role?: string; operators?: boolean };
  params?: unknown;
  correlation?: string;
  requested_at?: string;
  expires_at?: string;
}

export interface EntryWire {
  pos: number;
  entry: string;
  agent?: string;
  kind: string;
  payload: unknown;
  for?: string;
  at: string;
  speaker?: { participant: string; role: string };
  /** a posted entry's message id (what `GET …/messages/{id}` reads it by) */
  message_id?: string;
}

/** A message as `GET …/messages/{id}` answers it. */
export interface MessageWire {
  message_id: string;
  seq: number;
  agent_id: string;
  kind: string;
  at: string;
  /** the position of the step that consumed it; absent until a turn has */
  consumed_pos?: number;
  withdrawn?: boolean;
}

export interface PostedWire {
  message_id: string;
  seq: number;
  agent_id?: string;
  /** a keyed post the node had stored already */
  repeated?: boolean;
}

/** A root's name by its id. */
export type RootNames = (id: string | undefined) => string | undefined;

export function participantOf(p: ParticipantWire): Participant {
  return {
    id: p.id, role: p.role, subject: p.subject, audience: p.audience,
    ...(p.name ? { name: p.name } : {}), joinedAt: p.joined_at, ...(p.left_at ? { leftAt: p.left_at } : {}),
  };
}

export function warningsOf(ws: CreatedWire['warnings']): Warning[] {
  return (ws ?? []).map((w) => ({ code: w.code, reason: w.reason, details: w.details ?? [] }));
}

/** The definition's agent name off its URN (`urn:whisper:1` → `whisper`) when the row names none. */
const definitionOf = (a: ActorWire): string => {
  if (a.definition) return a.definition;
  const p = a.definition_urn.split(':');
  return p.length === 3 ? (p[1] as string) : a.definition_urn;
};

export function actorOf(a: ActorWire): Actor {
  return {
    id: a.id, ...(a.parent_id ? { parentId: a.parent_id } : {}), definition: definitionOf(a), definitionUrn: a.definition_urn,
    ...(a.name ? { name: a.name } : {}), ...(a.instance_key ? { instanceKey: a.instance_key } : {}), status: a.status,
    ...(a.phase ? { phase: a.phase } : {}), modules: a.modules ?? [], ...(a.summary ? { summary: a.summary } : {}),
    ...(a.projection !== undefined ? { projection: a.projection } : {}), createdAt: a.created_at, ...(a.closed_at ? { closedAt: a.closed_at } : {}),
  };
}

export function rootTargetOf(r: RootWire): RootTarget {
  return { name: r.name, instance: r.instance, ...(r.key ? { key: r.key } : {}), actor: actorOf(r.agent) };
}

/** The label a session is stamped with: the ingress it was opened through (docs/2026-10-23-design-ingress.md §3.3). */
export const LABEL_INGRESS = 'arbor.ingress';

export function sessionViewOf(s: SessionWire, actors: ActorWire[] = []): SessionView {
  const roots = s.roots ?? {};
  const entry = Object.entries(roots).find(([, id]) => id === s.entry_agent)?.[0];
  const instances: Record<string, RootInstance[]> = {};
  for (const [name, rows] of Object.entries(s.instances ?? {})) instances[name] = rows.map((r) => ({ key: r.key, id: r.agent_id, status: r.status }));
  const me: CallerView = {
    ...(s.me?.participant ? { participant: { id: s.me.participant.id, role: s.me.participant.role } } : {}),
    may: { post: !!s.me?.may?.post, tail: !!s.me?.may?.tail, grant: !!s.me?.may?.grant },
    join: (s.me?.join ?? []).map((j) => ({ role: j.role, how: j.how })),
    instances: { ...(s.me?.instances ?? {}) },
  };
  const roles: Record<string, Role> = {};
  for (const [name, r] of Object.entries(s.roles ?? {})) roles[name] = { max: r.max, principal: !!r.principal, join: r.join, admits: r.admits ?? [] };
  return {
    id: s.id, app: s.app, status: s.status, labels: s.labels ?? {}, ...(s.external_id ? { externalId: s.external_id } : {}),
    ...(s.labels?.[LABEL_INGRESS] ? { ingress: s.labels[LABEL_INGRESS] } : {}),
    createdAt: s.created_at, ...(s.closed_at ? { closedAt: s.closed_at } : {}), ...(entry ? { entry } : {}),
    roots, instances, participants: (s.participants ?? []).map(participantOf), me, roles, actors: actors.map(actorOf),
    ...(s.partition ? { partition: s.partition } : {}), ...(s.partition_mode ? { partitionMode: s.partition_mode } : {}),
    ...(s.successor ? { successor: s.successor } : {}), ...(s.predecessor ? { predecessor: s.predecessor } : {}),
  };
}

export function callOf(c: CallWire, names: RootNames, from?: string): WaitingCall {
  const id = c.agent_id ?? from ?? '';
  const root = names(id);
  return {
    callId: c.call_id, tool: c.tool, reason: c.reason, from: id, ...(root ? { root } : {}),
    ...(c.arguments !== undefined ? { arguments: c.arguments } : {}),
    ...(c.prompt ? { prompt: c.prompt } : {}),
    ...(c.interrupted ? { interrupted: true } : {}),
    ...(c.to ? { to: c.to } : {}),
    ...(c.params !== undefined ? { params: c.params } : {}),
    ...(c.correlation ? { correlation: c.correlation } : {}),
    ...(c.requested_at ? { requestedAt: c.requested_at } : {}),
    ...(c.expires_at ? { expiresAt: c.expires_at } : {}),
  };
}

export function entryOf(e: EntryWire, names: RootNames): OutboxEntry {
  const root = names(e.agent);
  const who = e.agent ? (e.entry === 'posted' ? { to: e.agent } : e.entry === 'emitted' ? { from: e.agent } : {}) : {};
  return {
    pos: e.pos, entry: e.entry, ...who, ...(e.entry !== 'fact' && root ? { root } : {}), kind: e.kind, payload: e.payload ?? null,
    ...(e.for ? { for: e.for } : {}), at: e.at, ...(e.speaker ? { speaker: e.speaker } : {}),
    ...(e.message_id ? { messageId: e.message_id } : {}),
  };
}

const CALL_WAITING = 'call_waiting';
const CALL_SETTLED = 'call_settled';
const OUTCOME = 'outcome';

/** A call_settled payload as a frame's fields: which call, how it was settled. */
function settledOf(p: unknown): { callId: string; tool: string; reason: string; settled: string } {
  const d = (p ?? {}) as Record<string, unknown>;
  return { callId: String(d['call_id'] ?? ''), tool: String(d['tool'] ?? ''), reason: String(d['reason'] ?? ''), settled: String(d['settled'] ?? '') };
}

/** An outbox entry as a frame. */
export function entryFrame(e: EntryWire, names: RootNames): Frame {
  const root = names(e.agent);
  const r = root ? { root } : {};
  const payload = e.payload ?? null;
  if (e.entry === 'fact') return { type: 'fact', pos: e.pos, kind: e.kind, payload, at: e.at };
  if (e.entry === 'posted') return { type: 'posted', pos: e.pos, ...(e.agent ? { to: e.agent } : {}), ...r, kind: e.kind, payload, at: e.at, ...(e.speaker ? { speaker: e.speaker } : {}), ...(e.message_id ? { messageId: e.message_id } : {}) };
  const from = e.agent ? { from: e.agent } : {};
  if (e.kind === CALL_WAITING) return { type: 'call_waiting', pos: e.pos, ...from, ...r, call: callOf(payload as CallWire, names, e.agent), at: e.at };
  if (e.kind === CALL_SETTLED) return { type: 'call_settled', pos: e.pos, ...from, ...r, ...settledOf(payload), at: e.at };
  if (e.kind === OUTCOME) return { type: 'outcome', pos: e.pos, ...from, ...r, outcome: payload as object, at: e.at };
  return { type: 'message', pos: e.pos, ...from, ...r, kind: e.kind, payload, ...(e.for ? { for: e.for } : {}), at: e.at };
}

/**
 * A frame of the outbox follow (GET /v1/apps/{app}/sessions/{id}/outbox?follow=true,
 * httpapi/outbox.go): `entry` (id: its position), `delta` and
 * `tool_progress` (live, no id), `gap`. Anything else is not the client's.
 */
export function outboxFrame(event: string, data: unknown, names: RootNames): Frame | undefined {
  const d = data as Record<string, unknown>;
  switch (event) {
    case 'entry':
      return entryFrame(data as EntryWire, names);
    case 'delta': {
      const from = d['agent_id'] as string | undefined;
      const root = names(from);
      const reply = from === undefined ? undefined : d['epoch'] === undefined ? from : `${from}:${String(d['epoch'])}`;
      return { type: 'delta', ...(from ? { from } : {}), ...(root ? { root } : {}), text: String(d['text'] ?? ''), ...(reply ? { reply } : {}) };
    }
    case 'tool_progress': {
      const from = d['agent_id'] as string | undefined;
      const root = names(from);
      return { type: 'tool_progress', ...(from ? { from } : {}), ...(root ? { root } : {}), callId: String(d['call_id'] ?? ''), tool: String(d['tool'] ?? ''), text: String(d['text'] ?? '') };
    }
    case 'gap':
      return { type: 'gap', first: String(d['first'] ?? '') };
  }
  return undefined;
}

/** A frame of a ledger follow (httpapi/ledger.go): `ledger` carries its row's position as its id. */
export function ledgerFrame(event: string, data: unknown): LedgerFrame | undefined {
  const d = (data ?? {}) as Record<string, unknown>;
  switch (event) {
    case 'session': return { type: 'session', session: d };
    case 'agent': return { type: 'agent', agent: d };
    case 'ledger': return { type: 'ledger', pos: Number(d['pos']), entry: d as unknown as LedgerEntry };
    case 'delta': {
      const from = d['agent_id'] as string | undefined;
      const epoch = d['epoch'] as number | undefined;
      return { type: 'delta', ...(from ? { from } : {}), ...(epoch !== undefined ? { epoch } : {}), text: String(d['text'] ?? '') };
    }
  }
  return undefined;
}

/**
 * A frame of one root's tail (GET /v1/apps/{app}/sessions/{id}/roots/{name}/events,
 * httpapi/sse.go): every outbox entry is an event named by its kind with
 * id {pos}-0 and its payload as data; `delta` ({text}) and
 * `tool_progress` are live; `gap` names where the stream resumes.
 */
export function tailFrame(event: string, id: string | undefined, data: unknown, root: string, names: RootNames): Frame | undefined {
  const d = (data ?? {}) as Record<string, unknown>;
  switch (event) {
    case 'delta':
      return { type: 'delta', root, text: String(d['text'] ?? '') };
    case 'tool_progress':
      return { type: 'tool_progress', root, callId: String(d['call_id'] ?? ''), tool: String(d['tool'] ?? ''), text: String(d['text'] ?? '') };
    case 'gap':
      return { type: 'gap', first: String(d['first'] ?? '') };
  }
  if (id === undefined) return undefined; // a live frame of a kind this client does not read
  const pos = Number.parseInt(id, 10);
  if (event === CALL_WAITING) {
    const call = callOf(data as CallWire, (x) => names(x) ?? root);
    return { type: 'call_waiting', pos, ...(call.from ? { from: call.from } : {}), root, call: { ...call, root } };
  }
  if (event === CALL_SETTLED) {
    const from = d['agent_id'] as string | undefined;
    return { type: 'call_settled', pos, ...(from ? { from } : {}), root, ...settledOf(data) };
  }
  if (event === OUTCOME) return { type: 'outcome', pos, root, outcome: data as object };
  return { type: 'message', pos, root, kind: event, payload: data ?? null };
}

/** One connection of GET /v1/apps/{app}/connections, as the node writes it. */
export interface ConnectionStatusWire {
  name: string;
  provider: string;
  holder: ConnectionHolder;
  connected: boolean;
  scopes?: string[] | null;
  obtained_at?: string;
  expires_at?: string;
  expired: boolean;
  refresh: boolean;
}

export const connectionStatusOf = (c: ConnectionStatusWire): ConnectionStatus => ({
  name: c.name, provider: c.provider, holder: c.holder, connected: c.connected, scopes: c.scopes ?? [],
  ...(c.obtained_at ? { obtainedAt: c.obtained_at } : {}), ...(c.expires_at ? { expiresAt: c.expires_at } : {}),
  expired: c.expired, refresh: c.refresh,
});
