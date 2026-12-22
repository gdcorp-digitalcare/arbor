// view/activity on both sources: the mock's three stories (the coding, the
// support and the team sessions) hold to the shape the node serves
// (docs/2026-11-08-design-console-views.md "Session Activity"), the API mapper reads a body as
// served, the pages merge, and the mock's Ledger links each row to the act
// that tells it.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { activityPath, sessionActivity, sessionActivityOf } from '../api/activity';
import type { WireSessionActivity } from '../api/journalWire';
import { activityFollow, activityLoaders, applyActivityForward, mergeActivityPages } from '../activity';
import { atLeastOf, forgetWrites, noteWrite } from '../atLeast';
import type { Activity } from '../activityViews';
import afterActivityJson from '../api/__fixtures__/view-activity-after.json';
import { activityViewOf } from '../mock/activity';
import { storyOf } from '../mock/activityStories';
import { linkedLedger, pageOf, resetLedgerMocks } from '../mock/ledger';
import { codingLedger, MOCK_CODING_SESSION } from '../mock/ledgerCoding';
import { MOCK_TEAM_SESSION, teamLedger } from '../mock/ledgerTeam';
import { ledgerViewOf } from '../mock/ledger';
import { resetLiveMocks, sessionOverviewView } from '../mock/session';
import { SESSION } from '../../story/pages/session-fixture';
import type { SessionLedgerView } from '../ledgerViews';

beforeEach(() => {
  resetLiveMocks();
  resetLedgerMocks();
});

const stories = (): [string, SessionLedgerView][] => [
  [MOCK_CODING_SESSION, codingLedger(MOCK_CODING_SESSION, sessionOverviewView(MOCK_CODING_SESSION))],
  [SESSION.id, ledgerViewOf(sessionOverviewView())],
  [MOCK_TEAM_SESSION, teamLedger(MOCK_TEAM_SESSION, sessionOverviewView(MOCK_TEAM_SESSION))],
];

