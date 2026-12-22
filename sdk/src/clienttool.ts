// Client tools (docs/model.md §7.3c): a tool the client runs. The model sees an ordinary tool;
// the platform never runs it. A call of it is held with reason `client`, the client gets a
// `call_waiting` signal with the arguments, and the client's answer is the call's result.

import type { ApprovalTo, ClientToolDef, ClientToolTo, ToolDef } from './types';

/** An approval's addressee on the wire (domain.CallAddressee). */
export type ApprovalToWire = { role: string } | { participant: string } | { operators: true };

/**
 * An approval's addressee as the host takes it (docs/model.md §7.3c "Who answers an approval"):
 * `'operators'`, `{ role }` or `{ participant }`; throws naming where otherwise.
 */
export function approvalToWire(to: ApprovalTo, where: string): ApprovalToWire {
  if (to === 'operators') return { operators: true };
  if (to && typeof to === 'object' && !Array.isArray(to)) {
    const keys = Object.keys(to);
    const o = to as Record<string, unknown>;
    if (keys.length === 1 && (keys[0] === 'role' || keys[0] === 'participant') && typeof o[keys[0]] === 'string' && o[keys[0]] !== '') {
      return keys[0] === 'role' ? { role: o['role'] as string } : { participant: o['participant'] as string };
    }
  }
  throw new Error(`${where}: to is 'operators', { role } or { participant }; got ${JSON.stringify(to)}`);
}

/** The four values of a tool's interrupted setting (domain.InterruptPolicy). */
export const interruptedValues = ['replay', 'unknown', 'ask', 'park'] as const;

/** Throws naming where (and the field, `interrupted` by default) unless v is one of the four interrupted values. */
export function checkInterrupted(v: unknown, where: string, field = 'interrupted'): void {
  if (!(interruptedValues as readonly unknown[]).includes(v)) {
    throw new Error(`${where}: ${field} is 'replay', 'unknown', 'ask' or 'park'; got ${JSON.stringify(v)}`);
  }
}

function checkTo(name: string, to: ClientToolTo | undefined): void {
  if (to === undefined || to === 'speaker') return;
  if (typeof to !== 'object' || to === null) throw new Error(`clientTool ${name}: to is 'speaker', { role }, { participant } or { arg }`);
  const named = ['role', 'participant', 'arg'].filter((k) => {
    const v = (to as Record<string, unknown>)[k];
    return typeof v === 'string' && v !== '';
  });
  if (named.length !== 1) throw new Error(`clientTool ${name}: to names exactly one of role, participant or arg`);
}

/**
 * A tool the client runs: attach it like any tool (`.tool(clientTool({...}))`). `to` says who
 * answers (default the speaker who woke the turn; anyone on the surface when no participant
 * spoke): `{ role }`, a fixed `{ participant }`, or `{ arg: 'for' }`, the call's own argument
 * naming the addressee per call (a participant id or display name, resolved against the
 * session's present participants; a name that resolves to nobody, or to more than one, fails
 * the call with an error the model reads; lint `clienttool/unknown-arg` when `params` lacks
 * it). `timeout` is how long they have (default 1h) before the call fails with a timeout the
 * model reads. The client answers `POST /v1/apps/{app}/sessions/{id}/agents/{agent}/calls/{call_id}`
 * with `{result}` or `{error}`.
 */
export function clientTool(def: ClientToolDef): ToolDef {
  if (!def || typeof def.name !== 'string' || def.name === '') throw new Error('clientTool: name is required');
  if (typeof def.description !== 'string' || def.description === '') throw new Error(`clientTool ${def.name}: description is required`);
  if (!def.params || typeof def.params !== 'object') throw new Error(`clientTool ${def.name}: params is a JSON Schema object`);
  checkTo(def.name, def.to);
  if (def.output !== undefined && (!def.output || typeof def.output !== 'object' || Array.isArray(def.output))) {
    throw new Error(`clientTool ${def.name}: output is a JSON Schema object`);
  }
  if (def.timeout !== undefined && typeof def.timeout !== 'string' && (typeof def.timeout !== 'number' || def.timeout <= 0)) {
    throw new Error(`clientTool ${def.name}: timeout is a duration ('10m') or milliseconds`);
  }
  if (def.interrupted !== undefined) checkInterrupted(def.interrupted, `clientTool ${def.name}`);
  const tool: ToolDef = {
    name: def.name,
    description: def.description,
    params: def.params,
    runsOn: 'client',
    ...(def.to !== undefined ? { to: def.to } : {}),
    ...(def.timeout !== undefined ? { timeout: def.timeout } : {}),
    ...(def.output !== undefined ? { output: def.output } : {}),
    ...(def.interrupted !== undefined ? { annotations: { interrupted: def.interrupted } } : {}),
    handler: () => {
      throw new Error(`${def.name} is a client tool; the client answers its calls`);
    },
  };
  return Object.freeze(tool);
}
