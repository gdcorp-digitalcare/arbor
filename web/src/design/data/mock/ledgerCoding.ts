// The mock's coding session for the Ledger (`/apps/code-fixer/sessions/sess-coding/ledger`,
// any id naming `coding`): the shape of a node's coding seed (an agent
// `extender` and its workspace `ext`; names, text and ids invented),
// with the content a node gives since K1 (docs/console-handoff.md "Asks of
// 2026-11-10, K1": the rows' previews, a step's results, what woke a turn,
// the hold's serving actor, the workspace's own step summaries), so the
// design can be judged as a story.
//
// The story: Mara asks extender to fix the failing slug tests and push the
// fix. extender opens a workspace (spawn ext), runs the tests (ws_shell, ext
// runs them: one fails), reads the file (ws_read), edits it (ws_edit), runs
// the tests again (all pass), asks a reviewer agent to check the change (the
// reviewer fails: the model returned no tool call), then commits (ws_commit)
// and asks to push (ws_push), which waits on a person's approval: now.
// Between, three of extender's old timers fire on holds already answered and
// change nothing (the mechanics).
//
// The rows follow the node's wire, step for step: a turn of extender is the
// answer (a client_event, call_settled on its outbox), the model's call (its
// tool calls, its words as an interim reply), the hold (the staged send to
// ext, a timer on itself, call_waiting on its outbox); a turn of ext is the
// request read, a step with no change, the report on its outbox.
import type {
  CallState, ExchangeItem, GradeWindow, LedgerActor, LedgerCall, LedgerConsumed, LedgerMessage, LedgerModel, LedgerResult, LedgerSent, LedgerStep,
  LedgerStepDetail, LedgerWoke, ModelExchange, SessionLedgerView, StepMark,
} from '../ledgerViews';
import type { SessionOverviewView } from '../views';
import { argsPreviewOf, previewOf } from '../ledgerPreview';

export const MOCK_CODING_SESSION = 'sess-coding';
export const isCodingSession = (id: string) => id.includes('coding');

const MARA = 'Mara';
const MODEL = { model: 'claude-sonnet-4-5', provider: 'anthropic' };
const SYSTEM = 'You fix small problems in the repository app. Open a workspace on it (spawn, template workspace, name ext), look at the code, change it, run the tests, commit, and push once the tests pass. A push needs a person\'s approval.';
const TOOLS = ['spawn', 'join', 'ws_status', 'ws_list', 'ws_read', 'ws_edit', 'ws_patch', 'ws_shell', 'ws_commit', 'ws_push', 'get_time'];

type Actor = 'extender' | 'ext' | 'reviewer';

/** One step of the story: who, what woke it or what it read, the model's call, a hold, what it sent; `ms` after the step before. */
interface CStep {
  id?: string;
  actor: Actor;
  ms: number;
  final?: boolean;
  /** What it took in; `answers` the tool of the held call it answers, `hold` that hold's label. */
  in?: { kind: string; from: Actor | null; ref?: string; speaker?: string; body?: unknown; answers?: string; hold?: string };
  model?: { text?: string; asks?: { tool: string; args: Record<string, unknown> }[]; tokens: [number, number]; ms: number; cost: number; error?: string };
  /** The results of the calls the step before asked for (the loop's next step). */
  ran?: { tool: string; result: unknown }[];
  /** A hold: the call it holds, sent to ext (the staged send), or to a person. */
  hold?: { tool: string; send?: { kind: string; body: unknown }; person?: boolean; open?: boolean };
  out?: { kind: string; to: Actor | null; body?: unknown; spawn?: boolean }[];
  summary?: string;
  fail?: string;
  set?: string[];
}

const ask = (tool: string, args: Record<string, unknown>) => ({ tool, args: { workspace: 'ext', ...args } });
const answer = (tool: string, result: unknown, ref: string, hold: string): CStep['in'] => ({ kind: 'client_event', from: null, ref, body: { subtype: 'call_answer', kind: 'complete', result }, answers: tool, hold });
const settled: CStep['out'] = [{ kind: 'call_settled', to: null, body: { settled: 'answered' } }];

