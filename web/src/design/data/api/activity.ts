// The API source for a session's Activity: view/activity, on the node since
// AV (GET /v1/apps/{app}/sessions/{id}/view/activity[?before_activity=&limit=&actor=],
// docs/console-handoff.md "The Activity view, AV"). A ledger reader's route
// (participants with ledger.read), read through the operator's door
// (infra/api.ts). The sentences are the node's: a clause's verb and parts are
// taken as served, never rewritten; this maps the wire's names to the view's.
import { api } from '../../../infra/api';
import type {
  Act, ActClause, Activity, ActivityCause, ActivityCursor, ActivityFailure, ActivityNeed, ActivityTurn, SessionActivityView,
} from '../activityViews';
import type {
  WireAct, WireActClause, WireActivity, WireActivityCause, WireActivityFailure, WireActivityNeed, WireActivityTurn, WireSessionActivity,
} from './journalWire';
import { headFactsOf, keysOf, servedOf } from './words';

/**
 * A clause as served (its parts copied, so the view never shares the wire's arrays); an actor part named by its key
 * (`names`, keysOf), so a repeated name says whose it is (`stock (case-p8)`) and links to that one.
 */
export const clauseOf = (c: WireActClause, names: ReadonlyMap<string, string> = new Map()): ActClause => ({
  act: c.act, verb: c.verb, parts: c.parts.map((p) => ({ k: p.k, v: p.k === 'actor' && p.id ? names.get(p.id) ?? p.v : p.v, ...(p.id ? { id: p.id } : {}) })),
  ...(c.tone ? { tone: c.tone } : {}), ...(c.mechanical ? { mechanical: true } : {}),
});

export const causeOf = (c: WireActivityCause): ActivityCause => ({
  kind: c.kind, ...(c.from ? { from: c.from } : {}), ...(c.schedule ? { schedule: c.schedule } : {}),
  ...(c.type ? { type: c.type } : {}), ...(c.preview ? { preview: c.preview } : {}),
});

export const needOf = (n: WireActivityNeed): ActivityNeed => ({
  kind: n.kind, callId: n.call_id, ...(n.tool ? { tool: n.tool } : {}),
  prompt: n.prompt, promptBy: n.prompt_by,
  to: {
    ...(n.to.role ? { role: n.to.role } : {}), ...(n.to.participant ? { participant: n.to.participant } : {}),
    ...(n.to.operators ? { operators: true } : {}), ...(n.to.anyone ? { anyone: true } : {}),
  },
  ...(n.since ? { since: n.since } : {}),
});

export const failureOf = (f: WireActivityFailure): ActivityFailure => ({
  code: f.code, reason: f.reason, ...(f.retrying ? { retrying: true } : {}), ...(f.attempt ? { attempt: f.attempt } : {}),
});

export const turnOf = (t: WireActivityTurn): ActivityTurn => ({
  epoch: t.epoch,
  ...(t.woke ? { woke: {
    kind: t.woke.kind, ...(t.woke.call_id ? { callId: t.woke.call_id } : {}), ...(t.woke.tool ? { tool: t.woke.tool } : {}),
    ...(t.woke.from_agent ? { from: t.woke.from_agent } : {}),
  } } : {}),
  outcome: t.outcome, steps: t.steps, firstStep: t.first_step, lastStep: t.last_step, startedAt: t.started_at,
  ...(t.ended_at ? { endedAt: t.ended_at } : {}), cost: t.cost_micros,
});

