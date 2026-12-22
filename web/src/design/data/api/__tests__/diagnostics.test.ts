// view/diagnostics' mappers (the Diagnostics page and a turn's span tree)
// against bodies a real node sent (the design-kit node, 2026-11-09):
// seed-supervisor (crashes, a park, the supervisor's model call) and seed-team (front
// spawning two researchers), with seed-team's spawning turn's spans and the
// supervisor session's failed turn's. The supervisor's turns are brought to the fixed
// wire by hand (2026-11-10: the three crashes read `crash` with their error's
// words, as the node now says them); the supervisor read again after the node's
// restart (view-diagnostics-supervisor-restarted.json, captured 2026-11-10) has
// its crashed turns with no span on this node: no trace, no duration.
import { describe, expect, it } from 'vitest';
import { levelOf, logOf, sessionDiagnosticsOf, turnSpansOf } from '../diagnostics';
import type { WireSessionDiagnostics, WireSessionTrace } from '../journalWire';
import supervisorJson from '../__fixtures__/view-diagnostics-supervisor.json';
import restartedJson from '../__fixtures__/view-diagnostics-supervisor-restarted.json';
import teamJson from '../__fixtures__/view-diagnostics-team.json';
import turnJson from '../__fixtures__/view-diagnostics-turn-team.json';
import failedTurnJson from '../__fixtures__/view-diagnostics-turn-supervisor-failed.json';

const SUPERVISOR = supervisorJson as unknown as WireSessionDiagnostics;
const RESTARTED = restartedJson as unknown as WireSessionDiagnostics;
const TEAM = teamJson as unknown as WireSessionDiagnostics;
const TURN = turnJson as unknown as WireSessionTrace;
const FAILED_TURN = failedTurnJson as unknown as WireSessionTrace;

describe('view/diagnostics on the page', () => {
  const v = sessionDiagnosticsOf(SUPERVISOR);

  it('keeps the head and the actors by name with their lanes', () => {
    expect(v.head).toMatchObject({ id: SUPERVISOR.head.id, app: 'seed-supervisor', state: 'parked' });
    expect(v.actors.map((a) => [a.name, a.lane, a.kind])).toEqual([['front', 1, 'agent'], ['supervisor', 2, 'agent'], ['watcher', 3, 'agent']]);
  });

  it('the counts in the page\'s names: failed turns as its errors, warnings and errors together as its warnings', () => {
    expect(v.counts).toEqual({ turns: 8, errors: 4, p95: 4248, logs: 26, exchanges: 1, warnings: 5 });
  });

  it('a turn a row: its trace, actor, steps, cost and status, its spans counted and not carried', () => {
    expect(v.traces).toHaveLength(8);
    expect(v.traces[0]).toEqual({ traceId: 'c49086eefa714818c2e472fb8b35b7fd', actor: 'supervisor', epoch: 1, started: SUPERVISOR.turns[0]!.started_at, duration: 2, steps: [1], cost: 0, status: 'ok', node: SUPERVISOR.turns[0]!.node, spanCount: 2 });
    expect(v.traces.every((t) => t.spans === undefined)).toBe(true);
  });

  it('says how a turn ended: the crashes with their error\'s words, the park at max_retries as an error', () => {
    expect(v.traces.filter((t) => t.status === 'error').map((t) => [t.steps, t.ending])).toEqual([[[4], 'crash'], [[5], 'crash'], [[6], 'crash'], [[7], 'error']]);
    expect(v.traces[3]!.error).toMatch(/^receive: Error: crash requested\n/);
    expect(v.traces[6]!.error).toBeUndefined();
    expect(v.traces.filter((t) => t.status === 'ok').every((t) => t.ending === undefined && t.error === undefined)).toBe(true);
  });

  it('a turn the ledger says ended and no span here shows has no trace, duration or span count (the node restarted since)', () => {
    const r = sessionDiagnosticsOf(RESTARTED);
    expect(r.counts).toMatchObject({ turns: 3, errors: 3 });
    expect(r.traces.map((t) => [t.steps, t.status, t.ending, t.traceId, t.duration, t.spanCount])).toEqual([
      [[4], 'error', 'crash', undefined, undefined, undefined], [[5], 'error', 'crash', undefined, undefined, undefined], [[6], 'error', 'crash', undefined, undefined, undefined],
    ]);
  });

  it('a shutdown or a stop is said, and is not a failure', () => {
    const t = { ...SUPERVISOR.turns[0]!, status: 'shutdown' as const };
    expect(sessionDiagnosticsOf({ ...SUPERVISOR, turns: [t] }).traces[0]).toMatchObject({ status: 'ok', ending: 'shutdown' });
  });

  it('the log lines with their level, actor, session step, source and trace', () => {
    const crash = v.logs.find((l) => l.msg === 'turn crashed')!;
    expect(crash).toMatchObject({ level: 'error', actor: 'front', epoch: 2, step: 4, source: 'runtime', traceId: 'f2dc64efe4dea653419c524702d2d83f' });
    expect(crash.attrs['exception.type']).toBe('*script.scriptError');
    expect(v.logs[0]!.step).toBeUndefined();
  });

  it('an exchange is the model call\'s model, tokens and cost at its step; its latency, status, request and redactions are not the list\'s', () => {
    expect(v.exchanges).toEqual([{ ref: SUPERVISOR.exchanges[0]!.ref, kind: 'model', at: SUPERVISOR.exchanges[0]!.at, actor: 'supervisor', epoch: 2, step: 8, model: '@cf/qwen/qwen3-30b-a3b-fp8', tokens: { input: 2339, output: 580 }, cost: 313 }]);
    expect(v.deliveries).toEqual([]);
    expect(v.exporter).toBeUndefined();
  });

  it('the team\'s turns name their actors and the steps each committed', () => {
    const t = sessionDiagnosticsOf(TEAM);
    expect(t.traces.map((x) => [x.actor, x.steps])).toEqual([['front', [1]], ['front', [2, 3]], ['lisbon-climate', [8, 9]], ['porto-climate', [4, 5]], ['front', [6, 7]], ['front', [10, 11]]]);
    expect(t.counts).toMatchObject({ errors: 0, warnings: 0, exchanges: 3 });
  });
});

