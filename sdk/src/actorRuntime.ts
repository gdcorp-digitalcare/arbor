// The activation of an actor: what the Go loader drives for an `actor()`
// definition. One call per step, `receive(batch)`, with the ctx built over
// the raw host functions (docs/2026-10-04-design-kernel.md §9). An agent's activation
// (runtime.ts) is the same host with the loop and the hooks in between.

import { agentName } from './agent';
import type { ActorCtx, ActorDef, ActorMessage, ChildHandle, LedgerEntry, LedgerReader, Sender, SubscribeSource, Via } from './actor';
import type { Bundle } from './bundle';
import { effectKey, emitForNobodyKey, emitWire } from './emit';
import { isRelayDef, ownRelayEcho } from './relay';
import { inboxOf } from './inbox';
import { principalOf, spawnFor } from './principal';
import { connectionsOf } from './connections';
import { hostCallKey } from './modules/hostcall';
import { memoryOf } from './modules/memory';
import { moduleUse } from './modules/resources';
import type { ParticipantInfo, Speaker } from './participants';
import type { Host, HostOp } from './runtime';
import type { AgentInfo, AgentRef, InstanceInfo, Json, JsonObject, JsonResult, LogLevel, SessionInfo } from './types';

/** An actor's activation: the Go loader calls `receive` once per step. */
export interface ActorActivation {
  readonly kind: 'actor';
  /** Run receive over a batch (JSON Message[]). Resolves to JSON `{state}`: the state to commit. */
  receive(messages: string): Promise<string>;
}

/** A message as the host hands it over (vm.go messageJSON). */
interface WireMessage {
  seq: number;
  id: string;
  kind: string;
  from: string;
  payload: Json;
  deliverAt: string;
  via?: Via;
  /** The sending actor's definition, where the host gives it (a relay's batch: script/actor.go). */
  fromDefinition?: string;
  /** Who spoke: the participant the platform stamped on the message (its field; the payload carries no copy). */
  speaker?: Speaker;
}

/** How many ledger entries one host read returns. */
const ledgerPage = 100;

/**
 * The async-iterator key. The sandbox predates `Symbol.asyncIterator`; the build lowers `for await` to
 * a helper that looks for this key, so it works there and under Node alike.
 */
const asyncIterator: symbol = (Symbol as unknown as { asyncIterator?: symbol }).asyncIterator ?? Symbol.for('Symbol.asyncIterator');

/** The sender of a wire message: an actor's address, a participant (the speaker the server stamps on the message), or the outside. */
export function senderOf(m: { from: string; fromDefinition?: string; speaker?: Speaker }): Sender {
  if (m.from) return Object.freeze({ principal: 'actor', actor: m.from, ...(m.fromDefinition ? { definition: m.fromDefinition } : {}) });
  const sp = m.speaker;
  if (sp && typeof sp.participant === 'string' && sp.participant !== '') {
    return Object.freeze({ principal: 'participant', participant: sp.participant, ...(typeof sp.role === 'string' && sp.role !== '' ? { role: sp.role } : {}) });
  }
  return Object.freeze({ principal: 'outside' });
}

/** A wire message as an actor sees it. */
export function actorMessage(m: WireMessage): ActorMessage {
  return Object.freeze({
    id: m.id, seq: m.seq, type: m.kind, body: m.payload, from: m.from ?? '', sender: senderOf(m), at: m.deliverAt,
    ...(m.via ? { via: Object.freeze({ ...m.via }) } : {}),
  });
}

