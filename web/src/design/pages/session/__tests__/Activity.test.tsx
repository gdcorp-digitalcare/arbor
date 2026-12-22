// The session's Activity as an operator meets it (docs/2026-11-07-design-console-pages.md
// §3.8.4a): the head and its intro; the marble strip from the activities and
// their acts (the line dashed while an actor waits on a person, a click on a
// marble selecting its act); the band (the actors as a filter, the mechanics and the node's
// count, each actor's figures on one line); ONE table of acts, an activity a section header
// row, every act row the same eight cells in the same order (the action a phrase
// from a closed vocabulary, the summary the node's words after the verb, the
// outcome only where it is worth a mark; tokens only in an opened row), a
// child's activity after the act that started it; what waits on a person (why,
// and who may answer) as a row under its act, an approval held, granted and
// denied, a copy, a refusal at the door, a judgement and its grade, what
// failed, a quiet run in the node's words, a timer's activity, an activity
// still expecting a report; each act's link to its steps in the Ledger; an act
// opened in place (the sentence whole, the model, the output, the whole reply)
// and its Request and Response in the drawer; the deep link; the actor filter;
// on the API source, view/activity read and paged by its cursor.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, within } from '@testing-library/react';

vi.mock('../../../editor/MonacoJson', () => ({ default: () => { throw new Error('no Monaco in jsdom'); } }));
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { Activity, ActivityBody, ACTIVITY_INTRO, activityNewer, newestActRow, busyTitle, durationShort, FIGURE_HEADS, figureTitles, figureWords } from '../Activity';
import { COLUMNS } from '../ActivityTable';
import { ACTION_COUNT, ACTIONS, actionOf, shownAct, stepsWords, summaryWords, treeOf } from '../ActivityWords';
import { actCountOf, busyOf, figuresOf, perMinute, RATE_FLOOR_MS, shownActivity, stripLanesOf, stripSpanOf, tickKindOf } from '../ActivityDrawings';
import { activityKey, actKey, actRowSelector, keyOf, parseOpenActs, peekValueOf, refOf } from '../ActivityKeys';
import { formatClock, formatTokens } from '../../../values/format';
import { activityViewOf } from '../../../data/mock/activity';
import { storyOf } from '../../../data/mock/activityStories';
import { resetLiveMocks, sessionOverviewView } from '../../../data/mock/session';
import { ledgerViewOf, resetLedgerMocks } from '../../../data/mock/ledger';
import { codingLedger, MOCK_CODING_SESSION } from '../../../data/mock/ledgerCoding';
import { MOCK_TEAM_SESSION, teamLedger } from '../../../data/mock/ledgerTeam';
import { SESSION } from '../../../story/pages/session-fixture';
import type { Activity as ActivityItem, SessionActivityView } from '../../../data/activityViews';
import type { WireSessionActivity } from '../../../data/api/journalWire';
import afterActivityJson from '../../../data/api/__fixtures__/view-activity-after.json';

const qc = () => new QueryClient({ defaultOptions: { queries: { retry: false } } });
function wrap(path: string, child: React.ReactNode, client = qc()) {
  if (`${window.location.pathname}${window.location.search}` !== path) window.history.replaceState(null, '', path);
  return <QueryClientProvider client={client}><Router>{child}</Router></QueryClientProvider>;
}

const CODING = MOCK_CODING_SESSION;
const TEAM = MOCK_TEAM_SESSION;
const codingLedgerView = () => codingLedger(CODING, sessionOverviewView(CODING));
const teamLedgerView = () => teamLedger(TEAM, sessionOverviewView(TEAM));
/** A whole story as one page (the mock pages it by six; the page's paging is its own test). */
const coding = () => activityViewOf(CODING, codingLedgerView(), {}, 1000);
const team = () => activityViewOf(TEAM, teamLedgerView(), {}, 1000);
const support = () => activityViewOf(SESSION.id, ledgerViewOf(sessionOverviewView()), {}, 1000);
const stories = () => [support(), coding(), team()];
const path = (app: string, id: string, search = '') => `/apps/${app}/sessions/${id}/activity${search}`;
const renderView = (view: SessionActivityView, search = '') => render(wrap(path(view.head.app, view.head.id, search), <ActivityBody view={view} />));

const account = () => screen.getByRole('region', { name: 'Activities' });
const table = () => within(account()).getByRole('table', { name: 'Acts' });
/** An activity's section header row. */
const head = (id: string) => account().querySelector<HTMLElement>(`tr[data-activity="${CSS.escape(id)}"]`);
/** An act's row, by its activity and its served key. */
const rowK = (id: string, key: string) => account().querySelector<HTMLElement>(actRowSelector(id, key));
/** An act's row, by its activity and the act's index in the view the test holds (the page names it by key). */
const row = (a: Pick<ActivityItem, 'id' | 'acts'>, i: number) => rowK(a.id, a.acts[i]!.key);
/** An activity's own act rows, in order. */
const rowsOf = (id: string) => Array.from(account().querySelectorAll<HTMLElement>('tr[data-act]')).filter((r) => r.dataset.actIn === id);
/** A row's cell for a column. */
const cell = (r: HTMLElement, column: (typeof COLUMNS)[number]) => Array.from(r.children).find((td) => new RegExp(`c_${column}`).test(td.className)) as HTMLElement;
/** Open an act's row in place (its action is the button), and the opened row under it. */
function open(r: HTMLElement): HTMLElement {
  fireEvent.click(within(cell(r, 'action')).getByRole('button'));
  const detail = r.nextElementSibling as HTMLElement;
  expect(detail.dataset.detail).toBe(r.dataset.act);
  return detail;
}
const byName = (v: SessionActivityView, name: string, n = 1) => v.activities.find((a) => a.name === name && a.n === n)!;
/** The rows from an activity's header to the next row of the same or a lower depth (its acts, its notes, its children). */
function section(a: ActivityItem): HTMLElement[] {
  const h = head(a.id)!;
  const depth = Number(h.dataset.depth ?? 0);
  const out: HTMLElement[] = [];
  for (let r = h.nextElementSibling as HTMLElement | null; r && !(r.dataset.activity && Number(r.dataset.depth ?? 0) <= depth); r = r.nextElementSibling as HTMLElement | null) out.push(r);
  return out;
}

beforeEach(() => {
  resetLiveMocks();
  resetLedgerMocks();
});
afterEach(() => vi.restoreAllMocks());

