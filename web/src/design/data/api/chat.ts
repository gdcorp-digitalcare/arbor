// The API source for a session's Chat: view/chat, on the node now
// (GET /v1/apps/{app}/sessions/{id}/view/chat, docs/console-handoff.md "Console views,
// third pass" §1), a ledger reader's route read through the operator's door
// (infra/api.ts). Actors are named by id on the wire and by name on the page;
// what the view does not carry (the dev node's act-as identities, the root a
// participant joined at, attachments, `for`, a live tail) is left absent, and
// a participant's presence is the console's judgement from their last activity,
// as on the Overview.
import { api } from '../../../infra/api';
import type { Lane } from '../../values/ActorName';
import type { ChatItem, ChatRoute, SessionChatView } from '../chatViews';
import type { WireAdmit, WireChatItem, WireSessionChat } from './journalWire';
import { ACTIVE_WINDOW_MS } from './session';
import { actorKind, headFactsOf, holderOf, keysOf } from './words';
import type { WireAddressee } from './wire';

/** An admit in words: the audience, or the audience with its attributes (`employee with team=billing`). */
export function admitWords(a: WireAdmit): string {
  if (typeof a === 'string') return a;
  const attrs = Object.entries(a.attrs ?? {}).map(([k, v]) => `${k}=${v}`);
  return attrs.length ? `${a.audience} with ${attrs.join(', ')}` : a.audience;
}

/** A quiet line's detail in words: the reason, else the code (`turn crashed`). */
export const detailWords = (d: NonNullable<WireChatItem['detail']>): string => d.reason || d.code.replace(/_/g, ' ');

/**
 * A held call's answer as a sentence (domain.CallAnswer, the payload of a
 * `call_answer` client event): who answered, how, and which call where the
 * view names its tool. The node serves the event's fields and no text.
 */
export function answerWords(payload: unknown, tools: ReadonlyMap<string, string> = new Map()): string | undefined {
  if (payload === null || typeof payload !== 'object') return undefined;
  const p = payload as { subtype?: unknown; call_id?: unknown; kind?: unknown; note?: unknown; by?: unknown; posted_by?: unknown };
  if (p.subtype !== 'call_answer') return undefined;
  const by = typeof p.by === 'string' && p.by ? p.by : 'someone';
  const call = (typeof p.call_id === 'string' && tools.get(p.call_id)) || 'the call';
  const note = typeof p.note === 'string' && p.note ? `: ${p.note}` : '';
  const posted = typeof p.posted_by === 'string' && p.posted_by && p.posted_by !== by ? ` (posted by ${p.posted_by})` : '';
  switch (p.kind) {
    case 'approve': return `${by} approved ${call}${note}${posted}`;
    case 'deny': return `${by} denied ${call}${note}${posted}`;
    case 'fail': return `${by} failed ${call}${note}${posted}`;
    default: return `${by} answered ${call}${posted}`;
  }
}

/** The tool of each call the view names, by call id: a held line's payload (call_id, tool) and a call line's id (`p<pos>:<call id>`). */
function toolsOf(w: WireSessionChat): Map<string, string> {
  const out = new Map<string, string>();
  const see = (it: WireChatItem) => {
    if (!it.tool) return;
    const held = it.payload !== null && typeof it.payload === 'object' ? (it.payload as { call_id?: unknown }).call_id : undefined;
    if (typeof held === 'string') out.set(held, it.tool);
    const cut = it.id.indexOf(':');
    if (it.what === 'call' && cut > 0) out.set(it.id.slice(cut + 1), it.tool);
  };
  for (const c of w.conversations) c.items.forEach(see);
  for (const st of w.streams) { st.inbox.forEach(see); st.outbox.forEach(see); }
  return out;
}

/**
 * One line of the board. `people` names a participant by its subject (the
 * view's speaker carries the session's short id, `p1`); `tools` names a call
 * by its tool. A line an actor sent is the actor's: the speaker the node
 * stamps on it is who its turn ran for (the speaker rule), not who said it,
 * so it is kept only on a line with no sending actor.
 */