/** extender's three steps around one workspace call: the answer, the model, the hold. */
function callTurn(o: { answerOf?: { tool: string; result: unknown; ref: string; hold: string }; text: string; tool: string; args: Record<string, unknown>; sendKind: string; tokens: [number, number]; ms: number; cost: number; id: string }): CStep[] {
  return [
    ...(o.answerOf ? [{ actor: 'extender' as const, ms: 40, in: answer(o.answerOf.tool, o.answerOf.result, o.answerOf.ref, o.answerOf.hold), out: settled }] : []),
    { actor: 'extender', ms: o.ms, model: { text: o.text, asks: [ask(o.tool, o.args)], tokens: o.tokens, ms: o.ms, cost: o.cost }, out: [{ kind: 'reply', to: null, body: { interim: true, text: o.text } }] },
    { id: o.id, actor: 'extender', ms: 8, final: true, hold: { tool: o.tool, send: { kind: o.sendKind, body: { call: { id: `toolu_${o.id}` }, ...o.args } } }, out: [{ kind: 'wake', to: 'extender', body: { text: `nobody answered ${o.tool} in time` } }, { kind: 'call_waiting', to: null, body: { tool: o.tool } }] },
  ];
}

/** ext's turn serving one call: the request, a step with no change, the report (its own summary on the first and the last). */
function serveTurn(o: { ref: string; kind: string; doing: string; summary: string; report: string; body: unknown; ms: number; id: string; quiet?: boolean }): CStep[] {
  return [
    { actor: 'ext', ms: 60, in: { kind: o.kind, from: 'extender', ref: o.ref }, summary: o.doing },
    ...(o.quiet === false ? [] : [{ actor: 'ext' as const, ms: 4 }]),
    { id: o.id, actor: 'ext', ms: o.ms, final: true, out: [{ kind: o.report, to: null, body: o.body }], summary: o.summary, set: ['workspace'] },
  ];
}

const TEST_FAIL = { exit: 1, command: 'npm test', output: 'FAIL src/slug.test.ts › title › keeps apostrophes out of the slug\n  Expected: "whats-new"  Received: "what-s-new"\n    at Object.<anonymous> (src/slug.test.ts:12:5)\nTests: 1 failed, 13 passed, 14 total\nTime: 0.84 s' };
const TEST_PASS = { exit: 0, command: 'npm test', output: 'PASS src/slug.test.ts\nTests: 14 passed, 14 total' };
const SLUG_TS = { path: 'src/slug.ts', lines: 24, text: 'export function slug(title: string): string {\n  return title.toLowerCase().split(/[^a-z0-9]+/).filter(Boolean).join(\'-\');\n}' };
const EDIT = { files: 1, text: 'Success. Updated src/slug.ts: 1 hunk, +2 −1' };
const COMMIT = { committed: true, hash: '0206ad3', message: 'Strip apostrophes before slugging' };

