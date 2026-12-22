// view/ledger's mappers (the Ledger's timeline) and view/ledger/{step}'s (the
// step's drawer and page) against bodies a real node sent (the design-kit
// node, 2026-11-10, after the backend's fix pass): seed-team (front spawning
// two researchers, both closed since), seed-supervisor (three crashes, a park),
// seed-echo read with limit=6 (a page with an older one before it; its
// cursor brought to K1's `before_step` by hand), and seed-held-calls' refund:
// its timeline captured while the refund was held (2026-11-09) and brought to
// the fixed wire by hand (the held mark on the row whose call is held and on
// the step that staged it, each with its call_id; `notes` on every row; no
// `next` at the end; K1's `woke`, `results`, the previews and the model call
// from its step read), its steps 2 and 3 read since (the approval timed out an
// hour later); and a small synthetic coding session on K1's wire (invented
// content: two pages, a step read and its exchange).
import { describe, expect, it } from 'vitest';
import { jsonOrText, ledgerPath, ledgerStep, ledgerStepDetailOf, sessionLedgerOf } from '../ledger';
import { applyLedgerForward } from '../../ledger';
import type { WireSessionLedger, WireSessionStep } from '../journalWire';
import teamJson from '../__fixtures__/view-ledger-team.json';
import heldJson from '../__fixtures__/view-ledger-held.json';
import supervisorJson from '../__fixtures__/view-ledger-supervisor.json';
import echoPageJson from '../__fixtures__/view-ledger-echo-page.json';
import stepHeld2Json from '../__fixtures__/view-ledger-step-held-2.json';
import stepHeld3Json from '../__fixtures__/view-ledger-step-held-3.json';
import stepTeam2Json from '../__fixtures__/view-ledger-step-team-2.json';
import codingPage1Json from '../__fixtures__/view-ledger-coding-page1.json';
import codingPage2Json from '../__fixtures__/view-ledger-coding-page2.json';
import aroundJson from '../__fixtures__/view-ledger-around.json';
import afterJson from '../__fixtures__/view-ledger-after.json';
import { summaryOf, inGroup, needsMe } from '../../../pages/session/LedgerWords';

const TEAM = teamJson as unknown as WireSessionLedger;
const HELD = heldJson as unknown as WireSessionLedger;
const SUPERVISOR = supervisorJson as unknown as WireSessionLedger;
const ECHO_PAGE = echoPageJson as unknown as WireSessionLedger;
const STEP_HELD_2 = stepHeld2Json as unknown as WireSessionStep;
const STEP_HELD_3 = stepHeld3Json as unknown as WireSessionStep;
const STEP_TEAM_2 = stepTeam2Json as unknown as WireSessionStep;

describe('view/ledger on the timeline', () => {
  const v = sessionLedgerOf(TEAM);

  it('keeps the head, the step count and every step in order, numbered by the session', () => {
    expect(v.head).toMatchObject({ id: TEAM.head.id, app: 'seed-team', revision: 'r2', state: 'idle' });
    expect(v.steps).toEqual({ count: 16 });
    expect(v.rows.map((r) => r.step)).toEqual([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16]);
  });

  it('lanes the actors in tree order, a child from the step that spawned it to the step that closed it', () => {
    expect(v.actors.map((a) => [a.name, a.lane, a.from, a.closedAt])).toEqual([
      ['front', 1, 0, undefined], ['lisbon-climate', 2, 3, 14], ['porto-climate', 3, 3, 15],
    ]);
  });

  it('names senders and addressees by name, the outside as null, and the step a message came from', () => {
    const spawn = v.rows[2]!;
    expect(spawn).toMatchObject({ actor: 'front', kind: 'spawned', epoch: 2, turnStep: 2, final: true });
    expect(spawn.sent.filter((m) => m.spawn).map((m) => m.to)).toEqual(['lisbon-climate', 'porto-climate']);
    expect(spawn.sent.at(-1)).toMatchObject({ kind: 'status', to: null });
    expect(spawn.marks).toEqual([{ kind: 'spawn', detail: 'spawned' }, { kind: 'spawn', detail: 'spawned' }]);
    const report = v.rows[5]!;
    expect(report.consumed).toMatchObject([{ kind: 'child_report', from: 'porto-climate', fromStep: 5 }]);
    expect(summaryOf(report)).toBe('consumed child_report from porto-climate');
  });

  it('keeps every call a step recorded, and the fork position apart from the row\'s', () => {
    const called = v.rows[1]!;
    expect(called.calls!.map((c) => c.tool)).toEqual(['spawn', 'spawn', 'join']);
    expect(inGroup(called, 'calls')).toBe(true);
    expect(v.rows[2]).toMatchObject({ pos: 1794, forkAt: 1801, forkPoint: true });
  });

  it('leaves out what the node\'s row lacks: the bindings, memory and state keys, the live tail', () => {
    for (const r of v.rows) for (const part of ['bound', 'remembered', 'changed', 'call'] as const) expect(r[part]).toBeUndefined();
    expect(v.tail).toBeUndefined();
    expect(v.grades).toEqual([]);
  });

  it('a page that holds the first step has no `next`, and so no older page', () => {
    expect(TEAM.next).toBeUndefined();
    expect(v.older).toBeUndefined();
  });
});