/** Copies the fields a wire act has under the view's names; an absent one stays absent. */
export function actOf(a: WireAct, names: ReadonlyMap<string, string> = new Map()): Act {
  const out: Act = {
    key: a.key, kind: a.kind, at: a.at, turn: a.turn, steps: a.steps.map((r) => ({ from: r.from, to: r.to })),
    lead: clauseOf(a.lead, names), rest: a.rest.map((c) => clauseOf(c, names)),
  };
  const put = <K extends keyof Act>(k: K, v: Act[K] | undefined) => { if (v !== undefined && v !== null && v !== '') out[k] = v; };
  put('sessionStep', a.session_step);
  if (a.mechanical) out.mechanical = true;
  if (a.cause) out.cause = true;
  put('text', a.text);
  if (a.text_cut) out.textCut = true;
  put('model', a.model); put('provider', a.provider);
  put('tokensIn', a.tokens_in); put('tokensCached', a.tokens_cached); put('tokensOut', a.tokens_out);
  put('calls', a.calls ? [...a.calls] : undefined);
  put('cost', a.cost_micros);
  put('tool', a.tool); put('callId', a.call_id); put('argsPreview', a.args_preview); put('resultPreview', a.result_preview);
  put('error', a.error); put('durationMs', a.duration_ms);
  put('to', a.to); put('from', a.from); put('type', a.type); put('preview', a.preview);
  put('output', a.output ? [...a.output] : undefined); put('outputMore', a.output_more);
  put('waitedMs', a.waited_ms); put('answeredBy', a.answered_by); put('answer', a.answer);
  put('children', a.children ? [...a.children] : undefined); put('ended', a.ended); put('missing', a.missing ? [...a.missing] : undefined);
  put('activity', a.activity);
  put('workspace', a.workspace ? { ...a.workspace } : undefined);
  if (a.served) {
    out.served = {
      actor: a.served.actor, name: names.get(a.served.actor) ?? a.served.name, steps: a.served.steps,
      ...(a.served.from_step ? { fromStep: a.served.from_step } : {}), ...(a.served.to_step ? { toStep: a.served.to_step } : {}),
      ...(a.served.failed ? { failed: true } : {}),
    };
  }
  put('batch', a.batch ? a.batch.map(causeOf) : undefined); put('batchMore', a.batch_more);
  put('pending', a.pending);
  put('timers', a.timers ? [...a.timers] : undefined);
  put('event', a.event); put('spent', a.spent_micros);
  put('endReason', a.end_reason); put('limit', a.limit);
  if (a.outcome) out.outcome = { status: a.outcome.status, ...(a.outcome.end_reason ? { endReason: a.outcome.end_reason } : {}), ...(a.outcome.summary ? { summary: a.outcome.summary } : {}) };
  put('eval', a.eval); put('version', a.version); put('score', a.score); put('threshold', a.threshold);
  if (a.passed !== undefined && a.passed !== null) out.passed = a.passed;
  if (a.window) {
    const w = a.window;
    out.window = { ...(w.actor ? { actor: w.actor } : {}), turns: [...(w.turns ?? [])], fromStep: w.from_step, toStep: w.to_step, ...(w.whole ? { whole: true } : {}) };
  }
  if (a.grade) {
    const g = a.grade;
    out.grade = {
      id: g.id,
      source: {
        kind: g.source.kind, ...(g.source.run ? { run: g.source.run } : {}), ...(g.source.run_kind ? { runKind: g.source.run_kind } : {}),
        ...(g.source.probe ? { probe: g.source.probe } : {}), ...(g.source.monitor ? { monitor: g.source.monitor } : {}),
      },
      fromPos: g.from_pos, toPos: g.to_pos, ...(g.at ? { at: g.at } : {}),
    };
  }
  if (a.copy) out.copy = { kind: a.copy.kind, type: a.copy.type, ...(a.copy.from ? { from: a.copy.from } : {}), fromKind: a.copy.from_kind };
  if (a.inbox) out.inbox = { refuse: [...(a.inbox.refuse ?? [])], ...(a.inbox.reason ? { reason: a.inbox.reason } : {}), ...(a.inbox.message ? { message: a.inbox.message } : {}) };
  put('role', a.role); put('reason', a.reason);
  if (a.needs) out.needs = needOf(a.needs);
  if (a.failure) out.failure = failureOf(a.failure);
  if (a.refs && (a.refs.exchange || a.refs.http?.length || a.refs.call_id || a.refs.grade)) {
    out.refs = {
      ...(a.refs.exchange ? { exchange: a.refs.exchange } : {}), ...(a.refs.http?.length ? { http: [...a.refs.http] } : {}),
      ...(a.refs.call_id ? { callId: a.refs.call_id } : {}), ...(a.refs.grade ? { grade: a.refs.grade } : {}),
    };
  }
  return out;
}

