// The host call behind a ctx: runtime.ts and actorRuntime.ts put it on the ctx they build, out of the
// public type, for capability modules that reach a host op of their own (`ctx.artifacts`).

/** The non-enumerable ctx property holding `(op, args) => Promise<Json>`. */
export const hostCallKey: unique symbol = Symbol.for('arbor.hostCall') as never;