describe('a page of the ledger with an older one before it', () => {
  it('carries the cursor the node gives: the session step the older page ends before, this page\'s first', () => {
    const v = sessionLedgerOf(ECHO_PAGE);
    expect(v.rows.map((r) => r.step)).toEqual([2]);
    expect(v.older).toEqual({ beforeStep: 2 });
    // four replies to the outside are one `replied`
    expect(summaryOf(v.rows[0]!)).toBe('consumed user_msg · replied');
  });
});

describe('what waits on a human', () => {
  const v = sessionLedgerOf(HELD);

  it('a call still held carries the node\'s open held mark, named for the row\'s call, so needs-me finds the step', () => {
    const step = v.rows.find((r) => r.step === 2)!;
    expect(step.calls).toEqual([{ tool: 'refund', state: 'held', callId: HELD.rows[1]!.calls[0]!.call_id, open: true, argsPreview: 'order: 8, amount: 250' }]);
    expect(step.marks).toMatchObject([{ kind: 'held', detail: 'refund held', open: true }]);
    expect(needsMe(step)).toBe(true);
    expect(summaryOf(step)).toBe('consumed user_msg · consumed user_msg · called refund (held)');
  });

  it('the step that staged the hold is marked too, in its request\'s words; the console adds no mark of its own', () => {
    const staged = v.rows.find((r) => r.step === 3)!;
    expect(staged.marks).toMatchObject([{ kind: 'held', detail: 'approval requested', open: true }]);
    expect(v.rows.find((r) => r.step === 1)!.marks).toEqual([]);
  });

  it('crashes and the park are said in words, open while the actor is parked', () => {
    const r = sessionLedgerOf(SUPERVISOR);
    expect(r.rows.filter((x) => x.kind === 'failed').map((x) => x.marks)).toEqual(Array(3).fill([{ kind: 'failed', detail: 'turn crashed', open: true }]));
    const park = r.rows[6]!;
    expect(park).toMatchObject({ kind: 'parked', marks: [{ kind: 'park', detail: 'parked', open: true }] });
    expect(park.sent).toMatchObject([{ kind: 'error', to: null }, { kind: 'park', to: 'supervisor' }]);
  });
});

