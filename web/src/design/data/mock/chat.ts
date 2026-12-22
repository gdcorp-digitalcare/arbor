// The mock source for view/chat: the ledger's mock (mock/ledger.ts) told as
// what was said. Each step's commit (stepDetailOf: the messages it consumed
// whole, its recorded call, what it sent) becomes the items of the root's
// conversation and of the actors' streams, so the Chat and the Ledger tell one
// story: Ana writes to front at 4, 9, 21 and 31, front answers on its outbox,
// Tim (an employee) is turned away at front's door at 23, lookup-order's call
// waits on approval at 20 (a quiet line in front's conversation, since Ana
// sees the wait), front and triage trade handoffs and child reports, and the
// live turns' replies arrive as the ledger ticks.
//
// MOCK_ONLY holds what the ledger does not: the roles, the dev node's act-as
// identities, the root's door, an attachment, the participants' joins.
// tickChat is pure (the ledger, the overview and the store are given), so a
// test drives it.
import { SESSION } from '../../story/pages/session-fixture';
import { environment } from '../../story/shells/fixture';
import { ledgerStore, sessionLedger, stepDetailOf, type Spec } from './ledger';
import { sessionOverview } from './session';
import type { SessionLedgerView } from '../ledgerViews';
import type { SessionOverviewView } from '../views';
import type { ChatItem, ChatParticipant, SessionChatView } from '../chatViews';

const MOCK_ONLY = {
  /** The exposed roots: front (the session's gateway). archivist is a root reached by `@root:archivist`, not from outside. */
  exposed: [SESSION.gateway],
  roles: [
    { name: 'customer', admits: ['customer'], join: 'self' as const, max: 1 },
    { name: 'employee', admits: ['employee'], join: 'invite' as const },
  ],
  /** front's door: it refuses employees since step 23. */
  refuses: { front: ['employee'] } as Record<string, string[]>,
  /** What Ana attached at step 9. */
  attachments: { 9: [{ ref: 'art_5f1c9a2e7b', name: 'receipt-A-20481.pdf', mime: 'application/pdf', bytes: 48_213 }] } as Record<number, ChatItem['attachments']>,
};

const LIVE_MINUTES = 15;
const MINUTE = 60_000;
const iso = (ms: number) => new Date(ms).toISOString();
const textOf = (payload: unknown): string | undefined => {
  const t = (payload as { text?: unknown } | null)?.text;
  return typeof t === 'string' ? t : undefined;
};

/** The participants: the overview's, each with a short id, its role (the audience it came in as), the root it joined at and its presence from what it said. */
function participantsOf(overview: SessionOverviewView, said: readonly ChatItem[], asOf: number): ChatParticipant[] {
  return overview.participants.map((p, i) => {
    const last = said.filter((s) => s.speaker?.participant === p.identity).reduce((m, s) => Math.max(m, Date.parse(s.at)), Date.parse(p.lastActiveAt!));
    return {
      id: `p${i + 1}`, identity: p.identity, audience: p.audience, role: p.audience,
      root: MOCK_ONLY.exposed.includes(p.seat) ? p.seat : MOCK_ONLY.exposed[0]!,
      joinedAt: p.joinedAt, lastActiveAt: iso(last), active: asOf - last < LIVE_MINUTES * MINUTE,
    };
  });
}

