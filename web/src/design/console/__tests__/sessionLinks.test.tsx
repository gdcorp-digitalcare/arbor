// A session is its app's: its console address is /apps/{app}/sessions/{id}, as
// its routes on the node are /v1/apps/{app}/sessions/{id}/… (docs/console-handoff.md
// "A session's routes are under its app"). Every link to a session, from every
// kind of row that makes one, carries the app it came from; none is the old
// /sessions/{id}, which is no page.
import { beforeEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import Console from '../Console';
import { resetLiveEnvMock } from '../../data/mock/env';
import { MOCK_CODING_SESSION } from '../../data/mock/ledgerCoding';
import { href, routes } from '../paths';

function renderAt(path: string) {
  const sep = path.includes('?') ? '&' : '?';
  const { hook, searchHook } = memoryLocation({ path: `${path}${sep}source=mock` });
  window.history.replaceState(null, '', `${path}${sep}source=mock`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}><Console /></Router></QueryClientProvider>);
}

/** Every href on the page that names one session (a session's page or a page under it), not an app's list of them. */
const sessionHrefs = () =>
  Array.from(document.querySelectorAll('a[href]'))
    .map((a) => a.getAttribute('href')!)
    .filter((h) => /\/sessions\/[^/?]+/.test(h));

async function linksOn(path: string): Promise<string[]> {
  renderAt(path);
  let found: string[] = [];
  await waitFor(() => {
    found = sessionHrefs();
    expect(found.length).toBeGreaterThan(0);
  }, { timeout: 8000 });
  return found;
}

describe('the session addresses', () => {
  it('every session path builder puts the session under its app', () => {
    expect(routes.session('support', 's1')).toBe('/apps/support/sessions/s1');
    expect(routes.sessionPage('support', 's1', 'chat')).toBe('/apps/support/sessions/s1/chat');
    expect(routes.actor('support', 's1', 'front')).toBe('/apps/support/sessions/s1/topology/actors/front');
    expect(routes.step('support', 's1', 4)).toBe('/apps/support/sessions/s1/ledger?step=4');
    expect(routes.turn('support', 's1', 'front', 2)).toBe('/apps/support/sessions/s1/ledger/turns/front/2');
    expect(routes.ledgerAt('support', 's1', 4)).toBe('/apps/support/sessions/s1/ledger?at=4');
    expect(routes.activity('support', 's1', { activity: 'a:1', act: '812.2' })).toBe('/apps/support/sessions/s1/activity?activity=a%3A1&act=812.2');
    expect(routes.activity('support', 's1', { activity: 'a:1', act: 'grade:x/y' })).toBe('/apps/support/sessions/s1/activity?activity=a%3A1&act=grade%3Ax%2Fy');
    expect(routes.sessionGrade('support', 's1', 'g1')).toBe('/apps/support/sessions/s1/quality?peek=grade%3Ag1');
    // an app or a session id with a slash in it stays one segment
    expect(routes.session('a/b', 'c/d')).toBe('/apps/a%2Fb/sessions/c%2Fd');
  });
});

describe('a session link carries the app of the row it was built from', () => {
  beforeEach(() => resetLiveEnvMock());

  it.each([
    ['the app Operations (its sessions card, its Needs me)', '/apps/support/operations'],
    ['the app\'s Sessions (its rows)', '/apps/support/sessions'],
    ['the app\'s Spend (the dearest sessions)', '/apps/support/spend'],
    ['an eval (its grades)', '/apps/support/quality/evals/order-lookup'],
    ['a monitor (its due grades)', '/apps/support/quality/monitors/live-sample'],
    ['the probes', '/apps/support/quality/probes'],
    ['the environment\'s Apps drawer (the app\'s Needs me)', '/apps?peek=app:support'],
  ])('%s', async (_what, path) => {
    const found = await linksOn(path);
    for (const h of found) expect(h.startsWith(href('/apps/support/sessions/'))).toBe(true);
  });

  it('the Sessions page\'s drawer: Open page is the session under its app', async () => {
    renderAt('/apps/support/sessions');
    let row: string | undefined;
    await waitFor(() => {
      row = sessionHrefs()[0];
      expect(row).toBeDefined();
    }, { timeout: 8000 });
    const id = decodeURIComponent(/\/sessions\/([^/?]+)/.exec(row!)![1]!);
    cleanup();
    renderAt(`/apps/support/sessions?peek=${encodeURIComponent(`session:${id}`)}`);
    const open = await screen.findByRole('link', { name: 'Open page' }, { timeout: 8000 });
    expect(open.getAttribute('href')).toBe(href(routes.session('support', id)));
  });

  it('a session\'s own pages link within its app: the rail, the crumbs and the page\'s links (the mock\'s coding session is code-fixer\'s)', async () => {
    const found = await linksOn(`/apps/code-fixer/sessions/${MOCK_CODING_SESSION}/activity`);
    for (const h of found) expect(h.startsWith(href(`/apps/code-fixer/sessions/${MOCK_CODING_SESSION}`))).toBe(true);
    // the app's own pages are a crumb above it
    expect(Array.from(document.querySelectorAll('a[href]')).map((a) => a.getAttribute('href'))).toContain(href('/apps/code-fixer/sessions'));
  });

  it('no link anywhere is a session\'s old address', async () => {
    for (const path of ['/apps/support/operations', '/apps/support/sessions', `/apps/support/sessions/${MOCK_CODING_SESSION}`]) {
      cleanup();
      const found = await linksOn(path);
      expect(found.filter((h) => h.startsWith(href('/sessions/')))).toEqual([]);
    }
  });
});
