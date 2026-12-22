// A held call's prompt keeps its line breaks wherever it is drawn
// (docs/console-handoff.md, "a push's approval says what the push carries":
// the prompt of a `ws_push` approval is several lines of plain text). Where a
// person decides (the answer drawer) it shows whole, breaks and indents kept,
// long paths wrapping; in a list row that opens the drawer it shows its first
// line; a row with no drawer shows it whole with its breaks kept; a one-
// sentence prompt reads as it always did. jsdom has no layout, so these
// assert on the text and on the class that sets `white-space` (the kit's
// design test holds the CSS modules to tokens; the class is read here from
// the rule itself).
import { beforeEach, describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { OverviewBody } from '../Overview';
import { ActorBody } from '../Actor';
import { ActivityBody } from '../Activity';
import { NeedsList } from '../../app/Operations';
import { promptHead } from '../HeldVerbs';
import { resetLiveMocks, sessionOverviewView } from '../../../data/mock/session';
import { ledgerViewOf, resetLedgerMocks } from '../../../data/mock/ledger';
import { actorViewOf } from '../../../data/mock/topology';
import { activityViewOf } from '../../../data/mock/activity';
import { codingLedger, MOCK_CODING_SESSION } from '../../../data/mock/ledgerCoding';
import { appOverviewView, resetLiveAppMocks } from '../../../data/mock/app';
import type { NeedsMeItem, SessionOverviewView } from '../../../data/views';
import type { AppNeedsMeItem } from '../../../data/appViews';

/** The five-line prompt of a push's approval, as the task gives it. */
const FIVE = 'Push branch a1 (3f2c9d1) of workspace w to repo r\ncompared with origin/main\nPROTECTED\n  .github/workflows/ci.yml\nadded\n  src/a.ts';
/** The handoff entry's example prompt. */
const HANDOFF = "push branch arbor/0b5c9e2a/repo at 7c41d09e2b3a of workspace repo to repository app (https://github.com/acme/app.git)\nit sends the branch's commits since the commit the workspace opened at (1db3dff31bdb)\nPROTECTED, 1 path the workspace's tools refuse to write (check these first):\n  added .github/workflows/x.yml (protected)\nadded, 1 path:\n  new.txt\nchanged, 1 path:\n  calc.go\ndeleted, 1 path:\n  old.txt\nthis approves further pushes of this branch for the session: they are not asked about or shown again";
const SENTENCE = 'push the branch of workspace repo to its repository';

const css = (file: string): string => readFileSync(decodeURIComponent(new URL(file, import.meta.url).href.replace(/^file:\/\//, '')), 'utf8');
/** The break-keeping classes of the places' CSS modules (`.prompt`, the drawer's `.promptWhole`): the rule that sets `white-space: pre-wrap`. */
const KEEPS = /(^|_)prompt(Whole)?(_|$)/;
const keepsBreaks = (el: Element) => KEEPS.test(el.className);

beforeEach(() => {
  try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ }
  resetLiveMocks(); resetLedgerMocks(); resetLiveAppMocks();
});

const mount = (path: string, child: React.ReactNode) => {
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}>{child}</Router></QueryClientProvider>);
};

/** The element that holds the text whole (a text node's parent, matched on its content with its breaks). */
const holding = (root: HTMLElement, text: string) => {
  const hit = Array.from(root.querySelectorAll<HTMLElement>('*')).filter((e) => e.children.length === 0 && e.textContent === text);
  expect(hit).toHaveLength(1);
  return hit[0]!;
};
const ancestorKeeping = (el: HTMLElement) => {
  for (let e: HTMLElement | null = el; e; e = e.parentElement) if (keepsBreaks(e)) return e;
  return undefined;
};

describe('the CSS modules that draw a prompt keep its breaks', () => {
  it('each sets white-space: pre-wrap on its prompt class and wraps long paths', () => {
    for (const f of ['../Overview.module.css', '../../app/Operations.module.css', '../Actor.module.css']) {
      expect(css(f), f).toMatch(/\.prompt \{[^}]*white-space: pre-wrap;[^}]*overflow-wrap: anywhere/);
    }
    expect(css('../Overview.module.css')).toMatch(/\.promptWhole \{[^}]*white-space: pre-wrap;[^}]*overflow-wrap: anywhere/);
  });
});

describe('promptHead', () => {
  it('is the first line; a one-sentence prompt is its own', () => {
    expect(promptHead(FIVE)).toBe('Push branch a1 (3f2c9d1) of workspace w to repo r');
    expect(promptHead(HANDOFF).startsWith('push branch arbor/0b5c9e2a/repo at 7c41d09e2b3a')).toBe(true);
    expect(promptHead(SENTENCE)).toBe(SENTENCE);
    expect(promptHead('')).toBe('');
  });
});

