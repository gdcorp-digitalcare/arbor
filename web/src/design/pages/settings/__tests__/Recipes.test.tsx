// The environment Settings' Recipes section as an admin meets it, on the mock
// (data/mock/plane.ts) and the API source (admin-recipes.json, captured from
// the node): the rows with their state, scopes, client and last put; the
// callback line (the public URL before the path where known, else the path
// and what goes before it); Edit and Add open the drawer form, which refuses a
// literal client secret and puts the record; Delete asks first; Register
// beside an mcp recipe with no registration, its refusal's reason shown.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import recipesJson from '../../../data/api/__fixtures__/admin-recipes.json';
import { Route } from 'wouter';
import { EnvRecipes, callbackLine, paramsOf, recipeRefusals } from '../Recipes';
import { EnvSettings } from '../../environment/Settings';
import { planeWrites } from '../../../data/plane';
import { MOCK_PUBLIC_URL, resetPlaneMock } from '../../../data/mock/plane';
import { SESSION } from '../../../story/pages/session-fixture';
import { CALLBACK_PATH } from '../../../data/planeViews';

/** The list's own rows (a row holds lists of its own: its scopes). */
const rowsOf = (list: HTMLElement) => Array.from(list.querySelectorAll<HTMLElement>(':scope > li'));

function renderAt(search: string) {
  const { hook, searchHook } = memoryLocation({ path: `/settings${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><EnvRecipes asOf={SESSION.now.toISOString()} /></Router>
    </QueryClientProvider>,
  );
}

const rowOf = (name: string) => document.querySelector<HTMLElement>(`[data-recipe="${name}"]`)!;

describe('Recipes on the mock', () => {
  beforeEach(() => {
    resetPlaneMock();
    vi.spyOn(console, 'info').mockImplementation(() => {});
  });
  afterEach(() => vi.restoreAllMocks());

  it('a row a recipe: name, kind, state, scopes, client, last put; the callback line with the public URL', async () => {
    renderAt('?source=mock');
    const list = await screen.findByRole('list', { name: 'Recipes' });
    expect(rowsOf(list).map((li) => li.getAttribute('data-recipe'))).toEqual(['atlassian', 'atlassian-mcp', 'github', 'google']);
    expect(within(rowOf('atlassian')).getByText('Shipped template')).toBeTruthy();
    expect(within(rowOf('atlassian')).getByText('no client')).toBeTruthy();
    expect(within(rowOf('github')).getByText('Ready')).toBeTruthy();
    expect(within(rowOf('github')).getByText('secret:github-client')).toBeTruthy();
    expect(within(rowOf('github')).getByText('Iv1.8a61f9b3a7aba766')).toBeTruthy();
    expect(within(within(rowOf('github')).getByLabelText('Scopes')).getAllByText(/./).map((t) => t.textContent)).toEqual(['repo', 'read:user']);
    expect(screen.getByText(MOCK_PUBLIC_URL + CALLBACK_PATH)).toBeTruthy();
    // Register only beside the mcp recipe the node has not registered with
    expect(within(rowOf('atlassian-mcp')).getByRole('button', { name: 'Register' })).toBeTruthy();
    expect(within(rowOf('github')).queryByRole('button', { name: 'Register' })).toBeNull();
  });

  it('Register: a client id is optional; the registration fills the client', async () => {
    const register = vi.spyOn(planeWrites.mock, 'registerRecipe');
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Recipes' });
    fireEvent.click(within(rowOf('atlassian-mcp')).getByRole('button', { name: 'Register' }));
    const form = within(rowOf('atlassian-mcp')).getByRole('form', { name: 'Register atlassian-mcp' });
    fireEvent.click(within(form).getByRole('button', { name: 'Register' }));
    await waitFor(() => expect(within(rowOf('atlassian-mcp')).getByText('mock-atlassian-mcp')).toBeTruthy());
    expect(register).toHaveBeenCalledWith('atlassian-mcp', undefined);
  });

  it('a refused registration shows its reason (503 unavailable.connection_recipe)', async () => {
    vi.spyOn(planeWrites.mock, 'registerRecipe').mockRejectedValue(Object.assign(new Error('x'), { reason: 'the server publishes no registration endpoint: register a client by hand and give its id' }));
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Recipes' });
    fireEvent.click(within(rowOf('atlassian-mcp')).getByRole('button', { name: 'Register' }));
    fireEvent.click(within(within(rowOf('atlassian-mcp')).getByRole('form')).getByRole('button', { name: 'Register' }));
    expect((await within(rowOf('atlassian-mcp')).findByRole('alert')).textContent).toBe('the server publishes no registration endpoint: register a client by hand and give its id');
  });

  it('Edit opens the drawer form with the recipe; a literal client secret is refused; a reference puts it', async () => {
    const put = vi.spyOn(planeWrites.mock, 'putRecipe');
    renderAt('?source=mock&peek=recipe:atlassian');
    const dialog = await screen.findByRole('dialog', { name: 'Edit atlassian' });
    const secret = within(dialog).getByPlaceholderText('secret:github-client');
    const submit = within(dialog).getByRole('button', { name: 'Put the recipe' }) as HTMLButtonElement;
    fireEvent.change(secret, { target: { value: 'a-literal-secret' } });
    expect(within(dialog).getByText('a reference, never the secret: secret:<name> or ${NAME}')).toBeTruthy();
    expect(submit.disabled).toBe(true);
    fireEvent.change(secret, { target: { value: 'secret:atlassian-client' } });
    expect(submit.disabled).toBe(false);
    fireEvent.click(submit);
    await waitFor(() => expect(put).toHaveBeenCalled());
    const [name, body] = put.mock.calls[0]!;
    expect(name).toBe('atlassian');
    expect(body).toMatchObject({ kind: 'oauth2', authorizeUrl: 'https://auth.atlassian.com/authorize', clientSecret: 'secret:atlassian-client', authorizeParams: { audience: 'api.atlassian.com', prompt: 'consent' } });
    expect(body).not.toHaveProperty('shipped');
  });

  it('Delete asks first, then the recipe is gone', async () => {
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Recipes' });
    fireEvent.click(within(rowOf('google')).getByRole('button', { name: 'Delete' }));
    fireEvent.click(within(within(rowOf('google')).getByRole('group', { name: /^Delete google\?/ })).getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(document.querySelector('[data-recipe="google"]')).toBeNull());
  });
});

describe('Recipes on the environment\'s Settings', () => {
  beforeEach(() => resetPlaneMock());

  it('the Connections tab on the environment\'s Settings: its intro, the recipes counted by name, the callback URL prominent and this environment\'s', async () => {
    const { hook, searchHook } = memoryLocation({ path: '/settings?source=mock&tab=connections' });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}><Route path="/:page"><EnvSettings /></Route></Router></QueryClientProvider>);
    await screen.findByRole('list', { name: 'Recipes' });
    expect(screen.getByRole('tab', { selected: true }).textContent).toBe('Connections');
    expect(screen.getByText(/^A connection recipe tells Arbor how an outside service/)).toBeTruthy();
    expect(screen.getByText(/^\d+ recipes?$/)).toBeTruthy();
    const callback = screen.getByRole('group', { name: 'Callback URL' });
    expect(within(callback).getByText(/this environment's own callback address/)).toBeTruthy();
  });
});

describe('Recipes on the API source', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('the node\'s templates; the callback line is the path, the public URL said to go before it', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify(recipesJson), { status: 200, headers: { 'Content-Type': 'application/json' } })));
    renderAt('?source=api');
    const list = await screen.findByRole('list', { name: 'Recipes' });
    expect(rowsOf(list)).toHaveLength(5);
    expect(screen.getByText(/put the node's public address \(its --public-url\) before it/)).toBeTruthy();
  });
});

describe('the recipe words', () => {
  it('the callback with and without a public URL', () => {
    expect(callbackLine({ path: '/p', url: 'https://a.example/p' })).toEqual({ line: 'https://a.example/p' });
    expect(callbackLine({ path: '/p' }).note).toMatch(/public URL/);
  });

  it('authorize parameters as key=value', () => {
    expect(paramsOf('audience=api.example prompt=consent junk')).toEqual({ audience: 'api.example', prompt: 'consent' });
  });

  it('a put\'s refusals: the name, a literal secret, an mcp recipe with no server', () => {
    expect(recipeRefusals('Bad Name', { kind: 'oauth2', scopes: [] })).toHaveProperty('name');
    expect(recipeRefusals('ok', { kind: 'oauth2', scopes: [], clientSecret: 'shh' })).toHaveProperty('clientSecret');
    expect(recipeRefusals('ok', { kind: 'mcp', scopes: [] })).toHaveProperty('url');
    expect(recipeRefusals('ok', { kind: 'oauth2', scopes: [], clientSecret: '${X}' })).toEqual({});
  });
});