/** One step's items: for each exposed root's conversation, and for its actor's stream. */
function itemsOf(ledger: SessionLedgerView, step: number, store: Map<number, Spec>, roleOf: (who: string) => string): { conversation: ChatItem[]; inbox: ChatItem[]; outbox: ChatItem[]; actor: string } | undefined {
  const d = stepDetailOf(ledger, step, store);
  if (!d) return undefined;
  const root = MOCK_ONLY.exposed.includes(d.actor);
  const conversation: ChatItem[] = [];
  const inbox: ChatItem[] = [];
  const outbox: ChatItem[] = [];
  const refused = d.marks.find((m) => m.kind === 'refusal');
  d.consumed.forEach((m, i) => {
    if (m.kind === 'boot') return;
    const text = textOf(m.payload);
    const att = MOCK_ONLY.attachments[step];
    const item: ChatItem = {
      id: `s${step}:in${i}`, at: m.at, what: m.from === null ? (refused ? 'refused' : 'said') : 'message', kind: m.kind, step,
      from: m.from, to: d.actor, payload: m.payload,
      ...(m.speaker ? { speaker: { participant: m.speaker, role: roleOf(m.speaker) } } : {}),
      ...(text !== undefined ? { text } : {}),
      ...(refused && m.from === null ? { detail: `${d.actor} refuses ${m.speaker ? roleOf(m.speaker) : 'this role'} at its door` } : {}),
      ...(att && m.from === null ? { attachments: att } : {}),
    };
    inbox.push(item);
    if (root && m.from === null) conversation.push(item);
  });
  if (d.call) {
    const held = d.call.state === 'held';
    const item: ChatItem = {
      id: `s${step}:call`, at: d.at, what: held ? 'held' : 'call', kind: 'tool_call', step, from: d.actor, to: null, tool: d.call.tool,
      payload: d.call.arguments,
      ...(held ? { detail: `${d.actor} is waiting on approval for ${d.call.tool}` } : {}),
    };
    outbox.push(item);
    // the root's own calls are quiet lines in its conversation; a held call anywhere in its tree is one too, since the participant sees the wait
    if (root || held) conversation.push(item);
  }
  d.sent.forEach((m, i) => {
    const text = textOf(m.payload);
    const item: ChatItem = {
      id: `s${step}:out${i}`, at: d.at, what: m.to === null ? 'reply' : 'message', kind: m.kind, step, from: d.actor, to: m.to, payload: m.payload,
      ...(text !== undefined ? { text } : {}),
    };
    outbox.push(item);
    if (root && m.to === null) conversation.push(item);
  });
  const failed = d.marks.find((m) => m.kind === 'failed');
  if (failed) outbox.push({ id: `s${step}:failed`, at: d.at, what: 'failed', kind: 'turn_crashed', step, from: d.actor, to: null, payload: { reason: failed.detail }, detail: failed.detail });
  return { conversation, inbox, outbox, actor: d.actor };
}

/** A participant's join, a quiet line before the first thing they said. */
function joinsOf(items: readonly ChatItem[]): ChatItem[] {
  const seen = new Set<string>();
  const out: ChatItem[] = [];
  for (const it of items) {
    const who = it.speaker?.participant;
    if (!who || seen.has(who)) continue;
    seen.add(who);
    out.push({ id: `join:${who}`, at: iso(Date.parse(it.at) - 2000), what: 'joined', kind: 'participant_joined', from: null, to: it.to, speaker: it.speaker, payload: { participant: who, role: it.speaker!.role } });
  }
  return out;
}

const byTime = (a: ChatItem, b: ChatItem) => Date.parse(a.at) - Date.parse(b.at) || (a.step ?? 0) - (b.step ?? 0);

/** The last step a chat view has read: the newest step any of its items names. */
function lastStepOf(v: SessionChatView | undefined): number {
  if (!v) return 0;
  let n = 0;
  for (const s of v.streams) for (const it of [...s.inbox, ...s.outbox]) n = Math.max(n, it.step ?? 0);
  return n;
}

/**
 * The chat at the ledger's reading: prev's items (once read), then the items
 * of every step the ledger holds after them, in step order; a participant's
 * join before the first thing they said; the presence from the overview and
 * what was said. Pure: the ledger, the overview and the store are given.
 */
