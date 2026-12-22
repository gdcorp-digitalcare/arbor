// The console's frame: each environment page titled by itself (not by the
// environment); the breadcrumb's first crumb the environment (its colour, name
// and health, the one place the name shows), every list page a crumb of its
// own so there is a way back (owner review 2026-11-10); the refresh indicator
// at every level.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import Console from '../Console';
import { resetLiveAppMocks } from '../../data/mock/app';
import { resetLiveEnvMock } from '../../data/mock/env';
import { href } from '../paths';

function renderAt(path: string) {
  const { hook, searchHook } = memoryLocation({ path: `${path}?source=mock` });
  window.history.replaceState(null, '', `${path}?source=mock`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}><Console /></Router></QueryClientProvider>);
}

describe('the environment level', () => {
  beforeEach(() => resetLiveEnvMock());

  it.each([
    ['/', 'Environment'],
    ['/apps', 'Apps'],
    ['/spend', 'Spend'],
    ['/nodes', 'Nodes'],
    ['/settings', 'Settings'],
  ])('%s is titled by its page, %s; the environment is the breadcrumb\'s first crumb', async (path, title) => {
    renderAt(path);
    expect(await screen.findByRole('heading', { level: 1, name: title }, { timeout: 4000 })).toBeTruthy();
    expect(screen.queryByRole('heading', { level: 1, name: 'local' })).toBeNull();
    const bar = screen.getAllByRole('banner')[0]!;
    const trail = within(bar).getByRole('navigation', { name: 'Where you are' });
    const crumbs = trail.querySelectorAll<HTMLElement>('ol > li');
    expect(crumbs[0]!.textContent).toMatch(/local/);
    expect(crumbs[0]!.querySelector('[data-colour]')).not.toBeNull();
    // the name once: no chip beside the trail (the narrow bar's way up is the same crumb, shown only in its place)
    expect(bar.querySelector('[title^="Environment: "]')).toBeNull();
    expect(await within(trail.querySelector<HTMLElement>('ol > li')!).findByText('Healthy')).toBeTruthy();
    if (title !== 'Environment') expect(crumbs[1]!.textContent).toBe(title);
    // the refresh indicator, a button in the bar
    expect(await within(bar).findByRole('button', { name: /^(Updated|Reading).*Read again now$/ })).toBeTruthy();
  });
});

describe('the trail below the environment', () => {
  beforeEach(() => resetLiveEnvMock());

  const crumbsOf = async () => {
    const trail = within(screen.getAllByRole('banner')[0]!).getByRole('navigation', { name: 'Where you are' });
    // the environment's crumb says "Environment" to assistive tech only
    return Array.from(trail.querySelectorAll('ol > li')).map((li) => ({ text: (li.textContent ?? '').replace(/^Environment /, ''), href: li.querySelector('a')?.getAttribute('href') ?? null }));
  };

  it('an app\'s page: local › Apps › support › Deployments, each a link but the last', async () => {
    renderAt('/apps/support/deployments');
    await screen.findByRole('heading', { level: 1, name: 'support' }, { timeout: 4000 });
    const c = await crumbsOf();
    expect(c.map((x) => x.text)).toEqual(['local', 'Apps', 'support', 'Deployments']);
    expect(c.map((x) => x.href)).toEqual([href('/'), href('/apps'), href('/apps/support'), null]);
  });

  it('a revision under Revisions continues the trail', async () => {
    renderAt('/apps/support/revisions/r2');
    await screen.findByRole('heading', { level: 1 }, { timeout: 4000 });
    const c = await crumbsOf();
    expect(c.map((x) => x.text)).toEqual(['local', 'Apps', 'support', 'Revisions', 'r2']);
    expect(c[3]!.href).toBe(href('/apps/support/revisions'));
  });

  it('a session: local › Apps › support › Sessions › the session, its Ledger after it', async () => {
    renderAt('/apps/support/sessions/0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00/ledger');
    const bar = screen.getAllByRole('banner')[0]!;
    await within(bar).findByText('Sessions', {}, { timeout: 4000 });
    const c = await crumbsOf();
    expect(c.slice(0, 4).map((x) => x.text)).toEqual(['local', 'Apps', 'support', 'Sessions']);
    expect(c[3]!.href).toBe(href('/apps/support/sessions'));
    expect(c[c.length - 1]!.text).toBe('Ledger');
    expect(c[c.length - 2]!.href).toBe(href('/apps/support/sessions/0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00'));
  });

  it('the narrow trail is the way up, named: ‹ Deployments\'s parent is support', async () => {
    renderAt('/apps/support/deployments');
    await screen.findByRole('heading', { level: 1, name: 'support' }, { timeout: 4000 });
    const up = within(screen.getAllByRole('banner')[0]!).getByRole('link', { name: 'Up to support' });
    expect(up.getAttribute('href')).toBe(href('/apps/support'));
    expect(up.textContent).toBe('support');
  });
});

