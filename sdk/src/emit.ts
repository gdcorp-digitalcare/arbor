// The emit effect's payload, an actor's ctx.emit and an agent's alike (script/effects.go "emit"):
// the type, the body and the audience. A participant rides as `for` (its id), a role as `for_role`;
// `nobody` (the relay's report, relay.ts) is an entry for no participant, which only the actors that
// bind to the outbox receive.

import type { EmitOptions, Json, JsonResult } from './types';

/** The non-enumerable ctx property holding the relay's emit for no participant: `(type, body) => void`. */
export const emitForNobodyKey: unique symbol = Symbol.for('arbor.emitForNobody') as never;

/**
 * The non-enumerable ctx property holding the raw effect, `(kind, payload) => result`: what a behavior
 * the library ships (the task behavior, a2a.ts) stages through, beside the ctx's own verbs. Not for app code.
 */
export const effectKey: unique symbol = Symbol.for('arbor.effect') as never;

/** The emit effect's payload for `ctx.emit(type, body, opts)`; throws on an audience that is not one. */
export function emitWire(type: string, body: JsonResult | undefined, opts?: EmitOptions): { [k: string]: JsonResult } {
  if (typeof type !== 'string' || type === '') throw new Error('emit(type): type is required');
  const payload: { [k: string]: JsonResult } = { kind: type, payload: body === undefined ? null : body };
  const f = opts?.for;
  if (f === undefined) return payload;
  const bad = (): never => {
    throw new Error("emit(type, body, { for }): for is 'everyone', a participant id, { participant } or { role }");
  };
  if (typeof f === 'string') {
    if (f === '') bad();
    payload['for'] = f;
    return payload;
  }
  if (f === null || typeof f !== 'object' || Array.isArray(f)) return bad();
  const o = f as { participant?: unknown; role?: unknown };
  const keys = Object.keys(o);
  if (keys.length !== 1) return bad();
  if (typeof o.participant === 'string' && o.participant !== '') payload['for'] = o.participant;
  else if (typeof o.role === 'string' && o.role !== '') payload['for_role'] = o.role;
  else bad();
  return payload;
}