export function tickChat(prev: SessionChatView | undefined, ledger: SessionLedgerView, overview: SessionOverviewView, store: Map<number, Spec> = new Map()): SessionChatView {
  const after = lastStepOf(prev);
  const roleOf = (who: string) => overview.participants.find((p) => p.identity === who)?.audience ?? 'customer';
  const conv = new Map<string, ChatItem[]>((prev?.conversations ?? MOCK_ONLY.exposed.map((root) => ({ root, items: [] as ChatItem[] }))).map((c) => [c.root, [...c.items]]));
  const streams = new Map(ledger.actors.map((a) => {
    const p = prev?.streams.find((s) => s.actor === a.name);
    return [a.name, { inbox: [...(p?.inbox ?? [])] as ChatItem[], outbox: [...(p?.outbox ?? [])] as ChatItem[] }] as [string, { inbox: ChatItem[]; outbox: ChatItem[] }];
  }));
  for (const r of ledger.rows) {
    if (r.step <= after) continue;
    const got = itemsOf(ledger, r.step, store, roleOf);
    if (!got) continue;
    const s = streams.get(got.actor);
    s?.inbox.push(...got.inbox);
    s?.outbox.push(...got.outbox);
    for (const it of got.conversation) {
      // a participant's message and the root's own lines go to its conversation; a held call in its tree to every exposed root's
      const roots = it.what === 'held' ? [...conv.keys()] : [got.actor];
      for (const root of roots) conv.get(root)?.push(it);
    }
  }
  // a connection's hold and an interrupted call (the overview's: the ledger mock has no such step) are a held line in every exposed root's conversation
  for (const n of overview.needsMe) {
    if (n.kind !== 'held' || !(n.connection || n.interrupted)) continue;
    const item: ChatItem = {
      id: `hold:${n.callId}`, at: n.since, what: 'held', kind: 'call_waiting', ...(n.step !== undefined ? { step: n.step } : {}), from: n.actor, to: null, tool: n.call,
      ...(n.connection ? {
        detail: `${n.actor} is waiting for a person to connect ${n.connection}`,
        hold: { connection: n.connection, ...(n.url ? { url: n.url } : {}), callId: n.callId, since: n.since, ...(n.holder ? { holder: n.holder } : {}) },
      } : { detail: n.prompt ?? '', interrupted: true as const }),
    };
    for (const items of conv.values()) if (!items.some((i) => i.id === item.id)) items.push(item);
  }
  const conversations = [...conv.entries()].map(([root, items]) => {
    const joins = joinsOf(items).filter((j) => !items.some((i) => i.id === j.id));
    return { root, items: joins.length > 0 ? [...items, ...joins].sort(byTime) : items };
  });
  const said = conversations.flatMap((c) => c.items.filter((i) => i.what === 'said'));
  const asOf = Date.parse(ledger.asOf);
  return {
    asOf: ledger.asOf,
    head: ledger.head,
    labels: ledger.labels,
    steps: ledger.steps,
    dev: { on: true },
    you: { identity: environment.you.subject, audience: environment.you.audience },
    roles: MOCK_ONLY.roles,
    roots: MOCK_ONLY.exposed.map((name) => {
      const a = ledger.actors.find((x) => x.name === name);
      return { name, kind: a?.kind ?? 'agent', instanced: a?.instanced ?? false, lane: a?.lane ?? 1, refuses: MOCK_ONLY.refuses[name] ?? [], post: 'messages.post' as const };
    }),
    actors: ledger.actors.map((a) => ({ name: a.name, kind: a.kind, instanced: a.instanced, lane: a.lane, root: MOCK_ONLY.exposed.includes(a.name) })),
    participants: participantsOf(overview, said, asOf),
    conversations,
    streams: [...streams.entries()].map(([actor, s]) => ({ actor, inbox: s.inbox, outbox: s.outbox })),
    tail: ledger.tail,
  };
}

/** The chat of the overview's fixture view: the ledger's, read once. */
export const chatViewOf = (ledger: SessionLedgerView, overview: SessionOverviewView): SessionChatView => tickChat(undefined, ledger, overview);

/* The loader: the ledger's live mock read, the chat stepped on to it. */

const live = new Map<string, SessionChatView>();

export async function sessionChat(id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionChatView> {
  const ledger = await sessionLedger(id, now, rnd);
  const overview = await sessionOverview(id, now, rnd);
  const v = tickChat(live.get(id), ledger, overview, ledgerStore(id));
  live.set(id, v);
  return v;
}

/** Forgets every live chat (tests; with resetLiveMocks and resetLedgerMocks). */
export function resetChatMocks(): void {
  live.clear();
}