describe('a step\'s commit from view/ledger/{step}', () => {
  it('has the messages with their payloads and times, the call with its arguments and the result a later step recorded', () => {
    const d = ledgerStepDetailOf(STEP_HELD_2);
    expect(d).toMatchObject({ step: 2, actor: 'front', epoch: 2, turnStep: 1, final: false, cost: 106, forkAt: 1670 });
    expect(d.consumed.map((m) => [m.seq, m.kind, m.at, m.payload])).toEqual([
      [1629, 'user_msg', '2026-11-10T00:59:26.733655Z', { text: 'Hi, I was overcharged.' }],
      [1634, 'user_msg', '2026-11-10T00:59:26.733655Z', { text: 'Please refund order 8, it was $250' }],
    ]);
    expect(d.calls).toEqual([{
      tool: 'refund', state: 'held', callId: 'chatcmpl-tool-859992d27c4d4c4e',
      arguments: { order: '8', amount: 250 }, result: { error: 'approval timed out' }, resultStep: 4,
    }]);
  });

  it('names each model call by its model, the API that served it, its tokens, cost and latency; the provider record only where the node kept one', () => {
    const d = ledgerStepDetailOf(STEP_HELD_2);
    expect(d.models).toMatchObject([{ name: '@cf/qwen/qwen3-30b-a3b-fp8', api: 'chat', tokens: { input: 706, output: 208 }, cost: 106, latency: 2227, purpose: 'generate' }]);
    expect(d.model).toBeUndefined();
  });

  it('says whether the state changed, with its hash, and the document only while it is still the actor\'s', () => {
    expect(ledgerStepDetailOf(STEP_HELD_2).state).toEqual({ changed: true, sha256: STEP_HELD_2.state.sha256, document: { arbor: { calls: { count: 1 } } } });
    expect(ledgerStepDetailOf(STEP_HELD_3).state).toEqual({ changed: true, sha256: STEP_HELD_3.state.sha256 });
  });

  it('keeps the notes with their bodies and the entries as recorded for the raw disclosure', () => {
    const d = ledgerStepDetailOf(STEP_HELD_3);
    expect(d.notes.map((n) => n.type)).toEqual(['loop.approval_requested', 'arbor.state']);
    expect(d.notes[0]!.body).toMatchObject({ tool: 'refund', prompt: 'a refund of $250 is over $100' });
    expect(d.raw).toBe(STEP_HELD_3.recorded);
    expect(d.sent.map((m) => [m.kind, m.pos, (m.payload as { call_id?: string }).call_id])).toEqual([
      ['wake', 1672, 'chatcmpl-tool-859992d27c4d4c4e'], ['call_waiting', 1673, 'chatcmpl-tool-859992d27c4d4c4e'],
    ]);
    // what the step read does not carry: the node, the labels it set
    for (const part of ['node', 'labels'] as const) expect(d[part]).toBeUndefined();
  });

  it('borrows the other actors\' names from the timeline\'s row; alone, an actor other than the stepping one is its id', () => {
    const team = sessionLedgerOf(TEAM);
    const spawnStep: WireSessionStep = { ...STEP_TEAM_2, row: TEAM.rows[3]!, consumed: [{ ...TEAM.rows[3]!.consumed[0]!, pos: 1805, at: TEAM.rows[3]!.at, payload: {} }], sent: [], calls: [], model: [] };
    expect(ledgerStepDetailOf(spawnStep, team.rows[3]).consumed[0]).toMatchObject({ from: 'front', fromStep: 3 });
    expect(ledgerStepDetailOf(spawnStep).consumed[0]!.from).toBe(TEAM.rows[3]!.consumed[0]!.from_agent);
    const called = ledgerStepDetailOf(STEP_TEAM_2, team.rows[1]);
    expect(called.calls!.map((c) => [c.tool, c.resultStep])).toEqual([['spawn', 3], ['spawn', 3], ['join', 3]]);
  });

  it('reads the step by its number, through the step\'s own route', async () => {
    const paths: string[] = [];
    const step = STEP_HELD_2.row.session_step;
    const d = await ledgerStep(STEP_HELD_2.head.app, STEP_HELD_2.head.id, step, undefined, async (path) => { paths.push(path); return STEP_HELD_2; });
    expect(paths).toEqual([`/v1/apps/${encodeURIComponent(STEP_HELD_2.head.app)}/sessions/${encodeURIComponent(STEP_HELD_2.head.id)}/view/ledger/${step}`]);
    expect(d.step).toBe(2);
  });

  it('reads a tool\'s JSON result text as its value, any other text as itself', () => {
    expect(jsonOrText('{"a":1}')).toEqual({ a: 1 });
    expect(jsonOrText('plain words')).toBe('plain words');
    expect(jsonOrText(3)).toBe(3);
  });
});

