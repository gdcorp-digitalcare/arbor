// The bodies the node serves for view/activity, as the backend keeps them for
// its own printout (cli/testdata/activity): the mapper reads every one, every
// act and clause is one the page can draw, and an activity's cost is its acts'.
// The second survey's fields (V11 to V18) hold on every body: every act names
// its steps, a judgement its window and its grade, an approval is one act with
// its type, a need says why and who may answer, a copy is typed and in words,
// a quiet run has its clause, the view its total.
import { describe, expect, it } from 'vitest';
import { sessionActivityOf } from '../api/activity';
import type { WireAct, WireActivityNeed, WireSessionActivity } from '../api/journalWire';
import { ACT_ICON, OUTCOME, actIconKey } from '../../pages/session/ActivityWords';

const files = import.meta.glob<{ default: WireSessionActivity }>('../../../../../cli/testdata/activity/*.json', { eager: true });
const bodies: [string, WireSessionActivity][] = Object.entries(files).map(([path, m]) => [path.split('/').pop() ?? path, m.default]);
const acts = (body: WireSessionActivity) => body.activities.flatMap((a) => a.acts.map((x) => ({ a, x })));
const allActs = () => bodies.flatMap(([, b]) => acts(b).map(({ x }) => x));

/** A need as V18 serves it: why, by whom, and who may answer. */
function expectNeed(n: WireActivityNeed, where: string) {
  expect(n.prompt, `prompt of ${where}`).toBeTruthy();
  expect(['app', 'node'], `prompt_by of ${where}`).toContain(n.prompt_by);
  expect(n.to, `to of ${where}`).toBeTruthy();
  expect(Object.values(n.to).some(Boolean), `to of ${where} names someone`).toBe(true);
}

const isApproval = (x: WireAct) => x.kind === 'asked_person' && (x.needs?.kind === 'approval' || x.answer === 'approved' || x.answer === 'denied' || x.answer === 'timed_out');