describe('a path no page answers', () => {
  beforeEach(() => resetLiveEnvMock());

  // a session's old address (before its routes moved under its app) is no page: no redirect, no alias
  it.each(['/sessions', '/next/apps', '/next', '/bogus', '/apps/support/bogus', '/sessions/s1', '/sessions/s1/ledger', '/sessions/0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00/topology/actors/front', '/sessions/s1/bogus', '/apps/support/sessions/s1/bogus', '/apps/support/revisions/r2/bogus'])(
    '%s is the not-found page, with the way back to the Overview and the Apps',
    async (path) => {
      renderAt(path);
      const page = await screen.findByRole('region', { name: 'Page not found' });
      expect(screen.queryByText('Not built yet')).toBeNull();
      expect(within(page).getByRole('link', { name: 'Overview' }).getAttribute('href')).toBe(href('/'));
      expect(within(page).getByRole('link', { name: 'Apps' }).getAttribute('href')).toBe(href('/apps'));
    },
  );

  it('the Overview is at the base, and also at /overview', async () => {
    expect(href('/')).toBe('/ui/');
    renderAt('/overview');
    expect(await screen.findByRole('heading', { level: 1, name: 'Environment' }, { timeout: 4000 })).toBeTruthy();
  });
});

describe('the app level\'s shell: the rail\'s count and the thin operations bar', () => {
  // The app's mock is live: stepped on by the wall clock, each event rolling whether a fourth call comes to be held
  // (mock/app.ts). The count here is the mock's three as first read, so each test starts the mock afresh and its
  // dice never roll the fourth, however long the run takes.
  beforeEach(() => { resetLiveEnvMock(); resetLiveAppMocks(); vi.spyOn(Math, 'random').mockReturnValue(0.99); });
  afterEach(() => { vi.restoreAllMocks(); });

  /** The rail's entry by its label (the bar's own link says "Operations →"). */
  const railEntry = (name: string) => within(screen.getByRole('navigation', { name: 'App navigation' })).getByRole('link', { name: new RegExp(`^${name}`) });
  /** The thin bar, found by the way it names Operations (the rail's entry does not carry the arrow). */
  const bar = () => screen.queryByText('Operations →');

  it('the rail counts what needs the reader on its Operations entry, on every app page, and links carry no variant', async () => {
    renderAt('/apps/support/operations');
    await screen.findByRole('heading', { level: 1, name: 'Operations' }, { timeout: 4000 });
    const entry = await screen.findByRole('link', { name: /^Operations\s*3$/ }, { timeout: 4000 });
    expect(entry.getAttribute('href')).toBe(href('/apps/support/operations'));
    expect(railEntry('Overview').getAttribute('href')).toBe(href('/apps/support'));
    for (const a of within(screen.getByRole('navigation', { name: 'App navigation' })).getAllByRole('link')) expect(a.getAttribute('href')).not.toMatch(/variant/);
  });

  it('the Overview has its own bar under its band, so the shell draws none above it', async () => {
    renderAt('/apps/support');
    await screen.findByRole('region', { name: 'Introduction' }, { timeout: 4000 });
    expect(await screen.findAllByText('Operations →')).toHaveLength(1);
    // the one bar is the Overview's, inside the page, not the shell's above it
    const page = screen.getByRole('region', { name: 'Introduction' }).parentElement!.parentElement!;
    expect(page.contains(bar())).toBe(true);
  });

  it('Operations draws no bar: it is the page the bar links to', async () => {
    renderAt('/apps/support/operations');
    await screen.findByRole('heading', { level: 1, name: 'Operations' }, { timeout: 4000 });
    await screen.findByRole('link', { name: /^Operations\s*3$/ }, { timeout: 4000 });
    expect(bar()).toBeNull();
  });

  it.each(['sessions', 'deployments', 'revisions', 'spend', 'settings'])('%s has the thin bar above its page, a link to Operations', async (page) => {
    renderAt(`/apps/support/${page}`);
    const text = await screen.findByText('Operations →', {}, { timeout: 4000 });
    const link = text.closest('a')!;
    expect(link.getAttribute('href')).toBe(href('/apps/support/operations'));
    expect(link.textContent).toContain('3 need you');
  });
});