describe('K1\'s fields on the rows (the synthetic coding session)', () => {
  const P1 = codingPage1Json as unknown as WireSessionLedger;
  const P2 = codingPage2Json as unknown as WireSessionLedger;
  const v1 = sessionLedgerOf(P1);
  const v2 = sessionLedgerOf(P2);

  it('pages by steps: the newest page\'s cursor is its first step; the page holding step 1 has none', () => {
    expect(v1.rows.map((r) => r.step)).toEqual([8, 9, 10, 11, 12, 13, 14]);
    expect(v1.older).toEqual({ beforeStep: 8 });
    expect(v2.older).toBeUndefined();
  });

  it('what woke a turn, by its kind; an answer by its call (its tool only where the page holds the call)', () => {
    expect(v2.rows.find((r) => r.step === 1)!.woke).toEqual({ kind: 'boot' });
    expect(v2.rows.find((r) => r.step === 7)!.woke).toEqual({ kind: 'message', from: 'extender' });
    expect(v1.rows.find((r) => r.step === 8)!.woke).toEqual({ kind: 'answer', callId: 'toolu_02' });
    expect(v1.rows.find((r) => r.step === 12)!.woke).toEqual({ kind: 'answer', callId: 'toolu_03', tool: 'ws_patch' });
    expect(v1.rows.find((r) => r.step === 9)!.woke).toBeUndefined();
  });

  it('the results a step recorded, a call\'s duration, the hold\'s serving actor by name, the model call', () => {
    expect(v1.rows.find((r) => r.step === 8)!.results).toEqual([{ callId: 'toolu_02', tool: 'ws_shell', preview: expect.stringMatching(/^--- FAIL: TestTitle/), durationMs: 3120 }]);
    expect(v1.rows.find((r) => r.step === 10)!.marks).toEqual([{ kind: 'held', detail: 'call requested', callId: 'toolu_03', servedBy: 'ext' }]);
    const m = v1.rows.find((r) => r.step === 9)!;
    expect(m.model).toEqual({ provider: 'anthropic', model: 'claude-sonnet-4-5', textPreview: expect.stringMatching(/^The apostrophe/), toolCalls: ['ws_patch'], tokensIn: 6890, tokensOut: 140 });
    expect(m.calls![0]).toMatchObject({ tool: 'ws_patch', durationMs: 52, resultPreview: 'patched 1 file (+3 −1)' });
  });

  it('a served JSON preview reads as its telling value; a failure\'s words stand as its result', () => {
    expect(v2.rows.find((r) => r.step === 5)!.calls![0]!.argsPreview).toBe('go test ./...');
    const failed = sessionLedgerOf({ ...P1, rows: [{ ...P1.rows[1]!, calls: [{ tool: 'ws_patch', call_id: 'x', state: 'failed', error: 'patch did not apply' }] }] });
    expect(failed.rows[0]!.calls![0]).toMatchObject({ error: true, resultPreview: 'patch did not apply' });
  });
});