/** The story, in commit order. */
const STORY: CStep[] = [
  { actor: 'extender', ms: 0, final: true, in: { kind: 'boot', from: null } },
  { id: 'ask', actor: 'extender', ms: 2724, in: { kind: 'user_msg', from: null, speaker: MARA, body: { text: 'The slug tests fail on main. Fix them, run the tests, and push the fix.' } }, model: { text: 'I\'ll open a workspace on the repository and run the tests first.', asks: [{ tool: 'spawn', args: { template: 'workspace', name: 'ext', task: 'app' } }], tokens: [4589, 116], ms: 2724, cost: 15_507 }, out: [{ kind: 'reply', to: null, body: { interim: true, text: 'I\'ll open a workspace on the repository and run the tests first.' } }] },
  { id: 'spawn', actor: 'extender', ms: 120, ran: [{ tool: 'spawn', result: { name: 'ext', template: 'workspace' } }], out: [{ kind: 'boot', to: 'ext', spawn: true, body: { task: 'app' } }] },
  { actor: 'ext', ms: 300, in: { kind: 'boot', from: 'extender', ref: 'spawn', body: { task: 'app' } }, summary: 'opening a worktree of app' },
  { actor: 'ext', ms: 900, final: true, out: [{ kind: 'coding.open', to: null, body: { text: 'opened arbor/slug-fix at 3c1ae80' } }], summary: 'opened arbor/slug-fix at 3c1ae80', set: ['workspace'] },
  ...callTurn({ text: 'The workspace is ready. Let me run the tests to see what fails.', tool: 'ws_shell', args: { command: 'npm test' }, sendKind: 'shell', tokens: [5120, 92], ms: 1792, cost: 16_602, id: 'shell1' }),
  ...serveTurn({ ref: 'shell1', kind: 'shell', doing: 'running npm test', summary: 'ran npm test: 13 passed, 1 failed', report: 'coding.exec', body: TEST_FAIL, ms: 3120, id: 'served1' }),
  ...callTurn({ answerOf: { tool: 'ws_shell', result: TEST_FAIL, ref: 'served1', hold: 'shell1' }, text: 'One test fails: an apostrophe becomes a hyphen ("what-s-new"). Let me read slug.ts.', tool: 'ws_read', args: { path: 'src/slug.ts' }, sendKind: 'read', tokens: [6203, 88], ms: 2010, cost: 19_880, id: 'read1' }),
  ...serveTurn({ ref: 'read1', kind: 'read', doing: 'reading src/slug.ts', summary: 'read src/slug.ts: 24 lines', report: 'coding.read', body: SLUG_TS, ms: 40, id: 'served2', quiet: false }),
  ...callTurn({ answerOf: { tool: 'ws_read', result: SLUG_TS, ref: 'served2', hold: 'read1' }, text: 'The split treats the apostrophe as a separator. I\'ll strip apostrophes before splitting.', tool: 'ws_edit', args: { path: 'src/slug.ts', old: 'title.toLowerCase()', new: 'title.toLowerCase().replace(/[\'’]/g, \'\')' }, sendKind: 'edit', tokens: [6890, 140], ms: 2470, cost: 22_869, id: 'edit1' }),
  ...serveTurn({ ref: 'edit1', kind: 'edit', doing: 'editing src/slug.ts', summary: 'edited src/slug.ts: +2 −1', report: 'coding.edit', body: EDIT, ms: 60, id: 'served3' }),
  ...callTurn({ answerOf: { tool: 'ws_edit', result: EDIT, ref: 'served3', hold: 'edit1' }, text: 'Now the tests again.', tool: 'ws_shell', args: { command: 'npm test' }, sendKind: 'shell', tokens: [7140, 64], ms: 1650, cost: 21_051, id: 'shell2' }),
  ...serveTurn({ ref: 'shell2', kind: 'shell', doing: 'running npm test', summary: 'ran npm test: 14 passed', report: 'coding.exec', body: TEST_PASS, ms: 2980, id: 'served4' }),
  { actor: 'extender', ms: 40, in: answer('ws_shell', TEST_PASS, 'served4', 'shell2'), out: settled },
  { actor: 'extender', ms: 2210, model: { text: 'All 14 tests pass. I\'ll ask a reviewer to look at the change before pushing.', asks: [{ tool: 'spawn', args: { template: 'reviewer', name: 'reviewer', task: 'review the diff of src/slug.ts' } }], tokens: [7402, 120], ms: 2210, cost: 23_958 }, out: [{ kind: 'reply', to: null, body: { interim: true, text: 'All 14 tests pass. I\'ll ask a reviewer to look at the change before pushing.' } }] },
  { id: 'spawnReviewer', actor: 'extender', ms: 110, final: true, ran: [{ tool: 'spawn', result: { name: 'reviewer', template: 'reviewer' } }], out: [{ kind: 'review_request', to: 'reviewer', spawn: true, body: { text: 'Review the diff of src/slug.ts: strip apostrophes before slugging.' } }] },
  { id: 'reviewerFailed', actor: 'reviewer', ms: 2400, final: true, in: { kind: 'review_request', from: 'extender', ref: 'spawnReviewer', body: { text: 'Review the diff of src/slug.ts: strip apostrophes before slugging.' } }, model: { text: 'The change looks fine to me.', tokens: [2210, 12], ms: 2380, cost: 8_120, error: 'model returned no tool call' }, fail: 'model returned no tool call', out: [{ kind: 'child_event', to: 'extender', body: { event: 'failed', reason: 'model returned no tool call' } }] },
  { actor: 'extender', ms: 900, final: true, in: { kind: 'wake', from: 'extender', ref: 'shell1', body: { text: 'nobody answered ws_shell in time' } } },
  { actor: 'extender', ms: 30, final: true, in: { kind: 'wake', from: 'extender', ref: 'read1', body: { text: 'nobody answered ws_read in time' } } },
  { actor: 'extender', ms: 30, final: true, in: { kind: 'wake', from: 'extender', ref: 'edit1', body: { text: 'nobody answered ws_edit in time' } } },
  { actor: 'extender', ms: 1800, in: { kind: 'child_event', from: 'reviewer', ref: 'reviewerFailed', body: { event: 'failed', reason: 'model returned no tool call' } }, model: { text: 'The reviewer could not run. The change is one line and the tests pass, so I\'ll commit it.', asks: [ask('ws_commit', { message: 'Strip apostrophes before slugging' })], tokens: [7790, 104], ms: 1780, cost: 25_120 }, out: [{ kind: 'reply', to: null, body: { interim: true, text: 'The reviewer could not run. The change is one line and the tests pass, so I\'ll commit it.' } }] },
  { id: 'commit1', actor: 'extender', ms: 8, final: true, hold: { tool: 'ws_commit', send: { kind: 'commit', body: { message: 'Strip apostrophes before slugging' } } }, out: [{ kind: 'wake', to: 'extender' }, { kind: 'call_waiting', to: null }] },
  ...serveTurn({ ref: 'commit1', kind: 'commit', doing: 'committing the change', summary: 'committed 0206ad3: Strip apostrophes before slugging', report: 'coding.commit', body: COMMIT, ms: 240, id: 'served5', quiet: false }),
  { actor: 'extender', ms: 40, in: answer('ws_commit', COMMIT, 'served5', 'commit1'), out: settled },
  { actor: 'extender', ms: 1960, model: { text: 'Committed as 0206ad3. Pushing arbor/slug-fix needs your approval.', asks: [ask('ws_push', { remote: 'origin', branch: 'arbor/slug-fix' })], tokens: [8104, 96], ms: 1960, cost: 26_157 }, out: [{ kind: 'reply', to: null, body: { interim: true, text: 'Committed as 0206ad3. Pushing arbor/slug-fix needs your approval.' } }] },
  { actor: 'extender', ms: 8, final: true, hold: { tool: 'ws_push', person: true, open: true }, out: [{ kind: 'wake', to: 'extender' }, { kind: 'call_waiting', to: null }] },
];

