// The viewer's own write, for the reads after it (docs/console-handoff.md,
// 2026-11-16, `?at_least=`): on a long session the node may serve the Ledger
// and the Activity the book it has in hand, from before the viewer's act. So
// after a write on the node whose answer carries a position (a post's
// `Posted.seq`, an answer's `Answered.seq`), the newest one is kept here per
// session, and every read of that session's Ledger or Activity (the newest
// page, its poll, a forward read) sends it as `at_least` until a read's head
// (`newer.after`) has reached it. Memory only, kept in this module as
// console/identity.ts keeps who the console acts as: a write happens on one
// page (the Overview's needs, the Chat) and the read on another.
const floors = new Map<string, number>();
const keyOf = (app: string, id: string) => `${app}\u0000${id}`;

/** A write landed on the session at `seq`: the next reads ask for a view at least that new. */
export function noteWrite(app: string, id: string, seq: unknown): void {
  if (typeof seq !== 'number' || !Number.isInteger(seq) || seq < 0) return;
  const k = keyOf(app, id);
  floors.set(k, Math.max(floors.get(k) ?? 0, seq));
}

/** The position a read of the session asks the view to have reached, while one is owed. */
export const atLeastOf = (app: string, id: string): number | undefined => floors.get(keyOf(app, id));

/** A read of the session was served at `head` (its `newer.after`): once that reaches the position, it is no longer sent. */
export function reached(app: string, id: string, head: number | undefined): void {
  const k = keyOf(app, id);
  const f = floors.get(k);
  if (f !== undefined && head !== undefined && head >= f) floors.delete(k);
}

/** Forgets every owed position (a test). */
export const forgetWrites = () => floors.clear();