describe('Activity: the head', () => {
  it('the session\'s head, `Session · Activity`, then the page\'s intro in at most two sentences', () => {
    renderView(coding());
    const title = screen.getByRole('heading', { level: 1, name: 'slug-fix' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Session · Activity');
    expect(screen.getByRole('note').textContent).toBe(ACTIVITY_INTRO);
    expect(ACTIVITY_INTRO.split(/(?<=\.)\s/).length).toBeLessThanOrEqual(2);
  });
});

describe('Activity: one uniform table', () => {
  it('ONE table; every shown activity a header row and every shown act a row', () => {
    for (const v of stories()) {
      const { unmount } = renderView(v);
      expect(within(account()).getAllByRole('table', { name: 'Acts' })).toHaveLength(1);
      for (const a of v.activities.filter((x) => shownActivity(x, false))) {
        expect(head(a.id), a.id).not.toBeNull();
        a.acts.forEach((x, i) => { if (shownAct(x, false)) expect(row(a, i), `${a.id} act ${i}`).not.toBeNull(); });
      }
      unmount();
    }
  });

  it('the columns, in order: time, actor, action, summary, outcome, steps, cost, took; every act row and header row has a cell of each, in that order', () => {
    expect(COLUMNS).toEqual(['time', 'actor', 'action', 'summary', 'outcome', 'steps', 'cost', 'took']);
    for (const v of stories()) {
      const { unmount } = renderView(v, '?mechanics=1');
      const heads = Array.from(table().querySelectorAll('thead th')).map((th) => th.textContent);
      expect(heads).toEqual(['Time', 'Actor', 'Action', 'Summary', 'Outcome', 'Steps', 'Cost', 'Took']);
      const rows = Array.from(table().querySelectorAll<HTMLElement>('tr[data-act], tr[data-activity]'));
      expect(rows.length).toBeGreaterThan(10);
      for (const r of rows) {
        const cells = Array.from(r.children);
        expect(cells, r.dataset.act ?? r.dataset.activity).toHaveLength(COLUMNS.length);
        cells.forEach((td, j) => expect(td.className, `${r.dataset.act ?? r.dataset.activity} cell ${j}`).toMatch(new RegExp(`c_${COLUMNS[j]}`)));
      }
      unmount();
    }
  });

  it('the action: every act of the stories maps to one phrase of the closed vocabulary, the same words for the same kind, never a name, a quote or a value', () => {
    const phrases = Object.values(ACTIONS);
    // one phrase a kind of act: no two kinds share a phrase
    expect(new Set(phrases).size).toBe(phrases.length);
    for (const p of phrases) expect(p, p).toMatch(/^[A-Z][a-z]+( [a-z]+)*$/);
    const seen = new Map<string, Set<string>>();
    for (const v of stories()) {
      const { unmount } = renderView(v, '?mechanics=1');
      for (const a of v.activities) a.acts.forEach((x, i) => {
        const key = actionOf(x);
        const phrase = ACTIONS[key];
        expect(phrases).toContain(phrase);
        seen.set(key, new Set([...(seen.get(key) ?? []), phrase]));
        // nothing variable: no part of the node's sentence is in it
        for (const p of x.lead.parts) if (p.k !== 'text' && p.v.length > 1) expect(phrase.includes(p.v), `${phrase} / ${p.v}`).toBe(false);
        const r = row(a, i);
        if (r) expect(within(cell(r, 'action')).getByRole('button').textContent).toBe(phrase);
      });
      unmount();
    }
    for (const [key, ps] of seen) expect(ps.size, key).toBe(1);
    // the stories reach a good part of the vocabulary
    expect(seen.size).toBeGreaterThanOrEqual(20);
  });

  it('the summary: what the act was about on one line, the node\'s words after its verb, its rest clauses after it; the opened row tells the sentence whole', () => {
    const v = support();
    renderView(v);
    const a = v.activities.find((y) => y.acts.some((x) => x.lead.verb === 'Read' && x.type === 'user_msg'))!;
    const i = a.acts.findIndex((x) => x.lead.verb === 'Read' && x.type === 'user_msg');
    const r = row(a, i)!;
    expect(r.getAttribute('aria-label')).toMatch(/^Read a message from Ana: “/);
    expect(cell(r, 'action').textContent).toBe('Read message');
    expect(cell(r, 'summary').textContent).toMatch(/^a message from Ana: “/);
    expect(cell(r, 'summary').getAttribute('title')).toBe(summaryWords(a.acts[i]!));
    const front4 = byName(v, 'front', 4);
    const granted = rowsOf(front4.id).find((x) => x.dataset.kind === 'asked_person')!;
    expect(cell(granted, 'summary').textContent).toMatch(/^a person to approve order_history\(.*\) → “.*”Approved by ops after 3m12s$/);
    // a verb's closing preposition stays with what leans on it
    const child = coding().activities.find((x) => x.acts[0]?.lead.verb === 'Started by')!;
    expect(summaryWords(child.acts[0]!)).toMatch(/^by extender with the task “/);
    const detail = open(granted);
    expect(within(detail).getByText('Asked', { selector: 'span' })).toBeTruthy();
    expect(detail.textContent).toMatch(/Approved by ops after 3m12s/);
  });

  it('the model\'s name and the tokens are never in a row: only in the opened row, with the cost in full', () => {
    const v = coding();
    renderView(v);
    const a = byName(v, 'extender', 2);
    const i = a.acts.findIndex((x) => x.kind === 'said' && x.model);
    const x = a.acts[i]!;
    const closed = Array.from(table().querySelectorAll<HTMLElement>('tbody tr')).map((r) => r.textContent).join('\n');
    expect(closed).not.toContain(x.model!);
    // no tokens column, and no row (an act's or a header's) carries a token count
    expect(Array.from(table().querySelectorAll('thead th')).map((th) => th.textContent)).not.toContain('Tokens');
    for (const y of v.activities) {
      const h = head(y.id);
      if (h && y.tokensIn + y.tokensOut > 0) expect(h.textContent, y.id).not.toContain(`${formatTokens(y.tokensIn)} / ${formatTokens(y.tokensOut)}`);
      y.acts.forEach((z, j) => {
        const rz = row(y, j);
        if (rz && z.kind === 'said' && z.tokensIn !== undefined) expect(rz.textContent, `${y.id} act ${j}`).not.toContain(`${formatTokens(z.tokensIn)} / ${formatTokens(z.tokensOut ?? 0)}`);
      });
    }
    const r = row(a, i)!;
    const detail = open(r);
    expect(detail.textContent).toMatch(/claude-sonnet-4-5.*4,589 tokens in \(2,753 cached\), 116 out.*\$0\.0155/);
    for (const other of Array.from(table().querySelectorAll<HTMLElement>('tbody tr:not([data-detail])'))) expect(other.textContent).not.toContain(x.model!);
  });

  it('the outcome has a column of its own: a mark and a word where an act ended in a way worth one, empty for an ordinary act; no chip or mark inside a text cell', () => {
    const v = support();
    renderView(v);
    const front4 = byName(v, 'front', 4);
    const rows = rowsOf(front4.id);
    const [granted, denied] = rows.filter((r) => r.dataset.kind === 'asked_person');
    expect(cell(granted!, 'outcome').textContent).toBe('');
    expect(cell(denied!, 'outcome').textContent).toBe('Denied');
    expect(cell(rows.find((r) => r.dataset.kind === 'refused')!, 'outcome').textContent).toBe('Refused');
    expect(cell(rows.find((r) => r.dataset.kind === 'heard')!, 'outcome').textContent).toBe('');
    const held = rowsOf(byName(v, 'lookup-order').id).find((r) => r.dataset.needs)!;
    expect(cell(held, 'outcome').textContent).toBe('Waiting');
    for (const td of Array.from(table().querySelectorAll<HTMLElement>('td')).filter((x) => !/c_outcome/.test(x.className))) {
      expect(td.querySelector('[class*="tag"], [class*="chip"], [data-pulse], [class*="status"]'), td.textContent!).toBeNull();
    }
  });
});

describe('Activity: an activity\'s header row and its acts (the coding session)', () => {
  it('the header row: when it began, the actor, `Activity 2`, what woke it and its turns and calls in words; its outcome, steps, cost and span in the table\'s own columns, no tokens', () => {
    const v = coding();
    renderView(v);
    const a = byName(v, 'extender', 2);
    const h = head(a.id)!;
    expect(cell(h, 'actor').textContent).toBe('extender');
    expect(cell(h, 'action').textContent).toContain('Activity 2');
    expect(cell(h, 'summary').textContent).toContain(`Woken by Mara · ${a.turns.length} turns · ${a.modelCalls} model calls · ${a.toolCalls} tool calls`);
    expect(cell(h, 'outcome').textContent).toBe('Waiting for a person');
    expect(h.children).toHaveLength(COLUMNS.length);
    expect(h.textContent).not.toContain(formatTokens(a.tokensIn));
    const first = Math.min(...a.turns.map((t) => t.firstStep));
    const last = Math.max(...a.turns.map((t) => t.lastStep));
    expect(within(cell(h, 'steps')).getByRole('link', { name: stepsWords([{ from: first, to: last }]) }).getAttribute('href')).toMatch(new RegExp(`/ledger\\?at=${first}$`));
  });

  it('the acts are the node\'s sentences, as served: the row named by its whole sentence; an actor in the summary a link to its page; a shell\'s output in the opened row', () => {
    const v = coding();
    renderView(v);
    const a = byName(v, 'extender', 2);
    const acts = rowsOf(a.id);
    expect(acts[0]!.getAttribute('aria-label')).toBe('Read a message from Mara: “The slug tests fail on main. Fix them, run the tests, and push the fix.”');
    expect(acts[1]!.getAttribute('aria-label')).toMatch(/^Asked the model → “I'll open a workspace on the repository and run the tests first\.”, then called spawn$/);
    const shell = acts.find((r) => r.getAttribute('aria-label')!.startsWith('Asked ext: shell npm test → exit 1'))!;
    expect(within(cell(shell, 'summary')).getByRole('link', { name: 'ext' }).getAttribute('href')).toMatch(new RegExp(`/apps/code-fixer/sessions/${CODING}/topology/actors/ext$`));
    const detail = open(shell);
    expect(new URLSearchParams(window.location.search).get('acts')).toBe(refOf(a.id, shell.dataset.act!));
    expect(within(detail).getByLabelText('Output').textContent).toMatch(/^FAIL src\/slug\.test\.ts/);
    expect(within(detail).getByText('2 more lines in the Ledger')).toBeTruthy();
    // and closes again
    fireEvent.click(within(cell(shell, 'action')).getByRole('button', { expanded: true }));
    expect(new URLSearchParams(window.location.search).get('acts')).toBeNull();
  });

  it('each act links to its steps in the Ledger; a judgement its window\'s, and its grade on the session\'s Quality in the opened row', () => {
    const v = coding();
    renderView(v);
    for (const a of v.activities.filter((x) => !x.mechanical)) {
      a.acts.forEach((x, i) => {
        if (x.mechanical || x.lead.mechanical) return;
        const r = row(a, i)!;
        const first = Math.min(...x.steps.map((s) => s.from));
        const link = within(cell(r, 'steps')).getByRole('link', { name: stepsWords(x.steps) });
        expect(link.getAttribute('href')).toMatch(new RegExp(`/apps/code-fixer/sessions/${CODING}/ledger\\?at=${first}$`));
        if (x.grade) {
          const detail = open(r);
          expect(within(detail).getByRole('link', { name: 'the grade' }).getAttribute('href')).toMatch(new RegExp(`/apps/code-fixer/sessions/${CODING}/quality\\?peek=${encodeURIComponent(`grade:${x.grade.id}`).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`));
        }
      });
    }
  });

  it('what waits on a person is the attention block in a row spanning the table under its act: why (the app\'s reason quoted), who may answer, since when, and the way to answer it', () => {
    const v = coding();
    renderView(v);
    const a = byName(v, 'extender', 2);
    const held = rowsOf(a.id).find((r) => r.dataset.kind === 'asked_person')!;
    expect(held.dataset.needs).toBe('approval');
    expect(held.getAttribute('aria-label')).toBe('Waiting on an approver to approve ws_push({"workspace":"ext","remote":"origin","branch":"arbor/slug-fix"}): “Push arbor/slug-fix to origin?”');
    const callout = held.nextElementSibling as HTMLElement;
    expect(callout.dataset.note).toBe('need');
    expect(callout.querySelector('td')!.colSpan).toBe(COLUMNS.length);
    const need = within(callout).getByRole('region', { name: 'Needs a person' });
    expect(need.textContent).toMatch(/^“Push arbor\/slug-fix to origin\?”Who may answer: role approver · since /);
    expect(within(need).getByRole('link', { name: 'Answer it on the Overview' }).getAttribute('href')).toMatch(new RegExp(`/apps/code-fixer/sessions/${CODING}$`));
  });

  it('a need the app gave no reason for reads the node\'s words, and anyone may answer', () => {
    const v = support();
    renderView(v);
    const need = section(byName(v, 'lookup-order')).map((r) => r.querySelector('[aria-label="Needs a person"]')).find(Boolean)!;
    expect(need.textContent).toMatch(/^lookup_order needs a person's approval before it runsWho may answer: anyone who may post to it · since /);
  });

  it('a quiet run is a muted row in the node\'s words, its steps a link to the Ledger', () => {
    const v = coding();
    renderView(v);
    const line = section(byName(v, 'extender', 2)).map((r) => r.querySelector<HTMLElement>('p[data-quiet="settled"]')).find(Boolean)!;
    expect(line.textContent).toBe('Took 3 turns that changed nothingsteps 32–34');
    expect(within(line).getByRole('link', { name: 'steps 32–34' }).getAttribute('href')).toMatch(/\/ledger\?at=32$/);
  });
});

describe('Activity: a child\'s activity after the act that started it', () => {
  it('the reviewer\'s header row follows extender\'s Started act, a level deeper, with its failure in the bad ink; it is drawn once', () => {
    const v = coding();
    renderView(v);
    const reviewer = byName(v, 'reviewer');
    const h = head(reviewer.id)!;
    expect(h.dataset.depth).toBe('1');
    const before = h.previousElementSibling as HTMLElement;
    expect(before.dataset.kind).toBe('started');
    expect(before.getAttribute('aria-label')).toMatch(/^Started reviewer \(reviewer\) with the task/);
    expect(before.dataset.actIn).toBe(byName(v, 'extender', 2).id);
    expect(account().querySelectorAll(`tr[data-activity="${CSS.escape(reviewer.id)}"]`)).toHaveLength(1);
    expect(cell(h, 'actor').querySelector('[data-depth="1"]')).not.toBeNull();
    const failure = section(reviewer).map((r) => r.querySelector('[aria-label="Failure"]')).find(Boolean)!;
    expect(failure.textContent).toMatch(/^Failed: model returned no tool callinternal\.model\.no_tool_call/);
  });

  it('the team: three researchers after the three Started acts, the join that waited for them, their reports read', () => {
    const v = team();
    renderView(v);
    const front = byName(v, 'front', 2);
    const started = rowsOf(front.id).filter((r) => r.dataset.kind === 'started');
    expect(started.map((r) => (r.nextElementSibling as HTMLElement).getAttribute('aria-label'))).toEqual(['dates, activity 1', 'translator, activity 1', 'lengths, activity 1']);
    const waited = rowsOf(front.id).find((r) => r.dataset.kind === 'waited')!;
    expect(waited.getAttribute('aria-label')).toBe('Waited for dates, translator, lengths to report back; All reported after 8.2s');
    expect(within(waited).getByRole('link', { name: 'steps 3, 11' })).toBeTruthy();
  });

  it('a parked child: its crash, its retry and its park, the failure with its attempts', () => {
    const v = team();
    renderView(v);
    const deep = byName(v, 'deep-check');
    expect((head(deep.id)!.previousElementSibling as HTMLElement).dataset.kind).toBe('started');
    expect(section(deep).map((r) => r.querySelector('[aria-label="Failure"]')).find(Boolean)!.textContent).toContain('after 3 attempts');
    expect(cell(head(deep.id)!, 'outcome').textContent).toBe('Stopped');
    const crashed = rowsOf(deep.id).find((r) => r.dataset.kind === 'crashed')!;
    expect(crashed.getAttribute('aria-label')).toBe('Crashed: “the model provider did not answer”');
    expect(cell(crashed, 'action').textContent).toBe('Crashed');
    expect(cell(crashed, 'outcome').textContent).toBe('Failed');
  });
});

describe('Activity: the mechanics', () => {
  it('off by default: bookkeeping activities, acts and clauses hidden, the node\'s count saying how many; on, in the URL, they show', () => {
    const v = team();
    renderView(v);
    const mechanical = v.activities.filter((a) => a.mechanical);
    expect(mechanical.length).toBe(6);
    expect(v.total).toEqual({ activities: v.activities.length, mechanical: 6 });
    for (const a of mechanical) expect(head(a.id)).toBeNull();
    const filters = screen.getByRole('group', { name: 'Filters' });
    expect(within(filters).getByText(`${v.activities.length} activities, 6 bookkeeping hidden`)).toBeTruthy();
    const translator = byName(v, 'translator');
    expect(rowsOf(translator.id).some((r) => r.getAttribute('aria-label')!.startsWith('Set its status'))).toBe(false);
    expect(rowsOf(translator.id).some((r) => /Bound/.test(cell(r, 'summary').textContent!))).toBe(false);
    fireEvent.click(screen.getByRole('switch', { name: /Show mechanics/ }));
    expect(window.location.search).toMatch(/mechanics=1/);
    for (const a of mechanical) expect(head(a.id)).not.toBeNull();
    expect(within(filters).getByText(`${v.activities.length} activities, 6 of them bookkeeping`)).toBeTruthy();
    expect(rowsOf(translator.id).some((r) => r.getAttribute('aria-label')!.startsWith('Set its status'))).toBe(true);
  });
});

describe('Activity: the rest of the shape (the team session)', () => {
  it('a judgement over its window, failed in the bad ink; a timer\'s activity linking back to the one that set it; an open activity still waiting on a report', () => {
    const v = team();
    renderView(v);
    const judged = rowsOf(byName(v, 'front', 2).id).find((r) => r.dataset.kind === 'judged')!;
    expect(judged.getAttribute('aria-label')).toBe('Judged by answers-every-question v3 over its turns 2 to 5 (steps 2 to 11): 0.67 against 0.80, failed');
    expect(cell(judged, 'action').querySelector('[data-tone="bad"]')).not.toBeNull();
    expect(cell(judged, 'outcome').textContent).toBe('Failed');
    expect(within(judged).getByRole('link', { name: 'steps 2–3, 9–11' })).toBeTruthy();
    const timer = byName(v, 'front', 6);
    const setter = byName(v, 'front', 5);
    const rows = section(timer);
    const back = rows.flatMap((r) => Array.from(r.querySelectorAll('a'))).find((x) => x.textContent === 'front\'s activity 5')!;
    expect(back.getAttribute('href')!.endsWith(`/apps/book-club/sessions/${TEAM}/activity?activity=${encodeURIComponent(setter.id)}`)).toBe(true);
    expect(rows.some((r) => within(r).queryByRole('link', { name: 'step 22' }))).toBe(true);
    expect(rows.map((r) => r.textContent).join('\n')).toContain('Still waiting on recheck');
    expect(cell(head(byName(v, 'recheck').id)!, 'outcome').textContent).toBe('Running');
  });

  it('a post refused at the door is the refusal\'s own act, its count bookkeeping (behind mechanics)', () => {
    const v = team();
    renderView(v, '?mechanics=1');
    const a = byName(v, 'front', 4);
    expect(a.mechanical).toBe(true);
    const refused = rowsOf(a.id).find((r) => r.dataset.kind === 'refused')!;
    expect(refused.getAttribute('aria-label')).toBe('Refused a message from Sol at the door: “checks are not skipped”');
    expect(refused.querySelector('[data-tone="warn"]')).not.toBeNull();
    const counted = rowsOf(a.id).find((r) => r.getAttribute('aria-label')!.startsWith('Counted a message the door refused'))!;
    expect(counted.querySelector('[data-act="inbox_refused"]')).not.toBeNull();
  });
});

describe('Activity: approvals, a refusal and a copy (the support session)', () => {
  it('an approval granted reads the result and who approved it; one denied reads as a failure', () => {
    const v = support();
    renderView(v);
    const front = byName(v, 'front', 4);
    const [granted, denied] = rowsOf(front.id).filter((r) => r.dataset.kind === 'asked_person');
    expect(granted!.getAttribute('aria-label')).toMatch(/^Asked a person to approve order_history\(.*\) → “.*”; Approved by ops after 3m12s$/);
    expect(granted!.hasAttribute('data-needs')).toBe(false);
    expect(denied!.getAttribute('aria-label')).toMatch(/^Asked a person to approve order_history\(.*\) → failed: “denied by the operator: the trace is already requested”; Denied by ops after 1m05s$/);
    expect(denied!.querySelector('[data-act="asked_person"][data-tone="bad"]')).not.toBeNull();
    // the call's own act, no Running act beside it
    expect(rowsOf(front.id).filter((r) => r.dataset.kind === 'called' && r.getAttribute('aria-label')!.startsWith('Ran order_history'))).toHaveLength(0);
  });

  it('a refusal at the door in its tone; a copy drawn quietly, in words', () => {
    const v = support();
    renderView(v);
    const refused = rowsOf(byName(v, 'front', 4).id).find((r) => r.dataset.kind === 'refused')!;
    expect(refused.getAttribute('aria-label')).toBe('Refused a message from Tim at the door: “staff answer from the console”');
    const copy = account().querySelector<HTMLElement>('tr[data-copy="outbox"]')!;
    expect(copy.getAttribute('aria-label')).toMatch(/^Copied its reply to archivist: “/);
    expect(copy.querySelector('[data-act="copy"]')).not.toBeNull();
    expect(cell(copy, 'action').textContent).toBe('Sent copy');
  });

  it('a reply\'s whole text in the opened row, as Markdown', () => {
    const v = team();
    renderView(v);
    const reply = rowsOf(byName(v, 'front', 2).id).find((r) => r.dataset.kind === 'replied')!;
    const detail = open(reply);
    const whole = within(detail).getByLabelText('The whole reply');
    expect(within(whole).getByRole('list')).toBeTruthy();
    expect(within(whole).getByText('Middlemarch', { selector: 'strong' })).toBeTruthy();
  });
});

describe('Activity: the deep link and the actor filter', () => {
  it('?activity=<id> marks the activity\'s header row; &act=<key> marks the act\'s row instead', () => {
    const v = team();
    const a = byName(v, 'translator');
    const { unmount } = renderView(v, `?activity=${encodeURIComponent(a.id)}`);
    expect(head(a.id)!.hasAttribute('data-marked')).toBe(true);
    unmount();
    renderView(v, `?activity=${encodeURIComponent(a.id)}&act=${encodeURIComponent(a.acts[3]!.key)}`);
    expect(row(a, 3)!.hasAttribute('data-marked')).toBe(true);
    expect(head(a.id)!.hasAttribute('data-marked')).toBe(false);
    expect(account().querySelectorAll('[data-marked]')).toHaveLength(1);
  });

  it('a mechanical activity asked for by link is shown though the mechanics are off', () => {
    const v = team();
    const a = v.activities.find((x) => x.mechanical && x.name === 'front')!;
    renderView(v, `?activity=${encodeURIComponent(a.id)}`);
    expect(head(a.id)).not.toBeNull();
  });

  it('the Ledger\'s "in Activity" link (an activity and an act) lands on that act\'s row, marked, though it is bookkeeping', () => {
    const v = team();
    const a = byName(v, 'translator');
    const i = a.acts.findIndex((x) => x.mechanical || x.lead.mechanical);
    expect(i).toBeGreaterThanOrEqual(0);
    renderView(v, `?activity=${encodeURIComponent(a.id)}&act=${encodeURIComponent(a.acts[i]!.key)}`);
    expect(row(a, i)!.dataset.marked).toBe('true');
  });

  it('an actor in the band\'s list reads that actor\'s activities (the view\'s `actor`), in the URL', async () => {
    render(wrap(path('book-club', TEAM, '?source=mock'), <Activity app="book-club" id={TEAM} />));
    await screen.findByRole('region', { name: 'Activities' });
    const actors = screen.getByRole('group', { name: 'Actors' });
    fireEvent.click(within(actors).getByRole('button', { name: /^translator/ }));
    expect(window.location.search).toMatch(/actor=translator/);
    await vi.waitFor(() => expect(Array.from(account().querySelectorAll('tr[data-activity]')).map((x) => x.getAttribute('aria-label'))).toEqual(['translator, activity 1']));
    // the band still lists every actor, from the whole session's read, the one filtered to pressed
    const list = screen.getByRole('group', { name: 'Actors' });
    expect(within(list).getAllByRole('button').length).toBeGreaterThan(1);
    expect(within(list).getByRole('button', { name: /^translator/ }).getAttribute('aria-pressed')).toBe('true');
  });
});

describe('Activity: the band\'s figures', () => {
  it('each actor\'s figures add up to the view\'s totals (the whole story loaded): busy time, steps, counts, cost', () => {
    for (const v of [support(), coding(), team()]) {
      for (const mechanics of [false, true]) {
        const f = figuresOf(v, mechanics);
        const shown = v.activities.filter((a) => shownActivity(a, mechanics));
        expect(f.total.activities).toBe(mechanics ? v.total.activities : v.total.activities - v.total.mechanical);
        expect(f.actors.reduce((n, a) => n + a.activities, 0)).toBe(f.total.activities);
        expect(f.total.cost).toBe(shown.reduce((n, a) => n + a.cost, 0));
        expect(f.total.steps).toBe(shown.reduce((n, a) => n + a.steps, 0));
        expect(f.total.busyMs).toBe(shown.reduce((n, a) => n + busyOf(a, v.asOf), 0));
        for (const k of ['modelCalls', 'toolCalls', 'actions'] as const) expect(f.total[k], k).toBe(f.actors.reduce((n, a) => n + a[k], 0));
      }
    }
  });

  it('busy is the time inside an actor\'s turns; steps a minute is its steps over that time, one decimal, a dash under the floor', () => {
    const v = support();
    const f = figuresOf(v, false);
    for (const a of f.actors) {
      const mine = v.activities.filter((x) => x.actor === a.actor && shownActivity(x, false));
      expect(a.busyMs, a.name).toBe(mine.reduce((n, x) => n + x.turns.reduce((m, t) => m + (Date.parse(t.endedAt ?? x.endedAt ?? v.asOf) - Date.parse(t.startedAt)), 0), 0));
      expect(a.steps, a.name).toBe(mine.reduce((n, x) => n + x.steps, 0));
    }
    expect(perMinute(30, 60_000)).toBe('30.0');
    expect(perMinute(7, 90_000)).toBe('4.7');
    expect(perMinute(3, RATE_FLOOR_MS - 1)).toBeUndefined();
    expect(perMinute(3, 0)).toBeUndefined();
    expect([durationShort(0), durationShort(830), durationShort(48_000), durationShort(85_000), durationShort(2 * 3_600_000 + 60_000)]).toEqual(['–', '830ms', '48s', '1m', '2h']);
  });

  it('what counts as a model call, a tool call or an action: one table beside the action vocabulary, every action placed', () => {
    expect(Object.keys(ACTION_COUNT).sort()).toEqual(Object.keys(ACTIONS).sort());
    const where = (c: 'model' | 'tool' | 'action' | null) => Object.entries(ACTION_COUNT).filter(([, x]) => x === c).map(([k]) => k).sort();
    expect(where('model')).toEqual(['asked_model']);
    expect(where('tool')).toEqual(['asked_outside', 'asked_person', 'ended_session', 'forgot', 'ran_tool', 'recalled', 'set_status']);
    expect(where('action')).toEqual(['asked_actor', 'bound', 'closed_actor', 'opened_workspace', 'remembered', 'replied', 'reported_back', 'sent_copy', 'sent_message', 'started_actor', 'updated_state', 'withdrew']);
    // what the actor received or what happened to it is never counted
    for (const k of ['read_message', 'read_report', 'heard_event', 'read_copy', 'was_started', 'woke_timer', 'was_stopped', 'unparked', 'was_refused', 'crashed', 'parked', 'noted'] as const) expect(ACTION_COUNT[k], k).toBeNull();
    // on the stories: each count is its acts by that table, bookkeeping never counted
    for (const v of stories()) for (const a of v.activities) for (const x of a.acts) {
      const c = actCountOf(x);
      if (x.mechanical || x.lead.mechanical) expect(c, x.lead.verb).toBeUndefined();
      else expect(c ?? null).toBe(({ model: 'modelCalls', tool: 'toolCalls', action: 'actions' } as const)[ACTION_COUNT[actionOf(x)]!] ?? null);
    }
  });

  it('one line an actor in four aligned columns (busy, steps a minute, the three counts as one #/#/#, spend) under a one-line legend, the total in the same columns; the count of activities is the filter list\'s alone', () => {
    const v = support();
    renderView(v);
    const f = figuresOf(v, false);
    const actors = screen.getByRole('group', { name: 'Actors' });
    for (const a of f.actors) expect(within(actors).getByRole('button', { name: new RegExp(`^${a.name}`) }).textContent).toBe(`${a.name}${a.activities}`);
    const figures = screen.getByRole('group', { name: 'Each actor\'s figures' });
    const rows = within(figures).getAllByRole('listitem');
    expect(rows.map((r) => r.getAttribute('aria-label'))).toEqual(f.actors.map(figureWords));
    const foot = figures.querySelector<HTMLElement>('[class*="figFoot"]')!;
    expect(foot.textContent).toContain('All actors');
    const grid = figures.querySelector<HTMLElement>('[class*="figGrid"]')!;
    // the legend: the grid's first row, one cell over each column, in their order
    const legend = grid.querySelector<HTMLElement>('[data-legend]')!;
    expect(grid.firstElementChild).toBe(legend);
    expect(Array.from(legend.children).map((c) => c.textContent)).toEqual([...FIGURE_HEADS]);
    expect(Array.from(legend.children).map((c) => (c as HTMLElement).dataset.fig)).toEqual(['busy', 'rate', 'counts', 'cost']);
    // every row and the total: its name (cut with an ellipsis), then exactly ONE figures line of the four cells, in order, one grid for them all
    for (const r of [...rows, foot]) {
      expect(grid.contains(r)).toBe(true);
      expect(Array.from(r.children).map((c) => c.className)).toEqual([expect.stringMatching(/figName/), expect.stringMatching(/figs/)]);
      const lines = r.querySelectorAll('[data-figures]');
      expect(lines).toHaveLength(1);
      expect(Array.from(lines[0]!.children).map((c) => (c as HTMLElement).dataset.fig)).toEqual(['busy', 'rate', 'counts', 'cost']);
      expect(r.querySelector('br, p, div')).toBeNull();
      // no icons in the figures: plain numbers
      expect(lines[0]!.querySelector('svg')).toBeNull();
    }
    for (const r of rows) {
      expect(r.getAttribute('aria-label')).not.toMatch(/activit|token/);
      expect(r.textContent).not.toMatch(/activit|token/);
    }
    // the three counts: one plain cell #/#/#, titled and named in full; every figure so
    const front = f.actors.find((a) => a.name === 'front')!;
    const fr = rows.find((r) => r.getAttribute('aria-label')!.startsWith('front:'))!;
    const counts = fr.querySelector<HTMLElement>('[data-fig="counts"]')!;
    expect(counts.textContent).toBe(`${front.modelCalls}/${front.toolCalls}/${front.actions}`);
    const words = `${front.modelCalls} model calls, ${front.toolCalls} tool calls, ${front.actions} actions`;
    expect(counts.title).toBe(words);
    expect(within(fr).getByRole('img', { name: words })).toBe(counts);
    const t = figureTitles(front);
    expect(t.busy).toMatch(/^\d+ (milliseconds|seconds?|minutes?|hours?|days?) busy$/);
    expect(t.rate).toMatch(/^\d+\.\d steps a minute while busy$/);
    expect(t.cost).toMatch(/^spent \$/);
    for (const k of ['busy', 'rate', 'counts', 'cost'] as const) {
      const cell = fr.querySelector<HTMLElement>(`[data-fig="${k}"]`)!;
      expect(cell.title, k).toBe(t[k]);
      expect(cell.getAttribute('aria-label'), k).toBe(t[k]);
    }
    // the total is the sum, and says when only some pages are loaded
    expect(foot.getAttribute('aria-label')).toMatch(/^All actors: busy /);
  });

  it('a busy time in full, for its title', () => {
    expect([busyTitle(0), busyTitle(830), busyTitle(1000), busyTitle(48_000), busyTitle(85_000), busyTitle(2 * 3_600_000 + 60_000), busyTitle(86_400_000)])
      .toEqual(['Not busy on the loaded pages', '830 milliseconds busy', '1 second busy', '48 seconds busy', '1 minute busy', '2 hours busy', '1 day busy']);
    expect(figureTitles({ activities: 1, busyMs: 48_000, steps: 19, modelCalls: 18, toolCalls: 5, actions: 15, cost: 1400 }))
      .toEqual({ busy: '48 seconds busy', rate: '23.8 steps a minute while busy', counts: '18 model calls, 5 tool calls, 15 actions', cost: 'spent $0.0014' });
  });
});

describe('Activity: the marble strip from the activity view', () => {
  it('its marbles are the acts (a reply among them), its waits the activities waiting on a person', () => {
    for (const v of stories()) {
      const lanes = stripLanesOf(v, false);
      const shown = v.activities.filter((a) => shownActivity(a, false));
      const keys = new Set(shown.map((a) => activityKey(a.id)));
      for (const g of lanes.flatMap((l) => l.waits)) expect(keys.has(g.key)).toBe(true);
      const ticks = lanes.flatMap((l) => l.ticks.map((t) => t.key));
      const acts = shown.flatMap((a) => a.acts.map((x) => ({ x, key: actKey(a.id, x.key) }))).filter(({ x }) => shownAct(x, false) && tickKindOf(x));
      expect(ticks.sort()).toEqual(acts.map((t) => t.key).sort());
      for (const k of ticks) expect(keyOf(k)!.act).toBeTypeOf('string');
    }
    expect(stripLanesOf(support(), false).flatMap((l) => l.ticks).some((t) => t.kind === 'reply')).toBe(true);
  });

  it('a turn holding a call for a person waits from the hold, to now', () => {
    const v = support();
    const held = v.activities.find((a) => a.outcome === 'waiting_on_person')!;
    const lane = stripLanesOf(v, false).find((l) => l.name === held.name)!;
    const waits = lane.waits.filter((g) => g.key === activityKey(held.id));
    expect(waits).toHaveLength(1);
    expect(waits[0]!.to).toBe(Date.parse(v.asOf));
  });

  it('an actor ends on the bar where the view says it closed, even at the span\'s very end', () => {
    let atEnd = 0;
    for (const v of stories()) {
      const { end } = stripSpanOf(v);
      for (const l of stripLanesOf(v, false)) {
        const actor = v.actors.find((x) => x.name === l.name)!;
        const closed = v.activities.filter((a) => a.actor === actor.id).flatMap((a) => a.acts).filter((x) => x.kind === 'closed').map((x) => Date.parse(x.at));
        expect(l.closedAt, l.name).toBe(closed.length > 0 ? Math.max(...closed) : undefined);
      }
      // the gap the strip once had: a close at the span's end, inferred from the line ending early, drew no bar
      const last = [...v.activities].reverse().find((a) => a.endedAt !== undefined);
      if (!last) continue;
      const closing: SessionActivityView = {
        ...v,
        activities: v.activities.map((a) => (a.id === last.id ? { ...a, acts: [...a.acts, { ...a.acts[a.acts.length - 1]!, kind: 'closed', at: new Date(end).toISOString() }] } : a)),
      };
      const lane = stripLanesOf(closing, true).find((l) => l.name === last.name);
      if (lane) { expect(lane.closedAt).toBe(end); atEnd += 1; }
    }
    expect(atEnd).toBeGreaterThan(0);
  });

  it('draws the marble strip: a line dashed in the waiting colour while an actor waits on a person, a click on it marking its activity', () => {
    const v = support();
    const { container } = renderView(v);
    const held = v.activities.find((a) => a.outcome === 'waiting_on_person')!;
    const strip = screen.getByRole('region', { name: 'Core sample' });
    expect(within(strip).getByText(/^Core sample · /)).toBeTruthy();
    expect(within(within(strip).getByRole('list', { name: 'Legend' })).getAllByRole('listitem').map((x) => x.textContent)).toEqual(['event', 'needs a person', 'failed', 'waiting', 'closed']);
    expect(container.querySelectorAll('g[class*="marbleAt"]').length).toBeGreaterThan(0);
    const wait = within(strip).getByRole('img', { name: new RegExp(`^${held.name} waiting on a person, .* to now`) });
    expect(wait.querySelector('line[class*="wait"]')).toBeTruthy();
    fireEvent.click(wait);
    expect(new URLSearchParams(window.location.search).get('activity')).toBe(held.id);
    expect(new URLSearchParams(window.location.search).get('act')).toBeNull();
    expect(head(held.id)!.dataset.marked).toBe('true');
  });

  it('a click on a marble selects its act: marks its row and draws the cursor', () => {
    const v = support();
    const { container } = renderView(v);
    const held = v.activities.find((a) => a.outcome === 'waiting_on_person')!;
    const strip = screen.getByRole('region', { name: 'Core sample' });
    expect(container.querySelector('line[class*="cursor"]')).toBeNull();
    fireEvent.click(within(strip).getAllByRole('img', { name: new RegExp(`^${held.name}: (held call at|\\d+ events .*held call at)`) })[0]!);
    const q = new URLSearchParams(window.location.search);
    expect(q.get('activity')).toBe(held.id);
    const at = q.get('act')!;
    expect(held.acts.some((x) => x.key === at)).toBe(true);
    expect(rowK(held.id, at)!.dataset.marked).toBe('true');
    expect(held.acts.find((x) => x.key === at)!.kind).toBe('asked_person');
    expect(container.querySelector('line[class*="cursor"]')).toBeTruthy();
  });
});

describe('Activity: a model or a tool call, from its opened row', () => {
  it('the model call\'s Request and Response: the Ledger\'s panes from its exchange', async () => {
    const v = coding();
    const a = byName(v, 'extender', 2);
    const i = a.acts.findIndex((x) => x.kind === 'said' && x.calls?.includes('ws_push'));
    renderView(v, '?source=mock');
    const detail = open(row(a, i)!);
    fireEvent.click(within(detail).getByRole('button', { name: 'The request and the response' }));
    expect(new URLSearchParams(window.location.search).get('peek')).toBe(peekValueOf(a.id, a.acts[i]!.key));
    const drawer = screen.getByRole('dialog', { name: 'Asked the model' });
    const call = await within(drawer).findByRole('region', { name: 'Model call' });
    expect(await within(within(call).getByRole('group', { name: 'Request' })).findByText(/^The window sent: \d+ items/)).toBeTruthy();
    expect(within(call).getByRole('group', { name: 'Response' }).textContent).toMatch(/Committed as 0206ad3/);
    expect(within(drawer).getByRole('link', { name: 'Open in the Ledger' }).getAttribute('href')).toMatch(/\/ledger\?at=40$/);
  });

  it('a tool call\'s Request and Response: the step\'s read where it holds the call whole', async () => {
    const v = coding();
    const a = byName(v, 'extender', 2);
    const i = a.acts.findIndex((x) => x.kind === 'asked' && x.type === 'shell');
    renderView(v, '?source=mock');
    const detail = open(row(a, i)!);
    fireEvent.click(within(detail).getByRole('button', { name: 'The request and the response' }));
    const drawer = screen.getByRole('dialog', { name: 'Asked' });
    const call = await within(drawer).findByRole('region', { name: 'Tool call' });
    await vi.waitFor(() => expect(within(call).getByRole('group', { name: 'Request' }).textContent).toMatch(/npm test/));
    await vi.waitFor(() => expect(within(call).getByRole('group', { name: 'Response' }).textContent).toMatch(/FAIL src\/slug\.test\.ts/));
  });
});

describe('Activity: on the node', () => {
  it('reads view/activity, the newest page, then the page before by `before_activity` on asking', async () => {
    const ledger = ledgerViewOf(sessionOverviewView());
    const body = storyOf('sess-node', ledger);
    const head0 = { id: 'sess-node', app: 'support', release: '0.1.0', revision: 2, placement: 'store-east', status: 'running', state: 'running' as const, kind: 'live', created_at: ledger.head.opened, elapsed_ms: 1000 };
    const total = { activities: body.activities.length, mechanical: body.activities.filter((a) => a.mechanical).length };
    const newest: WireSessionActivity = { as_of: ledger.asOf, head: head0, labels: [], ...body, activities: body.activities.slice(-4), next: { before_activity: body.activities.at(-4)!.id }, total };
    const older: WireSessionActivity = { as_of: ledger.asOf, head: head0, labels: [], ...body, activities: body.activities.slice(0, -4), total };
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input instanceof Request ? input.url : input);
      urls.push(url);
      return new Response(JSON.stringify(url.includes('before_activity') ? older : newest), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    render(wrap(path('support', 'sess-node', '?source=api'), <Activity app="support" id="sess-node" />));
    await screen.findByRole('region', { name: 'Activities' });
    expect(urls.some((u) => /\/v1\/apps\/support\/sessions\/sess-node\/view\/activity\?limit=50$/.test(u))).toBe(true);
    expect(account().querySelectorAll('tr[data-activity]').length).toBeGreaterThan(0);
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Load earlier activities' })); });
    await screen.findByText('The session began here.');
    expect(urls.some((u) => u.includes(`before_activity=${encodeURIComponent(body.activities.at(-4)!.id)}`))).toBe(true);
    // the children now follow the acts that started them, a level deeper
    const front1 = body.activities.find((a) => a.name === 'front' && a.n === 1)!;
    const triage1 = body.activities.find((a) => a.name === 'triage' && a.n === 1)!;
    const t = head(triage1.id)!;
    expect(t.dataset.depth).toBe('1');
    expect((t.previousElementSibling as HTMLElement).dataset.actIn).toBe(front1.id);
  });
});

describe('Activity: on the node, how old the view is', () => {
  const serve = (asOf: string) => {
    const ledger = ledgerViewOf(sessionOverviewView());
    const body = storyOf('sess-node', ledger);
    const head0 = { id: 'sess-node', app: 'support', release: '0.1.0', revision: 2, placement: 'store-east', status: 'running', state: 'running' as const, kind: 'live', created_at: ledger.head.opened, elapsed_ms: 1000 };
    const total = { activities: body.activities.length, mechanical: body.activities.filter((a) => a.mechanical).length };
    const wire: WireSessionActivity = { as_of: asOf, head: head0, labels: [], ...body, total };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(wire), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    render(wrap(path('support', 'sess-node', '?source=api'), <Activity app="support" id="sess-node" />));
  };
  it('a view built well before the read that returned it says as of when', async () => {
    serve(new Date(Date.now() - 8000).toISOString());
    await screen.findByRole('region', { name: 'Activities' });
    expect(screen.getByText(/^as of \d\d:\d\d:\d\d$/)).toBeTruthy();
  });
  it('a current view says nothing', async () => {
    serve(new Date(Date.now() + 1000).toISOString());
    await screen.findByRole('region', { name: 'Activities' });
    expect(screen.queryByText(/^as of /)).toBeNull();
  });
});

describe('new acts are held until the reader asks for them', () => {
  /** The view as an earlier read held it: without its last activity. */
  const before = (v: SessionActivityView): SessionActivityView => ({ ...v, activities: v.activities.slice(0, -1) });
  const again = (r: ReturnType<typeof render>, v: SessionActivityView) => r.rerender(wrap(`${window.location.pathname}${window.location.search}`, <ActivityBody view={v} />));
  const pill = () => screen.queryByRole('button', { name: /new act|new activit|updated/ });
  const strip = () => screen.getByRole('region', { name: 'Core sample' });
  const band = () => screen.getByRole('group', { name: "Each actor's figures" });
  const actRows = () => Array.from(account().querySelectorAll<HTMLElement>('tr[data-act]')).map((r) => r.dataset.act);
  const follow = () => screen.getByRole('switch', { name: 'Follow' }) as HTMLInputElement;
  const q = () => new URLSearchParams(window.location.search);
  let scrolled: Element[] = [];
  beforeEach(() => {
    scrolled = [];
    Element.prototype.scrollIntoView = function scrollIntoView(this: Element) { scrolled.push(this); };
  });
  afterEach(() => { delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView; });
  const lastTr = () => Array.from(account().querySelectorAll('tr')).at(-1)!;

  it('a refresh with newer acts leaves the rows, the marble strip and the figures as they were and shows the count; a second changes the count only', () => {
    const v = support();
    const last = v.activities.at(-1)!;
    const r = renderView(before(v));
    const rows = actRows();
    const marbles = strip().innerHTML;
    const figures = band().textContent;
    expect(pill()).toBeNull();
    again(r, { ...v, activities: [...before(v).activities, { ...last, acts: last.acts.slice(0, 1) }] });
    expect(actRows()).toEqual(rows);
    expect(strip().innerHTML).toBe(marbles);
    expect(band().textContent).toBe(figures);
    expect(pill()!.textContent).toBe('1 new act');
    again(r, v);
    expect(actRows()).toEqual(rows);
    expect(strip().innerHTML).toBe(marbles);
    expect(pill()!.textContent).toBe(last.acts.length === 1 ? '1 new act' : `${last.acts.length} new acts`);
    expect(pill()!.closest('[role="status"]')!.getAttribute('aria-live')).toBe('polite');
    expect(scrolled).toHaveLength(0);
  });

  it('an activity the snapshot holds that changes (an outcome arriving) is held, and counted', () => {
    const v = support();
    const a = v.activities[0]!;
    const r = renderView(v);
    const header = head(a.id)!.textContent;
    again(r, { ...v, activities: v.activities.map((x) => (x.id === a.id ? { ...x, outcome: 'failed' as const } : x)) });
    expect(head(a.id)!.textContent).toBe(header);
    expect(pill()!.textContent).toBe('1 activity updated');
  });

  it('clicking the count applies the rows, the strip and the figures at once, scrolls to the newest and clears it', () => {
    const v = support();
    const r = renderView(before(v));
    again(r, v);
    const marbles = strip().innerHTML;
    fireEvent.click(pill()!);
    expect(head(v.activities.at(-1)!.id)).toBeTruthy();
    expect(strip().innerHTML).not.toBe(marbles);
    expect(pill()).toBeNull();
    expect(scrolled.at(-1)).toBe(lastTr());
    expect(q().get('follow')).toBeNull();
  });

  it('a filter and a deep link past the snapshot show current data', () => {
    const v = support();
    const last = v.activities.at(-1)!;
    const r = renderView(before(v));
    again(r, v);
    fireEvent.click(screen.getByRole('switch', { name: /Show mechanics/ }));
    expect(head(last.id)).toBeTruthy();
    expect(pill()).toBeNull();
    r.unmount();
    const r2 = renderView(before(v));
    again(r2, v);
    window.history.replaceState(null, '', `${window.location.pathname}?activity=${encodeURIComponent(last.id)}`);
    again(r2, v);
    expect(head(last.id)!.dataset.marked).toBe('true');
  });

  it('Follow: off by default; on, a refresh is drawn at once and the last row is pinned to the foot', () => {
    const v = support();
    const r = renderView(before(v));
    expect(follow().checked).toBe(false);
    fireEvent.click(follow());
    expect(q().get('follow')).toBe('on');
    again(r, v);
    expect(head(v.activities.at(-1)!.id)).toBeTruthy();
    expect(pill()).toBeNull();
    expect(scrolled.at(-1)).toBe(lastTr());
  });

  it('Follow: brings the newest act into view, which is not the last row when a child nested under its parent is newest', () => {
    const v = support();
    const { nested } = treeOf(v);
    const child = v.activities.find((a) => nested.has(a.id) && a.acts.length > 0)!;
    const far = '2099-01-01T00:00:00.000Z';
    const moved = { ...v, activities: v.activities.map((a) => (a.id === child.id ? { ...a, acts: a.acts.map((x, i) => (i === a.acts.length - 1 ? { ...x, at: far } : x)) } : a)) };
    renderView(moved, '?follow=on');
    const idx = child.acts.length - 1;
    const want = row(child, idx)!;
    expect(want).toBeTruthy();
    expect(want).not.toBe(lastTr());
    expect(scrolled.at(-1)).toBe(want);
  });

  it('Follow: a scroll away from the end turns it off and the next refresh is held; turning it on applies what is held', () => {
    const v = support();
    const r = renderView(before(before(v)), '?follow=on');
    again(r, before(v));
    // the end is the newest act's row, the one Follow pinned (the last row only when it is the newest)
    const tr = scrolled.at(-1) as HTMLElement;
    tr.getBoundingClientRect = () => ({ bottom: window.innerHeight + 500 } as DOMRect);
    fireEvent.scroll(window);
    expect(q().get('follow')).toBeNull();
    expect(follow().checked).toBe(false);
    const rows = actRows();
    again(r, v);
    expect(actRows()).toEqual(rows);
    expect(pill()).toBeTruthy();
    fireEvent.click(follow());
    expect(head(v.activities.at(-1)!.id)).toBeTruthy();
    expect(pill()).toBeNull();
  });

  it('Follow: any click in the account turns it off, the newest row\'s too, and a marble\'s', () => {
    const v = support();
    renderView(v, '?follow=on');
    const rows = account().querySelectorAll<HTMLElement>('tr[data-act]');
    fireEvent.click(within(cell(rows[rows.length - 1]!, 'action')).getByRole('button'));
    expect(q().get('follow')).toBeNull();
    fireEvent.click(follow());
    expect(q().get('follow')).toBe('on');
    fireEvent.click(strip().querySelector('g[class*="marbleAt"]')!);
    expect(q().get('follow')).toBeNull();
  });
});

describe('the Activity: the time column and the day', () => {
  const DAY = 24 * 3600 * 1000;
  const back = (iso: string, days: number) => new Date(Date.parse(iso) - days * DAY).toISOString();
  /** The view with every activity and act two days before its asOf, bar the last activity's, which is one day before. */
  const earlier = (v: SessionActivityView): SessionActivityView => ({
    ...v,
    activities: v.activities.map((a, i) => {
      const d = i === v.activities.length - 1 ? 1 : 2;
      return { ...a, startedAt: back(a.startedAt, d), acts: a.acts.map((x) => ({ ...x, at: back(x.at, d) })) };
    }),
  });

  it('every Time cell is the clock alone with the full date in its title; the day is a row where it changes', () => {
    const v = earlier(support());
    renderView(v);
    for (const c of Array.from(table().querySelectorAll<HTMLElement>('tbody tr[data-act] td:first-child time, tbody tr[data-activity] td:first-child time'))) {
      expect(c.textContent).toMatch(/^\d\d:\d\d:\d\d$/);
      expect(c.getAttribute('title')).toMatch(/^\d{4}-\d\d-\d\d /);
    }
    const days = Array.from(table().querySelectorAll<HTMLElement>('tr[data-day]'));
    expect(days.length).toBeGreaterThanOrEqual(1);
    expect(table().querySelector('tbody tr')).toBe(days[0]);
    expect(days.every((d) => /^[A-Z][a-z]{2} \d{1,2}$/.test(d.textContent!))).toBe(true);
    expect(new Set(days.map((d) => d.textContent)).size).toBe(days.length);
  });

  it('with every row on the view\'s day, no day row is drawn', () => {
    renderView(support());
    expect(table().querySelector('tr[data-day]')).toBeNull();
  });
});

describe('the Activity: a view that is not live', () => {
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

describe('an act is named by its served key, never by its index (S22)', () => {
  /** The view as a later read holds it: an act inserted before the first, so every index in the activity moved by one. */
  const NEW_KEY = '0.9';
  function inserted(v: SessionActivityView, id: string): SessionActivityView {
    return {
      ...v,
      activities: v.activities.map((a) => {
        if (a.id !== id) return a;
        const first = a.acts[0]!;
        return { ...a, acts: [{ ...first, key: NEW_KEY, lead: { ...first.lead, verb: 'Noticed' } }, ...a.acts] };
      }),
    };
  }
  const pick = (v: SessionActivityView) => {
    const a = byName(v, 'translator');
    const x = a.acts.find((y) => (y.kind === 'called' || y.kind === 'asked') && shownAct(y, false)) ?? a.acts[2]!;
    return { a, x };
  };
  const again = (r: ReturnType<typeof render>, v: SessionActivityView) => r.rerender(wrap(`${window.location.pathname}${window.location.search}`, <ActivityBody view={v} />));

  it('the stories serve keys that are unique in the session and do not come from the index', () => {
    for (const v of stories()) {
      const keys = v.activities.flatMap((a) => a.acts.map((x) => x.key));
      expect(keys.every((k) => k !== '')).toBe(true);
      expect(new Set(keys).size).toBe(keys.length);
    }
    const first = team().activities[0]!;
    // a key made from the ledger step, so a later read that adds an act before it leaves it alone
    expect(first.acts.map((x) => x.key)).not.toEqual(first.acts.map((_, i) => String(i)));
  });

  it('a link to an act opens the same act when an act is inserted before it in a later read', () => {
    const v = team();
    const { a, x } = pick(v);
    const link = `?activity=${encodeURIComponent(a.id)}&act=${encodeURIComponent(x.key)}`;
    const first = renderView(v, link);
    const words = rowK(a.id, x.key)!.getAttribute('aria-label');
    expect(rowK(a.id, x.key)!.dataset.marked).toBe('true');
    first.unmount();
    renderView(inserted(v, a.id), link);
    const marked = account().querySelectorAll<HTMLElement>('tr[data-marked]');
    expect(marked).toHaveLength(1);
    expect(marked[0]!.dataset.act).toBe(x.key);
    expect(marked[0]!.getAttribute('aria-label')).toBe(words);
  });

  it('the link an act writes holds its key, encoded, and an index there is an unknown key: the activity, no act selected', () => {
    const v = team();
    const { a, x } = pick(v);
    const r = renderView(v, `?activity=${encodeURIComponent(a.id)}`);
    const opened = open(rowK(a.id, x.key)!);
    const href = within(opened).getByRole('link', { name: 'A link to this act' }).getAttribute('href')!;
    expect(new URL(href, 'http://x').searchParams.get('act')).toBe(x.key);
    expect(href).toContain(`&act=${encodeURIComponent(x.key)}`);
    r.unmount();
    renderView(v, `?activity=${encodeURIComponent(a.id)}&act=1`);
    expect(account().querySelectorAll('[data-marked]')).toHaveLength(0);
    expect(head(a.id)).not.toBeNull();
  });

  it('an opened drawer stays on its act across a read that inserts an act before it', () => {
    const v = team();
    const { a, x } = pick(v);
    const r = renderView(v, `?activity=${encodeURIComponent(a.id)}&peek=${encodeURIComponent(peekValueOf(a.id, x.key))}`);
    const title = () => screen.getByRole('dialog').textContent;
    const before = title();
    expect(before).toContain(a.name);
    again(r, inserted(v, a.id));
    fireEvent.click(screen.getByRole('button', { name: /new act/ }));
    expect(rowK(a.id, NEW_KEY)).not.toBeNull();
    expect(title()).toBe(before);
  });

  it('the opened acts survive such a read: the same row is open, no other', () => {
    const v = team();
    const { a, x } = pick(v);
    const r = renderView(v, `?acts=${encodeURIComponent(refOf(a.id, x.key))}`);
    expect(rowK(a.id, x.key)!.dataset.open).toBe('true');
    again(r, inserted(v, a.id));
    fireEvent.click(screen.getByRole('button', { name: /new act/ }));
    expect(rowK(a.id, NEW_KEY)).not.toBeNull();
    const openRows = Array.from(account().querySelectorAll<HTMLElement>('tr[data-open]'));
    expect(openRows.map((y) => y.dataset.act)).toEqual([x.key]);
    // and the toggle writes keys, not indexes
    fireEvent.click(within(cell(rowK(a.id, NEW_KEY)!, 'action')).getByRole('button'));
    expect(parseOpenActs(new URLSearchParams(window.location.search).get('acts'))).toEqual([
      { activity: a.id, key: x.key }, { activity: a.id, key: NEW_KEY },
    ]);
  });

  it('the count of new acts counts keys the shown view lacks: an act inserted mid-list is one, an act changed in place is none', () => {
    const v = team();
    const { a } = pick(v);
    const mid = { ...v, activities: v.activities.map((y) => (y.id === a.id ? { ...y, acts: [...y.acts.slice(0, 2), { ...y.acts[1]!, key: NEW_KEY }, ...y.acts.slice(2)] } : y)) };
    expect(activityNewer(v, mid)).toBe('1 new act');
    const changed = { ...v, activities: v.activities.map((y) => (y.id === a.id ? { ...y, acts: y.acts.map((z, i) => (i === 1 ? { ...z, kind: 'replied' as const, lead: { ...z.lead, verb: 'Replied' } } : z)) } : y)) };
    expect(activityNewer(v, changed)).toBe('1 activity updated');
    // the same acts in another order are not new
    const moved = { ...v, activities: v.activities.map((y) => (y.id === a.id ? { ...y, acts: [...y.acts].reverse() } : y)) };
    expect(activityNewer(v, moved)?.includes('new')).not.toBe(true);
    expect(activityNewer(v, v)).toBeUndefined();
  });

  it('the pill says what is new and what shown changed, as the Ledger\'s does: new only, updated only, both, a resent unchanged activity neither', () => {
    const v = team();
    const [a, b] = v.activities.filter((y) => y.acts.length > 1);
    const withNew = (y: typeof a) => ({ ...y!, acts: [...y!.acts, { ...y!.acts[1]!, key: NEW_KEY }] });
    const changedAct = (y: typeof a) => ({ ...y!, acts: y!.acts.map((z, i) => (i === 1 ? { ...z, kind: 'replied' as const, lead: { ...z.lead, verb: 'Replied' } } : z)) });
    const put = (...ys: NonNullable<typeof a>[]) => ({ ...v, activities: v.activities.map((y) => ys.find((z) => z.id === y.id) ?? y) });
    expect(activityNewer(v, put(withNew(a!)))).toBe('1 new act');
    expect(activityNewer(v, put(changedAct(a!)))).toBe('1 activity updated');
    expect(activityNewer(v, put(withNew(a!), changedAct(b!)))).toBe('1 new act, 1 updated');
    // the held call answered: new acts and the activity's own outcome changed, in the one activity
    expect(activityNewer(v, put({ ...withNew(a!), outcome: a!.outcome === 'done' ? 'failed' : 'done', endedAt: '2099-01-01T00:00:00Z' }))).toBe('1 new act, 1 updated');
    // an activity sent again, unchanged, is neither
    expect(activityNewer(v, put(JSON.parse(JSON.stringify(a))))).toBeUndefined();
    expect(activityNewer(v, put(JSON.parse(JSON.stringify(a)), withNew(b!)))).toBe('1 new act');
  });

  it('a row carries the activity and the key as two attributes, and Follow finds the newest act\'s row by them', () => {
    const v = team();
    const a = byName(v, 'translator');
    renderView(v);
    for (const x of a.acts.filter((y) => shownAct(y, false))) {
      const r = rowK(a.id, x.key)!;
      expect(r.dataset.actIn).toBe(a.id);
      expect(r.dataset.act).toBe(x.key);
    }
    const rows = Array.from(account().querySelectorAll<HTMLElement>('tr'));
    const newest = newestActRow(rows, v.activities)!;
    const drawn = v.activities.flatMap((y) => y.acts.map((x) => ({ y, x }))).filter(({ y, x }) => rowK(y.id, x.key));
    const latest = drawn.reduce((m, c) => (c.x.at >= m.x.at ? c : m));
    expect(newest.dataset.act).toBe(latest.x.key);
    expect(newest.dataset.actIn).toBe(latest.y.id);
  });
});

describe('Activity on the node follows by forward reads (S17, the follow\'s signal)', () => {
  // the served forward body: the table's activity (sent again, unchanged here) and the scout's (new, three acts)
  const W = afterActivityJson as unknown as WireSessionActivity;
  const { app, id } = W.head;
  const newestW: WireSessionActivity = { ...W, activities: W.activities.slice(0, 1), newer: { after: 50, state: 'S0' } };
  const forwardW: WireSessionActivity = { ...W, newer: { after: 62, state: 'S1' } };
  function node() {
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input instanceof Request ? input.url : input);
      urls.push(url);
      if (url.includes('/ledger?follow=true')) {
        const body = new ReadableStream<Uint8Array>({ start(c) { init?.signal?.addEventListener('abort', () => { try { c.error(new DOMException('aborted', 'AbortError')); } catch { /* closed */ } }); } });
        return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      return new Response(JSON.stringify(url.includes('after=50') ? forwardW : newestW), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    return urls;
  }
  const pill = () => screen.queryByRole('button', { name: /new act|new activit|updated/ });
  const actRows = () => Array.from(account().querySelectorAll<HTMLElement>('tr[data-act]')).map((r) => r.dataset.act);

  it('with Follow off, the forward read waits behind the pill: the new activity\'s acts counted, the one sent again unchanged not', async () => {
    const urls = node();
    render(wrap(path(app, id, '?source=api&mechanics=1'), <Activity app={app} id={id} />));
    await screen.findByRole('region', { name: 'Activities' });
    await vi.waitFor(() => expect(pill()?.textContent).toBe('3 new acts'));
    expect(urls.some((u) => u.endsWith(`/view/activity?limit=50&after=50&state=S0`))).toBe(true);
    expect(urls.filter((u) => u.includes('/ledger?follow=true'))).toHaveLength(1);
    const before = actRows();
    expect(before).not.toContain('53');
    await act(async () => { fireEvent.click(pill()!); });
    expect(actRows()).toEqual(expect.arrayContaining([...before, '53', '53.1', '54']));
  });

  it('with Follow on, it is drawn at once', async () => {
    node();
    render(wrap(path(app, id, '?source=api&mechanics=1&follow=on'), <Activity app={app} id={id} />));
    await screen.findByRole('region', { name: 'Activities' });
    await vi.waitFor(() => expect(actRows()).toContain('54'));
    expect(pill()).toBeNull();
  });
});
