// The session's Ledger as an operator meets it (docs/2026-11-07-design-console-pages.md §3.8.5,
// the literal record: the account is the Activity page's): the head with its
// intro; every loaded step a table row in commit order, opened in place
// (?expand=) to what it recorded slot by slot and its ways on (its page, its
// turn, its drawer, the act that tells it); the grade windows; the filters and
// the counter; Load earlier steps and the deep links that read back (?at=);
// following and the new-steps pill; no strip; the lane graph
// beside the rows (a pip a step, one tab stop, the arrows between pips, a
// spawn's branch and a close's merge); the step's drawer with its calls'
// Request and Response (and the words when the node kept no exchange), the
// step's page and the turn's page (the node's turn summary, S11) with their
// ways back; on the API source, the node's two pages (a synthetic coding
// session on the wire), read by steps.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, within } from '@testing-library/react';

// Monaco needs workers and a canvas jsdom lacks: its chunk fails here as it would in a browser that cannot load it, and JsonInput keeps its plain editor.
vi.mock('../../../editor/MonacoJson', () => ({ default: () => { throw new Error('no Monaco in jsdom'); } }));
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import page1Json from '../../../data/api/__fixtures__/view-ledger-coding-page1.json';
import page2Json from '../../../data/api/__fixtures__/view-ledger-coding-page2.json';
import step9Json from '../../../data/api/__fixtures__/view-ledger-step-coding-9.json';
import exchangeJson from '../../../data/api/__fixtures__/exchange-coding-9.json';
import aroundJson from '../../../data/api/__fixtures__/view-ledger-around.json';
import afterJson from '../../../data/api/__fixtures__/view-ledger-after.json';
import { formatClock } from '../../../values/format';
import { Ledger, LedgerBody, LEDGER_INTRO } from '../Ledger';
import { graphOf, stepWords } from '../LedgerDrawings';
import { LedgerTurn, TurnBody } from '../LedgerTurn';
import type { LedgerPages } from '../LedgerPages';
import { resetLiveMocks, sessionOverviewView } from '../../../data/mock/session';
import { ledgerViewOf, pageOf, resetLedgerMocks } from '../../../data/mock/ledger';
import { codingLedger, MOCK_CODING_SESSION } from '../../../data/mock/ledgerCoding';
import { storyOf, withActivity } from '../../../data/mock/activityStories';
import { SESSION } from '../../../story/pages/session-fixture';
import type { SessionLedgerRead, SessionLedgerView } from '../../../data/ledgerViews';

/* The browser's own location: the page sets several query keys in turn, and useQueryState merges each into window.location's. */
const qc = () => new QueryClient({ defaultOptions: { queries: { retry: false } } });
function wrap(path: string, child: React.ReactNode, client = qc()) {
  if (`${window.location.pathname}${window.location.search}` !== path) window.history.replaceState(null, '', path);
  return <QueryClientProvider client={client}><Router>{child}</Router></QueryClientProvider>;
}

const CODING = MOCK_CODING_SESSION;
const path = (app: string, id: string, search = '') => `/apps/${app}/sessions/${id}/ledger${search}`;
/** The mock's coding session as the Ledger reads it: its rows linked to the Activity's acts, its turns. */
const coding = () => {
  const v = codingLedger(CODING, sessionOverviewView(CODING));
  return withActivity(v, storyOf(CODING, v).activities);
};
const support = () => ledgerViewOf(sessionOverviewView());
const renderView = (view: SessionLedgerRead, search = '', pages?: LedgerPages) => render(wrap(path(view.head.app, view.head.id, search), <LedgerBody view={view} {...(pages ? { pages } : {})} />));

const timeline = () => screen.getByRole('region', { name: 'Timeline' });
const stepLine = (n: number) => timeline().querySelector<HTMLElement>(`tr[data-step="${n}"]`);
const shownSteps = () => Array.from(timeline().querySelectorAll<HTMLElement>('tr[data-step]')).map((r) => Number(r.getAttribute('data-step')));
const lastStep = (v: SessionLedgerRead) => v.rows[v.rows.length - 1]!.step;
/** A step opened in place: its record and its ways on. */
const detail = (n: number) => timeline().querySelector<HTMLElement>(`tr[data-detail="${n}"]`);
/** An opened step's record in words, a line a slot after semicolons: `model …; called …; sent …`. */
const recordWords = (n: number) => Array.from(detail(n)!.querySelectorAll('[data-slot]')).map((l) => `${l.children[0]!.textContent} ${l.children[1]!.textContent}`).join('; ');
const graph = () => screen.getByRole('group', { name: /^The lane graph/ });
const query = () => new URLSearchParams(window.location.search);
/** The support session as the Ledger reads it: its rows linked to the Activity's acts, its turns (S11). */
const supportActs = (): SessionLedgerRead => {
  const v = support();
  return withActivity(v, storyOf(v.head.id, v).activities);
};

beforeEach(() => {
  resetLiveMocks();
  resetLedgerMocks();
  try { window.localStorage.clear(); } catch { /* storage off */ }
});
afterEach(() => vi.restoreAllMocks());