describe('the AV wave on view/ledger and the step read (S2, S3, S4, S5, S11, S13), on the synthetic coding session', () => {
  const page = sessionLedgerOf(codingPage1Json as unknown as WireSessionLedger);

  it('a row names the act that tells it (`activity`), a call the step that recorded its result (S5), the page its turns (S11)', () => {
    const r9 = page.rows.find((r) => r.step === 9)!;
    expect(r9.activity).toEqual({ id: 'seed-coding.a0000000-0000-4000-8000-0000000000e1:3' });
    expect(r9.calls![0]).toMatchObject({ tool: 'ws_patch', state: 'answered', resultStep: 12 });
    expect(page.turns!.map((t) => [t.actor, t.epoch, t.firstStep, t.lastStep, t.outcome])).toEqual([
      ['extender', 3, 8, 10, 'waiting'], ['ext', 3, 11, 11, 'replied'], ['extender', 4, 12, 14, 'waiting'],
    ]);
    expect(page.turns![1]!.woke).toEqual({ kind: 'message', from: 'extender' });
    expect(page.turns![2]!.endedAt).toBeUndefined();
  });

  it('the step read names every actor (S3) and gives the roster in tree order (S4): the stepping actor\'s lane and kind', async () => {
    const d = await ledgerStep('code-fixer', 's', 9, undefined, async () => (await import('../__fixtures__/view-ledger-step-coding-9.json')).default as unknown as WireSessionStep);
    expect(d.names).toEqual({ 'seed-coding.a0000000-0000-4000-8000-0000000000e1': 'extender', 'seed-coding.b0000000-0000-4000-8000-0000000000e2': 'ext' });
    expect(d.roster!.map((a) => [a.name, a.kind, a.parentId])).toEqual([['extender', 'agent', undefined], ['ext', 'actor', 'seed-coding.a0000000-0000-4000-8000-0000000000e1']]);
    expect([d.lane, d.kind, d.instanced]).toEqual([1, 'agent', false]);
    expect(d.calls![0]).toMatchObject({ resultStep: 12 });
  });

  it('a row\'s answer, a person by name, a served hold, what it withdrew, bound, remembered, changed and closed, whom it acted for (S2, S13)', () => {
    const base = (codingPage1Json as unknown as WireSessionLedger).rows[0]!;
    const row = {
      ...base,
      consumed: [{ kind: 'user_msg', seq: 9, speaker: { participant: 'p1', role: 'user', name: 'Mara' }, preview: 'hello' }, { kind: 'client_event', seq: 10, answers: 'toolu_02' }],
      woke: { kind: 'message' as const, serves: { call_id: 'toolu_02', step: 7 } },
      withdrawn: [{ kind: 'wake', seq: 41, pos: 90, from_step: 6, preview: 'nobody answered' }],
      changed: true, bound: [{ address: '@root:archivist', actor: 'a', op: 'bind' }], remembered: [{ key: 'pet', op: 'remember', scope: 'session/actor' }, { key: 'old', op: 'forget', scope: 'session/actor' }],
      closed: true, acted_for: ['u-7c41'],
    };
    const r = sessionLedgerOf({ ...(codingPage1Json as unknown as WireSessionLedger), rows: [row] }).rows[0]!;
    expect(r.consumed.map((c) => [c.speaker, c.answers])).toEqual([['Mara', undefined], [undefined, 'toolu_02']]);
    expect(r.woke).toEqual({ kind: 'message', serves: { callId: 'toolu_02', step: 7 } });
    expect(r.withdrawn).toEqual([{ kind: 'wake', seq: 41, fromStep: 6, preview: 'nobody answered' }]);
    expect([r.stateChanged, r.bound, r.remembered, r.closed, r.actedFor]).toEqual([true, ['@root:archivist (bind)'], ['pet', 'forgot old'], true, ['u-7c41']]);
  });
});

describe('view/ledger around_step and after (S16, S17): the page that holds a step and what is newer', () => {
  // the served bodies of the node's two reads (testdata/views: around_step=10&limit=4, and after, on the same session)
  const around = sessionLedgerOf(aroundJson as unknown as WireSessionLedger);
  const forward = sessionLedgerOf(afterJson as unknown as WireSessionLedger);

  it('an around page is an ordinary page with both cursors: before_step as ever, and where the forward read starts', () => {
    expect(around.rows.map((r) => r.step)).toEqual([9, 10, 11, 12]);
    expect(around.older).toEqual({ beforeStep: 9 });
    expect(around.newer).toEqual({ after: 30, state: '89ccba3d8a0d5dd5b7101349', more: true });
    expect(around.steps.count).toBe(23);
    // its turn is whole though a step of it is on no page shown here
    expect(around.turns?.map((t) => [t.actor, t.epoch, t.firstStep, t.lastStep])).toEqual([['table', 4, 6, 12]]);
  });

  it('a forward read is the same shape, oldest first, its `newer` always there with the overlay\'s print (`state`, opaque); `more` absent reads false', () => {
    expect(forward.rows.map((r) => r.step)).toEqual([18, 19, 20, 21, 22, 23]);
    expect(forward.newer).toEqual({ after: 62, state: '89ccba3d8a0d5dd5b7101349', more: false });
    expect(forward.older).toBeUndefined();
    expect(forward.turns?.map((t) => `${t.actor}:${t.epoch}`)).toEqual(['table:5', 'north-door:1', 'table:6']);
  });

  it('a row names its act by the key the node serves (S23), the same string as the act\'s on view/activity; none for a quiet step', () => {
    expect(forward.rows.map((r) => r.activity?.key)).toEqual(['49', '49.1', '53', '54', '59', '60']);
    expect(forward.rows.every((r) => r.activity!.id.startsWith('fixtures.'))).toBe(true);
    expect(around.rows.map((r) => r.activity?.key)).toEqual(['19.4', '19.5', '28', '29']);
    expect(JSON.stringify(forward.rows)).not.toContain('"act"');
    // a row served with no key links to the activity alone
    const bare = sessionLedgerOf({ ...(afterJson as unknown as WireSessionLedger), rows: [{ ...(afterJson as any).rows[0], activity: { id: 'x:1' } }] });
    expect(bare.rows[0]!.activity).toEqual({ id: 'x:1' });
  });

  it('the paths: one query beside limit, named as the node names it', () => {
    const [app, id] = ['fixtures', 's1'];
    const base = `/v1/apps/${app}/sessions/${id}/view/ledger?limit=200`;
    expect(ledgerPath(app, id)).toBe(base);
    expect(ledgerPath(app, id, { before: { beforeStep: 9 } })).toBe(`${base}&before_step=9`);
    expect(ledgerPath(app, id, { around: 10 })).toBe(`${base}&around_step=10`);
    expect(ledgerPath(app, id, { after: 30 })).toBe(`${base}&after=30`);
    // a forward read sends the state back with its position, as served
    expect(ledgerPath(app, id, { after: 30, state: 'a b' })).toBe(`${base}&after=30&state=a%20b`);
  });
});

