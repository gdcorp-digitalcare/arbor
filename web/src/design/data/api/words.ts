// The mappers the API sources share: the wire's structure (wire.ts) into the
// views' shapes and words, written once. Where the page's words need a
// sentence the view gives as structure (an actor's state and what it is
// doing, an activity row, an attention item, who a held call waits on), the
// sentence is written here; nothing is invented that the wire does not carry,
// and a part it lacks is left absent.
import type { Lane } from '../../values/ActorName';
import type { StatusTone } from '../../Status';
import type { ActorKind } from '../../KindMark';
import { formatMoney } from '../../values/format';
import { ViewError } from '../errors';
import type {
  ActivityItem, ActorPrincipal, ActorRetry, ActorSays, NeedsMeItem, ServedPath, SessionHeadFacts, SessionOverviewView, SpendCap, TopologyNode, VerbRoute,
} from '../views';
import type { AppNeedsMeItem } from '../appViews';
import type { AttentionItem } from '../envViews';
import type { WireActivity, WireActor, WireAddressee, WireAttentionItem, WireCapLine, WireIngressTarget, WireNeed, WireNeedIn, WireSessionHead } from './wire';

/** A revision as the pages write it: `r2`; none when the wire has none. */
export const rev = (n: number | undefined): string => (n ? `r${n}` : '');

/**
 * The environment's name. The node knows none (the CLI's `--env` and the
 * console's own are the only names): the console says where it reaches the
 * node, its own host.
 */
export function environmentName(): string {
  try {
    return typeof window === 'undefined' ? 'this environment' : window.location.host;
  } catch {
    return 'this environment';
  }
}

/** The views' parts a ledger reader alone sees: an operator always does, so their absence is the token's. */
export function ledgerReaderOnly(what: string): ViewError {
  return new ViewError({ code: 'auth.forbidden', reason: `the view's ${what} are a ledger reader's (an operator, a role granted ledger.read); this token is not one` });
}

/* Actors: lanes, names, kinds, state words. */

/** Each actor's lane, in the view's order (roots first, children after their parents): one of the kit's eight, cycled. */
export function lanesOf(actors: readonly WireActor[]): Map<string, Lane> {
  const out = new Map<string, Lane>();
  actors.forEach((a, i) => out.set(a.id, ((i % 8) + 1) as Lane));
  return out;
}

/**
 * Each actor's key by its id: what every page names, keys, filters and links an actor by. Its name where the session
 * has one actor of that name; else, since a name is unique only among its siblings (market-day's eight `stock`
 * lookups, one under each `case`), the name qualified by its parent's key, `stock (case-p8)`; by the parent's key and
 * the id's head where the parent repeats it too (`stock (case-p8, 39f17e7d)`); by the id's head alone for a root or
 * an actor whose parent the list does not hold. A name has no space or bracket
 * (`domain/agentname.go`), so a key is never another actor's name.
 */
export function keysOf(actors: readonly { id: string; name: string; parent_id?: string }[]): Map<string, string> {
  const count = new Map<string, number>();
  for (const a of actors) count.set(a.name, (count.get(a.name) ?? 0) + 1);
  // a name its parent repeats too: the kernel refuses a sibling's name (ChildName, conflict.duplicate_name), but an
  // actor with no name of its own shows its definition's, so two unnamed siblings of one definition would share it
  const sibling = (a: { name: string; parent_id?: string }) => `${a.parent_id ?? ''}\u0000${a.name}`;
  const siblings = new Map<string, number>();
  for (const a of actors) siblings.set(sibling(a), (siblings.get(sibling(a)) ?? 0) + 1);
  const byId = new Map(actors.map((a) => [a.id, a]));
  const out = new Map<string, string>();
  const keyOf = (a: { id: string; name: string; parent_id?: string }, depth: number): string => {
    const have = out.get(a.id);
    if (have !== undefined) return have;
    const parent = a.parent_id ? byId.get(a.parent_id) : undefined;
    const twin = (siblings.get(sibling(a)) ?? 0) > 1;
    const k = (count.get(a.name) ?? 0) < 2 ? a.name
      : parent && depth < 16 ? `${a.name} (${keyOf(parent, depth + 1)}${twin ? `, ${idHead(a.id)}` : ''})`
      : `${a.name} (${idHead(a.id)})`;
    out.set(a.id, k);
    return k;
  };
  for (const a of actors) keyOf(a, 0);
  return out;
}

/** An id's first eight characters after its placement (`market-day.39f17e7d-…` → `39f17e7d`). */
export const idHead = (id: string) => id.slice(id.indexOf('.') + 1, id.indexOf('.') + 9);

