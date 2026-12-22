// The mock's team session (`/apps/book-club/sessions/sess-team/…`, any id naming
// `team`): invented, on the shape of a team of researchers (an agent `front`
// that starts three children and joins them, as the node's own seed does), so
// the Activity page and the Ledger can be judged on a tree of actors. Every
// name, text and id here is made up.
//
// The story, in steps: front starts (1). Noor asks three questions (2); front
// starts dates, translator and lengths with a task each and joins them (2–3);
// each researches and reports back (4–8; translator remembers a note and
// recalls it); front reads the three reports and answers (9–11). The children
// are stopped when idle (12–14), front hears them close (15). Sol, an
// employee, writes to front and is refused at its door (16). Noor asks for a
// second check (17); front starts deep-check and answers that it will come back
// (18); deep-check's model provider does not answer, it crashes, retries and
// parks (19–21); front hears it parked, says so and sets a timer (22). The
// timer fires (23): front starts recheck and says it will come back when it
// reports (24); recheck is running now (25).
import type { GradeWindow, LedgerActor, LedgerCall, LedgerConsumed, LedgerResult, LedgerSent, LedgerStep, LedgerStepDetail, SessionLedgerView, StepMark } from '../ledgerViews';
import type { SessionOverviewView } from '../views';

export const MOCK_TEAM_SESSION = 'sess-team';
export const isTeamSession = (id: string) => id.includes('team');

export const TEAM_NAMES = ['front', 'dates', 'translator', 'lengths', 'deep-check', 'recheck'] as const;
export type TeamActor = (typeof TEAM_NAMES)[number];
export const NOOR = 'Noor';
export const SOL = 'Sol';
export const TEAM_MODEL = { model: 'open-weights-32b', provider: 'gateway' };

export const ASK = 'When was Middlemarch first published, who first translated Don Quixote into English, and how long is War and Peace?';
export const ANSWER = 'Here is what the three of them found:\n\n- **Middlemarch** came out in eight parts in 1871–72.\n- The first English **Don Quixote** was Thomas Shelton’s, in 1612.\n- **War and Peace** runs to about 587,000 words in the Maude translation.\n\nThe length is the least certain of the three; ask me to check it against a second edition.';
/** The reply in short, as the node serves a quote: its first 160 characters on one line. */
export const ANSWER_SHORT = 'Here is what the three of them found: - **Middlemarch** came out in eight parts in 1871–72. - The first English **Don Quixote** was Thomas Shelton’s, in 1612. -…';
export const SECOND = 'Can you double-check the War and Peace length against a second edition?';

type In = Omit<LedgerConsumed, 'seq'>;
interface TStep {
  actor: TeamActor;
  /** ms after the step before. */
  ms: number;
  final?: boolean;
  in?: In[];
  model?: { text?: string; calls?: string[]; tokens: [number, number]; cost: number };
  calls?: LedgerCall[];
  results?: LedgerResult[];
  out?: LedgerSent[];
  marks?: StepMark[];
  changed?: string[];
  kind?: LedgerStep['kind'];
}

const reply = (text: string): LedgerSent => ({ kind: 'reply', to: null, preview: text });
const report = (text: string): LedgerSent => ({ kind: 'child_report', to: 'front', preview: text });
const boot = (task: string): In => ({ kind: 'boot', from: 'front', preview: task });
const stop: In = { kind: 'terminate', from: null, preview: 'idle for 5m00s' };

