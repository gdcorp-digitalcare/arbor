// The relay (docs/model.md §3 "The relay", docs/scripting.md "Relays"): the second behavior Arbor
// ships over the actor, beside the agent's loop. A relay re-emits each message it receives to the
// audience that message calls for: its kind's declared audience, or what a hook decides. Several
// participants and agents send messages in; the visibility of each is the message's own.
//
//   const lobby = relay('lobby', {
//     roles: ['customer', 'employee'],
//     messages: {
//       text: {},                                   // for everyone (the default)
//       note: { for: { role: 'employee' } },        // staff see it, the customer does not
//       whisper: { for: { participant: 'to' } },    // the payload's `to` names the one reader
//       aside: { for: [{ role: 'employee' }, { participant: 'to' }] }, // a list: an entry per member
//     },
//     readers: [coach],                             // agents that hear everything (a wiretap each)
//     writers: [coach],                             // agents whose sends land in it (a peer edge each)
//   }).hooks({ admit, audience, present, onMessage, summary });
//
// A relay is an actor to the runtime and the stores: `relay()` returns an ActorDef whose receive the
// SDK ships, so every capability of an actor applies to it (`.wake`, `.labels`, `.subagents`, its
// inbox control, `ctx.send`, `ctx.spawn`, its state), and it is a root or a child alike.
//
// The wire shape of a message. A participant posts a `user_msg` whose payload's `kind` names the
// message's kind and whose other fields (less the platform's `speaker` and `posted_by`) are its body;
// a post with no `kind` is of the relay's first declared kind. An actor sends the kind as the
// message's type, its body the body. What the relay re-emits is an outbox entry of the message's
// kind, its body what `present` returned plus `from` (who said it: `{ participant, role }`,
// `{ actor, definition }`, or `{ outside: true }`) and `message_id` and `message_pos` (the original
// message's id and its position, the `pos` of the post's `posted` entry in the outbox read), so a
// reader knows who said it and a client can thread on it and dedupe.
//
// An outbox entry has one audience (everyone, one role, one participant), so an audience that is a
// list re-emits the message once per member of the list, in order, each entry with that member's
// `for` and the same body, `from`, `message_id` and `message_pos`: a reader counts entries, not
// messages, and dedupes on `message_id`. A member named twice gets one entry, and a participant who
// said the message gets none: a list's poster reads its own `posted` entry, never an echo.

import { checkDefinitionName, defineActor } from './agent';
import type { ActorCtx, ActorDef, ActorMessage, Address } from './actor';
import { emitForNobodyKey } from './emit';
import { validRoleName } from './participants';
import type { AgentRef, EmitOptions, Json, JsonObject, JsonResult, JsonResultObject } from './types';

/** One member of a relay audience: every participant holding a role, or one participant. */
export type RelayMember = { readonly role: string } | { readonly participant: string };

/**
 * Who a relay message's audience is: everyone, one role, one participant, a list of them, or nobody
 * (not re-emitted). A list re-emits one outbox entry per member, in order (a member named twice, once;
 * the participant who said it, none: its post is its own); an empty list is nobody.
 */
export type RelayAudience = 'everyone' | 'nobody' | RelayMember | readonly RelayMember[];

/** A kind's declared audience member: `{ role }`, or `{ participant: field }`, the body's field holding the id. */
export type RelayKindMember = { readonly role: string } | { readonly participant: string };

/**
 * A kind's declared audience: `{ role }`, every participant holding the role, `{ participant: field }`,
 * the one participant whose id the message body's `field` holds (a message without it reaches nobody),
 * or a list of them (an entry per member, as an audience list; empty, nobody). Absent: everyone.
 */
export interface RelayKindDecl {
  readonly for?: RelayKindMember | readonly RelayKindMember[];
}

/** Who said a relay message. */
export type RelayFrom =
  | { readonly participant: string; readonly role: string }
  | { readonly actor: Address; readonly definition: string }
  | { readonly outside: true };

/** One message of a relay, as its hooks read it. */
export interface RelayMessage<T extends JsonResultObject = JsonObject> {
  /** The original message's id. */
  readonly id: string;
  /** Its position in the session (its inbox sequence: the `pos` its `posted` entry carries). */
  readonly pos: number;
  /** Its kind: the post's `payload.kind` (or the first declared kind), or the type an actor sent. */
  readonly kind: string;
  /** The message without the platform's fields: what is re-emitted unless `present` says otherwise. */
  readonly body: T;
  readonly from: RelayFrom;
  /** When it was due (RFC 3339). */
  readonly at: string;
  /** The message as the actor received it. */
  readonly message: ActorMessage;
}