export function activateActor(bundle: Bundle, def: ActorDef<any, any>, host: Host): ActorActivation {
  if (typeof def.handler !== 'function') throw new Error(`actor ${def.name}: no receive; give one in actor(name, { receive }) or with .receive(fn)`);
  const session = JSON.parse(host.session) as SessionInfo;
  const info = JSON.parse(host.agent) as AgentInfo;
  return {
    kind: 'actor',
    async receive(messagesJSON) {
      // A member never hears its own words back (relay.ts): a relay's re-emission of what this actor
      // sent is consumed unseen.
      const all = JSON.parse(messagesJSON) as WireMessage[];
      const wire = all.filter((m) => !ownRelayEcho(bundle, info.id, m));
      if (all.length > 0 && wire.length === 0) return JSON.stringify({ state: info.state ?? {} });
      // An actor that others listen to emits what it heard, as an agent does (runtime.ts; docs/2026-10-04-design-agent.md
      // 3d): each inbound message of a kind its listeners' .wiretap() inbound asks for is a `heard` entry for
      // no participant, with this step. A relay emits none: what a listener hears of it is its re-emissions.
      const heard = new Set(def.relay ? [] : ((info as AgentInfo & { heard?: string[] }).heard ?? []));
      for (const m of wire) {
        if (!heard.has(m.kind)) continue;
        host.effect('heard', JSON.stringify({ type: m.kind, from: m.from, sender: senderOf(m), body: m.payload ?? null }));
      }
      const batch = wire.map(actorMessage);
      const ctx = actorCtx(bundle, host, session, info);
      for (const m of def.modules) {
        if (m.extend) Object.assign(ctx, m.extend(ctx as never));
      }
      // What receive returns is the actor's projection: what it shows of itself, which the kernel stores
      // with the step and a reader reads without its state (docs/core-model.md "What a step commits").
      // Nothing returned: the previous one stands.
      const shown = (await def.handler!(ctx as never, batch)) as unknown;
      if (ctx.state === null || typeof ctx.state !== 'object' || Array.isArray(ctx.state)) {
        throw new Error(`actor ${def.name}: ctx.state must stay a plain object`);
      }
      const state = JSON.stringify(ctx.state);
      if (state === undefined) throw new Error(`actor ${def.name}: ctx.state is not JSON`);
      if (shown === undefined || shown === null) return `{"state":${state}}`;
      const projection = JSON.stringify(shown);
      if (projection === undefined) throw new Error(`actor ${def.name}: receive returned something that is not JSON`);
      return `{"state":${state},"projection":${projection}}`;
    },
  };
}

/** The binding source a `ctx.subscribe` names, as the host reads it (domain.BindingSource). */
interface WireSource {
  [k: string]: Json;
  kind: 'actor' | 'definition' | 'forest' | 'session';
}

/**
 * subscribeSource reads what `ctx.subscribe` was given: an address, or one source by kind. A
 * definition must be a root of the bundle (a definition source watches its root instances).
 */
function subscribeSource(source: SubscribeSource, bundle: Bundle): WireSource {
  const bad = (): never => {
    throw new Error('subscribe(source): source is an address this actor holds, { actor }, { definition }, { forest: true } or { session: true }');
  };
  if (typeof source === 'string') return source === '' ? bad() : { kind: 'actor', actor: source };
  if (source === null || typeof source !== 'object') return bad();
  const s = source as { [k: string]: unknown };
  const kinds = ['actor', 'definition', 'forest', 'session'].filter((k) => s[k] !== undefined);
  if (kinds.length !== 1) return bad();
  const descendants = s['descendants'];
  if (descendants !== undefined && typeof descendants !== 'boolean') throw new Error('subscribe(source): descendants is a boolean');
  const withDesc = (w: WireSource): WireSource => (descendants === true ? { ...w, descendants: true } : w);
  switch (kinds[0]) {
    case 'actor':
      if (typeof s['actor'] !== 'string' || s['actor'] === '') return bad();
      return withDesc({ kind: 'actor', actor: s['actor'] });
    case 'definition': {
      const def = s['definition'];
      if (typeof def !== 'string' && (def === null || typeof def !== 'object' || typeof (def as { name?: unknown }).name !== 'string')) return bad();
      const name = agentName(def as string | AgentRef);
      if (!bundle.roots.includes(name)) throw new Error(`subscribe({ definition: '${name}' }): not a root definition of this bundle (roots: ${bundle.roots.join(', ')})`);
      return withDesc({ kind: 'definition', definition: name });
    }
    case 'forest':
      if (s['forest'] !== true) return bad();
      return withDesc({ kind: 'forest' });
    default:
      if (s['session'] !== true || descendants !== undefined) return bad();
      return { kind: 'session' };
  }
}

