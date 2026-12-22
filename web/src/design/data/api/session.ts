// The API source for a session's Overview: view/overview, on the node now
// (GET /v1/apps/{app}/sessions/{id}/view/overview, docs/console-handoff.md "Console
// views of 2026-11-09" item 1). It is a participant route (a session reader),
// so it is read through the other door, @arbor/client (infra/client.ts), with
// the same stored token; an operator is a ledger reader and gets the spend
// and steps a participant does not. The wire is mapped to the page's shape
// here (wire.ts → views.ts); the parts the view does not carry (the grades,
// the memory notes, the documents: the modules' own views) are left absent.
import { operatorSession } from '../../../infra/client';
import type { SessionOverviewView } from '../views';
import type { WireSessionOverview } from './wire';
import { activityOf, capOf, headOf, lanesOf, ledgerReaderOnly, namesOf, needOf, topologyNodeOf } from './words';

/** How long after their last activity a participant still counts as active: the mock's window, the console's own judgement. */
export const ACTIVE_WINDOW_MS = 15 * 60_000;

export function sessionOverviewOf(w: WireSessionOverview): SessionOverviewView {
  if (!w.spend || !w.steps) throw ledgerReaderOnly('spend and steps');
  const lanes = lanesOf(w.actors);
  const names = namesOf(w.actors);
  // a bound actor names its participant by id: the participants' names, never their subjects
  const people = new Map(w.participants.filter((p) => p.name).map((p) => [p.id, p.name!]));
  const now = Date.parse(w.as_of);
  const turn = w.steps.turn;
  return {
    asOf: w.as_of,
    head: headOf(w.head, w.activity[0]?.at, w.labels),
    spend: {
      spent: w.spend.spent_micros,
      ...(w.spend.budget_micros ? { cap: w.spend.budget_micros } : {}),
      series: w.spend.series,
      mode: w.spend.mode,
      onExhausted: w.spend.on_exhausted,
      caps: w.spend.cap_lines.map(capOf),
    },
    steps: {
      count: w.steps.count,
      ...(turn ? { turn: { actor: names.get(turn.agent) ?? turn.actor, number: turn.epoch, step: turn.step } } : {}),
    },
    needsMe: w.needs_me.map((n) => needOf(n, lanes, names)),
    errors: w.errors?.count ?? 0,
    participants: w.participants.map((p) => {
      const last = p.last_active_at ?? undefined;
      return {
        identity: p.subject,
        audience: p.audience,
        seat: p.role,
        joinedAt: p.joined_at,
        ...(last ? { lastActiveAt: last } : {}),
        ...(p.left_at ? { leftAt: p.left_at } : {}),
        active: !p.left_at && last !== undefined && now - Date.parse(last) < ACTIVE_WINDOW_MS,
        ...(p.you ? { you: true } : {}),
      };
    }),
    labels: w.labels,
    miniTopology: w.actors.map((a) => topologyNodeOf(a, lanes, names, people)),
    recentActivity: w.activity.map((r) => activityOf(r, names, lanes)),
  };
}

export async function sessionOverview(app: string, id: string): Promise<SessionOverviewView> {
  return sessionOverviewOf((await operatorSession(app, id).view('overview')) as WireSessionOverview);
}