/** What `relay()` takes. */
export interface RelayConfig<S extends JsonObject> {
  /** The participant roles that take part (`.participants(roles)`). Default: the bundle's principal role, as a root's. */
  roles?: string[];
  /** The kinds the relay takes, each with its audience; at least one. */
  messages: Record<string, RelayKindDecl>;
  /** Agents (or actors) that hear every re-emitted entry: a wiretap each from the reader onto this relay. */
  readers?: AgentRef[];
  /** Agents (or actors) whose `send(relay, kind, body)` lands: a peer edge each from the writer to this relay. */
  writers?: AgentRef[];
  /** The state a new relay starts with. Default {}. */
  state?: S;
}

/**
 * The relay's hooks, each optional; per message they run in this order: admit, audience, present,
 * (the emit), onMessage. A hook that returns nothing (`undefined`) leaves that message's default.
 */
export interface RelayHooks<S extends JsonObject = JsonObject> {
  /** At its boot, with the spawn's input (a root's is empty): set up state. */
  boot?: (ctx: ActorCtx<S>, input: Json) => void | Promise<void>;
  /** Take the message or drop it, silently. Default: every declared kind, and nothing else. */
  admit?: (ctx: ActorCtx<S>, m: RelayMessage) => boolean | undefined | Promise<boolean | undefined>;
  /** Who it is for: everyone, nobody, a role, a participant, or a list (an entry per member). Default: the kind's declared `for`, else everyone. */
  audience?: (ctx: ActorCtx<S>, m: RelayMessage) => RelayAudience | undefined | Promise<RelayAudience | undefined>;
  /** What is re-emitted: the returned message's body (redaction, enrichment), which may hold undefined values. Default: as it came. */
  present?: (ctx: ActorCtx<S>, m: RelayMessage) => RelayMessage<JsonResultObject> | undefined | Promise<RelayMessage<JsonResultObject> | undefined>;
  /** Side effects after the emit: state, sends, spawns, `refuse`/`accept`. */
  onMessage?: (ctx: ActorCtx<S>, m: RelayMessage) => void | Promise<void>;
  /** What a child relay reports to its parent when closed. Default: `{ messages, closed_at }`. */
  summary?: (ctx: ActorCtx<S>) => JsonResult | Promise<JsonResult>;
}

/** What a relay definition carries beside an actor's: its declaration and its hooks. */
export interface RelaySpec {
  readonly kinds: Readonly<Record<string, RelayKindDecl>>;
  readonly readers: readonly AgentRef[];
  readonly writers: readonly AgentRef[];
  readonly hooks: Readonly<RelayHooks<any>>;
  /** The spec with these hooks merged in by name, and its receive. Not for app code. */
  rehook(hooks: RelayHooks<any>): { spec: RelaySpec; handler: unknown };
}

/** A relay definition: an actor definition with `.hooks()`. */
export type RelayDef<S extends JsonObject = JsonObject> = ActorDef<S, {}> & {
  readonly relay: RelaySpec;
  /** The relay's hooks. Calling again merges by hook name. */
  hooks(hooks: RelayHooks<S>): RelayDef<S>;
};

/** A relay kind's name: what the re-emitted entry's type is. */
export const relayKindPattern = /^[a-z][a-z0-9_.-]{0,63}$/;

/** Kinds the platform means something by: a relay may not take them as its own. */
const platformKinds: readonly string[] = [
  'user_msg', 'client_event', 'boot', 'terminate', 'wake', 'inbox', 'child_report', 'child_event', 'cap_reached',
  'undeliverable', 'heard', 'wiretap', 'reply', 'outcome', 'error', 'status', 'call_waiting', 'call_settled', 'approval_required',
  'retract', 'fallback', 'tool_progress',
];

const hookNames: readonly (keyof RelayHooks)[] = ['boot', 'admit', 'audience', 'present', 'onMessage', 'summary'];