function isoOf(at: Date | string, what: string): string {
  const d = at instanceof Date ? at : new Date(at);
  if (Number.isNaN(d.getTime())) throw new Error(`${what}: at ${JSON.stringify(at)} is not an instant (a Date or an RFC 3339 string)`);
  return d.toISOString();
}

/** The id a send or a wake effect answers with ('' when it made no one message). */
export function handleOf(r: Json): string {
  const id = r !== null && typeof r === 'object' && !Array.isArray(r) ? (r as { id?: unknown }).id : undefined;
  return typeof id === 'string' ? id : '';
}

/** ctx.withdraw: the host's withdraw effect over a handle send or wake returned. */
export function withdrawWith(effect: (kind: string, payload: Json) => Json, handle: string): { readonly withdrawn: boolean } {
  if (typeof handle !== 'string' || handle === '') throw new Error('withdraw(handle): handle is the id a send to this actor returned');
  const r = effect('withdraw', { id: handle });
  const withdrawn = r !== null && typeof r === 'object' && !Array.isArray(r) && (r as { withdrawn?: unknown }).withdrawn === true;
  return Object.freeze({ withdrawn });
}

function actorCtx(bundle: Bundle, host: Host, session: SessionInfo, info: AgentInfo): ActorCtx {
  const participants = Object.freeze(((host.participants ? JSON.parse(host.participants) : []) as ParticipantInfo[]).map((p) => Object.freeze({ ...p })));
  const effect = (kind: string, payload: JsonResult): Json => JSON.parse(host.effect(kind as never, JSON.stringify(payload))) as Json;
  const call = async (op: HostOp, args: JsonResult): Promise<Json> => JSON.parse(await host.call(op, JSON.stringify(args))) as Json;

  const read = (from: number, backward: boolean): AsyncIterable<LedgerEntry> =>
    ({
      [asyncIterator]() {
        let next = from;
        let buf: LedgerEntry[] = [];
        let done = false;
        return {
          async next(): Promise<IteratorResult<LedgerEntry>> {
            if (buf.length === 0 && !done) {
              const r = (await call('ledger.read', { from: next, backward, limit: ledgerPage })) as unknown as { entries: LedgerEntry[] };
              buf = r.entries ?? [];
              if (buf.length < ledgerPage) done = true;
              const last = buf[buf.length - 1];
              if (last) {
                next = backward ? last.index - 1 : last.index + 1;
                if (backward && next < 1) done = true;
              }
            }
            const e = buf.shift();
            return e ? { value: e, done: false } : { value: undefined, done: true };
          },
        };
      },
    }) as unknown as AsyncIterable<LedgerEntry>;
  // which recorded call the code runs in, for a module call's id: `<name>#<n>`, the n-th call of that
  // name in this activation (a resumed turn makes them in the same order). A call's identity travels with
  // it: its handle's `use` is bound to its label. `ctx.use` reads the calls in flight instead, and only
  // when they are one chain: every in-flight call but the last-started is an ancestor of it (a ctx.call
  // started inside another's fn is a stack). Two that do not enclose each other make the enclosing call ambiguous.
  interface Flight {
    label: string;
    outer: Flight | undefined;
  }
  const inFlight: Flight[] = [];
  let running: Flight | undefined; // the call whose fn is executing synchronously now
  const enclosing = (): string => {
    const cur = inFlight[inFlight.length - 1];
    if (!cur) return '';
    for (const f of inFlight) {
      if (f === cur) continue;
      let a = cur.outer;
      while (a && a !== f) a = a.outer;
      if (!a) {
        throw new Error(
          `ctx.use(): two recorded calls are in flight (${inFlight.map((x) => x.label).join(' and ')}); ` +
            "use the call's own handle, c.use, inside ctx.call(…, async (c) => …)",
        );
      }
    }
    return cur.label;
  };
  const counts = new Map<string, number>();
  const occurrences = new Map<string, number>();
  const ledger: LedgerReader = Object.freeze({
    async head() {
      return ((await call('ledger.head', {})) as { head: number }).head;
    },
    from: (index = 1) => read(index, false),
    back: (index = 0) => read(index, true),
  });

  const useIn = moduleUse(call as never, enclosing, counts);
  const use = (name: string) => {
    enclosing(); // refuse at once, not at the module call
    return useIn(name);
  };
  const inbox = inboxOf(effect as never);
  const self = { id: info.id, urn: info.urn, name: info.name, parentId: info.parentId, status: info.status };
  // the inbox control: the getter asks the host, so a verb earlier in the step is reflected
  Object.defineProperty(self, 'inbox', { get: () => inbox.read(), enumerable: true });
  const conns = connectionsOf(call as never);
  const ctx: ActorCtx = {
    state: JSON.parse(JSON.stringify(info.state ?? {})) as JsonObject,
    self: info.id,
    parent: info.parentId || undefined,
    actor: Object.freeze(self) as ActorCtx['actor'],
    principal: principalOf(info),
    needConnection: conns.needConnection,
    connections: conns.connections,
    session,
    participants,
    ledger,
    send(to, type, body, opts) {
      // a definition stands for its name: a root's, which the host resolves when an edge grants it
      const addr = typeof to === 'object' && to !== null && typeof (to as AgentRef).name === 'string' ? (to as AgentRef).name : to;
      if (typeof addr !== 'string' || addr === '') throw new Error('send(to, type): to is an address (an actor id, or a root this actor may reach)');
      if (typeof type !== 'string' || type === '') throw new Error('send(to, type): type is required');
      const payload: { [k: string]: JsonResult } = { to: addr, kind: type, payload: body === undefined ? null : body };
      if (opts?.at !== undefined && opts.in !== undefined) throw new Error('send(): give at or in, not both');
      if (opts?.at !== undefined) payload['at'] = isoOf(opts.at, 'send()');
      if (opts?.in !== undefined) payload['in'] = opts.in;
      return handleOf(effect('send', payload));
    },
    withdraw(handle) {
      return withdrawWith(effect, handle);
    },
    async instances(definition) {
      const name = agentName(definition as string | AgentRef);
      if (typeof name !== 'string' || name === '') throw new Error('instances(definition): name an instanced root');
      return (await call('instances', { definition: name })) as unknown as InstanceInfo[];
    },
    emit(type, body, opts) {
      effect('emit', emitWire(type, body, opts));
    },
    async call(name, fn, opts) {
      if (typeof name !== 'string' || name.trim() === '') throw new Error('call(name, fn): name the call');
      if (typeof fn !== 'function') throw new Error('call(name, fn): fn is the call to record');
      const meter: { [k: string]: Json } = {};
      if (opts?.meter !== undefined) {
        if (typeof opts.meter !== 'object' || opts.meter === null || Array.isArray(opts.meter)) throw new Error('call(name, fn, { meter }): meter maps counters to counts');
        for (const [k, v] of Object.entries(opts.meter)) {
          if (k === '' || typeof v !== 'number' || !Number.isInteger(v)) throw new Error(`call(name, fn, { meter }): ${JSON.stringify(k)} needs a whole count`);
          meter[k] = v;
        }
      }
      const occ = (occurrences.get(name) ?? 0) + 1;
      occurrences.set(name, occ);
      const metered = Object.keys(meter).length > 0;
      const label = `${name}#${occ}`;
      const replay = effect('replay', metered ? { name, meter, label } : { name, label }) as { found: boolean; result?: Json; key?: string };
      if (replay.found) return (replay.result ?? null) as never;
      // nested only when started while a call's fn is still running its first, synchronous stretch: after an
      // await a ctx.call cannot be told from a sibling of it (Promise.all), so it names no outer
      const flight: Flight = { label, outer: running };
      inFlight.push(flight);
      let v: unknown;
      try {
        const prev = running;
        running = flight;
        let p: unknown;
        try {
          p = fn(Object.freeze({ idempotencyKey: replay.key ?? '', use: moduleUse(call as never, () => label, counts) }));
        } finally {
          running = prev;
        }
        v = await p;
      } finally {
        inFlight.splice(inFlight.indexOf(flight), 1);
      }
      const body = JSON.stringify(v === undefined ? null : v);
      if (body === undefined) throw new Error(`call(${name}): the result is not JSON`);
      await host.call('record', `{"name":${JSON.stringify(name)},${metered ? `"meter":${JSON.stringify(meter)},` : ''}"result":${body}}`);
      return JSON.parse(body) as never;
    },
    spawn(definition, input, opts): ChildHandle {
      const name = agentName(definition);
      bundle.agent(name); // throws early on a definition the bundle does not have
      const payload: { [k: string]: JsonResult } = { template: name, args: input === undefined ? {} : input };
      if (opts?.name !== undefined) payload['name'] = opts.name;
      if (opts?.summary !== undefined) payload['summary'] = opts.summary;
      if (opts?.for !== undefined) payload['for'] = spawnFor(opts.for);
      if (opts?.addresses !== undefined) {
        if (!Array.isArray(opts.addresses) || opts.addresses.some((a) => typeof a !== 'string' || a === '')) throw new Error('spawn(): addresses is a list of addresses');
        payload['addresses'] = [...opts.addresses];
      }
      if (opts?.wants !== undefined) {
        if (!Array.isArray(opts.wants) || opts.wants.some((w) => typeof w !== 'string' || w === '')) throw new Error('spawn(): wants is a list of outbox types');
        payload['wants'] = [...opts.wants];
      }
      if (opts?.expose !== undefined) {
        if (typeof opts.expose !== 'boolean') throw new Error('spawn(): expose is true or false');
        // a relay is exposed unless the parent says false, so a false is said for a relay alone
        if (opts.expose || isRelayDef(bundle.agent(name))) payload['expose'] = opts.expose;
      }
      return Object.freeze(effect('spawn', payload) as unknown as ChildHandle);
    },
    close(child) {
      const id = typeof child === 'object' && child !== null ? (child as { id?: unknown }).id : child;
      if (typeof id !== 'string' || id === '') throw new Error("close(child): child is a child's address, its handle or its name");
      effect('close', { child: id });
    },
    subscribe(source, types) {
      if (types !== undefined && (!Array.isArray(types) || types.some((t) => typeof t !== 'string' || t === ''))) throw new Error('subscribe(source, types): types is a list of outbox types');
      effect('subscribe', { source: subscribeSource(source, bundle), types: types ? [...types] : [] });
    },
    setLabel(key, value) {
      effect('setLabel', { key, value: String(value) });
      session.labels[key] = String(value);
    },
    endSession(outcome) {
      if (outcome !== undefined && (outcome === null || typeof outcome !== 'object' || Array.isArray(outcome))) throw new Error('endSession(outcome): outcome is { status?, end_reason?, summary?, artifacts?, successor? }');
      effect('endSession', outcome === undefined ? {} : { outcome: outcome as unknown as Json });
    },
    refuse: inbox.refuse,
    accept: inbox.accept,
    log(level: LogLevel, msg: string, attrs?: JsonObject) {
      host.log(level, msg, JSON.stringify(attrs ?? {}));
    },
    summary(text: string) {
      if (typeof text !== 'string') throw new Error('summary(text): text must be a string');
      effect('summary', { text });
    },
    llm: Object.freeze({
      async text(prompt: string) {
        return ((await call('llm.text', { prompt })) as { text: string }).text;
      },
    }),
    use,
    memory: memoryOf(use),
  };
  // Host operations for capability modules (ctx.artifacts); not part of the public ctx.
  Object.defineProperty(ctx, hostCallKey, { value: call, enumerable: false });
  // The raw effect, for a behavior the library ships (a2a.ts).
  Object.defineProperty(ctx, effectKey, { value: effect, enumerable: false });
  // The relay's report (relay.ts): an entry for no participant, which only its parent's binding receives.
  Object.defineProperty(ctx, emitForNobodyKey, { value: (type: string, body: JsonResult) => effect('emit', { ...emitWire(type, body), nobody: true }), enumerable: false });
  return ctx;
}
