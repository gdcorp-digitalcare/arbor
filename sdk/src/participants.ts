// Participants (docs/model.md §4 "Participants"): the roles an app declares in
// `bundle({ participants })`, and the roles a root admits with
// `.participants([...])`. Validation mirrors domain.Manifest.

/** How a role is joined: by entering (`self`) or by a `session.grant` holder naming the subject (`invite`). */
export type ParticipantJoin = 'self' | 'invite';

/** One role the app declares (domain.ParticipantRole). */
export interface ParticipantRole {
  /** How many present participants may hold the role at once; at least 1. */
  max: number;
  /** The role turns derive their identity from. Exactly one role is principal. */
  principal?: boolean;
  /** Default `self`. */
  join?: ParticipantJoin;
  /**
   * The actions the role is granted: a resource module's (docs/2026-10-04-design-resource.md §2) `memory.read`, or
   * `memory.*` for every action of a module, and the kernel's `ledger.read` (the journal) and `session.upload`
   * (put a blob in the session: `POST /v1/apps/{app}/sessions/{id}/artifacts`; posting does not carry it). An action no role is
   * granted is open only to operators.
   */
  may?: string[];
}

/** The manifest's `participants`: role name → role. */
export type ParticipantsDecl = Record<string, ParticipantRole>;

/** A present participant as a hook sees it (`ctx.participants`). Subjects never reach the sandbox. */
export interface ParticipantInfo {
  /** Short, unique in the session (`p1`, `p2` …), never reused. */
  id: string;
  role: string;
  /** Display name, when the session has one. */
  name?: string;
  /** Always true: `ctx.participants` lists present participants only. */
  present: boolean;
}

/** Who posted a user message: stamped by the server on `user_msg` payloads; absent for a non-participant (an operator). */
export interface Speaker {
  participant: string;
  role: string;
}

/** The implicit role of an app with no `participants` section (domain.ImplicitParticipantRole). */
export const implicitParticipantRole = 'user';

import { moduleGrantPattern } from './modules/resources';

const joins: ParticipantJoin[] = ['self', 'invite'];

/** A role name (domain.ValidRoleName): a lower-case letter, then up to 31 of a-z, 0-9 and _. */
export const roleNamePattern = /^[a-z][a-z0-9_]{0,31}$/;

export function validRoleName(role: string): boolean {
  return typeof role === 'string' && roleNamePattern.test(role);
}

/** Check the bundle's roles and return them in wire form (join spelled out). Throws on the first mistake. */
export function normalizeParticipants(decl: ParticipantsDecl, what: string): Record<string, ParticipantRole> {
  if (typeof decl !== 'object' || decl === null || Array.isArray(decl)) {
    throw new Error(`${what}: participants must be an object of roles`);
  }
  const out: Record<string, ParticipantRole> = {};
  let principals = 0;
  for (const [role, r] of Object.entries(decl)) {
    if (!validRoleName(role)) throw new Error(`${what}: participants: ${JSON.stringify(role)} is not a valid role name`);
    if (typeof r !== 'object' || r === null) throw new Error(`${what}: participants.${role} must be { max, principal?, join? }`);
    if (!Number.isInteger(r.max) || r.max < 1) throw new Error(`${what}: participants.${role}.max must be a whole number, 1 or more`);
    const join = r.join ?? 'self';
    if (!joins.includes(join)) throw new Error(`${what}: participants.${role}.join must be self or invite, got ${JSON.stringify(r.join)}`);
    if (r.principal) principals++;
    let may: string[] | undefined;
    if (r.may !== undefined) {
      if (!Array.isArray(r.may)) throw new Error(`${what}: participants.${role}.may is a list of actions`);
      for (const g of r.may) {
        if (typeof g !== 'string' || !moduleGrantPattern.test(g)) {
          throw new Error(`${what}: participants.${role}.may: ${JSON.stringify(g)} is not an action ('<module>.<verb>') or a module's wildcard ('<module>.*')`);
        }
      }
      may = [...r.may];
    }
    out[role] = { max: r.max, ...(r.principal ? { principal: true } : {}), join, ...(may && may.length ? { may } : {}) };
  }
  if (Object.keys(out).length === 0) throw new Error(`${what}: participants declares no role; omit it for the implicit "${implicitParticipantRole}" role`);
  if (principals !== 1) throw new Error(`${what}: participants needs exactly one principal role, got ${principals}`);
  return out;
}

/** The principal role of a declaration, or the implicit role when there is none. */
export function principalRole(decl: Record<string, ParticipantRole> | undefined): string {
  if (!decl) return implicitParticipantRole;
  for (const [role, r] of Object.entries(decl)) if (r.principal) return role;
  return implicitParticipantRole;
}