/** Whether a key is a qualified one (`stock (case-p8)`), naming an actor whose name repeats. */
export const isQualified = (key: string) => key.includes(' (');

/** The name a qualified key qualifies (`stock (case-p8)` → `stock`); a plain key is its name. */
export const bareName = (key: string) => (isQualified(key) ? key.slice(0, key.indexOf(' (')) : key);

/** What the node takes for an actor (its routes and filters take a name or an id): the key where it is the name, else the id. */
export const nodeRefOf = (key: string, id: string) => (isQualified(key) ? id : key);

/** An actor's key by its id, for the rows that name actors by id (needs, activity, flows, edges): keysOf. */
export function namesOf(actors: readonly WireActor[]): Map<string, string> {
  return keysOf(actors);
}

/** An actor's name as the node gives it: its display name, an instance's with its key already (`whisper[p1]`). */
export const displayName = (a: WireActor): string => a.name;

export const actorKind = (k: string): ActorKind => (k === 'agent' || k === 'relay' || k === 'a2a' ? k : 'actor');

/**
 * An actor's state in words and tone, from the wire's structure (status,
 * receiving, needs, retry): the console's words (docs/console-handoff.md
 * "Where main's name won": the console words and tones them).
 */
export function actorState(a: WireActor): { tone: StatusTone; state: string; doing?: string } {
  if (a.needs === 'held') return { tone: 'warn', state: 'Waiting on a human', doing: a.held?.length ? `${a.held.join(', ')}, held` : undefined };
  if (a.needs === 'failed') return { tone: 'bad', state: 'Failed', doing: a.retry?.reason };
  if (a.needs === 'park' || a.status === 'parked') return { tone: 'warn', state: 'Parked' };
  if (a.retry && !a.retry.exhausted) return { tone: 'warn', state: 'Retrying', doing: `attempt ${a.retry.attempt} of ${a.retry.of}` };
  switch (a.status) {
    case 'initializing': return { tone: 'live', state: 'Starting' };
    case 'running': return a.receiving ? { tone: 'live', state: 'Running', doing: `turn ${a.epoch}` } : { tone: 'neutral', state: 'Idle' };
    case 'closing': return { tone: 'neutral', state: 'Closing' };
    case 'closed': return { tone: 'neutral', state: 'Closed' };
    default: return { tone: 'neutral', state: a.status.charAt(0).toUpperCase() + a.status.slice(1) };
  }
}

export function retryOf(r: WireActor['retry']): ActorRetry | undefined {
  if (!r) return undefined;
  return { ...(r.due_at ? { at: r.due_at } : {}), attempt: r.attempt, of: r.of, exhausted: !!r.exhausted, reason: r.reason ?? '' };
}

export function saysOf(s: WireActor['says'], names: Map<string, string>): ActorSays | undefined {
  if (!s) return undefined;
  const out: ActorSays = {};
  if (s.status) out.status = s.status;
  if (s.summary) out.summary = s.summary;
  if (s.phase) out.phase = s.phase;
  if (s.waiting_on?.length) out.waitingOn = s.waiting_on.map((id) => names.get(id) ?? id);
  if (s.refused) out.refused = { count: s.refused.count, last: s.refused.role };
  return Object.keys(out).length ? out : undefined;
}

/** The overview's mini topology row of an actor. */
/**
 * Who an actor acts for, its participant named from the session's participants
 * (`people`: participant id → name) where the view carries them; never the
 * subject. The app's principal is said only when the wire says it.
 */
export function principalOf(p: WireActor['principal'], people?: Map<string, string>): ActorPrincipal | undefined {
  if (!p) return undefined;
  if (p.kind !== 'participant') return { kind: 'app' };
  const name = people?.get(p.participant);
  return { kind: 'participant', participant: p.participant, ...(name ? { name } : {}) };
}

export function topologyNodeOf(a: WireActor, lanes: Map<string, Lane>, names: Map<string, string>, people?: Map<string, string>): TopologyNode {
  const st = actorState(a);
  const principal = principalOf(a.principal, people);
  const retry = retryOf(a.retry);
  const says = saysOf(a.says, names);
  const parent = a.parent_id ? names.get(a.parent_id) : undefined;
  return {
    name: names.get(a.id) ?? displayName(a),
    lane: lanes.get(a.id) ?? 1,
    tone: st.tone,
    state: st.state,
    own: a.spend?.own_micros ?? 0,
    inclusive: a.spend?.inclusive_micros ?? 0,
    kind: actorKind(a.kind),
    instanced: a.instanced,
    ...(a.last ? { lastStep: a.last.session_step, lastAt: a.last.at } : {}),
    ...(a.last_turn_at ? { lastTurnAt: a.last_turn_at } : {}),
    ...(parent ? { parent } : {}),
    ...(retry ? { retry } : {}),
    ...(says ? { says } : {}),
    ...(principal ? { principal } : {}),
  };
}

