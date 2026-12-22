// A call the viewer has answered, until the node's views stop listing it as a
// need. After the node takes an answer its views still list the call (until
// the agent consumes the answer), so the row would come back with live
// buttons; the write's own response is the proof that the call was answered, so
// it is remembered here by app, session and call id, and every row that offers
// answer verbs shows `ANSWERED_WORDS` in their place. Memory only, kept in this
// module as data/atLeast.ts keeps the viewer's position: the write happens in a
// drawer or a row and the list is on another page.
//
// Cleared for a call once a read of the needs no longer lists it (the session's
// Overview, the app's Overview: the lists that are whole), and for the
// sessions the page has left when the page's session changes. A call another
// person answered is not here: the node says so itself (`state: 'answered'`).
import { useEffect, useSyncExternalStore } from 'react';

/** What a row says in place of its answer verbs. */
export const ANSWERED_WORDS = 'Answered, waiting for the agent';

const kept = new Set<string>();
let version = 0;
const listeners = new Set<() => void>();
const keyOf = (app: string, session: string, call: string) => `${app}\u0000${session}\u0000${call}`;
const changed = () => { version += 1; for (const l of [...listeners]) l(); };

/** The node took the viewer's answer to the call. */
export function noteAnswered(app: string, session: string, callId: string): void {
  if (kept.has(keyOf(app, session, callId))) return;
  kept.add(keyOf(app, session, callId));
  changed();
}

/** Whether the viewer's answer to the call was taken and the views have not yet dropped it. */
export const isAnswered = (app: string, session: string, callId: string): boolean => kept.has(keyOf(app, session, callId));

const subscribe = (l: () => void) => { listeners.add(l); return () => { listeners.delete(l); }; };

/** Re-renders when the memory changes; the number is the memory's version. */
export const useAnsweredVersion = (): number => useSyncExternalStore(subscribe, () => version);

/** Whether the call is remembered as answered (re-rendered when that changes). */
export function useAnswered(app: string, session: string, callId: string): boolean {
  useAnsweredVersion();
  return isAnswered(app, session, callId);
}

function drop(keep: (k: string[]) => boolean): void {
  let any = false;
  for (const k of [...kept]) if (!keep(k.split('\u0000'))) { kept.delete(k); any = true; }
  if (any) changed();
}

/** A read of the session's whole needs listed these calls: the others are no longer waiting. */
export function settleSession(app: string, session: string, listed: Iterable<string>): void {
  const on = new Set(listed);
  drop(([a, s, c]) => a !== app || s !== session || on.has(c!));
}

/** A read of the app's whole needs listed these calls (session and call id): the others are no longer waiting. */
export function settleApp(app: string, listed: Iterable<readonly [string, string]>): void {
  const on = new Set([...listed].map(([s, c]) => `${s}\u0000${c}`));
  drop(([a, s, c]) => a !== app || on.has(`${s}\u0000${c}`));
}

/** The page is on this session: what was remembered of any other session is dropped. */
export function enterSession(app: string, session: string): void {
  drop(([a, s]) => a === app && s === session);
}

/** The page of a session reads its whole needs: the session is entered and what is no longer listed is settled. */
export function useSettledSession(app: string, session: string, listed: readonly string[]): void {
  const key = listed.join('\u0001');
  useEffect(() => {
    enterSession(app, session);
    settleSession(app, session, listed);
  }, [app, session, key]);
}

/** The page of an app reads its whole needs (session and call id): what is no longer listed is settled. */
export function useSettledApp(app: string, listed: readonly (readonly [string, string])[]): void {
  const key = listed.map(([s, c]) => `${s}\u0000${c}`).join('\u0001');
  useEffect(() => { settleApp(app, listed); }, [app, key]);
}

/** Forgets every answer (a test). */
export function forgetAnswered(): void {
  if (kept.size === 0) return;
  kept.clear();
  changed();
}