/** When each actor began, by the step that spawned it, and the step it closed at. */
const LANES: Record<Actor, { lane: 1 | 2 | 3; kind: 'agent' | 'actor' }> = { extender: { lane: 1, kind: 'agent' }, ext: { lane: 2, kind: 'actor' }, reviewer: { lane: 3, kind: 'agent' } };

interface Built {
  view: SessionLedgerView;
  /** Each step's spec, by step. */
  specs: Map<number, CStep>;
  /** A label's step. */
  stepOf: Map<string, number>;
}

/** The step numbers, the times, the turns. */
function build(overview: SessionOverviewView): Built {
  const stepOf = new Map<string, number>();
  STORY.forEach((s, i) => { if (s.id) stepOf.set(s.id, i + 1); });
  const total = STORY.reduce((n, s) => n + s.ms, 0);
  const t0 = Date.parse(overview.asOf) - total - 25_000;
  const epochs = new Map<Actor, number>();
  const turnSteps = new Map<Actor, number>();
  const ended = new Set<Actor>(['extender', 'ext', 'reviewer']);
  const calls = new Map<string, LedgerCall>(); // by the hold's label: the call the model asked for
  const specs = new Map<number, CStep>();
  const rows: LedgerStep[] = [];
  let at = t0;
  STORY.forEach((s, i) => {
    const step = i + 1;
    at += s.ms;
    specs.set(step, s);
    if (ended.has(s.actor)) { epochs.set(s.actor, (epochs.get(s.actor) ?? 0) + 1); turnSteps.set(s.actor, 0); ended.delete(s.actor); }
    turnSteps.set(s.actor, (turnSteps.get(s.actor) ?? 0) + 1);
    if (s.final) ended.add(s.actor);
    // a message an actor sent carries its sending step's body: the hold's staged send, or the send of that kind
    const sender = s.in?.ref ? STORY[(stepOf.get(s.in.ref) ?? 0) - 1] : undefined;
    const body = s.in?.body ?? (sender?.hold?.send?.kind === s.in?.kind ? sender?.hold?.send?.body : sender?.out?.find((o) => o.kind === s.in?.kind)?.body);
    const inPreview = s.in?.kind === 'boot' ? undefined : s.in?.answers ? previewOf(body) : argsPreviewOf(body) ?? previewOf(body);
    const consumed: LedgerConsumed[] = s.in ? [{
      kind: s.in.kind, from: s.in.from,
      ...(s.in.speaker ? { speaker: s.in.speaker } : {}),
      ...(s.in.ref && s.in.kind !== 'client_event' ? { fromStep: stepOf.get(s.in.ref)! } : {}),
      ...(inPreview ? { preview: inPreview } : {}),
    }] : [];
    // what woke the turn, as the node reads it off the first step's messages
    const answered = s.in?.hold ? calls.get(s.in.hold) : undefined;
    const woke: LedgerWoke | undefined = turnSteps.get(s.actor) !== 1 || !s.in ? undefined
      : s.in.kind === 'boot' ? { kind: 'boot' }
      : s.in.answers ? { kind: 'answer', tool: s.in.answers, ...(answered?.callId ? { callId: answered.callId } : {}) }
      : s.in.kind === 'wake' ? { kind: 'timer', ...(s.in.ref && calls.get(s.in.ref)?.callId ? { callId: calls.get(s.in.ref)!.callId! } : {}) }
      : { kind: 'message', ...(s.in.from ? { from: s.in.from } : {}) };
    // the results the step recorded: an answer's, or the loop's for the calls the step before asked for
    const prior = rows[rows.length - 1];
    const results: LedgerResult[] = [
      ...(s.in?.answers ? [{ callId: answered?.callId ?? `toolu_${step}`, tool: s.in.answers, ...(inPreview ? { preview: inPreview } : {}), durationMs: STORY[(stepOf.get(s.in.ref ?? '') ?? 1) - 1]!.ms }] : []),
      ...(s.ran ?? []).map((r) => ({ callId: prior?.calls?.find((c) => c.tool === r.tool)?.callId ?? `toolu_${step}`, tool: r.tool, preview: previewOf(r.result)!, durationMs: 120 })),
    ];
    // the model's calls: a workspace call answered later (its hold the next step), a spawn the loop runs, the push held for a person
    const next = STORY[i + 1];
    const modelCalls: LedgerCall[] = (s.model?.asks ?? []).map((a) => {
      const held = next?.hold?.tool === a.tool ? next.hold : undefined;
      const state: CallState = held ? (held.open ? 'held' : 'answered') : 'held';
      const c: LedgerCall = {
        tool: a.tool, state, callId: `toolu_${step}`,
        ...(argsPreviewOf(a.args) ? { argsPreview: argsPreviewOf(a.args)! } : {}),
        ...(held?.open ? { open: true } : {}),
      };
      if (next?.id) calls.set(next.id, c);
      return c;
    });
    const model: LedgerModel | undefined = s.model ? {
      ...MODEL, ...(s.model.text && !s.model.error ? { textPreview: previewOf(s.model.text)! } : {}),
      ...(s.model.asks ? { toolCalls: s.model.asks.map((a) => a.tool) } : {}), tokensIn: s.model.tokens[0], tokensOut: s.model.tokens[1],
    } : undefined;
    const sent: LedgerSent[] = [
      ...(s.hold?.send ? [{ kind: s.hold.send.kind, to: 'ext', ...(argsPreviewOf(s.hold.send.body) ? { preview: argsPreviewOf(s.hold.send.body)! } : {}) }] : []),
      ...(s.out ?? []).map((o): LedgerSent => ({
        kind: o.kind, to: o.to, ...(o.spawn ? { spawn: true } : {}),
        ...(o.kind !== 'boot' && previewOf(o.body) ? { preview: previewOf(o.body)! } : {}),
        ...(o.kind === 'wake' ? { deliverAt: new Date(at + 10 * 60_000).toISOString() } : {}),
      })),
    ];
    const marks: StepMark[] = [
      ...(s.fail ? [{ kind: 'failed' as const, detail: s.fail }] : []),
      ...(s.hold ? [{ kind: 'held' as const, detail: s.hold.person ? `${s.hold.tool}, waiting for a person to approve` : `${s.hold.tool} sent to ext`, ...(s.hold.open ? { open: true } : {}), callId: `toolu_${step - 1}`, ...(s.hold.send ? { servedBy: 'ext' } : {}) }] : []),
      ...(s.out ?? []).filter((o) => o.spawn).map((o) => ({ kind: 'spawn' as const, detail: `spawned ${o.to}` })),
    ];
    const kind: LedgerStep['kind'] = s.fail ? 'failed' : s.hold ? 'held' : s.out?.some((o) => o.spawn) ? 'spawned' : s.out?.some((o) => o.to === null) ? 'replied' : sent.length > 0 ? 'sent' : modelCalls.length > 0 ? 'called' : 'consumed';
    rows.push({
      step, pos: step * 4, at: new Date(at).toISOString(), actor: s.actor, epoch: epochs.get(s.actor)!, turnStep: turnSteps.get(s.actor)!, final: s.final ?? false, kind,
      ...(woke ? { woke } : {}),
      consumed,
      ...(modelCalls.length > 0 ? { calls: modelCalls } : {}),
      results,
      ...(model ? { model } : {}),
      sent, bound: [], remembered: [], changed: s.set ?? [], marks,
      cost: s.model?.cost ?? 0,
      forkPoint: s.final ?? false,
      ...(s.summary ? { summary: s.summary } : {}),
    } as LedgerStep);
  });
  const first = (a: Actor) => rows.find((r) => r.actor === a)?.step ?? 0;
  const actors: LedgerActor[] = (['extender', 'ext', 'reviewer'] as Actor[]).map((a) => ({
    name: a, lane: LANES[a].lane, kind: LANES[a].kind, instanced: false,
    from: a === 'extender' ? 0 : rows.find((r) => r.sent.some((m) => m.spawn && m.to === a))?.step ?? first(a),
    ...(a === 'reviewer' ? { closedAt: stepOf.get('reviewerFailed')! } : {}),
    ...(a !== 'extender' ? { parent: 'extender' } : {}),
  }));
  const grades: GradeWindow[] = [{ eval: 'Fix verified before push', actor: 'extender', from: 2, to: rows.length, grade: 0.8, threshold: 0.7 }];
  const view: SessionLedgerView = {
    asOf: overview.asOf,
    head: {
      id: overview.head.id, label: 'slug-fix', state: 'waiting', app: overview.head.app, release: overview.head.release, revision: overview.head.revision,
      ingress: overview.head.ingress, partition: overview.head.partition, placement: overview.head.placement,
      opened: new Date(t0).toISOString(), elapsed: Date.parse(overview.asOf) - t0, kind: overview.head.kind,
    } as SessionLedgerView['head'],
    labels: [{ key: 'name', value: 'slug-fix' }, { key: 'repo', value: 'app' }],
    steps: { count: rows.length },
    actors, rows, grades, tail: 'following',
  };
  // the held calls' rows carry the call too (the node's held mark names it): fill the model's call into the hold's row
  for (const r of rows) {
    const s = specs.get(r.step)!;
    if (s.hold && s.id && calls.has(s.id)) {
      const c = calls.get(s.id)!;
      r.marks = r.marks.map((m) => (m.kind === 'held' ? { ...m, callId: c.callId! } : m));
    }
  }
  return { view, specs, stepOf };
}

