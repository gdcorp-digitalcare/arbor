// A session's writes, both sources side by side (as plane.ts): post a message
// to a root, answer a held call, join in a role, each on a session of an app
// (its routes are under its app). A page picks the writes by
// the current source, so the mock's verbs log what they would call and the
// API's call the node, as whoever the console is (identity.ts: the operator,
// or on a development node the participant the operator acts as). After a
// write every read is made again; a refusal is the node's reason in words.
import { useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import type { Answer, Answered, Posted } from '@arbor/client';
import * as apiWrites from './api/sessionWrites';
import * as mockWrites from './mock/sessionWrites';
import { envelopeOf } from './errors';
import { useSource, type Source } from './source';
import { noteWrite } from './atLeast';
import { noteAnswered } from './answered';

/** Who joins: the identity the console acts as. */
export interface Joiner {
  subject: string;
  audience: string;
  name?: string;
}

export interface SessionWrites {
  /** A user message to the root named (`roots.post`), as whoever the console is. */
  post(app: string, session: string, root: string, text: string): Promise<Posted>;
  /** Answers a held call (`call.answer`): an approval's {approved, note?}, a client call's {result} or {error}. `from` is the id of the actor holding it where the view said (a held need's `agent`); without it the client asks the node which calls wait on the caller. */
  answer(app: string, session: string, callId: string, answer: Answer, from?: string): Promise<Answered>;
  /**
   * Takes a role (`participants.join`): a role entered by oneself is joined as
   * whoever the console is; one entered by invitation is the operator's to
   * hand `who` (the grant is theirs, whoever the console acts as).
   */
  join(app: string, session: string, role: string, who: Joiner, entered: 'self' | 'invite'): Promise<void>;
}

const pick = (m: typeof apiWrites | typeof mockWrites): SessionWrites => ({ post: m.post, answer: m.answer, join: m.join });

/**
 * The node's writes, each answer's position kept for the session (data/atLeast.ts):
 * the next reads of its Ledger and Activity ask for a view at least that new.
 */
const remembered = (m: typeof apiWrites): SessionWrites => ({
  post: async (app, session, root, text) => { const r = await m.post(app, session, root, text); noteWrite(app, session, r.seq); return r; },
  answer: async (app, session, callId, a, from) => { const r = await m.answer(app, session, callId, a, from); noteWrite(app, session, r.seq); return r; },
  join: m.join,
});

export const sessionWrites: Record<Source, SessionWrites> = { mock: pick(mockWrites), api: remembered(apiWrites) };

/**
 * The current source's writes. An accepted answer is remembered for its call
 * (data/answered.ts), so the rows that offer verbs for it show that it was
 * answered until the node's views stop listing it.
 */
export function useSessionWrites(): SessionWrites {
  const [source] = useSource();
  const w = sessionWrites[source];
  return {
    ...w,
    answer: async (app, session, callId, a, from) => {
      const r = await w.answer(app, session, callId, a, from);
      noteAnswered(app, session, callId);
      return r;
    },
  };
}

/** An approval's answer. */
export const approval = (approved: boolean, note?: string): Answer => ({ approved, ...(note?.trim() ? { note: note.trim() } : {}) });

/**
 * A held call that is no longer waiting refuses an answer with a code under
 * this prefix (`conflict.no_pending_approval`, `conflict.no_pending_call`): a
 * second answer, or one that came after the call ended. Matched by prefix, never
 * by the reason's words.
 */
export const NO_PENDING = 'conflict.no_pending';

/** What the console says when an answer finds its call no longer waiting and the node gave no reason of its own. */
export const alreadyAnswered = (call: string) => `${call} was already answered, or is no longer waiting.`;

/**
 * The note for a second answer, in the node's own sentence (its reason says who
 * answered: "you already answered…; your first answer stands", "already
 * answered by <who>"; it is written for people), the console's only when the
 * reason is empty.
 */
export const alreadyWords = (said: string | undefined, call: string): string => said?.trim() || alreadyAnswered(call);

/**
 * One write's state for the verb that runs it: busy while it runs, the node's
 * reason (and its code) when it is refused, and every read made again when it
 * lands. A refusal under NO_PENDING is not a failure: `already` is set instead
 * of `error`, the reads are made again so the stale row goes, and the run
 * answers true, as a landed write does, so a drawer closes. `said` is the
 * node's own reason for that refusal (alreadyWords), empty when it gave none.
 */
export function useWrite() {
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const [refusal, setRefusal] = useState<{ code: string; reason: string; said: string }>();
  const run = async (write: () => Promise<unknown>): Promise<boolean> => {
    setBusy(true);
    setRefusal(undefined);
    try {
      await write();
      await qc.invalidateQueries();
      return true;
    } catch (e) {
      const env = envelopeOf(e);
      setRefusal({ code: env.code, reason: env.reason || env.code, said: env.reason });
      if (env.code.startsWith(NO_PENDING)) {
        await qc.invalidateQueries();
        return true;
      }
      return false;
    } finally {
      setBusy(false);
    }
  };
  const already = refusal?.code.startsWith(NO_PENDING) ?? false;
  return { busy, error: already ? undefined : refusal?.reason, code: refusal?.code, said: refusal?.said, already, run, clear: () => setRefusal(undefined) };
}
