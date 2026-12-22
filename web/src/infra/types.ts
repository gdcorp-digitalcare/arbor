// The wire shapes the quality types (quality.ts) name, from the node's JSON
// (domain.Intercept, domain.Overlay, the meter). Kept as types, not schemas:
// the edge is ours and versioned. The console's own views are typed under
// src/design/data.

export type InterceptMode = 'live' | 'recorded' | 'stub' | 'generate' | 'fuzz' | 'fault';
export interface InterceptFault { kind: string; retryable?: boolean; message?: string }
export interface Intercept {
  cutpoint: string; mode: InterceptMode;
  /** a stub's list: one value per call, the last repeated; a model's value is a string or {text, calls} */
  values?: unknown[];
  /** a model row with mode recorded */
  tolerate?: string[]; through?: number; strict?: boolean;
  /** fuzz */
  invalid?: boolean;
  /** fault */
  fault?: InterceptFault; after?: number; every?: number;
}
/**
 * An overlay (domain.Overlay, docs/2026-10-23-design-overlay.md §3.2): flat keys of the
 * configuration to their values, RFC 7386 (null removes the key). A fork's,
 * a variant's or a probe's patches `actor.`, `prompt.`, `tool.` and `var.`
 * only (`prompt.style: {text}`, `actor.front.model.temperature: 0.2`); a draft
 * patch (PATCH …/draft) any key.
 */
export type Overlay = Record<string, unknown>;
/** Named counters (docs/2026-10-04-design-kernel.md §7): a step's additions, or a row's sums. */
export type Meter = Record<string, number>;
