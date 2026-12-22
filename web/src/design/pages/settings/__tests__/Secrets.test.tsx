// The Secrets section as an admin meets it, on the mock (data/mock/plane.ts)
// and the API source (admin-secrets-env.json and admin-secrets-care.json,
// captured from the node): the records at the scope (and under it, an app's),
// never a value; Put takes the value in a password field, checks the name
// against the plane's pattern and clears the value after; Rotate in the row's
// place, cleared after; Delete asks first; the environment's on its Settings
// in its Secrets tab, the app's on its Settings.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Route, Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import envJson from '../../../data/api/__fixtures__/admin-secrets-env.json';
import careJson from '../../../data/api/__fixtures__/admin-secrets-care.json';
import { SecretsSection, putRefusal } from '../Secrets';
import { EnvSettings } from '../../environment/Settings';
import { planeWrites } from '../../../data/plane';
import { resetPlaneMock } from '../../../data/mock/plane';
import { SESSION } from '../../../story/pages/session-fixture';

function renderAt(search: string, scope: string, under: boolean) {
  const { hook, searchHook } = memoryLocation({ path: `/settings${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><SecretsSection scope={scope} under={under} asOf={SESSION.now.toISOString()} /></Router>
    </QueryClientProvider>,
  );
}

const rowOf = (key: string) => document.querySelector<HTMLElement>(`[data-secret="${key}"]`)!;

describe('Secrets on the mock', () => {
  beforeEach(() => {
    resetPlaneMock();
    vi.spyOn(console, 'info').mockImplementation(() => {});
  });
  afterEach(() => vi.restoreAllMocks());

  it('the environment\'s: its records, the reference each is named by, the rotation and the previous version still readable', async () => {
    renderAt('?source=mock', 'env', false);
    const list = await screen.findByRole('list', { name: 'Secrets' });
    expect(within(list).getAllByRole('listitem').map((li) => li.getAttribute('data-secret'))).toEqual(['env/CF_AIG_TOKEN', 'env/github-client']);
    const r = within(rowOf('env/CF_AIG_TOKEN'));
    expect(r.getByText('secret:CF_AIG_TOKEN')).toBeTruthy();
    expect(r.getByText('version 3')).toBeTruthy();
    expect(rowOf('env/CF_AIG_TOKEN').textContent).toMatch(/version 2 readable until/);
    expect(rowOf('env/CF_AIG_TOKEN').textContent).toMatch(/rotated .+ by richard/);
    expect(screen.getByText('at env · values are never shown')).toBeTruthy();
  });

  it('an app\'s and under it: a record below the app names its scope', async () => {
    renderAt('?source=mock', 'app/support', true);
    await screen.findByRole('list', { name: 'Secrets' });
    expect(within(rowOf('app/support/participant/ana/notes-token')).getByText('app/support/participant/ana')).toBeTruthy();
    expect(document.querySelector('[data-secret^="env/"]')).toBeNull();
  });

  it('Put: the name\'s pattern, the value a password field cleared after; the record appears', async () => {
    const put = vi.spyOn(planeWrites.mock, 'putSecret');
    renderAt('?source=mock', 'env', false);
    await screen.findByRole('list', { name: 'Secrets' });
    const form = screen.getByRole('form', { name: 'Put a secret' });
    const name = within(form).getByPlaceholderText('carrier-api-key');
    const value = within(form).getByPlaceholderText('never shown again') as HTMLInputElement;
    expect(value.type).toBe('password');
    const submit = within(form).getByRole('button', { name: 'Put' }) as HTMLButtonElement;
    fireEvent.change(name, { target: { value: 'bad name!' } });
    expect(within(form).getByText('letters, digits, _ . and -')).toBeTruthy();
    fireEvent.change(name, { target: { value: 'ORDERS_KEY' } });
    expect(submit.disabled).toBe(true);
    fireEvent.change(value, { target: { value: 'hunter2' } });
    expect(submit.disabled).toBe(false);
    fireEvent.click(submit);
    await waitFor(() => expect(rowOf('env/ORDERS_KEY')).toBeTruthy());
    expect(put).toHaveBeenCalledWith('env', 'ORDERS_KEY', 'hunter2');
    expect(value.value).toBe('');
    expect(document.body.textContent).not.toContain('hunter2');
  });

  it('Rotate in the row\'s place: a password field, cleared after; the version moves', async () => {
    const rotate = vi.spyOn(planeWrites.mock, 'rotateSecret');
    renderAt('?source=mock', 'env', false);
    await screen.findByRole('list', { name: 'Secrets' });
    fireEvent.click(within(rowOf('env/github-client')).getByRole('button', { name: 'Rotate' }));
    const form = within(rowOf('env/github-client')).getByRole('form', { name: 'Rotate github-client' });
    const field = within(form).getByLabelText('The new value of github-client') as HTMLInputElement;
    expect(field.type).toBe('password');
    fireEvent.change(field, { target: { value: 'next-one' } });
    fireEvent.click(within(form).getByRole('button', { name: 'Rotate' }));
    await waitFor(() => expect(within(rowOf('env/github-client')).getByText('version 2')).toBeTruthy());
    expect(rotate).toHaveBeenCalledWith('env', 'github-client', 'next-one');
    expect(document.body.textContent).not.toContain('next-one');
  });

  it('Delete asks first, then the record is gone', async () => {
    renderAt('?source=mock', 'env', false);
    await screen.findByRole('list', { name: 'Secrets' });
    fireEvent.click(within(rowOf('env/github-client')).getByRole('button', { name: 'Delete' }));
    fireEvent.click(within(within(rowOf('env/github-client')).getByRole('group', { name: /^Delete github-client\?/ })).getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(document.querySelector('[data-secret="env/github-client"]')).toBeNull());
  });

  it('on the environment\'s Settings, its own tab after Access, counted by name', async () => {
    const { hook, searchHook } = memoryLocation({ path: '/settings?source=mock&tab=secrets' });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}><Route path="/:page"><EnvSettings /></Route></Router></QueryClientProvider>);
    await screen.findByRole('list', { name: 'Secrets' });
    const tabs = screen.getAllByRole('tab').map((t) => t.textContent);
    expect(tabs.findIndex((t) => t?.startsWith('Secrets'))).toBe(tabs.findIndex((t) => t?.startsWith('Access')) + 1);
    expect(screen.getByRole('tab', { selected: true }).textContent).toBe('Secrets');
    expect(screen.getByText(/^\d+ secrets?$/)).toBeTruthy();
  });
});

describe('Secrets on the API source', () => {
  afterEach(() => vi.unstubAllGlobals());

  const answer = (body: unknown, seen: string[]) => vi.fn(async (input: RequestInfo | URL) => {
    seen.push(String(input));
    return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
  });

  it('the environment\'s scope alone', async () => {
    const seen: string[] = [];
    vi.stubGlobal('fetch', answer(envJson, seen));
    renderAt('?source=api', 'env', false);
    await screen.findByRole('list', { name: 'Secrets' });
    const u = new URL(seen[0]!, 'http://x');
    expect([u.pathname, u.searchParams.get('scope'), u.searchParams.has('under')]).toEqual(['/v1/admin/secrets', 'env', false]);
    expect(rowOf('env/CONSOLE_FIXTURE')).toBeTruthy();
  });

  it('an app\'s and under it', async () => {
    const seen: string[] = [];
    vi.stubGlobal('fetch', answer(careJson, seen));
    renderAt('?source=api', 'app/care', true);
    await screen.findByRole('list', { name: 'Secrets' });
    const u = new URL(seen[0]!, 'http://x');
    expect([u.searchParams.get('scope'), u.searchParams.get('under')]).toEqual(['app/care', '1']);
    expect(rowOf('app/care/participant/ana/notes-token')).toBeTruthy();
  });

  it('a put goes to the scope\'s path with the value, and the refusal shows', async () => {
    const calls: { url: string; method?: string; body?: string }[] = [];
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), method: init?.method, body: typeof init?.body === 'string' ? init.body : undefined });
      if (init?.method === 'PUT') return new Response(JSON.stringify({ code: 'req.invalid', reason: 'a secret\'s name is …', details: [], retryable: false }), { status: 400, headers: { 'Content-Type': 'application/json' } });
      return new Response(JSON.stringify(careJson), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }));
    renderAt('?source=api', 'app/care', true);
    await screen.findByRole('list', { name: 'Secrets' });
    const form = screen.getByRole('form', { name: 'Put a secret' });
    fireEvent.change(within(form).getByPlaceholderText('carrier-api-key'), { target: { value: 'k1' } });
    fireEvent.change(within(form).getByPlaceholderText('never shown again'), { target: { value: 'v1' } });
    fireEvent.click(within(form).getByRole('button', { name: 'Put' }));
    expect((await within(form).findByRole('alert')).textContent).toBe('a secret\'s name is …');
    const put = calls.find((c) => c.method === 'PUT')!;
    expect(new URL(put.url, 'http://x').pathname.split('/')).toEqual(['', 'v1', 'admin', 'secrets', 'app', 'care', 'k1']);
    expect(JSON.parse(put.body!)).toEqual({ value: 'v1' });
    expect((within(form).getByPlaceholderText('never shown again') as HTMLInputElement).value).toBe('');
  });
});

describe('a put\'s refusals', () => {
  it('the name, the scope, the value', () => {
    expect(putRefusal('env', 'env', false, '', 'v')).toBe('name it');
    expect(putRefusal('env', 'env', false, '-x', 'v')).toMatch(/letters/);
    expect(putRefusal('app/x', 'env', false, 'n', 'v')).toBe('the scope is env');
    expect(putRefusal('app/a/partition/p', 'app/a', true, 'n', 'v')).toBeUndefined();
    expect(putRefusal('app/b', 'app/a', true, 'n', 'v')).toMatch(/or one under it/);
    expect(putRefusal('env', 'env', false, 'n', '')).toBe('give its value');
  });
});