/* Needs me. */

/** Who a held call waits on, in words: `role gm`, `participant p1`, `the operators`. */
export function addresseeWords(to: WireAddressee | undefined): string | undefined {
  if (!to) return undefined;
  if (to.operators) return 'the operators';
  if (to.role) return `role ${to.role}`;
  if (to.participant) return `participant ${to.participant}`;
  return undefined;
}

/** Whose connection a hold waits on, by its addressee: a participant's own, a role's (the partition's), the operators' (the app's). */
export function holderOf(to: WireAddressee | undefined): 'participant' | 'partition' | 'app' {
  if (to?.operators) return 'app';
  if (to?.role) return 'partition';
  return 'participant';
}

const reasonWords = (r: string) => r.replace(/_/g, ' ');

/** A park's or a failure's reason in words: the reason code, and the error beside it when there is one. */
export const parkReason = (n: Pick<WireNeed, 'reason' | 'error'>): string =>
  [n.reason ? reasonWords(n.reason) : '', n.error ?? ''].filter(Boolean).join(': ') || 'parked';

/** A need of the wire as the session's needs-me item. `lanes` and `names` (keysOf) by agent id where the view lists the actors. */
export function needOf(n: WireNeed, lanes?: Map<string, Lane>, names?: Map<string, string>): NeedsMeItem {
  const lane = lanes?.get(n.agent);
  // by its key where the view lists the session's actors (keysOf), else as the node names it
  const actor = (n.agent && names?.get(n.agent)) || n.actor;
  const laned = lane ? { lane } : {};
  if (n.kind === 'held') {
    const to = addresseeWords(n.to);
    return {
      kind: 'held',
      actor,
      ...(n.agent ? { agent: n.agent } : {}),
      ...laned,
      callId: n.call_id ?? '',
      call: n.tool ?? '',
      args: n.arguments ?? {},
      reason: n.reason === 'client' ? 'client' : 'approval',
      ...(n.session_step ? { step: n.session_step } : {}),
      since: n.requested_at ?? '',
      mayAnswer: !!n.may_answer,
      ...(n.state === 'answered' || n.state === 'waiting' ? { state: n.state } : {}),
      ...(n.params ? { schema: n.params } : {}),
      ...(n.expires_at ? { expiresAt: n.expires_at } : {}),
      ...(n.prompt ? { prompt: n.prompt } : {}),
      ...(n.reason === 'approval' && n.interrupted ? { interrupted: true as const } : {}),
      ...(to ? { to } : {}),
      ...(n.connection ? { connection: n.connection, holder: holderOf(n.to) } : {}),
      ...(n.connection && n.url ? { url: n.url } : {}),
      routes: { answer: (n.routes['answer'] ?? 'call.answer') as VerbRoute },
    };
  }
  const routes = { unpark: (n.routes['unpark'] ?? 'agent.unpark') as VerbRoute, caps: (n.routes['caps'] ?? 'caps.set') as VerbRoute };
  if (n.kind === 'failed') {
    return { kind: 'failed', actor, ...(n.agent ? { agent: n.agent } : {}), ...laned, step: n.step ?? 0, reason: parkReason(n), at: n.at ?? '' };
  }
  return { kind: 'park', actor, ...(n.agent ? { agent: n.agent } : {}), ...laned, reason: parkReason(n), since: n.at ?? '', routes };
}

/** A need across sessions (the home's, an app's) with the session it is in, named as the sessions list names it (its `name` label, else the id). */
export function needInOf(n: WireNeedIn): AppNeedsMeItem & { app: string } {
  return { ...needOf(n), session: { id: n.session, ...(handleOf(n.labels) ? { label: handleOf(n.labels)! } : {}) }, app: n.app };
}

/* The session's head and spend. */

export function capOf(c: WireCapLine): SpendCap {
  return {
    kind: c.kind,
    ...(c.kind === 'counter' ? { counter: c.counter } : {}),
    ...(c.scope ? { scope: c.scope } : {}),
    limit: c.limit,
    used: c.used,
    ...(c.soft ? { soft: c.soft } : {}),
    ...(c.wrap_up ? { wrapUp: c.wrap_up } : {}),
  };
}