/** Declare a relay: an actor that re-emits each message it receives to the audience that message calls for. */
export function relay<S extends JsonObject = JsonObject>(name: string, config: RelayConfig<S>): RelayDef<S> {
  checkDefinitionName('relay', name);
  const where = `relay ${name}`;
  if (config === null || typeof config !== 'object') throw new Error(`${where}: config is { roles?, messages, readers?, writers?, state? }`);
  for (const k of Object.keys(config)) {
    if (!['roles', 'messages', 'readers', 'writers', 'state'].includes(k)) throw new Error(`${where}: unknown config ${JSON.stringify(k)} (a relay takes roles, messages, readers, writers and state)`);
  }
  const m = config.messages;
  if (m === null || typeof m !== 'object' || Array.isArray(m) || Object.keys(m).length === 0) throw new Error(`${where}: messages declares at least one kind`);
  const kinds: Record<string, RelayKindDecl> = {};
  for (const [kind, d] of Object.entries(m)) {
    if (!relayKindPattern.test(kind)) throw new Error(`${where}: messages: ${JSON.stringify(kind)} is not a kind name (a lower-case letter, then up to 63 of a-z, 0-9, _, . or -)`);
    if (platformKinds.includes(kind)) throw new Error(`${where}: messages: ${kind} is the platform's kind; name the relay's own`);
    if (d === null || typeof d !== 'object' || Array.isArray(d)) throw new Error(`${where}: messages.${kind} is { for? }`);
    for (const k of Object.keys(d)) if (k !== 'for') throw new Error(`${where}: messages.${kind}: unknown field ${JSON.stringify(k)} (a kind is { for? })`);
    kinds[kind] = d.for === undefined ? {} : { for: kindAudience(`${where}: messages.${kind}.for`, d.for) };
  }
  if (config.state !== undefined && (config.state === null || typeof config.state !== 'object' || Array.isArray(config.state))) {
    throw new Error(`${where}: state must be a plain object`);
  }
  const refs = (what: 'readers' | 'writers'): AgentRef[] => {
    const xs = config[what];
    if (xs === undefined) return [];
    if (!Array.isArray(xs) || xs.some((x) => x === null || typeof x !== 'object' || typeof (x as AgentRef).name !== 'string')) {
      throw new Error(`${where}: ${what} is a list of definitions`);
    }
    const names = xs.map((x) => x.name);
    if (new Set(names).size !== names.length) throw new Error(`${where}: ${what} lists a definition twice`);
    if (names.includes(name)) throw new Error(`${where}: ${what}: a relay is not its own ${what === 'readers' ? 'reader' : 'writer'}`);
    return [...xs];
  };
  const roles = Array.isArray(config.roles) ? Object.freeze([...config.roles]) : undefined;
  const spec = makeSpec(Object.freeze(kinds), Object.freeze(refs('readers')), Object.freeze(refs('writers')), Object.freeze({}), roles);
  let def = defineActor(name, config.state, spec.handler, undefined, spec.spec) as ActorDef<S, {}>;
  if (config.roles !== undefined) def = def.participants(config.roles);
  return def as unknown as RelayDef<S>;
}

/** Whether a definition is a relay (`relay()`). */
export function isRelayDef(x: unknown): x is RelayDef<any> {
  return typeof x === 'object' && x !== null && (x as { relay?: unknown }).relay !== undefined && (x as { kind?: unknown }).kind === 'actor';
}

/**
 * A kind's declared `for`, checked for its shape. Whether a role is one the relay and the bundle declare
 * is the linter's (`relay/undeclared-role`), which places it.
 */
function kindAudience(where: string, f: unknown): RelayKindDecl['for'] {
  if (Array.isArray(f)) return Object.freeze(f.map((x, i) => kindMember(`${where}[${i}]`, x)));
  return kindMember(where, f);
}

function kindMember(where: string, f: unknown): RelayKindMember {
  if (f === null || typeof f !== 'object' || Array.isArray(f) || Object.keys(f).length !== 1) throw new Error(`${where} is { role } or { participant: '<field>' }, or a list of them`);
  const o = f as { role?: unknown; participant?: unknown };
  if (o.role !== undefined) {
    if (typeof o.role !== 'string' || !validRoleName(o.role)) throw new Error(`${where}.role: ${JSON.stringify(o.role)} is not a role name`);
    return { role: o.role };
  }
  if (typeof o.participant !== 'string' || o.participant === '') throw new Error(`${where}.participant names the body's field that holds the participant's id`);
  return { participant: o.participant };
}

function undeclaredRole(role: string, roles: readonly string[]): string {
  return `${JSON.stringify(role)} is not one of the relay's roles (${roles.join(', ')})`;
}

function makeSpec(kinds: Readonly<Record<string, RelayKindDecl>>, readers: readonly AgentRef[], writers: readonly AgentRef[], hooks: Readonly<RelayHooks<any>>, roles: readonly string[] | undefined): { spec: RelaySpec; handler: unknown } {
  const spec: RelaySpec = Object.freeze({
    kinds,
    readers,
    writers,
    hooks,
    rehook(next: RelayHooks<any>) {
      if (next === null || typeof next !== 'object') throw new Error('relay .hooks(): hooks is an object of functions');
      for (const [k, v] of Object.entries(next)) {
        if (!hookNames.includes(k as keyof RelayHooks)) throw new Error(`relay .hooks(): unknown hook ${JSON.stringify(k)} (a relay's hooks are ${hookNames.join(', ')})`);
        if (typeof v !== 'function') throw new Error(`relay .hooks(): ${k} must be a function`);
      }
      return makeSpec(kinds, readers, writers, Object.freeze({ ...hooks, ...next }), roles);
    },
  });
  return { spec, handler: (ctx: ActorCtx, batch: ActorMessage[]) => relayReceive(spec, roles, ctx, batch) };
}

