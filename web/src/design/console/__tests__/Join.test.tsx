// The invite's landing (/ui/join?code=…): the code is taken out of the address
// as it is read, redeemed once (under StrictMode too) as an anonymous caller,
// the token stored where the console keeps its own, and the person lands on
// the Overview; a code the node refuses shows its reason in plain words and
// the way to sign in with a token instead. The token is never in the page,
// an address or the console. A development node's only: on any other node the
// address is the not-found page, the code still leaves it, and nothing is
// redeemed.
import { StrictMode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import Console from '../Console';
import { resetLiveEnvMock } from '../../data/mock/env';
import { getToken, setToken } from '../../../infra/token';
import { href } from '../paths';
import { joinRefusal } from '../Join';
import { captureConsole, isPath, refusal, stubNode, type Handler } from './signIn.helpers';

const TOKEN = 'tok_joined_31c8e4';

let location: ReturnType<typeof memoryLocation>;
function renderAt(path: string) {
  location = memoryLocation({ path, record: true });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<StrictMode><QueryClientProvider client={qc}><Router hook={location.hook} searchHook={location.searchHook}><Console /></Router></QueryClientProvider></StrictMode>);
}

const redeemsOf = (seen: ReturnType<typeof stubNode>) => seen.filter((r) => isPath(r, 'v1', 'auth', 'redeem'));
/** The node's me for a caller with no token: the anonymous audience, on a development node unless `dev` is false. */
const anonymousMe = (dev = true) => ({ status: 200, body: { subject: 'anonymous', audience: 'anonymous', scopes: ['sessions:read'], ...(dev ? { dev: true } : {}) } });
let consoleText: () => string;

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

describe('joining with an invite', () => {
  it('redeems once with no Authorization, strips the code, stores the token and lands on the Overview', async () => {
    setToken('operator-token'); // what the browser holds is never sent with the code
    const seen = stubNode((req) => isPath(req, 'v1', 'auth', 'redeem')
      ? { status: 200, body: { token: TOKEN, identity: { subject: 'sam', name: 'Sam', audience: 'customer', attributes: {} } } }
      : refusal(404, 'not_found.route', 'no'));
    renderAt('/join?code=inv_1&source=mock');

    // the code leaves the address at once
    await waitFor(() => expect(window.location.search).toBe('?source=mock'));
    expect(await screen.findByRole('heading', { level: 1, name: 'Environment' }, { timeout: 4000 })).toBeTruthy();
    expect(getToken()).toBe(TOKEN);
    expect(location.history?.at(-1)).toBe('/?source=mock');

    const calls = redeemsOf(seen);
    expect(calls).toHaveLength(1);
    expect(calls[0]!.method).toBe('POST');
    expect(calls[0]!.authorization).toBeNull();
    expect(calls[0]!.body).toEqual({ code: 'inv_1' });

    expect(document.body.innerHTML).not.toContain(TOKEN);
    expect(window.location.href).not.toContain(TOKEN);
    expect(location.history?.join(' ')).not.toContain(TOKEN);
    expect(consoleText()).not.toContain(TOKEN);
  });

  it.each([
    [409, 'conflict.invite_redeemed', 'This invite has already been used.'],
    [404, 'not_found.invite', 'No invite has this code. It may have been revoked, or replaced by a newer one.'],
    [401, 'auth.invite_expired', 'This invite has expired. Ask whoever sent it for a new one.'],
    [503, 'unavailable.users', 'this node does not run the identities plane'],
  ])('a refused redeem (%s %s) shows the reason in plain words and the way to sign in with a token', async (status, code, words) => {
    const handler: Handler = (req) => (isPath(req, 'v1', 'auth', 'redeem') ? refusal(status, code, 'this node does not run the identities plane') : isPath(req, 'v1', 'me') ? anonymousMe() : refusal(404, 'not_found.route', 'no'));
    stubNode(handler);
    renderAt('/join?code=inv_used&source=api');
    const page = await screen.findByRole('region', { name: 'Join with an invite' });
    expect(await within(page).findByText(words)).toBeTruthy();
    expect(within(page).getByText(code)).toBeTruthy();
    expect(within(page).getByRole('link', { name: 'sign in with a token' }).getAttribute('href')).toBe(href('/?peek=sign-in'));
    expect(window.location.search).toBe('?source=api');
    expect(getToken()).toBe('');
  });

  it('on a node that is not a development node /join is the not-found page: the code leaves the address and nothing is redeemed', async () => {
    const seen = stubNode((req) => (isPath(req, 'v1', 'me') ? anonymousMe(false) : refusal(404, 'not_found.route', 'no')));
    renderAt('/join?code=inv_9&source=api');
    expect(await screen.findByRole('region', { name: 'Page not found' })).toBeTruthy();
    expect(window.location.search).toBe('?source=api');
    expect(redeemsOf(seen)).toHaveLength(0);
  });

  it('nor while the node will not say what it is (its me refused)', async () => {
    const seen = stubNode(() => refusal(401, 'auth.unauthenticated', 'no'));
    renderAt('/join?code=inv_9&source=api');
    expect(await screen.findByRole('region', { name: 'Page not found' })).toBeTruthy();
    expect(redeemsOf(seen)).toHaveLength(0);
  });

  it('a link with no code says so and redeems nothing', async () => {
    const seen = stubNode((req) => (isPath(req, 'v1', 'me') ? anonymousMe() : refusal(404, 'not_found.route', 'no')));
    renderAt('/join?source=api');
    expect(await screen.findByText('This link has no invite code')).toBeTruthy();
    expect(redeemsOf(seen)).toHaveLength(0);
  });

  it('a code it does not know falls back to the node\'s reason', () => {
    expect(joinRefusal({ code: 'internal.store', reason: 'boom' })).toBe('boom');
  });
});
