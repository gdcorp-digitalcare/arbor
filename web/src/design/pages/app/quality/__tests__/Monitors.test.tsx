// Monitors and the monitor as an operator meets them on the mock: the week's
// totals and the evals no monitor runs; a row per monitor with its policy as
// a sentence, graded of matched, clipped, due, spend and the On/Off verb; the
// monitor's four parts, its evals this week, its days, its due list and its
// grades, its one verb and the recipe with its current values.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import type { ReactNode } from 'react';
import { AppMonitors, changeWords } from '../Monitors';
import { AppMonitor, dueWords } from '../Monitor';
import { resetLiveQualityMock } from '../../../../data/mock/quality';
import { resetLiveAppMocks } from '../../../../data/mock/app';

function renderAt(path: string, el: ReactNode) {
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}>{el}</Router></QueryClientProvider>);
}

beforeEach(() => { resetLiveQualityMock(); resetLiveAppMocks(); });
afterEach(() => vi.restoreAllMocks());

describe('Monitors', () => {
  it('the head, the week\'s totals, the evals no monitor runs (each a link)', async () => {
    renderAt('/apps/support/quality/monitors?source=mock', <AppMonitors name="support" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality · Monitors');
    const totals = screen.getByRole('group', { name: 'This week' });
    expect(within(totals).getByText('Spend this week')).toBeTruthy();
    expect(within(totals).getByText('Due now').nextElementSibling!.textContent).toBe('9');
    const line = screen.getByText(/evals are run by no monitor that is on/);
    expect(within(line).getAllByRole('link').map((a) => a.textContent)).toEqual(['budget-wrap', 'refund-dispute']);
  });

  it('a row per monitor in the view\'s order: name and state, the policy as a sentence, its week; off greyed', async () => {
    renderAt('/apps/support/quality/monitors?source=mock', <AppMonitors name="support" />);
    const table = await screen.findByRole('table', { name: 'Monitors' });
    const rows = within(table).getAllByRole('row').slice(1);
    expect(rows.map((r) => within(r).getAllByRole('link')[0]!.textContent)).toEqual(['live-sample', 'every-lookup', 'closing', 'partners-watch']);
    expect(within(rows[0]!).getByText('grades triage-handoff and first-reply on sessions through latest, 1 in 10, up to 3 an hour, 24h after the match, or at close')).toBeTruthy();
    expect(within(rows[0]!).getByText(/^on \d days?$/)).toBeTruthy();
    expect(within(rows[1]!).getByText('free')).toBeTruthy();
    expect(rows[3]!.getAttribute('data-off')).toBe('true');
    expect(within(rows[3]!).getByText('Off')).toBeTruthy();
  });

  it('On/Off per row logs the route it would call', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt('/apps/support/quality/monitors?source=mock', <AppMonitors name="support" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Turn off live-sample' }));
    fireEvent.click(screen.getByRole('button', { name: 'Turn on partners-watch' }));
    expect(log.mock.calls.map((c) => c[0])).toEqual(['[console] turn the monitor off → quality.monitor.off', '[console] turn the monitor on → quality.monitor.on']);
    expect(log.mock.calls[0]![1]).toEqual({ app: 'support', monitor: 'live-sample' });
  });

  it('a change in words', () => {
    expect(changeWords(135, 100)).toBe('up 35% on last week');
    expect(changeWords(50, 100)).toBe('down 50% on last week');
    expect(changeWords(10, 0)).toBe('new this week');
  });
});

describe('the monitor', () => {
  it('the head with its one verb, the policy in a sentence and in four parts', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt('/apps/support/quality/monitors/live-sample?source=mock', <AppMonitor name="support" id="live-sample" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'live-sample' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality · Monitor');
    fireEvent.click(within(within(header).getByRole('group', { name: 'Monitor actions' })).getByRole('button', { name: 'Turn off' }));
    expect(log.mock.calls[0]![0]).toBe('[console] turn the monitor off → quality.monitor.off');
    const parts = screen.getByRole('heading', { name: 'The policy, in four parts' }).parentElement!;
    expect(Array.from(parts.querySelectorAll('dt'), (d) => d.textContent)).toEqual(['Which sessions', 'How many', 'Which evals', 'When']);
    expect(within(parts).getByText('24h after the match, or at close')).toBeTruthy();
  });

  it('its evals this week, its days (7, then 30), its due list soonest first, its grades, the recipe', async () => {
    renderAt('/apps/support/quality/monitors/live-sample?source=mock', <AppMonitor name="support" id="live-sample" />);
    const evals = (await screen.findByRole('heading', { name: 'Its evals this week' })).parentElement!;
    expect(within(evals).getAllByRole('link').map((a) => a.textContent)).toEqual(['triage-handoff', 'first-reply']);
    expect(screen.getByRole('img', { name: 'graded, clipped and due by day over 7 days' })).toBeTruthy();
    fireEvent.click(screen.getByRole('radio', { name: '30 days' }));
    expect(screen.getByRole('img', { name: 'graded, clipped and due by day over 13 days' })).toBeTruthy();
    expect(screen.getByText('13 days: the monitor is that old.')).toBeTruthy();
    expect(screen.getByText('6 waiting')).toBeTruthy();
    expect(screen.getAllByText(/^matched at \d\d:\d\d$/).length).toBe(6);
    const grades = screen.getByRole('table', { name: "live-sample's recent grades" });
    expect(within(grades).getAllByRole('row').length).toBe(13);
    expect(screen.getByText('arbor quality monitor set live-sample --app support --sample 0.1 --ceiling 3 --trigger after:24h --evals triage-handoff,first-reply')).toBeTruthy();
  });

  it('an on-match monitor has nothing due; the reasons in words', async () => {
    renderAt('/apps/support/quality/monitors/every-lookup?source=mock', <AppMonitor name="support" id="every-lookup" />);
    expect(await screen.findByText(/Nothing waits: this monitor grades as soon as a match is made/)).toBeTruthy();
    const s = { id: 'x', label: 'x' };
    expect(dueWords({ session: s, eval: 'e', reason: { kind: 'at_close' } })).toBe('waits for the session to close');
    expect(dueWords({ session: s, eval: 'e', reason: { kind: 'quiet', since: new Date(2026, 10, 7, 15, 24).toISOString() } })).toBe('quiet since 15:24');
  });
});
