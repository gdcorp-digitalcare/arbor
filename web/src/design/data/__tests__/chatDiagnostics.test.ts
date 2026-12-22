// The chat's and the diagnostics' mocks: both told from the ledger's, so the
// Chat, the Diagnostics and the Ledger tell one story, and both ticking with it.
import { beforeEach, describe, expect, it } from 'vitest';
import { liveMock, resetLiveMocks, sessionOverviewView, tick } from '../mock/session';
import { ledgerViewOf, resetLedgerMocks, tickLedger, type Spec } from '../mock/ledger';
import { chatViewOf, resetChatMocks, sessionChat, tickChat } from '../mock/chat';
import { diagnosticsViewOf, p95, resetDiagnosticsMocks, sessionDiagnostics, tickDiagnostics } from '../mock/diagnostics';
import { SESSION } from '../../story/pages/session-fixture';

const overview = sessionOverviewView();
const ledger = ledgerViewOf(overview);

describe('the chat mock at the fixture', () => {
  const v = chatViewOf(ledger, overview);
  const front = v.conversations.find((c) => c.root === 'front')!;

  it('one exposed root, front, posted to through messages.post; its door refuses employees', () => {
    expect(v.roots).toEqual([{ name: 'front', kind: 'agent', instanced: true, lane: 1, refuses: ['employee'], post: 'messages.post' }]);
    expect(v.dev.on).toBe(true);
    expect(v.roles.map((r) => r.name)).toEqual(['customer', 'employee']);
  });

  it('front\'s conversation: Ana\'s messages and front\'s replies in the ledger\'s order, with the joins, the held call and the refusal as quiet lines', () => {
    const said = front.items.filter((i) => i.what === 'said').map((i) => [i.step, i.speaker?.participant, i.text]);
    expect(said.map(([s]) => s)).toEqual([4, 9, 21, 31]);
    expect(said.every(([, who]) => who === 'Ana')).toBe(true);
    const replies = front.items.filter((i) => i.what === 'reply').map((i) => i.step);
    expect(replies).toEqual(ledger.rows.filter((r) => r.actor === 'front' && r.sent.some((m) => m.to === null)).map((r) => r.step));
    expect(front.items.find((i) => i.what === 'held')).toMatchObject({ step: 20, tool: 'lookup_order', from: 'lookup-order' });
    expect(front.items.find((i) => i.what === 'refused')).toMatchObject({ step: 23, speaker: { participant: 'Tim', role: 'employee' } });
    expect(front.items.filter((i) => i.what === 'joined').map((i) => i.speaker?.participant)).toEqual(['Ana', 'Tim']);
    // the root's own tool calls are quiet lines; triage's are not front's
    expect(front.items.filter((i) => i.what === 'call').map((i) => i.step)).toEqual([11, 22, 25, 28, 30]);
    // in time order
    const at = front.items.map((i) => Date.parse(i.at));
    expect(at.every((t, i) => i === 0 || t >= at[i - 1]!)).toBe(true);
    // Ana's receipt, inline
    expect(front.items.find((i) => i.step === 9 && i.what === 'said')!.attachments?.[0]?.name).toBe('receipt-A-20481.pdf');
  });

  it('an actor\'s stream: what it was asked and what it said, with the payloads its sender sent', () => {
    const triage = v.streams.find((s) => s.actor === 'triage')!;
    expect(triage.inbox.map((i) => [i.step, i.kind, i.from])).toEqual([[3, 'handoff', 'front'], [7, 'handoff', 'front'], [33, 'handoff', 'front']]);
    expect(triage.inbox[1]!.payload).toMatchObject({ request: 'order not arrived' });
    expect(triage.outbox.filter((i) => i.what === 'message').map((i) => [i.step, i.kind, i.to])).toEqual([[15, 'child_report', 'front'], [33, 'child_report', 'front']]);
    const draft = v.streams.find((s) => s.actor === 'draft-reply')!;
    expect(draft.outbox.map((i) => i.what)).toEqual(['message', 'failed']);
  });

  it('presence: a participant who spoke within the live window is active', () => {
    const ana = v.participants.find((p) => p.identity === 'Ana')!;
    expect(ana).toMatchObject({ role: 'customer', root: 'front', active: true });
    expect(v.participants.find((p) => p.identity === 'Nora')!.active).toBe(false);
  });
});