describe('the Ledger: the head', () => {
  it('the session\'s head, then the page\'s intro', () => {
    renderView(coding());
    const title = screen.getByRole('heading', { level: 1, name: 'slug-fix' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Session · Ledger');
    expect(screen.getByRole('note').textContent).toBe(LEDGER_INTRO);
  });
});

describe('the Ledger: the literal record (the mock\'s coding session)', () => {
  it('every loaded step is a table row, in commit order: no turn headers, no folds, nothing hidden', () => {
    const v = coding();
    renderView(v);
    expect(shownSteps()).toEqual(v.rows.map((r) => r.step));
    expect(timeline().querySelector('[data-turn], [data-fold], [data-quiet]')).toBeNull();
    expect(screen.queryByRole('switch', { name: /Show mechanics/ })).toBeNull();
    const table = screen.getByRole('table', { name: 'Steps' });
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Open', 'Step', 'Time', 'Actor', 'Turn', 'Consumed', 'Call', 'Model', 'Sent', 'State', 'Marks', 'Cost']);
  });

  it('a row opened in place says what the step recorded, slot by slot, with the served previews', () => {
    const v = coding();
    const n = lastStep(v);
    const served = v.rows.find((r) => r.actor === 'ext' && r.consumed.some((c) => c.kind === 'shell'))!;
    renderView(v, `?expand=${served.step},39,${n - 1}`);
    expect(stepLine(n - 1)!.textContent).toMatch(/^40.*extender.*ws_push held.*claude-sonnet-4-5 8,104\/96.*reply → outbox/);
    expect(recordWords(n - 1)).toMatch(/^model claude-sonnet-4-5 · 8,104 in, 96 out: “Committed as 0206ad3\. Pushing arbor\/slug-fix needs your approval\.”; chose ws_push; called ws_push\(remote: origin, branch: arbor\/slug-fix\) → held, waiting on a person; sent reply to the outbox/);
    expect(Array.from(detail(n - 1)!.querySelectorAll('[data-slot]')).map((l) => l.getAttribute('data-slot'))).toEqual(['model', 'called', 'sent']);
    // a workspace's step: its own summary, the request it consumed and the step that sent it
    expect(recordWords(served.step)).toMatch(new RegExp(`consumed shell from extender, sent at step ${served.consumed[0]!.fromStep}`));
    // an answer: the client event and the call's result the step recorded
    expect(recordWords(39)).toMatch(/consumed client_event from outside: .*; result ws_commit: “.*” · 240ms/);
  });

  it('each step opened links to the act that tells it on the Activity page; a workspace\'s rows to the act that asked it', () => {
    const v = coding();
    renderView(v, `?expand=${v.rows.map((r) => r.step).join(',')}`);
    for (const r of v.rows) {
      const link = within(detail(r.step)!).getByRole('link', { name: 'in Activity' });
      const url = new URL(link.getAttribute('href')!, 'http://x');
      expect(url.pathname).toMatch(new RegExp(`/apps/code-fixer/sessions/${CODING}/activity$`));
      expect(url.searchParams.get('activity')).toBe(r.activity!.id);
      // S23: the link names the act by its key, the string the mock's Activity gives it; a row with no key names the activity alone
      expect(url.searchParams.get('act')).toBe(r.activity!.key ?? null);
    }
    const ext = v.rows.filter((r) => r.actor === 'ext').map((r) => r.activity!.id);
    expect(new Set(ext).size).toBe(1);
    expect(ext[0]).toBe(v.rows.find((r) => r.step === 2)!.activity!.id);
  });

  it('the link lands on that act: its key is one of the acts of the same mock session\'s Activity', () => {
    const v = coding();
    const acts = new Map(storyOf(CODING, v).activities.map((a) => [a.id, new Set(a.acts.map((x) => x.key))]));
    const keyed = v.rows.filter((r) => r.activity?.key !== undefined);
    expect(keyed.length).toBeGreaterThan(0);
    for (const r of keyed) expect(acts.get(r.activity!.id)?.has(r.activity!.key!)).toBe(true);
    expect(v.rows.some((r) => r.activity && r.activity.key === undefined)).toBe(true);
  });

  it('in the graph a spawn branches off its parent\'s lane; a close merges back', () => {
    const v = coding();
    renderView(v);
    const spawn = v.rows.find((r) => r.sent.some((m) => m.spawn && m.to === 'reviewer'))!;
    const closed = v.actors.find((a) => a.name === 'reviewer')!.closedAt!;
    const g = graphOf(v, v.rows);
    expect(g.edges.filter((e) => e.kind === 'spawn' && e.to.lane === 'reviewer').map((e) => `${e.from.lane}:${e.from.key}`)).toEqual([`extender:${spawn.step}`]);
    expect(g.edges.filter((e) => e.kind === 'merge' && e.from.lane === 'reviewer').map((e) => `${e.to.lane}:${e.from.key}`)).toEqual([`extender:${closed}`]);
    // drawn: the branch and the merge in the reviewer's lane colour
    const reviewer = String(v.actors.find((a) => a.name === 'reviewer')!.lane);
    expect(graph().querySelector(`[data-kind="spawn"][data-lane="${reviewer}"]`)).toBeTruthy();
    expect(graph().querySelector('[data-kind="merge"]')).toBeTruthy();
  });

  it('the grade windows: a line above the first shown step each judged, its eval (to the Quality page), the steps and the grade', () => {
    const v = coding();
    renderView(v);
    const g = v.grades[0]!;
    const line = timeline().querySelector<HTMLElement>(`tr[data-window-eval="${g.eval}"]`)!;
    expect(line.textContent).toBe(`${g.eval}judged ${g.actor}'s steps ${g.from}–${g.to}:0.8`);
    expect(within(line).getByRole('link', { name: g.eval }).getAttribute('href')).toMatch(/\/quality$/);
    const first = v.rows.find((r) => r.step >= g.from && r.actor === g.actor)!;
    expect(line.nextElementSibling!.getAttribute('data-step')).toBe(String(first.step));
  });

  it('no chip inside a text cell (the marks have their own column)', () => {
    renderView(supportActs());
    const table = screen.getByRole('table', { name: 'Steps' });
    const heads = within(table).getAllByRole('columnheader').map((h) => h.textContent);
    const text = ['Step', 'Time', 'Actor', 'Turn', 'Consumed', 'Call', 'Model', 'Sent', 'State', 'Cost'].map((h) => heads.indexOf(h));
    for (const tr of Array.from(table.querySelectorAll('tr[data-step]'))) {
      for (const i of text) {
        const td = tr.children[i]!;
        expect(td.querySelector('[class*="tag"], [class*="chip"], [class*="status"]'), `${heads[i]} of step ${(tr as HTMLElement).dataset.step}`).toBeNull();
      }
    }
  });
});

describe('the Ledger: the time column and the day', () => {
  const DAY = 24 * 3600 * 1000;
  const onEarlierDays = (v: SessionLedgerRead): SessionLedgerRead => ({
    ...v,
    rows: v.rows.map((r, i) => ({ ...r, at: new Date(Date.parse(v.asOf) - (i < 2 ? 3 : i < 4 ? 1 : 0) * DAY - (v.rows.length - i) * 1000).toISOString() })),
  });

  /** The first step row after a day row (a grade window's line may sit between). */
  const stepAfter = (d: Element) => { let e = d.nextElementSibling; while (e && !e.hasAttribute('data-step')) e = e.nextElementSibling; return e?.getAttribute('data-step'); };

  it('every Time cell is the clock alone, the full date in its title; the day is said once in a row where it changes', () => {
    const v = onEarlierDays(support());
    renderView(v);
    const cells = Array.from(timeline().querySelectorAll<HTMLElement>('tr[data-step] td:nth-child(3) time'));
    expect(cells).toHaveLength(v.rows.length);
    for (const c of cells) {
      expect(c.textContent).toMatch(/^\d\d:\d\d:\d\d$/);
      expect(c.getAttribute('title')).toMatch(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3}$/);
    }
    const days = Array.from(timeline().querySelectorAll<HTMLElement>('tr[data-day]'));
    expect(days).toHaveLength(3);
    expect(stepAfter(days[0]!)).toBe(String(v.rows[0]!.step));
    expect(stepAfter(days[1]!)).toBe(String(v.rows[2]!.step));
    expect(stepAfter(days[2]!)).toBe(String(v.rows[4]!.step));
    expect(new Set(days.map((d) => d.textContent)).size).toBe(3);
    expect(shownSteps()).toEqual(v.rows.map((r) => r.step));
  });

  it('when every loaded row is on the view\'s day, no day row is drawn', () => {
    renderView(support());
    expect(timeline().querySelector('tr[data-day]')).toBeNull();
  });

  it('the model cell keeps its tokens and shortens the name to its last segment, the whole in the title', () => {
    const v = support();
    const row = v.rows.find((r) => r.model)!;
    const long: SessionLedgerRead = { ...v, rows: v.rows.map((r) => (r.step === row.step ? { ...r, model: { ...r.model!, model: '@cf/qwen/qwen3-30b-a3b-fp8' } } : r)) };
    renderView(long);
    const cell = stepLine(row.step)!.querySelector<HTMLElement>('td[title="@cf/qwen/qwen3-30b-a3b-fp8"]')!;
    expect(cell).not.toBeNull();
    expect(cell.querySelector('[data-model-name]')!.textContent).toBe('qwen3-30b-a3b-fp8');
    expect(cell.querySelector('[data-model-tokens]')!.textContent).toMatch(/^[\d,]+\/[\d,]+$/);
  });
});

describe('the Ledger: a row opened in place', () => {
  it('its button (named by the step in words) opens it (?expand=) and selects it (?at=), with its record and its ways on', () => {
    const v = supportActs();
    renderView(v);
    const open = within(stepLine(20)!).getByRole('button', { name: stepWords(v.rows.find((r) => r.step === 20)!) });
    expect(open.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(open);
    expect(open.getAttribute('aria-expanded')).toBe('true');
    expect(query().get('expand')).toBe('20');
    expect(query().get('at')).toBe('20');
    const d = screen.getByRole('navigation', { name: "Step 20's pages" }).parentElement!;
    expect(d.textContent).toMatch(/called\s*lookup_order\(.*\) → held/);
    const links = within(d).getAllByRole('link').map((a) => a.getAttribute('href'));
    expect(links.some((h) => /\/ledger\?step=20$/.test(h!))).toBe(true);
    expect(links.some((h) => /\/ledger\/turns\/lookup-order\/1$/.test(h!))).toBe(true);
    expect(links.some((h) => /\/activity\?activity=/.test(h!))).toBe(true);
    fireEvent.click(within(d).getByRole('button', { name: 'commit' }));
    expect(query().get('peek')).toBe('step:20');
  });

  it('a click on the row opens it too; Escape closes it', () => {
    renderView(supportActs());
    fireEvent.click(stepLine(18)!.children[1]!);
    expect(query().get('expand')).toBe('18');
    fireEvent.keyDown(stepLine(18)!, { key: 'Escape' });
    expect(query().get('expand')).toBeNull();
    expect(detail(18)).toBeNull();
  });

  it('the open rows are read back from the URL', () => {
    renderView(supportActs(), '?expand=4,20');
    expect(screen.getByRole('navigation', { name: "Step 4's pages" })).toBeTruthy();
    expect(screen.getByRole('navigation', { name: "Step 20's pages" })).toBeTruthy();
  });
});

describe('the Ledger: filters and the counter', () => {
  it('the counter says what is loaded of the session: all of them, or the range of the total', () => {
    const v = coding();
    renderView(v);
    expect(screen.getAllByText(`all ${v.rows.length} steps`).length).toBeGreaterThan(0);
  });

  it('an actor\'s chip shows its own steps, and the graph its pips alone', () => {
    const v = coding();
    renderView(v, '?actor=ext');
    expect(new Set(shownSteps().map((n) => v.rows.find((r) => r.step === n)!.actor))).toEqual(new Set(['ext']));
    expect(within(graph()).getAllByRole('button').length).toBe(shownSteps().length);
  });

  it('a chip\'s click writes the filter in the URL, in place', () => {
    renderView(coding());
    fireEvent.click(within(screen.getAllByRole('group', { name: 'Actors' })[0]!).getByRole('button', { name: /ext$/ }));
    expect(query().get('actor')).toBe('ext');
  });

  it('the step jump selects the step (?at=)', () => {
    renderView(coding());
    const jump = screen.getAllByRole('search', { name: 'Jump to a step' })[0]!;
    fireEvent.change(within(jump).getByRole('textbox', { name: 'Step number' }), { target: { value: '12' } });
    fireEvent.submit(jump);
    expect(query().get('at')).toBe('12');
    expect(stepLine(12)!.className).toMatch(/selected/);
  });

  it('needs me only: the hold on ws_push', () => {
    const v = coding();
    renderView(v, '?needs=1');
    expect(shownSteps()).toEqual([lastStep(v)]);
    expect(screen.getAllByText(/· 1 matches/).length).toBeGreaterThan(0);
  });

  it('Calls: the steps that recorded a call or called the model', () => {
    const v = coding();
    renderView(v, '?kind=calls');
    expect(shownSteps()).toEqual(v.rows.filter((r) => (r.calls?.length ?? 0) > 0 || r.call || r.model).map((r) => r.step));
  });
});

describe('the Ledger: reading back', () => {
  /** Pages over a whole view: the newest `size` steps, older ones read on asking. */
  function paged(v: SessionLedgerView, size: number) {
    let loaded = [pageOf(v, undefined, size)];
    const merged = () => {
      const rows = loaded.flatMap((p) => p.rows).sort((a, b) => a.step - b.step);
      const oldest = loaded[loaded.length - 1]!;
      const { older: _o, ...rest } = loaded[0]!;
      return { ...rest, rows, ...(oldest.older ? { older: oldest.older } : {}) } as SessionLedgerRead;
    };
    const pages = (): LedgerPages => {
      const view = merged();
      return {
        view, loading: false, loadingLater: false, laterReads: 0, loadLater: () => {}, ...(view.older ? { next: view.older } : {}),
        loadEarlier: () => { const o = merged().older; if (o) loaded = [...loaded, pageOf(v, o, size)]; },
      };
    };
    return { pages, merged };
  }

  it('the counter names the loaded range; Load earlier steps reads the page before and keeps every row', () => {
    const v = coding();
    const total = v.rows.length;
    const half = Math.ceil(total / 2);
    const p = paged(v, half);
    const r = renderView(p.merged(), '', p.pages());
    expect(screen.getAllByText(`steps ${total - half + 1}–${total} of ${total}`).length).toBeGreaterThan(0);
    expect(within(timeline()).getByText(`steps 1–${total - half} are before these`)).toBeTruthy();
    fireEvent.click(within(timeline()).getByRole('button', { name: 'Load earlier steps' }));
    r.rerender(wrap(path('code-fixer', CODING), <LedgerBody view={p.merged()} pages={p.pages()} />));
    expect(screen.getAllByText(`all ${total} steps`).length).toBeGreaterThan(0);
    expect(within(timeline()).getByText('The session began here.')).toBeTruthy();
  });

  it('?at=<n> lights the step once the view holds it', () => {
    renderView(coding(), '?at=3');
    const lit = document.querySelectorAll<HTMLElement>('tr[data-step="3"]');
    expect([...lit].some((l) => /selected/.test(l.className))).toBe(true);
  });

  it('a scroll to the box\'s top reads the page before', () => {
    const v = coding();
    const p = paged(v, 10);
    const pages = p.pages();
    const spy = vi.spyOn(pages, 'loadEarlier');
    renderView(p.merged(), '', pages);
    const box = timeline().querySelector<HTMLElement>('[data-scroll]')!;
    Object.defineProperty(box, 'scrollHeight', { configurable: true, value: 2000 });
    Object.defineProperty(box, 'clientHeight', { configurable: true, value: 400 });
    box.scrollTop = 0;
    fireEvent.scroll(box);
    expect(spy).toHaveBeenCalledTimes(1);
  });

  it('on the node: view/ledger alone, a page of steps at a time, the older read by `before_step` on asking; a row\'s act and a call\'s result step as served', async () => {
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input instanceof Request ? input.url : input);
      urls.push(url);
      const body = url.includes('before_step=8') ? page2Json : page1Json;
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    const { app, id } = page1Json.head;
    render(wrap(path(app, id, '?source=api'), <Ledger app={app} id={id} />));
    await screen.findByRole('region', { name: 'Timeline' });
    expect(urls.some((u) => u.endsWith(`/v1/apps/${app}/sessions/${id}/view/ledger?limit=200`))).toBe(true);
    expect(screen.getAllByText('steps 8–14 of 14').length).toBeGreaterThan(0);
    fireEvent.click(within(stepLine(9)!).getByRole('button', { name: /^step 9, / }));
    expect(recordWords(9)).toMatch(/model claude-sonnet-4-5 · 6,890 in, 140 out: “The apostrophe splits the word\. I'll strip it in Title before slugging\.”; chose ws_patch; called ws_patch\(.*\) → answered: “patched 1 file \(\+3 −1\)” · result at step 12/);
    expect(within(detail(9)!).getByRole('link', { name: 'step 12' }).getAttribute('href')).toMatch(/\/ledger\?at=12$/);
    expect(within(detail(9)!).getByRole('link', { name: 'in Activity' }).getAttribute('href')).toMatch(/\/activity\?activity=seed-coding\.a0000000-0000-4000-8000-0000000000e1%3A3$/);
    await act(async () => { fireEvent.click(within(timeline()).getByRole('button', { name: 'Load earlier steps' })); });
    await screen.findAllByText('all 14 steps');
    expect(urls.some((u) => u.endsWith('/view/ledger?limit=200&before_step=8'))).toBe(true);
  });
});

describe('the Ledger: a link to a far step reads the page that holds it (S16)', () => {
  // the node's around page (steps 9–12 of 23, from the served body), with the pages a reader goes on to
  const { app, id } = aroundJson.head;
  const template = aroundJson.rows[2]!;
  const row = (step: number, over: Record<string, unknown> = {}) => ({ ...template, session_step: step, pos: step * 3, step: step - 5, ...over });
  const rowsOf = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => row(from + i));
  const text = (t: string) => ({ ...template.model, text_preview: t });
  const aroundPage = aroundJson;
  const newestPage = { ...aroundJson, rows: rowsOf(20, 23), next: { before_step: 20 }, newer: { after: 69 } };
  const earlierPage = { ...aroundJson, rows: rowsOf(1, 8), next: undefined, newer: { after: 24, more: true } };
  // steps 13–19, and step 11 sent again (a later row resolved it)
  const laterPage = { ...aroundJson, rows: [row(11, { model: text('resolved by a later step') }), ...rowsOf(13, 19)], next: undefined, newer: { after: 57, more: false } };
  const reply = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  function node() {
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input instanceof Request ? input.url : input);
      urls.push(url);
      if (url.includes('around_step=999')) return reply({ code: 'not_found.step', reason: 'the session has no step 999', details: [], retryable: false }, 404);
      if (url.includes('around_step=')) return reply(aroundPage);
      if (url.includes('before_step=9')) return reply(earlierPage);
      if (url.includes('after=30')) return reply(laterPage);
      return reply(newestPage);
    });
    return urls;
  }
  const start = (search: string) => render(wrap(path(app, id, `?source=api${search}`), <Ledger app={app} id={id} />));
  const readsOf = (urls: string[], what: string) => urls.filter((u) => u.includes(what)).length;

  it('?at=<far step> reads that page in one request, not page by page: the step selected and in view, the newest page not drawn as the next steps', async () => {
    const urls = node();
    start('&at=10');
    await screen.findByRole('region', { name: 'Timeline' });
    expect(readsOf(urls, 'around_step=10')).toBe(1);
    expect(readsOf(urls, 'before_step')).toBe(0);
    expect(shownSteps()).toEqual([9, 10, 11, 12]);
    expect([...document.querySelectorAll<HTMLElement>('tr[data-step="10"]')].some((l) => /selected/.test(l.className))).toBe(true);
    expect(screen.getAllByText('steps 9–12 of 23').length).toBeGreaterThan(0);
    // a refresh of the newest page does not splice it on: the way on is the later read
    expect(within(timeline()).getByRole('button', { name: 'Load later steps' })).toBeTruthy();
    expect(within(timeline()).getByText('steps 13–23 are after these')).toBeTruthy();
  });

  it('the reader goes earlier from it by before_step, as ever, and later by the forward read: the newest page joins when it is reached', async () => {
    const urls = node();
    start('&at=10');
    await screen.findByRole('region', { name: 'Timeline' });
    await act(async () => { fireEvent.click(within(timeline()).getByRole('button', { name: 'Load earlier steps' })); });
    await screen.findAllByText('steps 1–12 of 23');
    expect(urls.some((u) => u.endsWith('/view/ledger?limit=200&before_step=9'))).toBe(true);
    expect(shownSteps()).toEqual([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]);
    await act(async () => { fireEvent.click(within(timeline()).getByRole('button', { name: 'Load later steps' })); });
    await screen.findAllByText('all 23 steps');
    // the forward read sends the around page's state back with its position (newer.state, opaque)
    expect(urls.some((u) => u.endsWith(`/view/ledger?limit=200&after=30&state=${aroundJson.newer.state}`))).toBe(true);
    expect(shownSteps()).toEqual(Array.from({ length: 23 }, (_, i) => i + 1));
    expect(within(timeline()).queryByRole('button', { name: 'Load later steps' })).toBeNull();
    expect(readsOf(urls, 'around_step')).toBe(1);
  });

  it('a row sent again by the forward read replaces the one held, by its position', async () => {
    node();
    start('&at=10&expand=11');
    await screen.findByRole('region', { name: 'Timeline' });
    expect(recordWords(11)).toMatch(/The hall is quiet/);
    await act(async () => { fireEvent.click(within(timeline()).getByRole('button', { name: 'Load later steps' })); });
    await screen.findAllByText('steps 9–23 of 23');
    expect(timeline().querySelectorAll('tr[data-step="11"]')).toHaveLength(1);
    expect(recordWords(11)).toMatch(/resolved by a later step/);
    expect(recordWords(11)).not.toMatch(/The hall is quiet/);
  });

  it('a step the session does not have (not_found.step) is said in the ledger\'s own words, with the newest page shown, not an error page', async () => {
    const urls = node();
    start('&at=999');
    await screen.findByRole('region', { name: 'Timeline' });
    expect(screen.getByText('The ledger holds no step 999.')).toBeTruthy();
    expect(shownSteps()).toEqual([20, 21, 22, 23]);
    expect(readsOf(urls, 'around_step=999')).toBe(1);
    expect(screen.queryByText(/The read failed/)).toBeNull();
  });

  it('a jump to a step the loaded ones do not hold reads its page once', async () => {
    const urls = node();
    start('');
    await screen.findByRole('region', { name: 'Timeline' });
    expect(shownSteps()).toEqual([20, 21, 22, 23]);
    expect(readsOf(urls, 'around_step')).toBe(0);
    fireEvent.change(screen.getAllByRole('textbox', { name: 'Step number' })[0]!, { target: { value: '10' } });
    fireEvent.submit(screen.getAllByRole('search', { name: 'Jump to a step' })[0]!);
    await screen.findAllByText('steps 9–12 of 23');
    expect(readsOf(urls, 'around_step=10')).toBe(1);
    expect(query().get('at')).toBe('10');
  });
});

