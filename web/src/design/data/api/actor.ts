// The API source for the actor's page: its own view on the node now
// (GET /v1/apps/{app}/sessions/{id}/view/topology/actors/{name}, docs/console-handoff.md
// "Console views, third pass" §2), a session reader's route read through
// @arbor/client (Session.actorView): one read. The view names every actor of
// the session by id (`names`, since the fix pass), so its parent, children,
// edges and senders are named from it; it gives no tree order or kinds, so
// the actors it names are drawn unlaned. A ledger reader's view counts who it
// sent to and heard from in the tail (`correspondents`). What the view does
// not carry (its memory, its inbox's due times, its pending sends, its
// claim's since, a wake policy) is left absent.
import { operatorSession } from '../../../infra/client';
import type { SessionActorRead } from '../topologyViews';
import type { SpendCap } from '../views';
import type { WireLedgerRow, WireSessionActorView } from './journalWire';
import { ledgerStepOf } from './ledger';
import { topologyActorOf } from './topology';
import { bareName, capOf, headFactsOf, idHead, isQualified, keysOf, lanesOf, ledgerReaderOnly, needOf } from './words';
import { ViewError } from '../errors';

const UNIT_MS: Record<string, number> = { h: 3_600_000, m: 60_000, s: 1000, ms: 1, us: 0.001, µs: 0.001, ns: 0.000001 };

/** A Go duration (`6h0m0s`, `1m30s`, `500ms`) in milliseconds; undefined when it is not one. */
export function durationMs(d: string | undefined): number | undefined {
  if (!d) return undefined;
  const parts = [...d.matchAll(/(\d+(?:\.\d+)?)(h|ms|us|µs|ns|m|s)/g)];
  if (parts.length === 0 || parts.map((p) => p[0]).join('') !== d) return undefined;
  return parts.reduce((ms, [, n, unit]) => ms + Number(n) * UNIT_MS[unit!]!, 0);
}

/** What a crash does, in words: `retried, up to 3 times`, `parked`. */
export function crashWords(l: WireSessionActorView['lifetime']): string {
  if (l.on_crash === 'park') return 'parked';
  if (l.on_crash === 'retry') return l.max_retries > 0 ? `retried, up to ${l.max_retries} ${l.max_retries === 1 ? 'time' : 'times'}` : 'retried';
  return l.on_crash.replace(/_/g, ' ');
}

/** Each of its steps' cost in the tail, oldest first, from its spend after each (the series ends at its own spend; the tail's steps cost `cost`). */
export function stepCostsOf(series: readonly number[], cost: number): number[] {
  if (series.length === 0) return [];
  let before = series[series.length - 1]! - cost;
  return series.map((after) => { const c = after - before; before = after; return c; });
}

/**
 * Its own ledger's marks by its own step number: a failure bad, a hold warn.
 * The node marks a hold on the step whose call is held and on the step that
 * staged it, each naming its call: a hold is marked once, at the first.
 */
export function ledgerMarksOf(recent: readonly WireLedgerRow[], steps: number): { at: number; tone: 'warn' | 'bad' }[] {
  const first = steps - recent.length + 1;
  const holds = new Set<string>();
  return recent.flatMap((r, i): { at: number; tone: 'warn' | 'bad' }[] => {
    if (r.marks.some((m) => m.kind === 'failed')) return [{ at: first + i, tone: 'bad' }];
    const fresh = r.marks.filter((m) => m.kind === 'held' && !(m.call_id && holds.has(m.call_id)));
    for (const m of r.marks) if (m.kind === 'held' && m.call_id) holds.add(m.call_id);
    return fresh.length > 0 ? [{ at: first + i, tone: 'warn' }] : [];
  });
}