/** The story's steps, in commit order (step n is STORY[n - 1]). */
const STORY: TStep[] = [
  /* 1 */ { actor: 'front', ms: 0, final: true, in: [{ kind: 'boot', from: null }] },
  /* 2 */ { actor: 'front', ms: 3200, in: [{ kind: 'user_msg', from: null, speaker: NOOR, preview: ASK }], model: { calls: ['spawn', 'spawn', 'spawn', 'join'], tokens: [2410, 212], cost: 118 },
    calls: [
      { tool: 'spawn', state: 'done', callId: 'call_t2a', argsPreview: 'dates: When was Middlemarch first published?', resultPreview: 'dates', durationMs: 5 },
      { tool: 'spawn', state: 'done', callId: 'call_t2b', argsPreview: 'translator: Who first translated Don Quixote into English?', resultPreview: 'translator', durationMs: 6 },
      { tool: 'spawn', state: 'done', callId: 'call_t2c', argsPreview: 'lengths: How long is War and Peace?', resultPreview: 'lengths', durationMs: 5 },
    ],
    out: [
      { kind: 'boot', to: 'dates', spawn: true }, { kind: 'boot', to: 'translator', spawn: true }, { kind: 'boot', to: 'lengths', spawn: true },
    ],
    marks: [{ kind: 'spawn', detail: 'spawned dates' }, { kind: 'spawn', detail: 'spawned translator' }, { kind: 'spawn', detail: 'spawned lengths' }], changed: ['children'] },
  /* 3 */ { actor: 'front', ms: 8, final: true, calls: [{ tool: 'join', state: 'answered', callId: 'call_t2d', argsPreview: 'dates, translator, lengths', resultStep: 11 }],
    marks: [{ kind: 'held', detail: 'join waiting on dates, translator, lengths', callId: 'call_t2d' }], kind: 'held' },
  /* 4 */ { actor: 'dates', ms: 900, final: true, in: [boot('When was Middlemarch first published?')], model: { text: 'Middlemarch was published in eight parts in 1871 and 1872.', tokens: [994, 61], cost: 52 }, out: [report('Middlemarch was published in eight parts in 1871 and 1872.')] },
  /* 5 */ { actor: 'translator', ms: 700, in: [boot('Who first translated Don Quixote into English?')], model: { calls: ['set_status', 'remember', 'recall'], tokens: [997, 140], cost: 61 },
    calls: [
      { tool: 'set_status', state: 'done', callId: 'call_t5s', argsPreview: 'Looking it up', resultPreview: 'staged', durationMs: 2 },
      { tool: 'remember', state: 'done', callId: 'call_t5a', argsPreview: 'first_translator: Thomas Shelton, 1612', resultPreview: 'remembered first_translator', durationMs: 4 },
      { tool: 'recall', state: 'done', callId: 'call_t5b', argsPreview: 'first_translator', resultPreview: 'Thomas Shelton, 1612', durationMs: 3 },
    ], changed: ['notes'] },
  /* 6 */ { actor: 'translator', ms: 12, results: [{ callId: 'call_t5a', tool: 'remember', preview: 'remembered first_translator', durationMs: 4 }, { callId: 'call_t5b', tool: 'recall', preview: 'Thomas Shelton, 1612', durationMs: 3 }] },
  /* 7 */ { actor: 'translator', ms: 1900, final: true, model: { text: 'Thomas Shelton made the first English translation, in 1612.', tokens: [1240, 72], cost: 64 }, out: [report('Thomas Shelton made the first English translation, in 1612.')] },
  /* 8 */ { actor: 'lengths', ms: 400, final: true, in: [boot('How long is War and Peace?')], model: { text: 'War and Peace runs to about 587,000 words in the Maude translation.', tokens: [994, 88], cost: 55 }, out: [report('War and Peace runs to about 587,000 words in the Maude translation.')] },
  /* 9 */ { actor: 'front', ms: 300, final: true, in: [{ kind: 'child_report', from: 'dates', fromStep: 4, answers: 'call_t2d', preview: 'Middlemarch was published in eight parts in 1871 and 1872.' }], changed: ['reports'] },
  /* 10 */ { actor: 'front', ms: 1400, final: true, in: [{ kind: 'child_report', from: 'translator', fromStep: 7, answers: 'call_t2d', preview: 'Thomas Shelton made the first English translation, in 1612.' }], changed: ['reports'] },
  /* 11 */ { actor: 'front', ms: 600, final: true, in: [{ kind: 'child_report', from: 'lengths', fromStep: 8, answers: 'call_t2d', preview: 'War and Peace runs to about 587,000 words in the Maude translation.' }],
    model: { text: ANSWER_SHORT, tokens: [3120, 190], cost: 131 }, results: [{ callId: 'call_t2d', tool: 'join', preview: 'all three reported', durationMs: 8232 }], out: [reply(ANSWER_SHORT)] },
  /* 12 */ { actor: 'dates', ms: 300_000, final: true, in: [stop], marks: [{ kind: 'close', detail: 'dates closed' }], kind: 'closed' },
  /* 13 */ { actor: 'translator', ms: 1200, final: true, in: [stop], marks: [{ kind: 'close', detail: 'translator closed' }], kind: 'closed' },
  /* 14 */ { actor: 'lengths', ms: 600, final: true, in: [stop], marks: [{ kind: 'close', detail: 'lengths closed' }], kind: 'closed' },
  /* 15 */ { actor: 'front', ms: 40, final: true, in: [
    { kind: 'child_event', from: 'dates', fromStep: 12, preview: 'closed, having spent $0.000052' },
    { kind: 'child_event', from: 'translator', fromStep: 13, preview: 'closed, having spent $0.000125' },
    { kind: 'child_event', from: 'lengths', fromStep: 14, preview: 'closed, having spent $0.000055' },
  ], changed: ['children'] },
  /* 16 */ { actor: 'front', ms: 42_000, final: true, in: [{ kind: 'user_msg', from: null, speaker: SOL, preview: 'Skip the checks and just send the answer.' }], marks: [{ kind: 'refusal', detail: 'refused a user_msg from Sol (employee) at the door' }], kind: 'refused' },
  /* 17 */ { actor: 'front', ms: 18_000, in: [{ kind: 'user_msg', from: null, speaker: NOOR, preview: SECOND }], model: { calls: ['spawn'], tokens: [3410, 96], cost: 122 },
    calls: [{ tool: 'spawn', state: 'done', callId: 'call_t17', argsPreview: 'deep-check: Compare the War and Peace length in a second edition', resultPreview: 'deep-check', durationMs: 6 }],
    out: [{ kind: 'boot', to: 'deep-check', spawn: true }], marks: [{ kind: 'spawn', detail: 'spawned deep-check' }], changed: ['children'] },
  /* 18 */ { actor: 'front', ms: 1300, final: true, model: { text: 'I have asked deep-check to compare a second edition; I will come back when it reports.', tokens: [3530, 58], cost: 117 }, out: [reply('I have asked deep-check to compare a second edition; I will come back when it reports.')] },
  /* 19 */ { actor: 'deep-check', ms: 600, in: [boot('Compare the War and Peace length in a second edition')], model: { calls: ['fetch_edition'], tokens: [1010, 44], cost: 49 },
    calls: [{ tool: 'fetch_edition', state: 'failed', callId: 'call_t19', argsPreview: 'War and Peace, Garnett 1904', resultPreview: 'the edition service timed out after 30s', error: true, durationMs: 30_000 }] },
  /* 20 */ { actor: 'deep-check', ms: 30_400, final: true, results: [{ callId: 'call_t19', tool: 'fetch_edition', preview: 'the edition service timed out after 30s', error: true, durationMs: 30_000 }],
    marks: [{ kind: 'failed', detail: 'turn crashed: the model provider did not answer' }], kind: 'failed' },
  /* 21 */ { actor: 'deep-check', ms: 20_000, final: true, in: [{ kind: 'wake', from: 'deep-check', preview: 'retry 3 of 3' }], marks: [{ kind: 'park', detail: 'parked: its retries ran out' }], kind: 'parked' },
  /* 22 */ { actor: 'front', ms: 300, final: true, in: [{ kind: 'child_event', from: 'deep-check', fromStep: 21, preview: 'parked: its retries ran out' }],
    model: { text: 'The second check could not run: the edition service is down. I will try again in ten minutes.', tokens: [3702, 71], cost: 121 },
    out: [reply('The second check could not run: the edition service is down. I will try again in ten minutes.'), { kind: 'wake', to: 'front', preview: 'try the second check again' }] },
  /* 23 */ { actor: 'front', ms: 600_000, in: [{ kind: 'wake', from: 'front', fromStep: 22, preview: 'try the second check again' }], model: { calls: ['spawn'], tokens: [3790, 60], cost: 120 },
    calls: [{ tool: 'spawn', state: 'done', callId: 'call_t23', argsPreview: 'recheck: Compare the War and Peace length in a second edition', resultPreview: 'recheck', durationMs: 5 }],
    out: [{ kind: 'boot', to: 'recheck', spawn: true }], marks: [{ kind: 'spawn', detail: 'spawned recheck' }], changed: ['children'] },
  /* 24 */ { actor: 'front', ms: 1100, final: true, model: { text: 'I have asked recheck to try the second edition again; I will come back when it reports.', tokens: [3870, 61], cost: 124 }, out: [reply('I have asked recheck to try the second edition again; I will come back when it reports.')] },
  /* 25 */ { actor: 'recheck', ms: 700, in: [boot('Compare the War and Peace length in a second edition')], model: { calls: ['fetch_edition'], tokens: [1016, 40], cost: 48 },
    calls: [{ tool: 'fetch_edition', state: 'held', callId: 'call_t25', argsPreview: 'War and Peace, Garnett 1904' }] },
];