describe('the mock\'s activity stories', () => {
  it('every activity\'s cost_micros is the sum of its acts\' cost_micros, on the wire and in the view; together the ledger\'s', () => {
    for (const [id, ledger] of stories()) {
      const body = storyOf(id, ledger);
      for (const a of body.activities) expect(a.cost_micros, `${id} ${a.name}:${a.n}`).toBe(a.acts.reduce((n, x) => n + (x.cost_micros ?? 0), 0));
      const view = activityViewOf(id, ledger, {}, 1000);
      for (const a of view.activities) expect(a.cost, `${id} ${a.name}:${a.n}`).toBe(a.acts.reduce((n, x) => n + (x.cost ?? 0), 0));
      expect(body.activities.reduce((n, a) => n + a.cost_micros, 0), id).toBe(ledger.rows.reduce((n, r) => n + r.cost, 0));
    }
  });

  it('every act names steps the ledger holds, runs of its own actor\'s (V11); the workspace\'s only in `served`; a judgement its window\'s', () => {
    for (const [id, ledger] of stories()) {
      const byStep = new Map(ledger.rows.map((r) => [r.step, r]));
      for (const a of storyOf(id, ledger).activities) {
        for (const x of a.acts) {
          expect(x.steps.length, `${id} ${a.name} ${x.lead.verb}`).toBeGreaterThan(0);
          if (x.kind === 'judged') for (const r of x.steps) expect(r.from >= x.window!.from_step && r.to <= x.window!.to_step, `${id} judged`).toBe(true);
          for (const r of x.steps) for (let n = r.from; n <= r.to; n++) {
            expect(byStep.get(n)?.actor, `${id} ${a.name} ${x.lead.verb} step ${n}`).toBe(a.name);
          }
          if (x.served) for (let n = x.served.from_step!; n <= x.served.to_step!; n++) expect(byStep.get(n)?.actor).toBe(x.served.name);
          expect(x.lead.verb, `${id}: no act has an empty verb`).not.toBe('');
        }
      }
    }
  });

  it('a started act names its child\'s first activity, which the story holds; ids are `<actor id>:<epoch>`', () => {
    for (const [id, ledger] of stories()) {
      const acts = storyOf(id, ledger).activities;
      const ids = new Set(acts.map((a) => a.id));
      for (const a of acts) {
        expect(a.id).toBe(`${a.actor}:${a.turns[0]!.epoch}`);
        for (const x of a.acts) if (x.activity) expect(ids.has(x.activity), `${id} ${x.lead.verb} → ${x.activity}`).toBe(true);
      }
    }
  });

  it('between them they carry every part of the shape: needs, approvals, failure, a crash\'s batch, a refusal, a judgement, quiet, a copy, follows, expecting, bookkeeping, output', () => {
    const all = stories().flatMap(([id, l]) => storyOf(id, l).activities);
    const acts = all.flatMap((a) => a.acts);
    expect(all.some((a) => a.needs?.kind === 'approval' && a.needs.prompt_by === 'app')).toBe(true);
    expect(all.some((a) => a.needs?.kind === 'approval' && a.needs.prompt_by === 'node' && a.needs.to.anyone)).toBe(true);
    const approvals = acts.filter((x) => x.kind === 'asked_person' && x.type === 'approval');
    expect(approvals.some((x) => x.needs && x.lead.verb === 'Waiting on' && x.lead.tone === 'warn')).toBe(true);
    expect(approvals.some((x) => x.answer === 'approved' && x.rest[0]?.verb === 'Approved')).toBe(true);
    expect(approvals.some((x) => x.answer === 'denied' && x.error && x.lead.tone === 'bad' && x.rest[0]?.verb === 'Denied')).toBe(true);
    expect(acts.filter((x) => x.kind === 'asked_person').every((x) => x.type === 'approval')).toBe(true);
    expect(acts.some((x) => x.kind === 'judged' && x.window && x.grade && x.refs?.grade === x.grade.id)).toBe(true);
    expect(acts.some((x) => x.copy?.kind === 'outbox' && x.lead.verb === 'Copied')).toBe(true);
    expect(all.flatMap((a) => a.quiet).every((qr) => qr.lead.verb === 'Took')).toBe(true);
    expect(all.some((a) => a.failure && a.outcome === 'parked')).toBe(true);
    expect(all.some((a) => a.failure && a.outcome === 'failed')).toBe(true);
    expect(acts.some((x) => x.kind === 'crashed' && x.batch?.length)).toBe(true);
    expect(acts.some((x) => x.kind === 'refused' && x.type === 'inbox' && x.role)).toBe(true);
    expect(acts.some((x) => x.type === 'inbox_refused' && x.mechanical)).toBe(true);
    expect(acts.some((x) => x.kind === 'judged' && x.passed === false)).toBe(true);
    expect(all.some((a) => a.quiet.length > 0)).toBe(true);
    expect(all.some((a) => a.follows)).toBe(true);
    expect(all.some((a) => a.expecting?.length && !a.ended_at && a.outcome === 'replied')).toBe(true);
    expect(all.some((a) => a.mechanical)).toBe(true);
    expect(acts.some((x) => x.output?.length && x.output_more)).toBe(true);
    expect(acts.some((x) => x.kind === 'waited' && x.children?.length === 3)).toBe(true);
  });

  it('the team\'s timer activity follows the activity and the step that set the timer', () => {
    const [id, ledger] = stories()[2]!;
    const acts = storyOf(id, ledger).activities;
    const timer = acts.find((a) => a.causes.some((c) => c.kind === 'timer'))!;
    const setter = acts.find((a) => a.id === timer.follows!.activity)!;
    expect(setter.acts.some((x) => x.timers?.length && x.steps.some((r) => r.from <= timer.follows!.step && r.to >= timer.follows!.step))).toBe(true);
  });
});