const cache = new Map<string, { asOf: string; built: Built }>();
function built(id: string, overview: SessionOverviewView): Built {
  const c = cache.get(id);
  if (c && c.asOf === overview.asOf) return c.built;
  const b = build({ ...overview, head: { ...overview.head, id } });
  cache.set(id, { asOf: overview.asOf, built: b });
  return b;
}

/** The coding session's whole view at the overview's reading (its asOf, its now). */
export function codingLedger(id: string, overview: SessionOverviewView): SessionLedgerView {
  return built(id, overview).view;
}

/* A step's commit and its model call's exchange. */

const refOf = (step: number) => `art_coding_${step}`;

/** The window a model call of extender's saw: the request, then every call and its result before the step. */
function windowOf(b: Built, step: number): ExchangeItem[] {
  const out: ExchangeItem[] = [];
  for (const [n, s] of b.specs) {
    if (n >= step || s.actor !== b.specs.get(step)!.actor) continue;
    if (s.in?.kind === 'user_msg') out.push({ role: 'user', text: previewOf(s.in.body, 2000) });
    if (s.in?.answers) out.push({ role: 'result', name: s.in.answers, value: (s.in.body as { result: unknown }).result });
    if (s.in?.kind === 'review_request' || s.in?.kind === 'child_event') out.push({ role: 'user', text: previewOf(s.in.body, 2000) });
    for (const r of s.ran ?? []) out.push({ role: 'result', name: r.tool, value: r.result });
    if (s.model?.text) out.push({ role: 'assistant', text: s.model.text });
    for (const a of s.model?.asks ?? []) out.push({ role: 'call', name: a.tool, value: a.args });
  }
  const s = b.specs.get(step)!;
  if (s.in?.kind === 'user_msg' || s.in?.kind === 'review_request' || s.in?.kind === 'child_event') out.push({ role: 'user', text: previewOf(s.in.body, 2000) });
  return out;
}