/** The label that names a session, by convention (decided 2026-11-10): nothing in the runtime names one. */
export const NAME_LABEL = 'name';

/**
 * What a person calls a session: its `name` label when someone gave it one,
 * else nothing, and the page shows the short id. The external id is the
 * caller's key, shown as itself, never as the name.
 */
export function handleOf(labels?: readonly { key: string; value: string }[]): string | undefined {
  return labels?.find((l) => l.key === NAME_LABEL && l.value)?.value || undefined;
}

/** The head every session page draws. */
export function headOf(h: WireSessionHead, lastActivity?: string, labels?: readonly { key: string; value: string }[]): SessionOverviewView['head'] {
  const label = handleOf(labels);
  return {
    id: h.id,
    ...(label ? { label } : {}),
    environment: h.env || environmentName(),
    app: h.app,
    release: h.release,
    revision: rev(h.revision),
    ingress: h.ingress ?? '',
    ...(h.partition ? { partition: h.partition } : {}),
    placement: h.placement,
    opened: h.created_at,
    elapsed: h.elapsed_ms,
    lastActivity: h.last_activity_at ?? lastActivity ?? h.created_at,
    state: h.state,
    kind: h.kind === 'replay' ? 'replay' : 'live',
    ...(h.kind === 'replay' && h.forked_from ? { replayOf: { session: h.forked_from.session, step: h.forked_from.step ?? 0 } } : {}),
    outcome: h.outcome ? { status: h.outcome.status, reason: h.outcome.end_reason, ...(h.outcome.summary ? { summary: h.outcome.summary } : {}) } : null,
    ...(h.clock_offset_ms ? { clockOffset: h.clock_offset_ms } : {}),
  };
}

/** The head's facts alone (a child page's). */
export function headFactsOf(h: WireSessionHead, labels?: readonly { key: string; value: string }[]): SessionHeadFacts {
  const { id, label, state, app, release, revision, ingress, partition, placement, opened, elapsed, kind, replayOf, outcome, clockOffset } = headOf(h, undefined, labels);
  return {
    id, state, app, release, revision, ingress, placement, opened, elapsed, kind, outcome,
    ...(label !== undefined ? { label } : {}), ...(partition ? { partition } : {}), ...(replayOf ? { replayOf } : {}),
    ...(clockOffset ? { clockOffset } : {}),
  };
}

/* The activity tail. */

/**
 * A row of the tail in the page's words. The actor is the row's own: the
 * sender of a step, an outbox entry or a message between actors; the receiver
 * of a message from outside or a consumed one.
 */
export function activityOf(r: WireActivity, names: Map<string, string>, lanes: Map<string, Lane>): ActivityItem {
  const fromName = r.from_agent ? names.get(r.from_agent) ?? r.from_agent : undefined;
  const toName = r.to_agent ? names.get(r.to_agent) ?? r.to_agent : undefined;
  const own = r.entry === 'processed' || (r.entry === 'message' && !r.from_agent) ? r.to_agent : r.from_agent ?? r.to_agent;
  const kind = r.kind ? reasonWords(r.kind) : '';
  let head: string;
  let detail: string;
  switch (r.entry) {
    case 'step':
      head = `turn ${r.epoch ?? 0}, step ${r.step ?? 0}${r.final ? ' (final)' : ''}`;
      detail = r.cost_micros ? formatMoney(r.cost_micros) : '';
      break;
    case 'message':
      head = kind || 'message';
      detail = r.from_agent && r.from_agent !== r.to_agent ? `from ${fromName} to ${toName}` : r.from_agent ? 'to itself' : `from outside to ${toName}`;
      break;
    case 'processed':
      head = `consumed ${kind || 'a message'}`;
      detail = r.epoch ? `in turn ${r.epoch}` : '';
      break;
    case 'outbox':
      head = `sent out ${kind || 'an entry'}`;
      detail = r.epoch ? `in turn ${r.epoch}` : '';
      break;
    default:
      head = kind || r.entry;
      detail = r.epoch ? `in turn ${r.epoch}` : '';
  }
  return {
    ...(r.session_step ? { step: r.session_step } : {}),
    pos: r.pos,
    at: r.at,
    actor: own ? names.get(own) ?? own : 'outside',
    lane: (own && lanes.get(own)) || 1,
    head,
    detail,
    ...(r.mark === 'held' ? { held: true } : {}),
    ...(r.mark && r.mark !== 'held' ? { bad: true } : {}),
  };
}

/* The environment's attention. */