/** The actor's page from its view: the actors it names by `names`. */
export function sessionActorOf(w: WireSessionActorView): SessionActorRead {
  if (!w.spend || !w.steps) throw ledgerReaderOnly('spend and steps');
  // the view gives no tree order: the actor's lane is the first, the others' none
  const lanes = lanesOf([w.actor]);
  // every actor by its key (keysOf), read from the roster's parents; an older capture without one names them bare
  const names = new Map([...Object.entries(w.names), [w.actor.id, w.actor.name], ...(w.roster ? keysOf(w.roster) : [])]);
  const nameOf = (id: string) => names.get(id) ?? id;
  const actor = topologyActorOf(w.actor, lanes, names);
  const session = w.spend.cap_lines.find((c) => c.kind === 'money');
  const parent = w.bindings.parent ? { name: nameOf(w.bindings.parent.id), ...(w.bindings.parent.hears.length ? { report: w.bindings.parent.hears } : {}) } : undefined;
  const children = w.bindings.children.map(nameOf);
  const edges = [...w.bindings.peers, ...w.bindings.subscriptions].map((e) => ({ kind: e.kind, from: nameOf(e.from), to: nameOf(e.to), via: e.via }));
  const others = [...new Set([...(parent ? [parent.name] : []), ...children, ...edges.flatMap((e) => [e.from, e.to])])]
    .filter((n) => n !== actor.name)
    .map((name) => ({ name }));
  const corr = w.correspondents;
  const inbox = w.inbox;
  const life = w.lifetime;
  const idleMs = durationMs(life.idle);
  const claim = w.claim;
  const sent = w.outbox ? Object.values(w.outbox.by_kind).reduce((n, k) => n + k, 0) : 0;
  return {
    asOf: w.as_of,
    head: headFactsOf(w.head, w.labels),
    labels: w.labels,
    steps: { count: w.steps.count },
    actor,
    id: w.actor.id,
    definition: w.definition_urn,
    spawned: { ...(w.spawned.step !== undefined ? { step: w.spawned.step } : {}), at: w.spawned.at },
    turns: { count: w.turns.count, failed: w.turns.failed },
    needs: w.needs.map((n) => needOf(n, lanes)),
    spend: {
      ...(w.series ? { series: w.series } : {}),
      caps: (w.caps ?? []).map(capOf),
      ...(session ? { session: capOf(session) as SpendCap } : {}),
      mode: w.spend.mode,
      onExhausted: w.spend.on_exhausted,
    },
    // the messages are a ledger reader's (who reads the ledger too; the node omits an empty list): the count alone is the row's
    ...(inbox && (inbox.messages || w.ledger) ? {
      inbox: {
        waiting: (inbox.messages ?? []).map((m) => ({
          seq: m.seq,
          kind: m.kind,
          from: m.from_agent ? nameOf(m.from_agent) : null,
          ...(m.speaker ? { speaker: m.speaker.participant } : {}),
          at: m.at,
        })),
        refuses: inbox.refuses ?? [],
        refused: inbox.refused ? [{ role: inbox.refused.role, count: inbox.refused.count, lastAt: inbox.refused.at, last: true }] : [],
      },
    } : {}),
    ...(w.outbox ? { outbox: { sent, byKind: w.outbox.by_kind } } : {}),
    bindings: { ...(parent ? { parent } : {}), children, edges },
    others,
    ...(corr ? {
      correspondents: {
        sentTo: corr.sent_to.map((c) => ({ name: names.get(c.id) ?? (c.name || c.id), messages: c.messages })),
        heardFrom: corr.heard_from.map((c) => ({ name: names.get(c.id) ?? (c.name || c.id), messages: c.messages })),
      },
    } : {}),
    ...(claim?.holder ? { claim: { node: claim.holder, epoch: claim.epoch, open: claim.live } } : {}),
    lifetime: {
      retryWakes: life.retry_wakes,
      ...(idleMs ? { idleMs } : {}),
      ...(life.max_lifetime_at ? { maxLifetimeAt: life.max_lifetime_at } : {}),
      crash: crashWords(life),
    },
    ...(w.state ? {
      state: {
        doc: w.state.document,
        ...(w.state.step ? { step: w.state.step } : {}),
        ...(w.state.release ? { release: w.state.release } : {}),
      },
    } : {}),
    ...(w.ledger ? {
      ledger: {
        costs: stepCostsOf(w.series ?? [], w.ledger.cost_micros),
        marks: ledgerMarksOf(w.ledger.recent, w.ledger.steps),
        rows: w.ledger.recent.map((r) => ledgerStepOf(r, names)),
      },
    } : {}),
  };
}

/**
 * The actor's page by its key. A plain key is the actor's name, which the route takes. A qualified one
 * (`stock (case-p8)`, a name the session repeats) is read by its name first, which answers one of them and the
 * roster; the key is found there (by its parent's key, or the id's head where a view without parents gave it), and
 * read again by that actor's id unless the first answer was it.
 */
export async function sessionActor(app: string, id: string, key: string): Promise<SessionActorRead> {
  const s = operatorSession(app, id);
  const first = (await s.actorView(bareName(key))) as WireSessionActorView;
  if (!isQualified(key)) return sessionActorOf(first);
  const roster = first.roster ?? [];
  const keys = keysOf(roster);
  const head = key.slice(key.lastIndexOf('(') + 1, -1);
  const target = roster.find((a) => keys.get(a.id) === key)?.id ?? roster.find((a) => a.name === bareName(key) && idHead(a.id) === head)?.id;
  if (!target) throw new ViewError({ code: 'not_found.actor', reason: `the session has no actor ${key}` });
  return sessionActorOf(target === first.actor.id ? first : ((await s.actorView(target)) as WireSessionActorView));
}