describe('the step: its calls as Request and Response', () => {
  it('a model call kept as an exchange: the window sent and the tools offered; its words, the tool it asked for, why it stopped, the tokens', async () => {
    const v = coding();
    const model = v.rows.filter((r) => r.model?.toolCalls?.includes('ws_push'))[0]!;
    renderView(v, `?source=mock&peek=step:${model.step}`);
    const drawer = screen.getByRole('dialog', { name: `Step ${model.step}` });
    const call = await within(drawer).findByRole('region', { name: 'Model call' });
    const request = within(call).getByRole('group', { name: 'Request' });
    expect(await within(request).findByText(/^The window sent: \d+ items/)).toBeTruthy();
    expect(within(request).getByRole('button', { name: /System prompt · \d+ characters/ })).toBeTruthy();
    expect(within(request).getByRole('button', { name: '11 tools offered' })).toBeTruthy();
    const response = within(call).getByRole('group', { name: 'Response' });
    expect(response.textContent).toMatch(/Committed as 0206ad3\. Pushing arbor\/slug-fix needs your approval\./);
    expect(response.textContent).toMatch(/It asked for a tool:ws_push/);
    expect(response.textContent).toMatch(/stopped: tool_use · 8,104 tokens in \(4,862 cached\) · 96 out/);
  });

  it('a held call on its own step: the message that carried it, and its answer with the step that recorded it', async () => {
    const v = coding();
    // the hold's call answered at a later step: the row says so (S5's result step)
    const hold = v.rows.find((r) => r.marks.some((m) => m.kind === 'held' && !m.open) && r.sent.some((m) => m.kind === 'shell'))!;
    const viewWithResult = { ...v, rows: v.rows.map((r) => (r.step === hold.step - 1 ? { ...r, calls: r.calls!.map((c) => ({ ...c, resultStep: 11 })) } : r)) };
    renderView(viewWithResult, `?source=mock&peek=step:${hold.step}`);
    const drawer = screen.getByRole('dialog', { name: `Step ${hold.step}` });
    const call = await within(drawer).findByRole('region', { name: 'Held call' });
    expect(within(call).getByRole('group', { name: 'Request' }).textContent).toMatch(/sent as shell to ext/);
    expect(within(call).getByRole('group', { name: 'Response' }).textContent).toMatch(/exit 1: FAIL src\/slug\.test\.ts.*its answer recorded at step 11/);
  });

  it('a model call the node kept no exchange for says so, and how to keep them', async () => {
    renderView(support(), '?source=mock&peek=step:4');
    const drawer = screen.getByRole('dialog', { name: 'Step 4' });
    const call = await within(drawer).findByRole('region', { name: 'Model call' });
    const request = within(call).getByRole('group', { name: 'Request' });
    expect(request.textContent).toMatch(/did not keep this call's request: model exchanges are off/);
    expect(request.textContent).toMatch(/set the exchanges tunable to artifacts/);
  });

  it('on the node: the step read and the exchange read: the request\'s window, the response\'s words and tool call', async () => {
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input instanceof Request ? input.url : input);
      urls.push(url);
      const body = url.includes('/exchanges/') ? exchangeJson : url.includes('/view/ledger/9') ? step9Json : page1Json;
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    const { app, id } = page1Json.head;
    render(wrap(path(app, id, '?source=api&peek=step:9'), <Ledger app={app} id={id} />));
    const drawer = await screen.findByRole('dialog', { name: 'Step 9' });
    const model = await within(drawer).findByRole('region', { name: 'Model call' });
    await within(model).findByText(/^The window sent:/);
    const response = within(model).getByRole('group', { name: 'Response' });
    expect(urls.some((u) => u.includes(`apps/${app}/sessions/${id}/exchanges/art_coding_9`))).toBe(true);
    expect(response.textContent).toMatch(/The apostrophe splits the word\./);
    expect(response.textContent).toMatch(/2,790 tokens in \(4,100 cached\) · 140 out/);
    const tool = within(drawer).getByRole('region', { name: 'Tool call' });
    expect(tool.textContent).toMatch(/recorded at step 12/);
    expect(tool.textContent).toMatch(/52ms/);
  });
});

