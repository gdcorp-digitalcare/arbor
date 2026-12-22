// The session's Diagnostics as an operator meets it: on the mock, the session's
// head (the eyebrow naming the page, no action bar), the counts, the three
// sub-views (Traces with a turn's span tree and a span's drawer; Logs with
// their filters, each line to its step; Exchanges with a call's drawer and the
// outbound deliveries); on the API source, the node's view/diagnostics drawn,
// an opened turn's spans read on demand.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import teamDiagJson from '../../../data/api/__fixtures__/view-diagnostics-team.json';
import teamTurnJson from '../../../data/api/__fixtures__/view-diagnostics-turn-team.json';
import supervisorDiagJson from '../../../data/api/__fixtures__/view-diagnostics-supervisor.json';
import restartedDiagJson from '../../../data/api/__fixtures__/view-diagnostics-supervisor-restarted.json';
import { fireEvent, render, screen, within } from '@testing-library/react';

vi.mock('../../../editor/MonacoJson', () => ({ default: () => { throw new Error('no Monaco in jsdom'); } }));
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { Diagnostics, DiagnosticsBody, logMatches } from '../Diagnostics';
import { resetLiveMocks, sessionOverviewView } from '../../../data/mock/session';
import { ledgerViewOf, resetLedgerMocks } from '../../../data/mock/ledger';
import { diagnosticsViewOf, resetDiagnosticsMocks } from '../../../data/mock/diagnostics';
import { SESSION } from '../../../story/pages/session-fixture';
import type { SessionDiagnosticsView } from '../../../data/diagnosticsViews';

const qc = () => new QueryClient({ defaultOptions: { queries: { retry: false } } });
function wrap(path: string, child: React.ReactNode, client = qc()) {
  if (`${window.location.pathname}${window.location.search}` !== path) window.history.replaceState(null, '', path);
  return (
    <QueryClientProvider client={client}>
      <Router>{child}</Router>
    </QueryClientProvider>
  );
}

const path = (search = '') => `/apps/${SESSION.app}/sessions/${SESSION.id}/diagnostics${search}`;
const view = () => diagnosticsViewOf(ledgerViewOf(sessionOverviewView()));
const renderView = (v: SessionDiagnosticsView, search = '') => render(wrap(path(search), <DiagnosticsBody view={v} />));
const failedTurn = (v: SessionDiagnosticsView) => v.traces.find((t) => t.status === 'error')!;

