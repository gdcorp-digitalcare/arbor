// Signing in: the bar's "you" is who the node takes this browser for (its me,
// through the client); on a development node (me.dev) it opens the sign-in
// drawer, and a refused page offers the same drawer; a pasted token is shown
// to the node first and stored only when it is taken, then every read is made
// again; Sign out forgets it. On a node that says it is not a development node
// there is no drawer at all: the chip is a name, the refused page says the
// sign-in is the deployment's. The token is never in the page's text or
// markup, an address or the console.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import Console from '../Console';
import { resetLiveEnvMock } from '../../data/mock/env';
import { getToken, setToken } from '../../../infra/token';
import { MINT_COMMAND, PRINT_COMMAND } from '../SignIn';
import { captureConsole, isPath, refusal, stubNode, type Seen } from './signIn.helpers';

const GOOD = 'tok_good_5f2a9c';
const BAD = 'tok_bad_77e1d0';

let location: ReturnType<typeof memoryLocation>;
function renderAt(path: string) {
  location = memoryLocation({ path, record: true });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={location.hook} searchHook={location.searchHook}><Console /></Router></QueryClientProvider>);
}

/**
 * A node that knows one token (and, when `loopback`, signs in a caller with
 * none; when `anonymous`, answers a caller with none as the anonymous
 * audience); every view refused to anyone else. A development node unless
 * `dev` is false.
 */
function node({ loopback = false, anonymous = false, dev = true, signIn }: { loopback?: boolean; anonymous?: boolean; dev?: boolean; signIn?: string } = {}): Seen[] {
  const mode = dev ? { dev: true } : {};
  return stubNode((req) => {
    // the public read, as a node with an outside issuer answers it
    if (signIn && isPath(req, 'v1', 'capabilities')) {
      return { status: 200, body: { capabilities: {}, auth: { chain: ['oidc', 'jwt'], tiers: ['enterprise'], audiences: ['employee'], issuer: 'https://id.example.test/t/1', sign_in: { url: signIn } } } };
    }
    if (isPath(req, 'v1', 'me')) {
      if (req.authorization === `Bearer ${GOOD}`) return { status: 200, body: { subject: 'pat', audience: 'employee', scopes: ['admin:read', 'sessions:read_all'], ...mode } };
      if (!req.authorization && loopback) return { status: 200, body: { subject: 'local', audience: 'employee', scopes: ['admin:write'], ...mode } };
      if (!req.authorization && anonymous) return { status: 200, body: { subject: 'anonymous', audience: 'anonymous', scopes: ['sessions:create', 'sessions:read', 'sessions:write'], ...mode } };
      return refusal(401, 'auth.unauthenticated', 'the token is not valid');
    }
    return refusal(401, 'auth.unauthenticated', 'a token is required');
  });
}

const bar = () => screen.getAllByRole('banner')[0]!;
let consoleText: () => string;

/** The token is nowhere a person or a log could see it. */
function expectNowhere(token: string, seen: Seen[] = []) {
  expect(document.body.innerHTML).not.toContain(token);
  expect(document.body.textContent ?? '').not.toContain(token);
  expect(window.location.href).not.toContain(token);
  expect(location.history?.join(' ') ?? '').not.toContain(token);
  for (const r of seen) expect(r.url).not.toContain(token);
  expect(consoleText()).not.toContain(token);
}

beforeEach(() => {
  resetLiveEnvMock();
  setToken('');
  consoleText = captureConsole();
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  setToken('');
});