describe('the step\'s page and the turn\'s page: the ways back', () => {
  it('?step=<n>: the Ledger at the step, its turn and its act on the Activity as its parents; its record, its calls', async () => {
    const v = coding();
    const n = lastStep(v);
    const last = v.rows[v.rows.length - 1]!;
    renderView(v, `?source=mock&step=${n}`);
    expect(screen.getByRole('heading', { level: 2, name: `Step ${n}` })).toBeTruthy();
    expect(screen.getByRole('link', { name: '‹ Ledger' }).getAttribute('href')).toMatch(new RegExp(`/ledger\\?at=${n}$`));
    expect(screen.getByRole('link', { name: `extender, turn ${last.epoch}` }).getAttribute('href')).toMatch(new RegExp(`/ledger/turns/extender/${last.epoch}$`));
    expect(screen.getByRole('link', { name: 'in Activity' }).getAttribute('href')).toMatch(/\/activity\?activity=[^&]*(&act=[^&]+)?$/);
    expect(await within(screen.getByRole('region', { name: 'Commit' })).findByRole('region', { name: 'Held call' })).toBeTruthy();
  });

  it('the turn\'s page: the node\'s turn summary (what woke it, how it ended, its steps), its rows in the Ledger\'s table; the Ledger at its first step, the actor\'s turns either side, its activity', () => {
    const v = coding();
    const t = v.turns!.find((x) => x.actor === 'extender' && x.woke?.kind === 'answer' && x.woke.tool === 'ws_shell')!;
    render(wrap(`/apps/code-fixer/sessions/${CODING}/ledger/turns/extender/${t.epoch}`, <TurnBody view={v} actor="extender" epoch={t.epoch} />));
    expect(screen.getByRole('heading', { level: 2 }).textContent).toBe(`extender · turn ${t.epoch}`);
    expect(screen.getByText(/^Woke to the answer of ws_shell/)).toBeTruthy();
    expect(screen.getByText('Waited on a call')).toBeTruthy();
    expect(screen.getByText(`${t.steps} steps (steps ${t.firstStep}–${t.lastStep})`, { exact: false })).toBeTruthy();
    expect(screen.getByRole('link', { name: '‹ Ledger' }).getAttribute('href')).toMatch(new RegExp(`/ledger\\?at=${t.firstStep}$`));
    expect(screen.getByRole('link', { name: `‹ turn ${t.epoch - 1}` })).toBeTruthy();
    expect(screen.getByRole('link', { name: `turn ${t.epoch + 1} ›` })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'its activity ›' }).getAttribute('href')).toContain(encodeURIComponent(t.activity!));
    const turn = screen.getByRole('region', { name: 'Turn' });
    const steps = Array.from(turn.querySelectorAll('tr[data-step]')).map((l) => Number(l.getAttribute('data-step')));
    expect(steps).toEqual(v.rows.filter((r) => r.actor === 'extender' && r.epoch === t.epoch).map((r) => r.step));
    // its rows carry no grade window: the turn is not where a window is read
    expect(turn.querySelector('tr[data-window-eval]')).toBeNull();
    fireEvent.click(turn.querySelector<HTMLElement>('tr[data-step]')!.children[1]!);
    expect(query().get('expand')).toBe(String(t.firstStep));
    fireEvent.click(within(turn).getByRole('button', { name: /^commit/ }));
    expect(screen.getByRole('dialog', { name: `Step ${t.firstStep}` })).toBeTruthy();
  });

  it('the turn\'s page reads the session as the Ledger does (the mock\'s pages), back to the turn\'s first step', async () => {
    render(wrap(`/apps/code-fixer/sessions/${CODING}/ledger/turns/extender/2?source=mock`, <LedgerTurn app="code-fixer" id={CODING} actor="extender" epoch={2} />));
    expect((await screen.findByText(/^Woke to a message/, undefined, { timeout: 4000 })).textContent).toBe('Woke to a message from outside');
    expect(await screen.findByText('4 steps (steps 2–7)', { exact: false })).toBeTruthy();
  });
});