describe('a forward read applied to the view it was read from (applyLedgerForward)', () => {
  const W = afterJson as unknown as WireSessionLedger;
  const held = sessionLedgerOf({ ...W, rows: W.rows.slice(0, 2), turns: W.turns!.slice(0, 1), newer: { after: 50, state: 'S0' } });
  const page = sessionLedgerOf({ ...W, rows: W.rows.slice(1), newer: { after: 62, state: 'S1' } });

  it('appends the new rows, replaces a resent one by its position (keeping the object when unchanged), the turns by turn, `newer` the read\'s', () => {
    const next = applyLedgerForward(held, page);
    expect(next.rows.map((r) => r.step)).toEqual([18, 19, 20, 21, 22, 23]);
    expect(next.rows[1]).toBe(held.rows[1]);
    expect(next.turns?.map((t) => `${t.actor}:${t.epoch}`)).toEqual(['table:5', 'north-door:1', 'table:6']);
    expect(next.newer).toEqual({ after: 62, state: 'S1', more: false });
  });

  it('a resent row that changed replaces the one held; a turn sent again replaces its own', () => {
    const changed = sessionLedgerOf({ ...W, rows: [{ ...W.rows[1]!, cost_micros: 99 }], turns: [{ ...W.turns![0]!, steps: 9 }], newer: { after: 50, state: 'S2' } });
    const next = applyLedgerForward(held, changed);
    expect(next.rows.map((r) => r.step)).toEqual([18, 19]);
    expect(next.rows[1]!.cost).toBe(99);
    expect(next.turns?.[0]!.steps).toBe(9);
    expect(next.newer?.state).toBe('S2');
  });

  it('a read whose cursor did not move and that brings nothing is no change: the view itself', () => {
    const still = sessionLedgerOf({ ...W, rows: [], turns: [], newer: { after: 50, state: 'S0' } });
    expect(applyLedgerForward({ ...held, asOf: W.as_of }, { ...still, asOf: W.as_of })).toEqual({ ...held, asOf: W.as_of });
    const same = { ...held, asOf: W.as_of };
    expect(applyLedgerForward(same, { ...still, asOf: W.as_of })).toBe(same);
  });
});

describe('the path that served a read (S25, `served`)', () => {
  it('the served bodies of the Ledger\'s after and around reads say fold, and the view carries it', () => {
    for (const j of [afterJson, aroundJson]) {
      const w = j as unknown as WireSessionLedger;
      expect(w.served).toEqual({ by: 'fold' });
      expect(sessionLedgerOf(w).served).toEqual({ by: 'fold' });
    }
  });

  it('a reference read keeps its cause; an older node says nothing and the view says nothing', () => {
    const w = afterJson as unknown as WireSessionLedger;
    expect(sessionLedgerOf({ ...w, served: { by: 'reference', cause: 'oversized' } }).served).toEqual({ by: 'reference', cause: 'oversized' });
    const { served: _s, ...old } = w;
    expect('served' in sessionLedgerOf(old)).toBe(false);
  });
});