describe('the session Overview', () => {
  const withPrompt = (prompt: string, over: Partial<Extract<NeedsMeItem, { kind: 'held' }>> = {}): { view: SessionOverviewView; call: Extract<NeedsMeItem, { kind: 'held' }> } => {
    const base = sessionOverviewView();
    let call: Extract<NeedsMeItem, { kind: 'held' }> | undefined;
    const needsMe = base.needsMe.map((n) => {
      if (n.kind !== 'held' || call) return n;
      call = { ...n, prompt, mayAnswer: true, reason: 'approval', ...over };
      return call;
    });
    return { view: { ...base, needsMe }, call: call! };
  };
  const row = (call: string) => within(screen.getByRole('region', { name: 'Needs me' })).getByText(call).closest('li')!;

  it('a row that can be answered shows the first line, in the class that keeps breaks', () => {
    const { view, call } = withPrompt(FIVE);
    mount(`/apps/${view.head.app}/sessions/${view.head.id}`, <OverviewBody view={view} />);
    const first = within(row(call.call)).getByText(promptHead(FIVE));
    expect(first.textContent).toBe('Push branch a1 (3f2c9d1) of workspace w to repo r');
    expect(ancestorKeeping(first)).toBeTruthy();
    expect(row(call.call).textContent).not.toContain('PROTECTED');
  });

  it('a row nobody here may answer shows the whole prompt, its breaks kept', () => {
    const { view, call } = withPrompt(HANDOFF, { mayAnswer: false });
    mount(`/apps/${view.head.app}/sessions/${view.head.id}`, <OverviewBody view={view} />);
    const whole = holding(row(call.call), HANDOFF);
    expect(ancestorKeeping(whole)).toBeTruthy();
  });

  it('the answer drawer shows the prompt whole, its breaks and indents kept, never cut', () => {
    for (const prompt of [FIVE, HANDOFF]) {
      const { view, call } = withPrompt(prompt);
      const r = mount(`/apps/${view.head.app}/sessions/${view.head.id}?peek=call:${call.callId}`, <OverviewBody view={view} />);
      const drawer = screen.getByRole('dialog');
      const whole = holding(drawer, prompt);
      expect(whole.textContent).toBe(prompt);
      expect(ancestorKeeping(whole)).toBeTruthy();
      expect(within(drawer).getByText('It asks')).toBeTruthy();
      r.unmount();
    }
  });

  it('a one-sentence prompt reads as before: in the row and in the drawer', () => {
    const { view, call } = withPrompt(SENTENCE);
    mount(`/apps/${view.head.app}/sessions/${view.head.id}?peek=call:${call.callId}`, <OverviewBody view={view} />);
    expect(within(row(call.call)).getByText(SENTENCE)).toBeTruthy();
    expect(holding(screen.getByRole('dialog'), SENTENCE)).toBeTruthy();
  });
});

describe('the app Overview\'s needs list (and the Apps drawer, which draws it)', () => {
  const items = (prompt: string, mayAnswer: boolean): AppNeedsMeItem[] => {
    const held = appOverviewView('support').needsMe.find((n) => n.kind === 'held')!;
    return [{ ...held, prompt, mayAnswer, reason: 'approval' } as AppNeedsMeItem];
  };
  const draw = (list: AppNeedsMeItem[]) => mount('/apps/support', <NeedsList app="support" items={list} now={appOverviewView('support').asOf} />);

  it('an answerable row shows the first line (the session\'s drawer has the rest), in the break-keeping class', () => {
    draw(items(FIVE, true));
    const first = screen.getByText(promptHead(FIVE));
    expect(ancestorKeeping(first)).toBeTruthy();
    expect(screen.queryByText(/PROTECTED/)).toBeNull();
  });

  it('a row nobody here may answer shows the whole prompt with its breaks kept', () => {
    draw(items(FIVE, false));
    expect(ancestorKeeping(holding(document.body, FIVE))).toBeTruthy();
  });

  it('a one-sentence prompt is as before', () => {
    draw(items(SENTENCE, true));
    expect(screen.getByText(SENTENCE)).toBeTruthy();
  });
});

describe('the actor page\'s needs me', () => {
  const overview = () => sessionOverviewView();
  const viewWith = (prompt: string) => {
    const v = actorViewOf(overview(), ledgerViewOf(overview()), 'lookup-order')!;
    return { ...v, needs: (v.needs ?? []).map((n) => (n.kind === 'held' ? { ...n, prompt } : n)) };
  };

  it('has no drawer in the row, so it shows the whole prompt, its breaks kept; a sentence is as before', () => {
    const v = viewWith(FIVE);
    mount(`/apps/${v.head.app}/sessions/${v.head.id}/topology/actors/${v.actor.name}`, <ActorBody view={v} />);
    expect(ancestorKeeping(holding(document.body, FIVE))).toBeTruthy();
    document.body.innerHTML = '';
    const w = viewWith(SENTENCE);
    mount(`/apps/${w.head.app}/sessions/${w.head.id}/topology/actors/${w.actor.name}`, <ActorBody view={w} />);
    expect(screen.getAllByText(SENTENCE).length).toBeGreaterThan(0);
  });
});

describe('the Activity\'s needs a person block', () => {
  const coding = () => activityViewOf(MOCK_CODING_SESSION, codingLedger(MOCK_CODING_SESSION, sessionOverviewView(MOCK_CODING_SESSION)), {}, 1000);
  const withPrompt = (prompt: string) => {
    const v = coding();
    return { ...v, activities: v.activities.map((a) => ({ ...a, acts: a.acts.map((x) => (x.needs ? { ...x, needs: { ...x.needs, prompt, promptBy: 'node' as const } } : x)) })) };
  };

  it('links to the Overview for the answer, so it shows the first line; a sentence is as before', () => {
    const v = withPrompt(FIVE);
    mount(`/apps/${v.head.app}/sessions/${v.head.id}/activity`, <ActivityBody view={v} />);
    const block = screen.getAllByRole('region', { name: 'Needs a person' })[0]!;
    expect(block.textContent).toContain(promptHead(FIVE));
    expect(block.textContent).not.toContain('PROTECTED');
    expect(within(block).getByRole('link', { name: 'Answer it on the Overview' })).toBeTruthy();
    document.body.innerHTML = '';
    const w = withPrompt(SENTENCE);
    mount(`/apps/${w.head.app}/sessions/${w.head.id}/activity`, <ActivityBody view={w} />);
    expect(screen.getAllByRole('region', { name: 'Needs a person' })[0]!.textContent).toContain(SENTENCE);
  });
});