describe('who am I', () => {
  it('on the mock source the bar is the fixture, and its drawer lists the scopes', async () => {
    renderAt('/?source=mock');
    fireEvent.click(await within(bar()).findByRole('button', { name: 'Signed in as employee local: act as someone, sign in or out' }));
    const dialog = await screen.findByRole('dialog', { name: 'Sign in' });
    expect(within(dialog).getByRole('list', { name: 'Scopes' }).textContent).toContain('admin:write');
    expect(within(dialog).getByText(/kit's example caller/)).toBeTruthy();
  });

  it('a loopback caller with no token is who the node says, and the drawer says no token is held', async () => {
    const seen = node({ loopback: true });
    renderAt('/?source=api&peek=sign-in');
    expect(await within(bar()).findByRole('button', { name: 'Signed in as employee local: act as someone, sign in or out' })).toBeTruthy();
    const dialog = screen.getByRole('dialog', { name: 'Sign in' });
    expect(await within(dialog).findByText('none: the node signed you in')).toBeTruthy();
    expect(seen.filter((r) => isPath(r, 'v1', 'me')).every((r) => r.authorization === null)).toBe(true);
    // no Sign out where there is nothing to forget
    expect(within(dialog).queryByRole('button', { name: 'Sign out' })).toBeNull();
  });
});

describe('signing in', () => {
  it('a refused page offers sign-in; a saved token is checked, stored, and identity and the views are read again', async () => {
    const seen = node();
    renderAt('/?source=api');
    expect(await within(bar()).findByRole('button', { name: 'Not signed in: sign in' })).toBeTruthy();
    const alert = (await screen.findAllByRole('alert'))[0]!;
    expect(within(alert).getByText(/This browser holds no token/)).toBeTruthy();
    expect(within(alert).queryByText(/arbor\.token/)).toBeNull();
    fireEvent.click(within(alert).getByRole('button', { name: 'Sign in' }));

    const dialog = await screen.findByRole('dialog', { name: 'Sign in' });
    // where a token comes from: the real commands, to copy
    const codes = Array.from(dialog.querySelectorAll('code')).map((c) => c.textContent);
    expect(codes).toEqual(expect.arrayContaining([MINT_COMMAND, PRINT_COMMAND]));
    const field = within(dialog).getByLabelText('Token') as HTMLInputElement;
    expect(field.type).toBe('password');
    const viewsBefore = seen.filter((r) => !isPath(r, 'v1', 'me')).length;
    const meBefore = seen.filter((r) => isPath(r, 'v1', 'me')).length;

    fireEvent.change(field, { target: { value: ` ${GOOD} ` } });
    expectNowhere(GOOD, seen);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(getToken()).toBe(GOOD));
    expect(await within(bar()).findByRole('button', { name: 'Signed in as employee pat: act as someone, sign in or out' })).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Sign in' })).toBeNull());
    // identity read again with the token, and the views too
    expect(seen.filter((r) => isPath(r, 'v1', 'me')).length).toBeGreaterThan(meBefore);
    expect(seen.filter((r) => isPath(r, 'v1', 'me')).some((r) => r.authorization === `Bearer ${GOOD}`)).toBe(true);
    await waitFor(() => expect(seen.filter((r) => !isPath(r, 'v1', 'me')).length).toBeGreaterThan(viewsBefore));
    expect(seen.filter((r) => !isPath(r, 'v1', 'me')).at(-1)!.authorization).toBe(`Bearer ${GOOD}`);
    expectNowhere(GOOD, seen);
  });

  it('a token the node refuses is not stored, and the drawer says why', async () => {
    const seen = node();
    renderAt('/?source=api&peek=sign-in');
    const dialog = await screen.findByRole('dialog', { name: 'Sign in' });
    fireEvent.change(within(dialog).getByLabelText('Token'), { target: { value: BAD } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
    expect(await within(dialog).findByText('The node did not take this token: the token is not valid')).toBeTruthy();
    expect(getToken()).toBe('');
    expectNowhere(BAD, seen);
  });

  it('Sign out asks, then clears the token and reads who you are again', async () => {
    setToken(GOOD);
    const seen = node();
    renderAt('/?source=api&peek=sign-in');
    expect(await within(bar()).findByRole('button', { name: 'Signed in as employee pat: act as someone, sign in or out' })).toBeTruthy();
    const dialog = screen.getByRole('dialog', { name: 'Sign in' });
    expect(await within(dialog).findByText('held by this browser')).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Sign out' }));
    expect(getToken()).toBe(GOOD);
    fireEvent.click(within(within(dialog).getByRole('group', { name: 'Sign out?' })).getByRole('button', { name: 'Sign out' }));
    await waitFor(() => expect(getToken()).toBe(''));
    expect(await within(bar()).findByRole('button', { name: 'Not signed in: sign in' })).toBeTruthy();
    expect(within(dialog).getByText(/This browser holds no token/)).toBeTruthy();
    expectNowhere(GOOD, seen);
  });
});

describe('a node that is not a development node', () => {
  it('signs people in its own way: the chip is only a name, no drawer even at ?peek=sign-in, no Development node mark', async () => {
    setToken(GOOD);
    node({ dev: false });
    renderAt('/?source=api&peek=sign-in');
    expect((await within(bar()).findAllByText('pat')).length).toBeGreaterThan(0);
    expect(within(bar()).queryByRole('button', { name: /^Signed in as/ })).toBeNull();
    expect(screen.queryByRole('dialog', { name: 'Sign in' })).toBeNull();
    expect(within(bar()).queryByText('Development node')).toBeNull();
  });

  it('an anonymous caller refused a view is told the sign-in is the deployment\'s, with no Sign in and no token words', async () => {
    node({ dev: false, anonymous: true });
    renderAt('/?source=api');
    const alert = (await screen.findAllByRole('alert'))[0]!;
    expect(await within(alert).findByText(/Signing in is this deployment's, not the console's/)).toBeTruthy();
    expect(within(alert).queryByRole('button', { name: 'Sign in' })).toBeNull();
    expect(within(alert).queryByText(/holds no token|Sign in with a token/)).toBeNull();
    expect(within(bar()).queryByRole('button', { name: /sign in/ })).toBeNull();
  });

  it('a refused view links to the deployment\'s sign-in page where the node names one, and still offers no token drawer', async () => {
    node({ dev: false, anonymous: true, signIn: 'https://id.example.test/t/1/login' });
    renderAt('/?source=api');
    const alert = (await screen.findAllByRole('alert'))[0]!;
    const link = await within(alert).findByRole('link', { name: 'sign in at its sign-in page' });
    expect(link.getAttribute('href')).toBe('https://id.example.test/t/1/login');
    expect(within(alert).queryByRole('button', { name: 'Sign in' })).toBeNull();
    expect(within(alert).queryByText(/holds no token|Sign in with a token/)).toBeNull();
  });

  it('a sign-in address that is not a web address is not drawn as a link', async () => {
    node({ dev: false, anonymous: true, signIn: 'javascript:alert(1)' });
    renderAt('/?source=api');
    const alert = (await screen.findAllByRole('alert'))[0]!;
    expect(await within(alert).findByText(/sign in the way your deployment signs you in/)).toBeTruthy();
    expect(within(alert).queryByRole('link')).toBeNull();
  });

  it('the chip shows the caller\'s display name where the node gives one', async () => {
    setToken(GOOD);
    stubNode((req) => (isPath(req, 'v1', 'me')
      ? { status: 200, body: { subject: 'dev-ana', audience: 'customer', scopes: ['sessions:read'], name: 'Ana', attributes: {}, dev: true } }
      : refusal(401, 'auth.unauthenticated', 'a token is required')));
    renderAt('/?source=api');
    expect((await within(bar()).findAllByText('Ana')).length).toBeGreaterThan(0);
    expect(within(bar()).queryByText('dev-ana')).toBeNull();
  });

  it('a development node says so in the bar, quietly', async () => {
    node({ loopback: true });
    renderAt('/?source=api');
    expect(await within(bar()).findByText('Development node')).toBeTruthy();
  });
});