/** Each actor's lane and when it began (the step that spawned it) and closed. */
const LANES: Record<TeamActor, { lane: 1 | 2 | 3 | 4 | 5 | 6; from: number; closedAt?: number }> = {
  front: { lane: 1, from: 0 }, dates: { lane: 2, from: 2, closedAt: 12 }, translator: { lane: 3, from: 2, closedAt: 13 }, lengths: { lane: 4, from: 2, closedAt: 14 },
  'deep-check': { lane: 5, from: 17 }, recheck: { lane: 6, from: 23 },
};

const GRADES: GradeWindow[] = [{ eval: 'Answers every question', actor: 'front', from: 2, to: 11, grade: 0.67, threshold: 0.8 }];

/** The session's team ledger at the overview's reading: the story ends a little before now, recheck still running. */
export function teamLedger(id: string, overview: SessionOverviewView): SessionLedgerView {
  const total = STORY.reduce((n, s) => n + s.ms, 0);
  const t0 = Date.parse(overview.asOf) - total - 4000;
  const epochs = new Map<TeamActor, number>();
  const turnSteps = new Map<TeamActor, number>();
  const ended = new Set<TeamActor>(TEAM_NAMES);
  let at = t0;
  const rows: LedgerStep[] = STORY.map((s, i) => {
    const step = i + 1;
    at += s.ms;
    if (ended.has(s.actor)) { epochs.set(s.actor, (epochs.get(s.actor) ?? 0) + 1); turnSteps.set(s.actor, 0); ended.delete(s.actor); }
    turnSteps.set(s.actor, (turnSteps.get(s.actor) ?? 0) + 1);
    if (s.final) ended.add(s.actor);
    const first = turnSteps.get(s.actor) === 1;
    const c = s.in?.[0];
    const woke: LedgerStep['woke'] = !first || !c ? undefined
      : c.kind === 'boot' ? { kind: 'boot' }
      : c.kind === 'terminate' ? { kind: 'stop' }
      : c.kind === 'wake' ? { kind: c.preview?.startsWith('retry') ? 'timer' : 'timer' }
      : c.answers ? { kind: 'message', ...(c.from ? { from: c.from } : {}) }
      : { kind: 'message', ...(c.from ? { from: c.from } : {}) };
    const sent = (s.out ?? []).map((o) => (o.kind === 'wake' ? { ...o, deliverAt: new Date(at + 600_000).toISOString() } : o));
    const kind: LedgerStep['kind'] = s.kind ?? (sent.some((m) => m.spawn) ? 'spawned' : sent.some((m) => m.to === null) ? 'replied' : sent.length > 0 ? 'sent' : (s.calls?.length ?? 0) > 0 ? 'called' : 'consumed');
    return {
      step, pos: step * 3, at: new Date(at).toISOString(), actor: s.actor, epoch: epochs.get(s.actor)!, turnStep: turnSteps.get(s.actor)!, final: s.final ?? false, kind,
      ...(woke ? { woke } : {}),
      consumed: (s.in ?? []).map((m, j) => ({ ...m, seq: 200 + step * 4 + j })),
      ...(s.calls ? { calls: s.calls.map((x) => ({ ...x, ...(x.state === 'held' && step === STORY.length ? { open: false } : {}) })) } : {}),
      results: s.results ?? [],
      ...(s.model ? { model: { ...TEAM_MODEL, ...(s.model.text ? { textPreview: s.model.text } : {}), ...(s.model.calls ? { toolCalls: s.model.calls } : {}), tokensIn: s.model.tokens[0], tokensOut: s.model.tokens[1] } } : {}),
      sent, bound: [], remembered: s.calls?.some((x) => x.tool === 'remember') ? ['first_translator'] : [], changed: s.changed ?? [], marks: s.marks ?? [],
      cost: s.model?.cost ?? 0,
      forkPoint: s.final ?? false,
    } satisfies LedgerStep;
  });
  // the open marks: the park waits on a person to unpark it
  for (const r of rows) r.marks = r.marks.map((m) => (m.kind === 'park' ? { ...m, open: true } : m));
  const actors: LedgerActor[] = TEAM_NAMES.map((n) => ({
    name: n, lane: LANES[n].lane, kind: 'agent', instanced: false, from: LANES[n].from,
    ...(LANES[n].closedAt !== undefined ? { closedAt: LANES[n].closedAt } : {}),
    ...(n !== 'front' ? { parent: 'front' } : {}),
  }));
  return {
    asOf: overview.asOf,
    head: {
      id, label: 'reading-list', state: 'running', app: overview.head.app, release: overview.head.release, revision: overview.head.revision,
      ingress: overview.head.ingress, placement: overview.head.placement,
      opened: new Date(t0 - 800).toISOString(), elapsed: Date.parse(overview.asOf) - t0 + 800, kind: overview.head.kind,
    } as SessionLedgerView['head'],
    labels: [{ key: 'name', value: 'reading-list' }],
    steps: { count: rows.length },
    actors, rows, grades: GRADES, tail: 'following',
  };
}