describe('the mock\'s Ledger, linked to the account', () => {
  it('each row names its activity and the first act that claimed its step; a quiet step names no act', async () => {
    const v = await linkedLedger(MOCK_CODING_SESSION, Date.parse(sessionOverviewView(MOCK_CODING_SESSION).asOf));
    const acts = storyOf(MOCK_CODING_SESSION, v).activities;
    for (const r of v.rows) {
      const link = r.activity;
      expect(link, `step ${r.step}`).toBeDefined();
      const a = acts.find((x) => x.id === link!.id)!;
      if (link!.key === undefined) { expect(a.quiet.some((qr) => r.step >= qr.steps.from && r.step <= qr.steps.to)).toBe(true); continue; }
      const act = a.acts.find((x) => x.key === link!.key)!;
      const covered = act.steps.some((s) => r.step >= s.from && r.step <= s.to) || (act.served !== undefined && r.step >= act.served.from_step! && r.step <= act.served.to_step!);
      expect(covered, `step ${r.step}`).toBe(true);
    }
    // a workspace's rows name the asker's activity
    expect(v.rows.filter((r) => r.actor === 'ext').every((r) => r.activity!.id.startsWith(acts.find((a) => a.name === 'extender' && a.n === 2)!.actor))).toBe(true);
  });

  it('the turns (S11): one a claim, whole on any page that holds a step of it, each with its activity', async () => {
    const v = await linkedLedger(MOCK_TEAM_SESSION, Date.parse(sessionOverviewView(MOCK_TEAM_SESSION).asOf));
    const page = pageOf(v, undefined, 5);
    expect(page.turns!.every((t) => page.rows.some((r) => r.actor === t.actor && r.epoch === t.epoch))).toBe(true);
    const front2 = v.turns!.find((t) => t.actor === 'front' && t.epoch === 2)!;
    expect([front2.firstStep, front2.lastStep, front2.steps, front2.outcome]).toEqual([2, 3, 2, 'waiting']);
    expect(front2.activity).toMatch(/:2$/);
  });
});

describe('the mock\'s pages', () => {
  it('newest last, `limit` before the cursor, the cursor the page\'s first; one actor by name', () => {
    const [id, ledger] = stories()[2]!;
    const all = activityViewOf(id, ledger, {}, 1000).activities;
    const p1 = activityViewOf(id, ledger, {}, 6);
    expect(p1.activities.map((a) => a.id)).toEqual(all.slice(-6).map((a) => a.id));
    expect(p1.older).toEqual({ beforeActivity: p1.activities[0]!.id });
    const p2 = activityViewOf(id, ledger, { before: p1.older! }, 6);
    expect(p2.activities.map((a) => a.id)).toEqual(all.slice(-12, -6).map((a) => a.id));
    const merged = mergeActivityPages(p1, [p2]);
    expect(merged.activities.map((a) => a.id)).toEqual(all.slice(-12).map((a) => a.id));
    expect(merged.older).toEqual(p2.older);
    expect(new Set(activityViewOf(id, ledger, { actor: 'translator' }, 1000).activities.map((a) => a.name))).toEqual(new Set(['translator']));
  });
});

describe('the pages across a refresh', () => {
  const story = () => {
    const [id, ledger] = stories()[2]!;
    const p1 = activityViewOf(id, ledger, {}, 6);
    const p2 = activityViewOf(id, ledger, { before: p1.older! }, 6);
    return { p1, p2 };
  };

  it('keeps an activity an earlier read held when the newest page has moved on, in order', () => {
    const { p1, p2 } = story();
    const seen = new Map();
    const first = mergeActivityPages(p1, [p2], seen);
    // the newest page slides: its oldest activity leaves it, the older page's cursor stays where it was
    const slid = { ...p1, activities: p1.activities.slice(1) };
    const again = mergeActivityPages(slid, [p2], seen);
    expect(again.activities.map((a) => a.id)).toEqual(first.activities.map((a) => a.id));
  });

  it('puts an older page loaded after a refresh before the rows already held, and updates a row in place', () => {
    const { p1, p2 } = story();
    const seen = new Map();
    mergeActivityPages(p1, [], seen);
    const changed = { ...p1, activities: p1.activities.map((a, i) => (i === 1 ? { ...a, steps: a.steps + 9 } : a)) };
    const merged = mergeActivityPages(changed, [p2], seen);
    expect(merged.activities.map((a) => a.id)).toEqual([...p2.activities, ...p1.activities].map((a) => a.id));
    expect(merged.activities.find((a) => a.id === p1.activities[1]!.id)!.steps).toBe(p1.activities[1]!.steps + 9);
  });
});

