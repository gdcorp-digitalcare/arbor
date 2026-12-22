// Principals (docs/2026-11-10-design-connections.md §1): who an actor acts for, as the host's agent info carries
// it, and a spawn's for, which the host checks against the session (script/effects.go "spawn").

import type { AgentInfo, Principal } from './types';

/** The principal the host's agent info carries (`{kind}` for the app, `{kind, participant}` for a person). */
export function principalOf(info: AgentInfo): Principal {
  const p = (info as AgentInfo & { principal?: { kind?: string; participant?: string } }).principal;
  if (p?.kind === 'participant' && typeof p.participant === 'string' && p.participant !== '') {
    return Object.freeze({ kind: 'participant' as const, participant: p.participant });
  }
  return Object.freeze({ kind: 'app' as const });
}

/** A spawn's for: `'app'` or a participant's id, checked against the session by the host. */
export function spawnFor(v: unknown): string {
  if (typeof v !== 'string' || v === '') throw new Error("spawn(): for is 'app' or a present participant's id");
  return v;
}

