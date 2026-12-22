// A child's held approval, relayed to the task's caller (docs/2026-12-19-design-child-holds.md).
//
//   import { relay } from 'arbor:relay';
//   const holds = relayHolds({ answer: (a) => relay.answer(a), hold: (a) => relay.hold(a) });
//   const foreman = actor('foreman', { state: { ... } })
//     .a2aTask({ onCancel: async (ctx) => { await holds.denyAll(ctx, 'the task was canceled'); return true; } })
//     .receive(async (ctx, batch) => {
//       for (const m of batch) {
//         if (await holds.told(ctx, m)) continue;      // a child holds a call addressed to its parent: the task asks
//         if (await holds.answered(ctx, m)) continue;  // the caller's reply decides it
//         ...
//
// A worker whose approval is addressed to its parent (`guardrails.rules: [{ match: 'ws_push', action: 'allow', to: { parent: true } }]`)
// tells the foreman, in the step that holds the call, with a child_event `held`. `told` moves the task to
// `input-required` with the call's tool and arguments (never the model's prose); the caller's next message
// is read by `answered`, which passes the decision to the child through `answer` (the app's `relay.answer` and `relay.hold`,
// whose answerer is this actor and whose session is its own, never arguments). The app imports 'arbor:relay'
// itself, so an app that does not relay holds never links the module.

import type { ActorCtx, ActorMessage } from './actor';
import type { TaskApi, TaskMessage } from './a2a';
import type { Json } from './types';

/** Where the foreman keeps the holds it has been told of and not yet decided, in its own state. */
export const HOLDS_STATE_KEY = 'relay_holds';

/**
 * What a child's `held` child_event carries of the call: which call, and when it expires. The event travels
 * the parent's stream, so it carries no argument and no prompt; `relay.hold` reads those.
 */
export interface ChildHold {
  call_id: string;
  tool: string;
  expires_at?: string;
}

/** What the parent reads of the call it is asked about (`relay.hold`): the tool, its prompt and arguments. */
export interface HoldView extends ChildHold {
  prompt?: string;
  arguments?: Json;
}

/** A hold and the child that holds it. */
export interface HeldChild extends HoldView {
  child: string;
}

/** One decision, as `relay.answer` (arbor:relay) takes it: the answerer and the session are the activation's. */
export interface HoldAnswer {
  child: string;
  callId: string;
  approved: boolean;
  note?: string;
  /** The id of the message that carried the decision: the answer is attributed to its speaker, read from the message. */
  decision?: string;
}

export interface RelayHoldsOptions {
  /** Passes a decision to the child: `(a) => relay.answer(a)` (import { relay } from 'arbor:relay'). */
  answer(a: HoldAnswer): Promise<unknown>;
  /** Reads the call the child holds (its prompt and arguments): `(a) => relay.hold(a)`. */
  hold(a: { child: string; callId: string }): Promise<HoldView>;
  /** What the caller is asked; the default says the tool, the prompt and the arguments, and how to reply. */
  question?(h: HeldChild): string | TaskMessage;
}

/** The ctx a relay needs: a task and a state, as an actor with `.a2aTask()` has. */
export interface HoldsCtx {
  readonly task: TaskApi;
  readonly session: { readonly id: string };
  readonly state: object;
}

/** What the caller decided about a hold. */
export interface HoldDecision {
  hold: HeldChild;
  approved: boolean;
  note?: string;
}

export interface HoldRelay {
  /** Takes a child's `held` event: reads the call, queues it and asks the caller. True when `m` was one. */
  told(ctx: HoldsCtx, m: ActorMessage): Promise<boolean>;
  /**
   * Reads the caller's message as the decision of the first hold waiting, and passes it to the child.
   * Returns the decision, or `true` when the message was consumed without one (the caller is asked again),
   * or `false` when it is not the relay's.
   */
  answered(ctx: HoldsCtx, m: ActorMessage): Promise<HoldDecision | boolean>;
  /** Refuses every hold waiting (a canceled task): the children are told no. */
  denyAll(ctx: HoldsCtx, note?: string): Promise<void>;
  /** The holds waiting for the caller, oldest first. */
  pending(ctx: HoldsCtx): readonly HeldChild[];
}

const yes = new Set(['approve', 'approved', 'yes', 'y', 'ok', 'accept']);
const no = new Set(['reject', 'rejected', 'deny', 'denied', 'no', 'n', 'refuse']);