/** The exchange of a model step (its ref `art_coding_<step>`), as the node keeps it. */
export function codingExchange(view: SessionLedgerView, ref: string): ModelExchange | undefined {
  const b = [...cache.values()].find((c) => c.built.view === view)?.built;
  const step = Number(ref.replace('art_coding_', ''));
  const s = b?.specs.get(step);
  const row = view.rows.find((r) => r.step === step);
  if (!b || !s?.model || !row) return undefined;
  const asks = (s.model.asks ?? []).map((a) => ({ name: a.tool, arguments: a.args }));
  const x: Omit<ModelExchange, 'raw'> = {
    ref, at: new Date(Date.parse(row.at) - s.model.ms).toISOString(), purpose: 'generate', ...MODEL,
    instructions: SYSTEM,
    items: windowOf(b, step),
    tools: TOOLS.map((n) => ({ name: n, description: n.startsWith('ws_') ? `the workspace's ${n.slice(3)}` : undefined })),
    response: {
      ...(s.model.text ? { text: s.model.text } : {}),
      items: [...(s.model.text ? [{ role: 'assistant' as const, text: s.model.text }] : []), ...asks.map((a) => ({ role: 'call' as const, name: a.name, value: a.arguments }))],
      toolCalls: asks, finish: 'stop', finishDetail: asks.length > 0 ? 'tool_use' : 'end_turn',
    },
    usage: { input: s.model.tokens[0], output: s.model.tokens[1], cacheRead: Math.round(s.model.tokens[0] * 0.6) },
    cost: s.model.cost, latency: s.model.ms,
    ...(s.model.error ? { error: { code: 'model.no_tool_call', reason: s.model.error } } : {}),
  };
  return { ...x, raw: { v: 1, ...x } };
}