describe('view/activity as served', () => {
  it('finds the served bodies', () => {
    expect(bodies.length).toBeGreaterThan(10);
  });

  it.each(bodies)('%s: the page can draw it', (_name: string, body: WireSessionActivity) => {
    const view = sessionActivityOf(body);
    expect(view.activities.length).toBe(body.activities.length);
    for (const a of view.activities) {
      expect(OUTCOME[a.outcome], `outcome ${a.outcome}`).toBeDefined();
      for (const act of a.acts) {
        expect(ACT_ICON[actIconKey(act)], `icon of ${act.kind}`).toBeDefined();
        for (const c of [act.lead, ...act.rest]) {
          expect(ACT_ICON[c.act], `clause ${c.act}`).toBeDefined();
          expect(c.verb, `verb of ${c.act}`).not.toBe('');
        }
        expect(act.steps.length, `steps of ${act.kind} in ${a.id}`).toBeGreaterThan(0);
        for (const r of act.steps) expect(r.from, `a run of ${act.kind} in ${a.id}`).toBeLessThanOrEqual(r.to);
      }
      for (const q of a.quiet) {
        expect(q.lead.verb, `a quiet run of ${a.id} is told`).not.toBe('');
        expect(ACT_ICON[q.lead.act], `quiet clause ${q.lead.act}`).toBeDefined();
      }
    }
  });

  it.each(bodies)('%s: every act carries a key, unique in the session, and the view keeps it as served (S22)', (_name: string, body: WireSessionActivity) => {
    const served = body.activities.flatMap((a) => a.acts.map((x) => x.key));
    expect(served.every((k) => typeof k === 'string' && k !== '')).toBe(true);
    expect(new Set(served).size, 'unique in the session').toBe(served.length);
    const view = sessionActivityOf(body);
    expect(view.activities.flatMap((a) => a.acts.map((x) => x.key))).toEqual(served);
  });

  it.each(bodies)('%s: an activity costs what its acts cost', (_name: string, body: WireSessionActivity) => {
    for (const a of body.activities) {
      const acts = a.acts.reduce((n, act) => n + ((act as { cost_micros?: number }).cost_micros ?? 0), 0);
      expect(acts, a.id).toBe(a.cost_micros);
    }
  });

  it.each(bodies)('%s: the total counts the activities and the bookkeeping among them (V13)', (_name: string, body: WireSessionActivity) => {
    expect(body.total).toBeDefined();
    expect(body.total.activities).toBeGreaterThanOrEqual(body.activities.length);
    expect(body.total.mechanical).toBeLessThanOrEqual(body.total.activities);
    if (!body.next) expect(body.total.mechanical).toBe(body.activities.filter((a) => a.mechanical).length);
    expect(sessionActivityOf(body).total).toEqual({ activities: body.total.activities, mechanical: body.total.mechanical });
  });

  it.each(bodies)('%s: a need says why and who may answer, on the activity and on its act (V18)', (_name: string, body: WireSessionActivity) => {
    for (const a of body.activities) {
      if (a.needs) expectNeed(a.needs, a.id);
      for (const x of a.acts) if (x.needs) expectNeed(x.needs, `${x.kind} in ${a.id}`);
    }
  });

  it.each(bodies)('%s: an approval is one act, `asked_person` with its type; no call act beside it (V15)', (_name: string, body: WireSessionActivity) => {
    for (const a of body.activities) {
      for (const x of a.acts.filter(isApproval)) {
        expect(x.type, `type of ${x.call_id}`).toBe('approval');
        expect(x.lead.verb, `verb of ${x.call_id}`).toBe(x.answer ? 'Asked' : 'Waiting on');
        expect(a.acts.filter((y) => y.call_id === x.call_id && y !== x), `another act of ${x.call_id}`).toEqual([]);
      }
    }
  });

  it.each(bodies)('%s: a judgement names its window, its steps and its grade (V14, V16)', (_name: string, body: WireSessionActivity) => {
    for (const { a, x } of acts(body).filter(({ x }) => x.kind === 'judged')) {
      expect(x.window, `window in ${a.id}`).toBeDefined();
      expect(x.steps.length).toBeGreaterThan(0);
      for (const r of x.steps) {
        expect(r.from).toBeGreaterThanOrEqual(x.window!.from_step);
        expect(r.to).toBeLessThanOrEqual(x.window!.to_step);
      }
      expect(x.grade?.id, `grade in ${a.id}`).toBeTruthy();
      expect(x.refs?.grade).toBe(x.grade!.id);
      expect(sessionActivityOf(body).activities.find((v) => v.id === a.id)!.acts.find((v) => v.kind === 'judged')!.grade!.id).toBe(x.grade!.id);
    }
  });

  it.each(bodies)('%s: a copy is typed and told in words, never as JSON (V17)', (_name: string, body: WireSessionActivity) => {
    for (const { a, x } of acts(body)) {
      const reads = x.lead.parts.some((p) => p.v.includes('\'s copy of'));
      if (x.lead.verb === 'Copied' || reads) {
        expect(x.copy, `copy of ${x.kind} in ${a.id}`).toBeDefined();
        expect(['heard', 'outbox', 'relay']).toContain(x.copy!.kind);
      }
      if (x.copy) for (const p of x.lead.parts) expect(p.v.trimStart().startsWith('{'), `JSON in a copy in ${a.id}`).toBe(false);
    }
  });

  it('between them the bodies carry the wave: a waiting approval and a granted one, a judgement with its grade, a copy, a quiet run, an inbox control, a refusal at the door', () => {
    const xs = allActs();
    expect(xs.some((x) => isApproval(x) && x.needs)).toBe(true);
    expect(xs.some((x) => isApproval(x) && x.answer === 'approved')).toBe(true);
    expect(xs.some((x) => x.kind === 'judged' && x.grade)).toBe(true);
    expect(xs.some((x) => x.copy?.kind === 'outbox') && xs.some((x) => x.copy?.kind === 'relay') && xs.some((x) => x.copy?.kind === 'heard')).toBe(true);
    expect(bodies.some(([, b]) => b.activities.some((a) => a.quiet.length > 0))).toBe(true);
    expect(xs.some((x) => x.inbox)).toBe(true);
    expect(xs.some((x) => x.kind === 'refused' && x.type === 'inbox' && x.role)).toBe(true);
  });
});