/** An activity, its actors named by their keys (`names`, keysOf). */
export function activityItemOf(a: WireActivity, names: ReadonlyMap<string, string> = new Map()): Activity {
  return {
    id: a.id, actor: a.actor, name: names.get(a.actor) ?? a.name, n: a.n,
    causes: a.causes.map(causeOf),
    ...(a.follows ? { follows: { activity: a.follows.activity, step: a.follows.step } } : {}),
    startedAt: a.started_at, ...(a.ended_at ? { endedAt: a.ended_at } : {}),
    turns: a.turns.map(turnOf),
    steps: a.steps, cost: a.cost_micros, tokensIn: a.tokens_in, tokensOut: a.tokens_out, modelCalls: a.model_calls, toolCalls: a.tool_calls,
    ...(a.duration_ms !== undefined ? { durationMs: a.duration_ms } : {}),
    outcome: a.outcome,
    ...(a.expecting?.length ? { expecting: a.expecting.map((e) => ({ actor: e.actor, name: names.get(e.actor) ?? e.name })) } : {}),
    acts: a.acts.map((x) => actOf(x, names)),
    quiet: a.quiet.map((q) => ({ kind: q.kind, count: q.count, steps: { from: q.steps.from, to: q.steps.to }, lead: clauseOf(q.lead, names) })),
    ...(a.mechanical ? { mechanical: true } : {}),
    ...(a.needs ? { needs: needOf(a.needs) } : {}),
    ...(a.failure ? { failure: failureOf(a.failure) } : {}),
  };
}

/** The body's people, actors and activities as the view's: everything but the head, which each source gives its own way. */
export function activityBodyOf(w: Pick<WireSessionActivity, 'people' | 'actors' | 'activities' | 'next' | 'total'>): Pick<SessionActivityView, 'people' | 'actors' | 'activities' | 'older' | 'total'> {
  // each actor by its key: its name, or `stock (case-p8)` where the name repeats
  const names = keysOf(w.actors);
  return {
    total: { activities: w.total.activities, mechanical: w.total.mechanical },
    people: w.people.map((p) => ({ id: p.id, subject: p.subject, ...(p.name ? { name: p.name } : {}), role: p.role, audience: p.audience })),
    actors: w.actors.map((a) => ({
      id: a.id, name: names.get(a.id) ?? a.name, kind: a.kind, ...(a.parent_id ? { parentId: a.parent_id } : {}),
      ...(a.description ? { description: a.description } : {}), ...(a.inline ? { inline: true } : {}),
    })),
    activities: w.activities.map((a) => activityItemOf(a, names)),
    ...(w.next ? { older: { beforeActivity: w.next.before_activity } } : {}),
  };
}

export function sessionActivityOf(w: WireSessionActivity): SessionActivityView {
  return {
    asOf: w.as_of, ...(w.served ? { served: servedOf(w.served) } : {}), head: headFactsOf(w.head, w.labels), labels: w.labels, ...activityBodyOf(w),
    ...(w.newer ? { newer: { after: w.newer.after, ...(w.newer.state !== undefined ? { state: w.newer.state } : {}), more: w.newer.more === true } } : {}),
  };
}

/** What a read asks for: the page before a cursor, or what is newer than a ledger position (`after`, with the `state` its page was served); one actor's activities (its id or name). */
export interface ActivityQuery {
  before?: ActivityCursor;
  after?: number;
  state?: string;
  actor?: string;
  /** A view at least as new as this ledger position (`at_least`): the viewer's own write (data/atLeast.ts). */
  atLeast?: number;
}

/** How many activities a page reads (the node's default; at most 500). */
export const ACTIVITY_PAGE = 50;

export function activityPath(app: string, id: string, q: ActivityQuery = {}): string {
  const p = new URLSearchParams({ limit: String(ACTIVITY_PAGE) });
  if (q.before) p.set('before_activity', q.before.beforeActivity);
  if (q.after !== undefined) p.set('after', String(q.after));
  if (q.after !== undefined && q.state !== undefined) p.set('state', q.state);
  if (q.actor) p.set('actor', q.actor);
  if (q.atLeast !== undefined) p.set('at_least', String(q.atLeast));
  return `/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/view/activity?${p.toString()}`;
}

/** A page of the session's activities. */
export async function sessionActivity(app: string, id: string, q: ActivityQuery = {}, read: <T>(path: string) => Promise<T> = api): Promise<SessionActivityView> {
  return sessionActivityOf(await read<WireSessionActivity>(activityPath(app, id, q)));
}