/** view/ledger/{step} of the coding session. */
export function codingStepDetail(view: SessionLedgerView, step: number): LedgerStepDetail | undefined {
  const b = [...cache.values()].find((c) => c.built.view === view)?.built;
  const row = view.rows.find((r) => r.step === step);
  const s = b?.specs.get(step);
  const actor = view.actors.find((a) => a.name === row?.actor);
  if (!b || !row || !s || !actor) return undefined;
  const consumed: LedgerMessage[] = s.in ? [{
    seq: 1000 + step, id: `msg_${step}`, kind: s.in.kind, from: s.in.from, ...(s.in.speaker ? { speaker: s.in.speaker } : {}),
    ...(row.consumed[0]?.fromStep !== undefined ? { fromStep: row.consumed[0].fromStep } : {}),
    at: new Date(Date.parse(row.at) - 30).toISOString(), payload: s.in.body ?? {},
  }] : [];
  const holdOf = (n: number) => b.specs.get(n + 1)?.hold;
  const answerStep = (n: number) => view.rows.find((r) => r.step > n + 1 && r.actor === row.actor && r.woke?.kind === 'answer')?.step;
  const callsHere = (s.model?.asks ?? []).map((a, i) => {
    const hold = holdOf(step);
    const ans = hold && !hold.open ? answerStep(step) : undefined;
    const ansSpec = ans !== undefined ? b.specs.get(ans) : undefined;
    return {
      tool: a.tool, state: row.calls?.[i]?.state ?? 'done', ...(row.calls?.[i]?.open ? { open: true } : {}), arguments: a.args, cost: 0,
      ...(ansSpec ? { result: (ansSpec.in!.body as { result: unknown }).result } : {}),
      ...(hold?.open ? { held: { reason: 'approval' as const, since: row.at, to: 'a person with the approver role' } } : hold ? { held: { reason: 'external' as const, since: row.at, to: 'ext', by: 'ext' } } : {}),
    };
  });
  const ranHere = (s.ran ?? []).map((r) => ({ tool: r.tool, state: 'done' as const, arguments: {}, result: r.result, cost: 0 }));
  return {
    step, pos: row.pos, at: row.at, actor: row.actor, lane: actor.lane, kind: actor.kind, instanced: false,
    epoch: row.epoch, turnStep: row.turnStep, final: row.final, cost: row.cost, node: 'east-1', forkPoint: row.forkPoint, marks: row.marks,
    consumed,
    ...(s.model ? { model: { name: MODEL.model, provider: MODEL.provider, tokens: { input: s.model.tokens[0], output: s.model.tokens[1] }, cost: s.model.cost } } : {}),
    ...(callsHere[0] ?? ranHere[0] ? { call: (callsHere[0] ?? ranHere[0])! } : {}),
    sent: row.sent.map((m, i) => ({ kind: m.kind, to: m.to, ...(m.spawn ? { spawn: true } : {}), payload: (s.hold?.send && i === 0 ? s.hold.send.body : s.out?.[s.hold?.send ? i - 1 : i]?.body) ?? {}, ...(m.deliverAt ? { wakesAt: m.deliverAt } : {}) })),
    state: { changed: (s.set ?? []).map((k) => ({ key: k, change: 'changed' as const, before: { step: step - 1 }, after: { step } })), after: { [s.actor]: { turn: row.epoch } } },
    labels: [], notes: s.summary ? [{ type: 'arbor.summary', body: { text: s.summary } }] : [],
    raw: { agent_id: row.actor, epoch: row.epoch, step: row.turnStep, final: row.final, committed_at: row.at },
    // the extras the drawer reads beside the commit: every call, the model call's exchange
    ...({ calls: [...callsHere, ...ranHere].map((c, i) => ({ ...c, callId: row.calls?.[i]?.callId ?? `toolu_${step}_${i}`, ...(c.tool !== 'spawn' && c.result !== undefined ? { resultStep: answerStep(step) } : {}) })) }),
    ...(s.model ? { models: [{ name: MODEL.model, provider: MODEL.provider, api: 'anthropic', tokens: { input: s.model.tokens[0], output: s.model.tokens[1] }, cost: s.model.cost, latency: s.model.ms, purpose: 'generate', exchange: refOf(step), ...(s.model.text ? { text: s.model.text } : {}), toolCalls: (s.model.asks ?? []).map((a) => ({ name: a.tool, arguments: a.args })) }] } : {}),
  } as LedgerStepDetail;
}