describe('Diagnostics on the mock', () => {
  beforeEach(() => {
    resetLiveMocks();
    resetLedgerMocks();
    resetDiagnosticsMocks();
    try { window.localStorage.clear(); } catch { /* storage off */ }
  });

  it('the head is the session\'s, with no action bar; the counts under it; the three sub-views', async () => {
    render(wrap(path('?source=mock'), <Diagnostics app={SESSION.app} id={SESSION.id} />));
    const title = await screen.findByRole('heading', { level: 1, name: 'support-main' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Session · Diagnostics');
    expect(within(header).queryByRole('group', { name: /actions/ })).toBeNull();
    expect(screen.getByText(/1 failed/).closest('p')!.textContent).toMatch(/^10 turns · 1 failed · p95 turn \S+ · 4 warnings and errors in \d+ log lines · \d+ exchanges$/);
    expect(within(screen.getByRole('radiogroup', { name: 'Telemetry' })).getAllByRole('radio').map((r) => r.textContent)).toEqual(['Traces', 'Logs', 'Exchanges']);
  });

  it('Traces: a row a turn, the failed one marked; a row opens its span tree, the error where it happened', () => {
    const v = view();
    renderView(v);
    const list = screen.getByRole('region', { name: 'Traces' });
    const rows = list.querySelectorAll<HTMLElement>('li[data-trace]');
    expect(rows.length).toBe(v.traces.length);
    const bad = list.querySelector<HTMLElement>(`li[data-trace="${failedTurn(v).traceId}"]`)!;
    expect(bad.getAttribute('data-status')).toBe('error');
    expect(within(bad).getByText('Failed')).toBeTruthy();
    expect(within(bad).getByText('step 32 · 7 spans')).toBeTruthy();
    fireEvent.click(within(bad).getByRole('button', { name: /draft-reply turn 1: open its spans/ }));
    expect(new URLSearchParams(window.location.search).get('open')).toBe(failedTurn(v).traceId);
    const spans = screen.getByRole('list', { name: 'Spans of draft-reply turn 1' });
    const items = within(spans).getAllByRole('listitem');
    expect(items.map((li) => [li.getAttribute('data-depth'), li.getAttribute('data-span')])).toEqual([
      ['0', 'arbor.turn'], ['1', 'arbor.turn.step'], ['2', 'arbor.inbox.consume'], ['2', 'arbor.behavior.receive'], ['2', 'arbor.llm.generate'], ['2', 'arbor.outbox.send'], ['2', 'arbor.store.commit'],
    ]);
    const llm = spans.querySelector<HTMLElement>('[data-span="arbor.llm.generate"]')!;
    expect(llm.getAttribute('data-status')).toBe('error');
    expect(within(llm).getByText('model returned no tool call')).toBeTruthy();
  });

  it('a span opens its drawer: the facets, the attributes read-only, its step, Open in trace tool', () => {
    const v = view();
    const t = failedTurn(v);
    const llm = t.spans.find((s) => s.name === 'arbor.llm.generate')!;
    renderView(v, `?open=${t.traceId}&peek=span:${t.traceId}:${llm.id}`);
    const drawer = screen.getByRole('dialog', { name: 'arbor.llm.generate' });
    expect(within(drawer).getByText('llm.model')).toBeTruthy();
    expect(within(drawer).getByText(SESSION.id)).toBeTruthy();
    const attrs = within(drawer).getByRole('textbox', { name: 'Attributes' }) as HTMLTextAreaElement;
    expect(attrs.readOnly).toBe(true);
    expect(attrs.value).toMatch(/"llm.outcome": "failed"/);
    expect(within(drawer).getByRole('link', { name: /Open in trace tool/ }).getAttribute('href')).toBe(`https://traces.example.internal/trace/${t.traceId}`);
    // a step span's drawer leads to its step
    const step = t.spans.find((s) => s.name === 'arbor.turn.step')!;
    renderView(v, `?peek=span:${t.traceId}:${step.id}`);
    expect(screen.getAllByRole('link', { name: 'Open step 32' })[0]!.getAttribute('href')).toMatch(/\/ledger\?step=32$/);
  });

  it('Logs: every line, each to its step; by level, by actor and by search, the URL keeping the first two', () => {
    const v = view();
    renderView(v, '?tab=logs');
    const lines = () => screen.getByRole('list', { name: 'Lines' }).querySelectorAll<HTMLElement>('li[data-level]');
    expect(lines().length).toBe(v.logs.length);
    fireEvent.click(screen.getByRole('radio', { name: 'Warn+' }));
    expect(Array.from(lines()).map((l) => l.getAttribute('data-level'))).toEqual(['warn', 'warn', 'error', 'error']);
    expect(new URLSearchParams(window.location.search).get('level')).toBe('warn');
    const held = Array.from(lines()).find((l) => /call held/.test(l.textContent ?? ''))!;
    expect(within(held).getByRole('link', { name: 'step 20' }).getAttribute('href')).toMatch(/\/ledger\?step=20$/);
    fireEvent.click(within(screen.getByRole('group', { name: 'Actors' })).getByRole('button', { name: 'draft-reply' }));
    expect(lines().length).toBe(2);
    expect(new URLSearchParams(window.location.search).get('actor')).toBe('draft-reply');
    fireEvent.click(screen.getByRole('radio', { name: 'All' }));
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search the lines' }), { target: { value: 'llm.generate failed' } });
    expect(lines().length).toBe(1);
    expect(screen.getByText('1 of', { exact: false }).textContent).toBe(`1 of ${v.logs.length} lines`);
  });

  it('the log filter alone', () => {
    const l = { id: 'x', at: '', level: 'info' as const, actor: 'front', msg: 'tool call search_kb', source: 'loop' as const, attrs: { 'tool.name': 'search_kb' } };
    expect(logMatches(l, { level: 'warn', actors: [], text: '' })).toBe(false);
    expect(logMatches(l, { level: 'info', actors: ['triage'], text: '' })).toBe(false);
    expect(logMatches(l, { level: 'all', actors: ['front'], text: 'TOOL.NAME=search' })).toBe(true);
  });

  it('Exchanges: the model and HTTP calls with latency, cost and status, each to its step; then the deliveries', () => {
    const v = view();
    renderView(v, '?tab=exchanges');
    const list = screen.getByRole('region', { name: 'Exchanges' });
    const rows = list.querySelectorAll<HTMLElement>('li[data-exchange]');
    expect(rows.length).toBe(v.exchanges.length);
    const bad = list.querySelector<HTMLElement>('li[data-status="error"]')!;
    expect(within(bad).getByText('qwen3-30b')).toBeTruthy();
    expect(within(bad).getByRole('link', { name: 'step 32' })).toBeTruthy();
    const http = list.querySelectorAll<HTMLElement>('li[data-kind="http"]');
    expect(http.length).toBe(3);
    expect(within(http[0]!).getByText('200')).toBeTruthy();
    const deliveries = screen.getByRole('region', { name: 'Outbound deliveries' });
    expect(deliveries.textContent).toMatch(/crm-webhook/);
    expect(deliveries.textContent).toMatch(/0 dead letters/);
  });

  it('an exchange opens its drawer: the request and response read-only, what was redacted said', () => {
    const v = view();
    const x = v.exchanges.find((e) => e.kind === 'model' && e.status === 'error')!;
    renderView(v, `?tab=exchanges&peek=exchange:${x.ref}`);
    const drawer = screen.getByRole('dialog', { name: 'Model call at step 32' });
    expect(within(drawer).getByText(/Redacted on every read: request.headers.cf-aig-authorization/)).toBeTruthy();
    const req = within(drawer).getByRole('textbox', { name: 'Request' }) as HTMLTextAreaElement;
    expect(req.readOnly).toBe(true);
    expect(req.value).toMatch(/"cf-aig-authorization": "\[redacted\]"/);
    expect((within(drawer).getByRole('textbox', { name: 'Response' }) as HTMLTextAreaElement).value).toMatch(/model returned no tool call/);
    expect(within(drawer).getByRole('link', { name: 'Open step 32' })).toBeTruthy();
  });
});

describe('Diagnostics on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/diagnostics and draws the turns; an opened turn reads its spans', async () => {
    const paths: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = new URL(String(input instanceof Request ? input.url : input), 'http://console.test');
      paths.push(url.pathname);
      const body = url.pathname.includes('/view/diagnostics/turns/') ? teamTurnJson : teamDiagJson;
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    render(wrap(path('?source=api'), <Diagnostics app={SESSION.app} id={SESSION.id} />));
    const traces = await screen.findByRole('region', { name: 'Traces' });
    expect(traces.querySelectorAll('li[data-trace]')).toHaveLength(6);
    expect(screen.queryByRole('alert')).toBeNull();
    fireEvent.click(within(traces).getByRole('button', { name: 'front turn 2: open its spans' }));
    const spans = await screen.findByRole('list', { name: 'Spans of front turn 2' });
    expect(Array.from(spans.querySelectorAll('li[data-span]'), (li) => li.getAttribute('data-span'))).toEqual([
      'arbor.turn', 'arbor.turn.step', 'arbor.loop.run', 'arbor.loop.call', 'arbor.llm.generate', 'arbor.tool.call', 'arbor.tool.call', 'arbor.tool.call', 'arbor.kernel.deliver',
    ]);
    expect(paths.at(-1)).toBe(`/v1/apps/${encodeURIComponent(teamDiagJson.head.app)}/sessions/${encodeURIComponent(teamDiagJson.head.id)}/view/diagnostics/turns/${teamDiagJson.turns[1]!.trace_id}`);
  });

  const serve = (body: unknown) => vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }));

  it('a crashed turn says how it ended and its error\'s first line; the park at max_retries is Failed', async () => {
    serve(supervisorDiagJson);
    render(wrap(path('?source=api'), <Diagnostics app={SESSION.app} id={SESSION.id} />));
    const traces = await screen.findByRole('region', { name: 'Traces' });
    const crashed = Array.from(traces.querySelectorAll<HTMLElement>('li[data-ending="crash"]'));
    expect(crashed).toHaveLength(3);
    expect(within(crashed[0]!).getByText('Crashed')).toBeTruthy();
    expect(within(crashed[0]!).getByText('receive: Error: crash requested')).toBeTruthy();
    expect(within(traces.querySelector<HTMLElement>('li[data-ending="error"]')!).getByText('Failed')).toBeTruthy();
  });

  it('a turn no span on this node shows has no trace to open and no duration', async () => {
    serve(restartedDiagJson);
    render(wrap(path('?source=api'), <Diagnostics app={SESSION.app} id={SESSION.id} />));
    const traces = await screen.findByRole('region', { name: 'Traces' });
    const rows = Array.from(traces.querySelectorAll<HTMLElement>('li[data-ending]'));
    expect(rows).toHaveLength(3);
    for (const r of rows) {
      expect(within(r).queryByRole('button')).toBeNull();
      expect(r.textContent).toMatch(/no trace here/);
    }
  });
});