/** The platform's fields a client's post carries beside its own: never part of the body. */
const platformFields = ['kind', 'speaker', 'posted_by'];

/** Message types a relay never relays: the kernel's and the platform's own. */
const notRelayed = new Set(['boot', 'terminate', 'wake', 'inbox', 'child_report', 'child_event', 'cap_reached', 'undeliverable', 'client_event', 'heard', 'wiretap']);

function isObject(x: unknown): x is JsonObject {
  return typeof x === 'object' && x !== null && !Array.isArray(x);
}

/** The relay message of an actor message, or undefined when it is none (a boot, a timer, a delivery, a client event). */
export function relayMessageOf(kinds: Readonly<Record<string, RelayKindDecl>>, m: ActorMessage): RelayMessage | undefined {
  if (m.via !== undefined) return undefined;
  let kind = m.type;
  let body: JsonObject;
  if (m.type === 'user_msg') {
    const p = isObject(m.body) ? m.body : {};
    kind = typeof p['kind'] === 'string' && p['kind'] !== '' ? p['kind'] : (Object.keys(kinds)[0] ?? '');
    body = Object.fromEntries(Object.entries(p).filter(([k]) => !platformFields.includes(k)));
  } else {
    if (notRelayed.has(m.type) || m.sender.principal !== 'actor') return undefined;
    body = isObject(m.body) ? { ...m.body } : { value: m.body };
  }
  const s = m.sender;
  const from: RelayFrom =
    s.principal === 'participant' ? { participant: s.participant ?? '', role: s.role ?? '' }
    : s.principal === 'actor' ? { actor: s.actor ?? '', definition: s.definition ?? '' }
    : { outside: true };
  return Object.freeze({ id: m.id, pos: m.seq, kind, body: Object.freeze(body), from: Object.freeze(from), at: m.at, message: m });
}

/**
 * A kind's declared audience for one message: `{ participant: field }` reads the id from the body (none:
 * that member reaches nobody); a list maps each member and drops the ones that reach nobody.
 */
function declaredAudience(decl: RelayKindDecl | undefined, m: RelayMessage): RelayAudience {
  const f = decl?.for;
  if (f === undefined) return 'everyone';
  const member = (x: RelayKindMember): RelayMember | undefined => {
    if ('role' in x) return { role: x.role };
    const id = m.body[x.participant];
    return typeof id === 'string' && id !== '' ? { participant: id } : undefined;
  };
  if (Array.isArray(f)) return (f as readonly RelayKindMember[]).map(member).filter((x): x is RelayMember => x !== undefined);
  return member(f as RelayKindMember) ?? 'nobody';
}

/** An audience hook's answer, checked: a list's members as a single one, a role one the relay declares. */
function checkAudience(a: unknown, roles: readonly string[] | undefined): RelayAudience {
  if (a === 'everyone' || a === 'nobody') return a;
  const bad = (): never => {
    throw new Error(`relay audience hook: ${JSON.stringify(a)} is not an audience ('everyone', 'nobody', { role }, { participant } or a list of { role } and { participant })`);
  };
  const member = (x: unknown): RelayMember => {
    if (isObject(x) && Object.keys(x).length === 1) {
      if (typeof x['role'] === 'string' && x['role'] !== '') {
        if (roles !== undefined && !roles.includes(x['role'])) throw new Error(`relay audience hook: role ${undeclaredRole(x['role'], roles)}`);
        return { role: x['role'] };
      }
      if (typeof x['participant'] === 'string' && x['participant'] !== '') return { participant: x['participant'] };
    }
    return bad();
  };
  return Array.isArray(a) ? a.map(member) : member(a);
}

/**
 * The emits of one message: none for nobody, one for everyone or a single member, and for a list one
 * per member in order, a member named twice once and the participant who said it never (its post is its
 * own: a list's poster hears no echo).
 */
function emitsOf(audience: RelayAudience, from: RelayFrom): (EmitOptions | undefined)[] {
  if (audience === 'nobody') return [];
  if (audience === 'everyone') return [undefined];
  if (!Array.isArray(audience)) return [{ for: audience as RelayMember }];
  const poster = 'participant' in from ? from.participant : undefined;
  const seen = new Set<string>();
  const out: EmitOptions[] = [];
  for (const x of audience as readonly RelayMember[]) {
    const key = 'role' in x ? `role:${x.role}` : `participant:${x.participant}`;
    if (seen.has(key) || ('participant' in x && x.participant === poster)) continue;
    seen.add(key);
    out.push({ for: x });
  }
  return out;
}