export function chatItemOf(it: WireChatItem, names: Map<string, string>, people: ReadonlyMap<string, string> = new Map(), tools: ReadonlyMap<string, string> = new Map()): ChatItem {
  const name = (id: string) => names.get(id) ?? id;
  const text = it.text || answerWords(it.payload, tools);
  return {
    id: it.id,
    at: it.at,
    what: it.what,
    kind: it.kind,
    ...(it.session_step ? { step: it.session_step } : {}),
    from: it.from_agent ? name(it.from_agent) : null,
    to: it.to_agent ? name(it.to_agent) : null,
    ...(it.speaker && !it.from_agent ? { speaker: { participant: people.get(it.speaker.participant) ?? it.speaker.participant, role: it.speaker.role } } : {}),
    ...(text ? { text } : {}),
    ...(it.payload !== undefined ? { payload: it.payload } : {}),
    ...(it.tool ? { tool: it.tool } : {}),
    ...(it.detail ? { detail: detailWords(it.detail) } : {}),
    ...(it.what === 'held' ? holdOfPayload(it.payload) : {}),
    ...(it.what === 'held' && interruptedPayload(it.payload) ? { interrupted: true as const } : {}),
  };
}

/** Whether a held line's call_waiting payload is an interrupted call's (domain.HeldCall.Interrupted): in flight when its node restarted. */
export const interruptedPayload = (payload: unknown): boolean =>
  !!payload && typeof payload === 'object' && (payload as { interrupted?: unknown }).interrupted === true;

/** A held line's connection, from its call_waiting payload (domain.HeldCall: connection, url, call_id, requested_at, to). */
export function holdOfPayload(payload: unknown): Pick<ChatItem, 'hold'> {
  if (!payload || typeof payload !== 'object') return {};
  const p = payload as { connection?: unknown; url?: unknown; call_id?: unknown; requested_at?: unknown; to?: WireAddressee };
  if (typeof p.connection !== 'string' || p.connection === '') return {};
  return {
    hold: {
      connection: p.connection,
      ...(typeof p.url === 'string' && p.url ? { url: p.url } : {}),
      ...(typeof p.call_id === 'string' ? { callId: p.call_id } : {}),
      ...(typeof p.requested_at === 'string' ? { since: p.requested_at } : {}),
      holder: holderOf(p.to),
    },
  };
}

export function sessionChatOf(w: WireSessionChat): SessionChatView {
  const lanes = new Map(w.actors.map((a, i) => [a.id, ((i % 8) + 1) as Lane]));
  // each actor by its key (keysOf; the view gives no parents, so a repeated name is told by its id's head)
  const names = keysOf(w.actors);
  const now = Date.parse(w.as_of);
  const ended = w.head.state === 'closed' || w.head.state === 'archived';
  const people = new Map(w.participants.map((p) => [p.id, p.subject]));
  const tools = toolsOf(w);
  const laneOfName = (name: string) => lanes.get(w.actors.find((a) => a.name === name)?.id ?? '') ?? (1 as Lane);
  return {
    asOf: w.as_of,
    head: headFactsOf(w.head, w.labels),
    labels: w.labels,
    steps: { count: w.steps.count },
    dev: { on: w.dev.on },
    you: { identity: w.you.subject, audience: w.you.audience },
    roles: w.roles.map((r) => ({ name: r.name, admits: r.admits.map(admitWords), join: r.join, ...(r.max ? { max: r.max } : {}) })),
    roots: w.roots.map((r) => ({
      name: (r.agent && names.get(r.agent)) || r.name,
      kind: actorKind(r.kind),
      instanced: r.instanced,
      lane: r.agent ? lanes.get(r.agent) ?? (1 as Lane) : laneOfName(r.name),
      refuses: r.refuses,
      post: r.post as ChatRoute,
    })),
    actors: w.actors.map((a) => ({ name: names.get(a.id) ?? a.name, kind: actorKind(a.kind), instanced: a.instanced, lane: lanes.get(a.id) ?? (1 as Lane), root: a.root })),
    participants: w.participants.map((p) => {
      const last = p.last_active_at;
      return {
        id: p.id,
        identity: p.subject,
        audience: p.audience,
        role: p.role,
        joinedAt: p.joined_at,
        ...(last ? { lastActiveAt: last } : {}),
        active: !p.left_at && last !== undefined && now - Date.parse(last) < ACTIVE_WINDOW_MS,
        ...(p.left_at ? { leftAt: p.left_at } : {}),
      };
    }),
    conversations: w.conversations.map((c) => ({ root: c.root, items: c.items.map((it) => chatItemOf(it, names, people, tools)) })),
    streams: w.streams.map((st) => ({
      actor: names.get(st.actor) ?? st.actor,
      inbox: st.inbox.map((it) => chatItemOf(it, names, people, tools)),
      outbox: st.outbox.map((it) => chatItemOf(it, names, people, tools)),
    })),
    // the node's view does not follow: only an ended session's tail is known
    ...(ended ? { tail: 'ended' as const } : {}),
  };
}

export async function sessionChat(app: string, id: string): Promise<SessionChatView> {
  return sessionChatOf(await api<WireSessionChat>(`/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/view/chat`));
}