describe('a turn\'s spans, read on demand', () => {
  it('the root first, each with its parent and what it was about, a step span its session step, unset as ok', () => {
    const t = turnSpansOf(TURN);
    expect(t.traceId).toBe('ebb4e6816190410885d36585fde37739');
    expect(t.spans.map((sp) => [sp.name, sp.subject, sp.step])).toEqual([
      ['arbor.turn', undefined, undefined], ['arbor.turn.step', undefined, 2], ['arbor.loop.run', undefined, undefined], ['arbor.loop.call', undefined, undefined],
      ['arbor.llm.generate', '@cf/qwen/qwen3-30b-a3b-fp8', undefined], ['arbor.tool.call', 'spawn', undefined], ['arbor.tool.call', 'join', undefined],
      ['arbor.tool.call', 'spawn', undefined], ['arbor.kernel.deliver', undefined, undefined],
    ]);
    expect(t.spans[0]).toMatchObject({ start: 0, duration: 4330, status: 'ok' });
    expect(t.spans[0]!.parent).toBeUndefined();
    expect(t.spans[1]!.parent).toBe(t.spans[0]!.id);
    expect(t.spans[0]!.attributes['agent.id']).toBe(TURN.spans[0]!.attributes['agent.id']);
  });

  it('a failed turn\'s root span is in error, with its words where the span carries them', () => {
    const [root] = turnSpansOf(FAILED_TURN).spans;
    expect(root).toMatchObject({ name: 'arbor.turn', status: 'error' });
    // captured before the store kept a span's status description
    expect(root!.error).toBeUndefined();
    const worded = { ...FAILED_TURN, spans: [{ ...FAILED_TURN.spans[0]!, error: 'max retries reached' }] };
    expect(turnSpansOf(worded).spans[0]).toMatchObject({ status: 'error', error: 'max retries reached' });
  });
});

describe('the words the mapper writes', () => {
  it('reads a level as the page ranks it', () => {
    expect(['debug', 'INFO', 'warning', 'error', 'trace'].map(levelOf)).toEqual(['debug', 'info', 'warn', 'error', 'info']);
    expect(logOf({ id: '1', at: SUPERVISOR.as_of, level: 'info', msg: 'x', attrs: {} })).toEqual({ id: '1', at: SUPERVISOR.as_of, level: 'info', msg: 'x', attrs: {} });
  });
});