describe('the API source', () => {
  it('reads view/activity with its limit, cursor and actor; the clauses as served', async () => {
    const [id, ledger] = stories()[0]!;
    const body = storyOf(id, ledger);
    const wire: WireSessionActivity = {
      as_of: ledger.asOf,
      head: { id, app: 'support', release: '0.1.0', revision: 2, placement: 'store-east', status: 'running', state: 'waiting', kind: 'live', created_at: ledger.head.opened, elapsed_ms: 1000 },
      labels: [{ key: 'name', value: 'slug-fix' }], ...body, next: { before_activity: body.activities[0]!.id },
      total: { activities: 9, mechanical: 2 },
    };
    const read = vi.fn(async (_path: string) => wire);
    const v = await sessionActivity('support', id, { before: { beforeActivity: 'x:3' }, actor: 'extender' }, read as never);
    expect(read.mock.calls[0]![0]).toMatch(new RegExp(`^/v1/apps/support/sessions/${id}/view/activity\\?limit=50&before_activity=x%3A3&actor=extender$`));
    expect(activityPath('code-fixer', 's')).toMatch(/^\/v1\/apps\/code-fixer\/sessions\/s\/view\/activity\?limit=50$/);
    expect(v.older).toEqual({ beforeActivity: body.activities[0]!.id });
    expect(v.head.label).toBe('slug-fix');
    const w2 = body.activities[1]!;
    const a2 = sessionActivityOf(wire).activities[1]!;
    expect(a2.acts.map((x) => x.lead)).toEqual(w2.acts.map((x) => x.lead));
    expect(a2.acts.find((x) => x.kind === 'asked')!.served).toEqual({ actor: w2.acts.find((x) => x.kind === 'asked')!.served!.actor, name: 'ext', steps: 3, fromStep: 8, toStep: 10 });
    expect(a2.needs).toMatchObject({ kind: 'approval', tool: 'ws_push', prompt: 'Push arbor/slug-fix to origin?', promptBy: 'app', to: { role: 'approver' } });
    expect(a2.quiet).toEqual([{ kind: 'settled', count: 3, steps: { from: 32, to: 34 }, lead: { act: 'noted', verb: 'Took', parts: [{ k: 'text', v: '3 turns that changed nothing' }], mechanical: true } }]);
    expect(v.total).toEqual({ activities: 9, mechanical: 2 });
    const j = a2.acts.find((x) => x.kind === 'judged')!;
    expect(j.grade!.id).toBe(j.refs!.grade);
    expect(j.window).toMatchObject({ fromStep: 23, toStep: 29 });
    expect(sessionActivityOf(wire).actors.find((a) => a.name === 'ext')).toMatchObject({ kind: 'workspace', inline: true });
  });
});