/** An audience in words, for the step's summary: everyone, nobody, or its members. */
function audienceWords(a: RelayAudience): string {
  if (a === 'everyone' || a === 'nobody') return a;
  const one = (x: RelayMember) => ('role' in x ? `role ${x.role}` : `participant ${x.participant}`);
  return Array.isArray(a) ? (a.length === 0 ? 'nobody' : (a as readonly RelayMember[]).map(one).join(', ')) : one(a as RelayMember);
}

/** The relay's receive: per message admit, audience, present, emit, onMessage; at a close, the report. */
async function relayReceive(spec: RelaySpec, roles: readonly string[] | undefined, ctx: ActorCtx, batch: ActorMessage[]): Promise<void> {
  const h = spec.hooks;
  let closing: ActorMessage | undefined;
  for (const raw of batch) {
    if (raw.type === 'boot') {
      if (h.boot) await h.boot(ctx, raw.body);
      continue;
    }
    if (raw.type === 'terminate') {
      closing = raw;
      continue;
    }
    const m = relayMessageOf(spec.kinds, raw);
    if (m === undefined) continue;
    const decl = spec.kinds[m.kind];
    const admit = h.admit ? await h.admit(ctx, m) : undefined;
    if (!(admit === undefined ? decl !== undefined : admit === true)) continue;
    const chosen = h.audience ? await h.audience(ctx, m) : undefined;
    const audience = chosen === undefined ? declaredAudience(decl, m) : checkAudience(chosen, roles);
    const shown: RelayMessage<JsonResultObject> = (h.present ? await h.present(ctx, m) : undefined) ?? m;
    if (!isObject(shown) || !isObject((shown as RelayMessage).body)) throw new Error(`relay ${ctx.actor.name}: present returns the message, its body an object`);
    const body: JsonResultObject = { ...(shown as RelayMessage<JsonResultObject>).body, from: m.from as unknown as Json, message_id: m.id, message_pos: m.pos };
    for (const opts of emitsOf(audience, m.from)) ctx.emit(m.kind, body, opts);
    // the step's summary: who the message went to (the last message's wins)
    ctx.summary(`relayed ${m.kind} to ${audienceWords(audience)}`);
    if (h.onMessage) await h.onMessage(ctx, m);
  }
  // A child relay closed by its parent reports to it (docs/model.md §3 "The relay"): the summary hook's
  // value, or a short default, as a child_report for no participant, which its spawn binding delivers.
  if (closing !== undefined && ctx.parent !== undefined) {
    let value: JsonResult;
    if (h.summary) value = (await h.summary(ctx)) ?? null;
    else value = { messages: await relayedCount(ctx), closed_at: closing.at };
    const report = (ctx as unknown as { [emitForNobodyKey]: (type: string, body: JsonResult) => void })[emitForNobodyKey];
    report('child_report', { text: JSON.stringify(value) ?? '', value });
  }
}

/**
 * How many messages this relay re-emitted: the distinct message ids its own ledger's sent entries carry
 * (a list audience re-emits a message once per member).
 */
async function relayedCount(ctx: ActorCtx): Promise<number> {
  const ids = new Set<string>();
  for await (const e of ctx.ledger.from(1)) {
    if (e.kind === 'sent' && isObject(e.body) && typeof e.body['message_id'] === 'string') ids.add(e.body['message_id']);
  }
  return ids.size;
}

/**
 * Whether a delivered message is a relay's re-emission of what `self` sent: a member never hears its
 * own words back. A delivery from a definition's binding (a reader's wiretap) whose source is a relay
 * of this bundle and whose `from` is this actor.
 */
export function ownRelayEcho(bundle: { agents: ReadonlyMap<string, unknown> }, self: string, m: { payload: Json; via?: { made?: string; sourceUrn?: string } }): boolean {
  if (m.via?.made !== 'definition' || !isObject(m.payload)) return false;
  const from = m.payload['from'];
  if (!isObject(from) || from['actor'] !== self) return false;
  const def = (m.via.sourceUrn ?? '').split(':')[1] ?? '';
  return isRelayDef(bundle.agents.get(def));
}

/** A definition's relay spec; undefined when it is no relay. */
export function relayOf(x: unknown): RelaySpec | undefined {
  return isRelayDef(x) ? x.relay : undefined;
}