/** The caller's decision in a message: `{ approve: boolean, note? }` in a data part, or the text's first word. */
export function decisionOf(body: { text?: string; data?: unknown } | null | undefined): { approved: boolean; note?: string } | undefined {
  const data = body?.data;
  if (data !== null && typeof data === 'object' && !Array.isArray(data)) {
    const d = data as { approve?: unknown; approved?: unknown; note?: unknown };
    const flag = typeof d.approve === 'boolean' ? d.approve : typeof d.approved === 'boolean' ? d.approved : undefined;
    if (flag !== undefined) return { approved: flag, ...(typeof d.note === 'string' && d.note !== '' ? { note: d.note } : {}) };
  }
  const text = (body?.text ?? '').trim();
  const word = text.split(/\s+/, 1)[0]?.toLowerCase().replace(/[.,!:;]+$/, '') ?? '';
  const rest = text.slice(text.split(/\s+/, 1)[0]?.length ?? 0).trim();
  if (yes.has(word)) return { approved: true, ...(rest !== '' ? { note: rest } : {}) };
  if (no.has(word)) return { approved: false, ...(rest !== '' ? { note: rest } : {}) };
  return undefined;
}

function heldOf(m: ActorMessage): { child: string; hold: ChildHold } | undefined {
  if (m.type !== 'child_event') return undefined;
  const b = m.body as { child?: unknown; event?: unknown; hold?: Partial<ChildHold> } | null;
  if (b === null || typeof b !== 'object' || b.event !== 'held' || typeof b.child !== 'string') return undefined;
  const h = b.hold;
  if (!h || typeof h.call_id !== 'string' || typeof h.tool !== 'string') return undefined;
  return { child: b.child, hold: { call_id: h.call_id, tool: h.tool, ...(h.expires_at ? { expires_at: h.expires_at } : {}) } };
}

function defaultQuestion(h: HeldChild): TaskMessage {
  const what = h.prompt && h.prompt !== '' ? h.prompt : `${h.tool} ${JSON.stringify(h.arguments ?? {})}`;
  return { parts: [{ text: `Approval needed: ${what}\nReply "approve" or "reject" (or send data { "approve": true|false, "note": "..." }).` }, { data: { call_id: h.call_id, tool: h.tool, ...(h.arguments !== undefined ? { arguments: h.arguments } : {}) } }] };
}

/** The relay of a foreman's children's held approvals to the task's caller. */
export function relayHolds(opts: RelayHoldsOptions): HoldRelay {
  const queue = (ctx: HoldsCtx): HeldChild[] => {
    const s = ctx.state as Record<string, unknown>;
    if (!Array.isArray(s[HOLDS_STATE_KEY])) s[HOLDS_STATE_KEY] = [];
    return s[HOLDS_STATE_KEY] as HeldChild[];
  };
  const ask = (ctx: HoldsCtx, h: HeldChild): void => {
    const q = (opts.question ?? defaultQuestion)(h);
    ctx.task.needInput(q);
  };
  const decide = async (ctx: HoldsCtx, h: HeldChild, approved: boolean, note: string | undefined, decision: string | undefined): Promise<void> => {
    try {
      await opts.answer({ child: h.child, callId: h.call_id, approved, ...(note ? { note } : {}), ...(decision ? { decision } : {}) });
    } catch (e) {
      // a hold that is no longer waiting (timed out, answered by an operator) is dropped; anything else is the turn's failure
      const code = (e as { code?: unknown } | null)?.code;
      if (typeof code === 'string' && code.startsWith('conflict')) return;
      throw e;
    }
  };
  return {
    async told(ctx, m) {
      const e = heldOf(m);
      if (!e) return false;
      const q = queue(ctx);
      if (q.some((x) => x.child === e.child && x.call_id === e.hold.call_id)) return true;
      // the call's prompt and arguments are read through the relay, a recorded read that is on no stream
      const view = await opts.hold({ child: e.child, callId: e.hold.call_id });
      const h: HeldChild = { ...e.hold, child: e.child, ...(view.prompt ? { prompt: view.prompt } : {}), ...(view.arguments !== undefined ? { arguments: view.arguments } : {}) };
      q.push(h);
      if (q.length === 1 && ctx.task.state === 'working') ask(ctx, h);
      return true;
    },
    async answered(ctx, m) {
      if (m.type !== 'user_msg') return false;
      const q = queue(ctx);
      if (q.length === 0) return false;
      const d = decisionOf(m.body as { text?: string; data?: unknown });
      if (!d) {
        if (ctx.task.state === 'working') ask(ctx, q[0]!);
        return true;
      }
      const h = q.shift()!;
      await decide(ctx, h, d.approved, d.note, m.id);
      if (q.length > 0 && ctx.task.state === 'working') ask(ctx, q[0]!);
      return { hold: h, approved: d.approved, ...(d.note ? { note: d.note } : {}) };
    },
    async denyAll(ctx, note) {
      const q = queue(ctx);
      while (q.length > 0) await decide(ctx, q.shift()!, false, note, undefined);
    },
    pending(ctx) {
      return [...queue(ctx)];
    },
  };
}