describe('a forward read of view/activity applied to the view it was read from (applyActivityForward)', () => {
  // the served forward body (testdata/views/view.activity.after.operator.json): the table's activity and the scout's
  const W = afterActivityJson as unknown as WireSessionActivity;
  const served = sessionActivityOf(W);
  const [table, scout] = served.activities as [Activity, Activity];
  const held = sessionActivityOf({ ...W, activities: [{ ...W.activities[0]!, acts: W.activities[0]!.acts.slice(0, 5) }], newer: { after: 50, state: 'S0' } });

  it('the served body: its cursor with the overlay\'s print, and the steps it tells', () => {
    expect(served.newer).toEqual({ after: 62, state: W.newer!.state, more: false });
    // the path that served it (S25), carried to the view and the follow's rule
    expect(W.served).toEqual({ by: 'fold' });
    expect(served.served).toEqual({ by: 'fold' });
    expect(activityFollow('fixtures', 's1').served(served)).toEqual({ by: 'fold' });
    const [app, id] = ['fixtures', 's1'];
    expect(activityPath(app, id, { after: 62, state: 'a b' })).toBe(`/v1/apps/${app}/sessions/${id}/view/activity?limit=50&after=62&state=a+b`);
  });

  it('swaps an activity by id (its acts the read\'s, by key), appends a new one, and takes the rest of the body from the read', () => {
    const next = applyActivityForward(held, { ...served, total: { activities: 9, mechanical: 2 } });
    expect(next.activities.map((a) => a.id)).toEqual([table.id, scout.id]);
    expect(next.activities[0]!.acts.map((x) => x.key)).toEqual(table.acts.map((x) => x.key));
    expect(next.total).toEqual({ activities: 9, mechanical: 2 });
    expect(next.newer).toEqual(served.newer);
  });

  it('an activity sent again unchanged keeps the object it was; a read that brings nothing is the view itself', () => {
    const whole = { ...held, activities: [table] };
    const next = applyActivityForward(whole, served);
    expect(next.activities[0]).toBe(table);
    const still = { ...served, activities: [], newer: whole.newer! };
    expect(applyActivityForward({ ...whole, asOf: served.asOf }, { ...still, asOf: served.asOf, head: whole.head, labels: whole.labels, people: whole.people, actors: whole.actors, total: whole.total })).toEqual({ ...whole, asOf: served.asOf });
    const same = { ...whole, asOf: served.asOf };
    expect(applyActivityForward(same, { ...still, asOf: served.asOf, head: same.head, labels: same.labels, people: same.people, actors: same.actors, total: same.total })).toBe(same);
  });

  it('an act the read no longer has is gone from the page (matched by key, never by index)', () => {
    const whole = { ...held, activities: [table] };
    // the read's table: its `said` at 59.1 gone (taken by the reply), a new act at the end
    const resent: Activity = { ...table, acts: [...table.acts.filter((x) => x.key !== '59.1'), { ...table.acts.at(-1)!, key: '61' }] };
    const next = applyActivityForward(whole, { ...served, activities: [resent] });
    expect(next.activities[0]!.acts.map((x) => x.key)).toEqual(['45', '45.1', '45.2', '49', '49.1', '59', '60', '61']);
  });

  it('sorts stably by started_at after applying: an activity whose start moved takes its new place', () => {
    const whole = { ...held, activities: [table, scout] };
    const moved: Activity = { ...table, startedAt: '2026-10-04T12:00:12Z' };
    const third: Activity = { ...scout, id: `${scout.id}x`, startedAt: '2026-10-04T12:00:11Z' };
    const next = applyActivityForward(whole, { ...served, activities: [moved, third] });
    // the table's new start ties the scout's: the order served before it is kept among equal times
    expect(next.activities.map((a) => a.id)).toEqual([third.id, table.id, scout.id]);
  });
});

describe('view/activity after the viewer\'s own write (`at_least`)', () => {
  it('the newest page and the forward read send it while it is owed; a read whose head reached it settles it', async () => {
    forgetWrites();
    const W = afterActivityJson as unknown as WireSessionActivity;
    const [app, id] = ['fixtures', 's1'];
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      urls.push(String(input));
      return new Response(JSON.stringify(urls.length === 1 ? { ...W, newer: { after: 50, state: 'S0' } } : W), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    noteWrite(app, id, 55);
    await activityLoaders(app, id).api();
    expect(urls[0]).toBe(`/v1/apps/${app}/sessions/${id}/view/activity?limit=50&at_least=55`);
    expect(atLeastOf(app, id)).toBe(55);
    await activityFollow(app, id).read({ after: 50, state: 'S0' });
    expect(urls[1]).toBe(`/v1/apps/${app}/sessions/${id}/view/activity?limit=50&after=50&state=S0&at_least=55`);
    expect(atLeastOf(app, id)).toBeUndefined();
    vi.restoreAllMocks();
  });
});