describe('the support session', () => {
  it('the held call waiting on a person and the failure: on their pips and on their rows', () => {
    renderView(support(), '?expand=20');
    expect(recordWords(20)).toMatch(/called lookup_order\(A-20481\) → held/);
    expect(stepLine(20)!.textContent).toMatch(/lookup_order held/);
    expect(within(stepLine(32)!).getByRole('img', { name: /^failed: model returned no tool call/ })).toBeTruthy();
    expect(graph().querySelector('[data-key="20"]')!.getAttribute('data-mark')).toBe('held');
    expect(graph().querySelector('[data-key="32"]')!.getAttribute('data-mark')).toBe('failed');
    expect(SESSION.id).toBe(support().head.id);
  });
});

describe('no strip', () => {
  it('the Ledger draws no strip between the filters and the box', () => {
    const { container } = renderView(supportActs());
    expect(screen.queryByRole('region', { name: 'Core sample' })).toBeNull();
    expect(container.querySelector('svg[role="group"][aria-label^="The session\'s actors over time"]')).toBeNull();
  });
});

describe('the lane graph beside the rows', () => {
  it('a pip a shown step, named in words; a click selects it (?at=) and marks its row', () => {
    const v = supportActs();
    renderView(v);
    const r20 = v.rows.find((r) => r.step === 20)!;
    const pip = within(graph()).getByRole('button', { name: stepWords(r20) });
    expect(within(graph()).getAllByRole('button').length).toBe(v.rows.length);
    expect(pip.getAttribute('data-mark')).toBe('held');
    fireEvent.click(pip);
    expect(query().get('at')).toBe('20');
    expect(pip.getAttribute('aria-pressed')).toBe('true');
    expect(stepLine(20)!.className).toMatch(/selected/);
  });

  it('a row under the pointer lights its pip; a pip under the pointer lights its row', () => {
    renderView(supportActs());
    fireEvent.pointerEnter(stepLine(18)!);
    expect(graph().querySelector('[data-key="18"]')!.hasAttribute('data-hot')).toBe(true);
    fireEvent.pointerLeave(stepLine(18)!);
    fireEvent.pointerEnter(graph().querySelector('[data-key="22"]')!);
    expect(stepLine(22)!.hasAttribute('data-hot')).toBe(true);
  });

  it('one tab stop; the arrows move between the pips; Enter selects, and the focus stays in the graph', () => {
    const v = supportActs();
    renderView(v);
    const pips = within(graph()).getAllByRole('button');
    expect(pips.filter((p) => p.getAttribute('tabindex') === '0')).toHaveLength(1);
    const last = pips[pips.length - 1]!;
    expect(last.getAttribute('tabindex')).toBe('0');
    last.focus();
    fireEvent.keyDown(last, { key: 'ArrowUp' });
    const before = pips[pips.length - 2]!;
    expect(document.activeElement).toBe(before);
    fireEvent.keyDown(before, { key: 'Enter' });
    expect(query().get('at')).toBe(String(v.rows[v.rows.length - 2]!.step));
    expect(document.activeElement).toBe(before);
  });

  it('its data: branches at the spawns, a pending send to the archivist, messages from sender to consumer', () => {
    const v = supportActs();
    const g = graphOf(v, v.rows);
    expect(g.edges.filter((e) => e.kind === 'spawn').map((e) => `${e.from.key}:${e.to.lane}`)).toEqual(['2:triage', '16:lookup-order', '26:draft-reply']);
    expect(g.edges.filter((e) => e.kind === 'pending').map((e) => `${e.from.key}:${e.to.lane}`)).toEqual(['35:archivist']);
    expect(g.edges.some((e) => e.kind === 'message' && e.from.key === 15 && e.to.key === 16)).toBe(true);
    // a spawn's first message is the branch, not a message edge
    expect(g.edges.some((e) => e.kind === 'message' && e.from.key === 16 && e.to.key === 17)).toBe(false);
  });

  it('at 390 the Graph toggle shows the band (?graph=shown)', () => {
    renderView(supportActs());
    const toggle = screen.getByRole('button', { name: 'Graph' });
    expect(toggle.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(toggle);
    expect(query().get('graph')).toBe('shown');
    expect(toggle.getAttribute('aria-pressed')).toBe('true');
    expect(graph().parentElement!.hasAttribute('data-shown')).toBe(true);
  });
});

describe('new steps are held until the reader asks for them', () => {
  /** The view as an earlier read held it: its steps up to `n`. */
  const upTo = (v: SessionLedgerRead, n: number): SessionLedgerRead => ({ ...v, rows: v.rows.filter((r) => r.step <= n) });
  const again = (r: ReturnType<typeof render>, v: SessionLedgerRead) => r.rerender(wrap(`${window.location.pathname}${window.location.search}`, <LedgerBody view={v} />));
  const pill = () => screen.queryByRole('button', { name: /new steps?|updated/ });
  const box = () => timeline().querySelector<HTMLElement>('[data-scroll]')!;
  const follow = () => screen.getByRole('switch', { name: 'Follow' }) as HTMLInputElement;
  /** A laid-out box: so tall, so high, scrolled to its end. */
  function layOut(height: number) {
    Object.defineProperty(box(), 'scrollHeight', { configurable: true, value: height });
    Object.defineProperty(box(), 'clientHeight', { configurable: true, value: 400 });
  }

  it('a refresh with newer steps leaves the rows and the graph as they were and shows the count; a second refresh changes the count only', () => {
    const v = supportActs();
    const n = lastStep(v);
    const r = renderView(upTo(v, n - 3));
    const steps = shownSteps();
    const pips = graph().innerHTML;
    expect(pill()).toBeNull();
    expect(screen.getByRole('status').textContent).toBe('');
    again(r, upTo(v, n - 1));
    expect(shownSteps()).toEqual(steps);
    expect(graph().innerHTML).toBe(pips);
    expect(pill()!.textContent).toBe('2 new steps');
    again(r, v);
    expect(shownSteps()).toEqual(steps);
    expect(graph().innerHTML).toBe(pips);
    expect(pill()!.textContent).toBe('3 new steps');
    // the count sits in a polite live region, a button the keyboard reaches
    expect(pill()!.closest('[role="status"]')!.getAttribute('aria-live')).toBe('polite');
    expect(pill()!.tagName).toBe('BUTTON');
  });

  it('a step the snapshot holds that changes is held too, and counted', () => {
    const v = supportActs();
    const r = renderView(v);
    const before = stepLine(20)!.textContent;
    again(r, { ...v, rows: v.rows.map((x) => (x.step === 20 ? { ...x, marks: [] } : x)) });
    expect(stepLine(20)!.textContent).toBe(before);
    expect(pill()!.textContent).toBe('1 step updated');
  });

  it('clicking the count applies everything at once, scrolls to the newest and clears it', () => {
    const v = supportActs();
    const n = lastStep(v);
    const r = renderView(upTo(v, n - 3));
    again(r, v);
    layOut(3000);
    box().scrollTop = 100;
    fireEvent.click(pill()!);
    expect(shownSteps()).toEqual(v.rows.map((x) => x.step));
    expect(within(graph()).getAllByRole('button')).toHaveLength(v.rows.length);
    expect(pill()).toBeNull();
    expect(box().scrollTop).toBe(3000);
    expect(query().get('follow')).toBeNull();
  });

  it('a filter and a link to a step past the snapshot show current data (earlier pages: the reading-back tests)', () => {
    const v = supportActs();
    const n = lastStep(v);
    const r = renderView(upTo(v, n - 3));
    again(r, v);
    fireEvent.click(screen.getAllByRole('button', { name: 'front' })[0]!);
    expect(shownSteps()).toEqual(v.rows.filter((x) => x.actor === 'front').map((x) => x.step));
    expect(pill()).toBeNull();
    r.unmount();

    const r2 = renderView(upTo(v, n - 3));
    again(r2, v);
    const jump = screen.getAllByRole('search', { name: 'Jump to a step' }).at(-1)!;
    fireEvent.change(within(jump).getByRole('textbox', { name: 'Step number' }), { target: { value: String(n) } });
    fireEvent.submit(jump);
    expect(stepLine(n)).toBeTruthy();
    expect(stepLine(n)!.className).toMatch(/selected/);
  });

  it('Follow: off by default; on, a refresh is drawn at once and the box stays at its end', () => {
    const v = supportActs();
    const n = lastStep(v);
    const r = renderView(upTo(v, n - 3));
    expect(follow().checked).toBe(false);
    fireEvent.click(follow());
    expect(query().get('follow')).toBe('on');
    layOut(3000);
    again(r, v);
    expect(shownSteps()).toEqual(v.rows.map((x) => x.step));
    expect(pill()).toBeNull();
    expect(box().scrollTop).toBe(3000);
  });

  it('Follow: a scroll away from the end turns it off, and the next refresh is held; turning it on applies what is held', () => {
    const v = supportActs();
    const n = lastStep(v);
    const r = renderView(upTo(v, n - 4), '?follow=on');
    layOut(3000);
    again(r, upTo(v, n - 3));
    expect(box().scrollTop).toBe(3000);
    box().scrollTop = 1000;
    fireEvent.scroll(box());
    expect(query().get('follow')).toBeNull();
    expect(follow().checked).toBe(false);
    const steps = shownSteps();
    again(r, v);
    expect(shownSteps()).toEqual(steps);
    expect(pill()!.textContent).toBe('3 new steps');
    fireEvent.click(follow());
    expect(shownSteps()).toEqual(v.rows.map((x) => x.step));
    expect(pill()).toBeNull();
    expect(box().scrollTop).toBe(3000);
  });

  it('Follow: any click in the list turns it off, the newest row\'s too, as does focus moving into it', () => {
    const v = supportActs();
    renderView(v, '?follow=on');
    fireEvent.click(stepLine(lastStep(v))!);
    expect(query().get('follow')).toBeNull();
    fireEvent.click(follow());
    expect(query().get('follow')).toBe('on');
    fireEvent.focus(within(graph()).getAllByRole('button').at(-1)!);
    expect(query().get('follow')).toBeNull();
    fireEvent.click(follow());
    fireEvent.click(graph().querySelector('[data-key="20"]')!);
    expect(query().get('follow')).toBeNull();
  });

  it('no foot line while the read is live: Follow is the control', () => {
    renderView(supportActs());
    expect(screen.queryByText(/new steps join at the bottom/)).toBeNull();
    expect(screen.queryByText('Following')).toBeNull();
  });
});

describe('the Ledger: a view that is not live', () => {
  const OLD = 'The node serves this view a few seconds old on a long session; it is not live.';
  it('says as of when it was built when it was read more than two seconds after', () => {
    const v = coding();
    renderView({ ...v, asOf: '2026-11-13T16:04:32Z', readAt: Date.parse('2026-11-13T16:04:40Z') });
    const mark = screen.getByText(/^as of \d\d:\d\d:\d\d$/);
    expect(mark.textContent).toBe(`as of ${formatClock(new Date('2026-11-13T16:04:32Z'))}`);
    fireEvent.focus(mark.parentElement!);
    expect(screen.getByRole('tooltip').textContent).toBe(OLD);
  });
  it('says nothing when the view is current, or when it was not told when it was read', () => {
    const v = coding();
    const { unmount } = renderView({ ...v, asOf: '2026-11-13T16:04:32Z', readAt: Date.parse('2026-11-13T16:04:33Z') });
    expect(screen.queryByText(/^as of /)).toBeNull();
    unmount();
    renderView(v);
    expect(screen.queryByText(/^as of /)).toBeNull();
  });
});

describe('the Ledger on the node follows by forward reads (S17, the follow\'s signal)', () => {
  // the served forward body: from the end of the join's write, step 18 sent again (its join resolved), then 19 to 23
  const W = afterJson as unknown as { head: { app: string; id: string }; rows: { session_step: number }[]; turns: unknown[]; newer: { after: number; state: string } };
  const { app, id } = W.head;
  // the newest page held steps 18 and 19, read to position 50; step 19 comes again unchanged
  const newestW = { ...W, rows: W.rows.slice(0, 2), turns: W.turns.slice(0, 1), newer: { after: 50, state: 'S0' } };
  const forwardW = { ...W, rows: W.rows.slice(1), newer: { after: 62, state: 'S1' } };
  const reply = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
  function node() {
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input instanceof Request ? input.url : input);
      urls.push(url);
      if (url.includes('/ledger?follow=true')) {
        // open, and nothing more said: the stream's opening is the signal
        const body = new ReadableStream<Uint8Array>({ start(c) { init?.signal?.addEventListener('abort', () => { try { c.error(new DOMException('aborted', 'AbortError')); } catch { /* closed */ } }); } });
        return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      return reply(url.includes('after=50') ? forwardW : newestW);
    });
    return urls;
  }
  const pill = () => screen.queryByRole('button', { name: /new steps?|updated/ });

  it('with Follow off, a forward read waits behind the pill, counting the new steps only (a row sent again unchanged is not new); its click shows them', async () => {
    const urls = node();
    render(wrap(path(app, id, '?source=api'), <Ledger app={app} id={id} />));
    await screen.findByRole('region', { name: 'Timeline' });
    await vi.waitFor(() => expect(pill()?.textContent).toBe('4 new steps'));
    expect(urls.some((u) => u.endsWith(`/view/ledger?limit=200&after=50&state=S0`))).toBe(true);
    expect(shownSteps()).toEqual([18, 19]);
    await act(async () => { fireEvent.click(pill()!); });
    expect(shownSteps()).toEqual([18, 19, 20, 21, 22, 23]);
    expect(pill()).toBeNull();
  });

  it('with Follow on, a forward read is drawn at once', async () => {
    node();
    render(wrap(path(app, id, '?source=api&follow=on'), <Ledger app={app} id={id} />));
    await screen.findByRole('region', { name: 'Timeline' });
    await vi.waitFor(() => expect(shownSteps()).toEqual([18, 19, 20, 21, 22, 23]));
    expect(pill()).toBeNull();
  });
});