const targetWords = (t: WireIngressTarget | undefined): string =>
  !t ? '' : t.kind === 'label' ? `label ${t.label}` : t.kind === 'revision' ? rev(t.revision) : t.split ? t.split.map((s) => `${s.label ?? rev(s.revision)} ${s.weight}%`).join(' · ') : t.kind;
export { targetWords };

/** A model circuit's state in plain words, the breaker's term kept in brackets. */
export function circuitStateWords(state: string): string {
  if (state === 'open') return 'stopped for a while (circuit open)';
  if (state === 'half_open') return 'being tried again (circuit half open)';
  if (state === 'throttled') return 'slowed down (throttled)';
  return reasonWords(state);
}

/** A circuit not closed, as a sentence: the model (the key's after its `|`), where, what the breaker did. */
export function circuitWords(key: string, state: string, nodes: string): string {
  const model = key.includes('|') ? key.slice(key.lastIndexOf('|') + 1) : key;
  return `calls to ${model} have been failing; on ${nodes} they are ${circuitStateWords(state)}`;
}

/** A drifting tunable: what the fleet says, what each node runs; a boot-only key stays until its nodes restart. */
function driftWords(i: WireAttentionItem): string {
  const key = i.key ?? 'a tunable';
  const runs = Object.entries(i.values ?? {}).map(([n, v]) => `${n} runs ${v}`).join(', ');
  const head = i.set ? `${key} is set to ${i.value ?? ''}${i.by ? ` by ${i.by}` : ''}, but ${runs || (i.nodes ?? []).join(', ')}` : `${key} is not set and the nodes disagree: ${runs}`;
  return `${head} (a tunable read only at boot changes when its nodes restart)`;
}

/** Calls with no price, as the nodes counted them over the metrics' window; the page says "since" beside it, and this is not Spend's figure. */
function unpricedWords(i: WireAttentionItem): string {
  const n = i.count ?? 0;
  const models = (i.models ?? []).map((m) => `${m.model} on ${m.provider}, ${m.count}`).join('; ');
  return `the nodes counted ${n} model ${n === 1 ? 'call' : 'calls'} with no price${models ? ` (${models})` : ''}; add the price in Settings › Prices`;
}

/** An attention item in the page's words, with the console page that owns it. */
export function attentionOf(i: WireAttentionItem): AttentionItem {
  const base = { kind: i.kind, ...(i.app ? { app: i.app } : {}), since: i.since, ...(i.count ? { count: i.count } : {}) };
  const nodes = i.nodes?.length ? i.nodes.join(', ') : 'a node';
  switch (i.kind) {
    case 'webhook':
      return { ...base, what: `${i.count ?? 0} ${i.count === 1 ? 'delivery' : 'deliveries'} to ${i.ingress}'s webhook failed and ${i.count === 1 ? 'was' : 'were'} given up on (dead-lettered)${i.last_status ? `, the last answered ${i.last_status}` : ''}`, routes: { open: `/apps/${i.app}/deployments` } };
    case 'schedule':
      return { ...base, what: `schedule ${i.schedule} failed ${i.count ?? 1} ${i.count === 1 ? 'tick' : 'ticks'} in a row${i.last_error ? `: ${i.last_error}` : ''}`, routes: { open: `/apps/${i.app}/settings` } };
    case 'provider':
      return { ...base, what: circuitWords(i.circuit ?? 'a model', i.state ?? 'open', nodes), routes: { open: '/settings/providers' } };
    case 'node':
      return { ...base, what: `${nodes}: ${i.reason ?? i.code ?? 'a warning'}`, routes: { open: '/nodes' } };
    case 'store':
      return { ...base, what: `the ${i.store} store (${i.backend}) is unreachable from ${nodes}${i.last_error ? `: ${i.last_error}` : ''}`, routes: { open: '/nodes' } };
    case 'tunable_drift':
      return { ...base, what: driftWords(i), routes: { open: `/settings/tunables/${encodeURIComponent(i.key ?? '')}` } };
    case 'unpriced':
      return { ...base, what: unpricedWords(i), routes: { open: '/spend' } };
    default:
      // a kind this console does not know: its name and since, nowhere to open
      return { ...base, what: i.kind, routes: { open: '' } };
  }
}

/** The path that served a read (S25): `by` and the cause as the node said them; an unknown `by` reads as the dearer one. */
export function servedOf(w: { by: string; cause?: string }): ServedPath {
  return { by: w.by === 'fold' ? 'fold' : 'reference', ...(w.cause !== undefined ? { cause: w.cause } : {}) };
}