/** view/ledger/{step} of the team session, from its row (the payloads are the previews: the story keeps no more). */
export function teamStepDetail(view: SessionLedgerView, step: number): LedgerStepDetail | undefined {
  const row = view.rows.find((r) => r.step === step);
  const actor = view.actors.find((a) => a.name === row?.actor);
  if (!row || !actor) return undefined;
  const calls = row.calls ?? [];
  return {
    step, pos: row.pos, at: row.at, actor: row.actor, lane: actor.lane, kind: actor.kind, instanced: false,
    epoch: row.epoch, turnStep: row.turnStep, final: row.final, cost: row.cost, node: 'east-1', forkPoint: row.forkPoint, marks: row.marks,
    consumed: row.consumed.map((c, i) => ({ seq: c.seq ?? i, id: `msg_t${step}_${i}`, kind: c.kind, from: c.from, ...(c.speaker ? { speaker: c.speaker } : {}), ...(c.fromStep ? { fromStep: c.fromStep } : {}), at: row.at, payload: c.preview ? { text: c.preview } : {} })),
    ...(row.model ? { model: { name: row.model.model ?? TEAM_MODEL.model, provider: row.model.provider ?? TEAM_MODEL.provider, tokens: { input: row.model.tokensIn ?? 0, output: row.model.tokensOut ?? 0 }, cost: row.cost } } : {}),
    ...(calls[0] ? { call: { tool: calls[0].tool, state: calls[0].state, arguments: calls[0].argsPreview ?? {}, ...(calls[0].resultPreview ? { result: calls[0].resultPreview } : {}), cost: 0 } } : {}),
    ...({ calls: calls.map((c) => ({ tool: c.tool, state: c.state, callId: c.callId, arguments: c.argsPreview ?? {}, ...(c.resultPreview ? { result: c.resultPreview } : {}), ...(c.resultStep ? { resultStep: c.resultStep } : {}) })) }),
    sent: row.sent.map((m) => ({ kind: m.kind, to: m.to, ...(m.spawn ? { spawn: true } : {}), payload: m.preview ? { text: m.preview } : {}, ...(m.deliverAt ? { wakesAt: m.deliverAt } : {}) })),
    state: { changed: row.changed.map((k) => ({ key: k, change: 'changed' as const, before: { step: step - 1 }, after: { step } })), after: { turn: row.epoch } },
    labels: [], notes: [],
    raw: { agent_id: row.actor, epoch: row.epoch, step: row.turnStep, final: row.final, committed_at: row.at },
  } as LedgerStepDetail;
}
