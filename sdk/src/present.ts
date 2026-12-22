// How an agent's hooks and loop read a delivered entry (docs/2026-10-04-design-agent.md 3d). The kernel hands
// every behavior the entry itself, with the binding that brought it (`via`); an agent() presents
// it to its hooks as it did before bindings, so a hook written against that keeps working, and the
// batch the hooks hand the loop reads the same (loop/present.go is the Go side of this rule):
//
//   - a session fact (participant_joined, ...: no sending actor) is the client_event it was, its
//     payload's `type` the fact's type;
//   - a spawn binding's delivery (a child's report and notices) and a behavior's own subscription
//     are as they are;
//   - a delivery of a binding the definition declared (`.wiretap()`) is a `wiretap` message, its
//     payload the tap (WiretapPayload); a `heard` entry is what the source heard (direction `in`,
//     the heard message's kind and body).

import type { Via } from './actor';
import type { Json, JsonObject } from './types';

/** A message as the host hands it over (vm.go messageJSON, with the delivery's binding). */
export interface DeliveredWire {
  seq: number;
  id: string;
  kind: string;
  from: string;
  payload: Json;
  deliverAt: string;
  createdAt?: string;
  traceContext?: string;
  via?: Via & { pos?: number };
  resumed?: boolean;
  /** Who spoke (the message's field, the platform's). */
  speaker?: { participant: string; role: string };
}

function isObject(x: Json | undefined): x is JsonObject {
  return typeof x === 'object' && x !== null && !Array.isArray(x);
}

/** The message as an agent's hooks read it; `via` is dropped. */
export function presentToAgent<M extends DeliveredWire>(m: M): Omit<M, 'via'> {
  const { via, ...rest } = m;
  if (!via) return rest;
  if (m.from === '') {
    const payload = isObject(m.payload) ? { ...m.payload, type: m.kind } : { type: m.kind };
    return { ...rest, kind: 'client_event', payload };
  }
  if (via.made === 'spawn' || via.made === 'behavior') return rest;
  let direction: 'in' | 'out' | 'event' = via.entry === 'event' ? 'event' : 'out';
  let kind = m.kind;
  let body: Json = m.payload ?? null;
  if (m.kind === 'heard' && isObject(m.payload) && typeof m.payload['type'] === 'string' && m.payload['type'] !== '') {
    direction = 'in';
    kind = m.payload['type'];
    body = m.payload['body'] ?? null;
  }
  const tap: JsonObject = {
    source: m.from,
    source_urn: via.sourceUrn ?? '',
    depth: via.depth ?? 0,
    direction,
    kind,
    pos: via.pos ?? 0,
    payload: body,
  };
  return { ...rest, kind: 'wiretap', payload: tap };
}