describe('the diagnostics mock at the fixture', () => {
  const v = diagnosticsViewOf(ledger);

  it('one trace a turn, each covering its steps once, the failed turn marked', () => {
    expect(v.traces.flatMap((t) => t.steps).sort((a, b) => a - b)).toEqual(ledger.rows.map((r) => r.step));
    expect(v.counts.turns).toBe(v.traces.length);
    const bad = v.traces.filter((t) => t.status === 'error');
    expect(bad.map((t) => [t.actor, t.epoch, t.error])).toEqual([['draft-reply', 1, 'model returned no tool call']]);
    expect(v.counts.errors).toBe(1);
    expect(v.counts.p95).toBe(p95(v.traces.map((t) => t.duration)));
    expect(v.traces.reduce((s, t) => s + t.cost, 0)).toBe(SESSION.spent);
  });

  it('every span carries the facets; a model span its llm attributes', () => {
    for (const t of v.traces) for (const sp of t.spans) {
      expect(sp.attributes['session.id']).toBe(SESSION.id);
      expect(sp.attributes['agent.id']).toBe(t.actor);
      expect(sp.attributes['turn.epoch']).toBe(t.epoch);
    }
    const llm = v.traces.flatMap((t) => t.spans).find((s) => s.name === 'arbor.llm.generate')!;
    expect(llm.attributes['llm.model']).toBe('qwen3-30b');
  });

  it('one model exchange a model call, its latency the trace\'s span; the HTTP tools\' calls; credentials redacted', () => {
    const models = v.exchanges.filter((x) => x.kind === 'model');
    const llmSpans = v.traces.flatMap((t) => t.spans).filter((s) => s.name === 'arbor.llm.generate');
    expect(models.length).toBe(llmSpans.length);
    const failed = models.find((x) => x.status === 'error')!;
    expect(failed).toMatchObject({ step: 32, actor: 'draft-reply', error: 'model returned no tool call' });
    const http = v.exchanges.filter((x) => x.kind === 'http');
    expect(http.map((x) => [x.step, x.method, x.code])).toEqual([[18, 'GET', 200], [22, 'GET', 200], [28, 'GET', 200]]);
    for (const x of v.exchanges) expect(x.redacted.length).toBeGreaterThan(0);
    expect(JSON.stringify(models[0]!.request)).toMatch(/\[redacted\]/);
  });

  it('log lines: the held call a warning, the refusal a warning, the failure an error, each to its step', () => {
    expect(v.logs.find((l) => l.msg.startsWith('call held'))).toMatchObject({ level: 'warn', step: 20, actor: 'lookup-order' });
    expect(v.logs.find((l) => l.msg === 'inbox refused a message')).toMatchObject({ level: 'warn', step: 23 });
    expect(v.logs.filter((l) => l.level === 'error').map((l) => l.step)).toEqual([32, 32]);
    expect(new Set(v.logs.map((l) => l.id)).size).toBe(v.logs.length);
  });
});

describe('both ticking with the ledger', () => {
  beforeEach(() => { resetLiveMocks(); resetLedgerMocks(); resetChatMocks(); resetDiagnosticsMocks(); });

  it('new steps bring front\'s new messages and replies, and new traces, logs and exchanges; the old stay as they were', () => {
    const rnd = () => 0.5;
    const m0 = liveMock(SESSION.id, 0, rnd);
    const store = new Map<number, Spec>();
    const l0 = tickLedger(undefined, m0.view, store);
    const c0 = tickChat(undefined, l0, m0.view, store);
    const d0 = tickDiagnostics(undefined, l0, store);
    const m1 = tick(m0, 20_000, rnd);
    const l1 = tickLedger(l0, m1.view, store);
    const c1 = tickChat(c0, l1, m1.view, store);
    const d1 = tickDiagnostics(d0, l1, store);
    const before = c0.conversations[0]!.items;
    const after = c1.conversations[0]!.items;
    expect(after.slice(0, before.length)).toEqual(before);
    const fresh = after.slice(before.length);
    expect(fresh.some((i) => i.what === 'said')).toBe(true);
    expect(fresh.some((i) => i.what === 'reply')).toBe(true);
    expect(fresh.every((i) => (i.step ?? 0) > 36)).toBe(true);
    expect(d1.traces.length).toBeGreaterThan(d0.traces.length);
    expect(d1.traces.slice(0, d0.traces.length)).toEqual(d0.traces);
    expect(d1.logs.slice(0, d0.logs.length)).toEqual(d0.logs);
    expect(d1.exchanges.length).toBeGreaterThan(d0.exchanges.length);
    expect(d1.traces.flatMap((t) => t.steps).sort((a, b) => a - b)).toEqual(l1.rows.map((r) => r.step));
  });

  it('is pure: the same ledger reads the same views, and an unchanged read adds nothing', () => {
    const c = chatViewOf(ledger, overview);
    expect(chatViewOf(ledger, overview)).toEqual(c);
    expect(tickChat(c, ledger, overview)).toEqual(c);
    const d = diagnosticsViewOf(ledger);
    expect(tickDiagnostics(d, ledger)).toEqual(d);
  });

  it('the loaders read the ledger\'s live mock', async () => {
    const c = await sessionChat(SESSION.id, 0, () => 0.5);
    expect(c.head.id).toBe(SESSION.id);
    const d = await sessionDiagnostics(SESSION.id, 0, () => 0.5);
    expect(d.traces.length).toBeGreaterThan(0);
  });
});
