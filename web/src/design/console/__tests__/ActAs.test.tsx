// Acting as someone on a development node (identity.ts): the chip's drawer
// mints a participant's token through the operator's door with the operator's
// own token, the client then speaks with it while the operator's door keeps the
// operator's, the bar says who the console acts as with Back to operator, and
// Back forgets the minted token. The minted token is never in the page's text
// or markup, an address, storage or the console. On the mock, a participant's
// Act as and the session writes as they reach the node.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import Console from '../Console';
import { resetLiveEnvMock } from '../../data/mock/env';
import { resetLiveMocks } from '../../data/mock/session';
import { SESSION } from '../../story/pages/session-fixture';
import { getActingToken, getToken, setActingToken, setToken } from '../../../infra/token';
import { sessionWrites } from '../../data/sessionWrites';
import { devModeOf, devSubjectOf, forgetActing, mintBody, offersSignIn } from '../identity';
import { captureConsole, isPath, refusal, stubNode, type Seen } from './signIn.helpers';

const OPERATOR = 'tok_operator_8d21aa';
const MINTED = 'tok_minted_c4e9f0';

let location: ReturnType<typeof memoryLocation>;
function renderAt(path: string) {
  location = memoryLocation({ path, record: true });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={location.hook} searchHook={location.searchHook}><Console /></Router></QueryClientProvider>);
}

const bar = () => screen.getAllByRole('banner')[0]!;
let consoleText: () => string;

/** A development node that knows the operator's token and mints MINTED for it alone; views are not found. */
function devNode({ mintRefused = false }: { mintRefused?: boolean } = {}): Seen[] {
  return stubNode((req) => {
    if (isPath(req, 'v1', 'me')) {
      if (req.authorization === `Bearer ${OPERATOR}`) return { status: 200, body: { subject: 'pat', audience: 'employee', scopes: ['admin:write', 'sessions:read_all'], dev: true } };
      if (req.authorization === `Bearer ${MINTED}`) return { status: 200, body: { subject: 'dev-ana', audience: 'customer', scopes: ['sessions:create', 'sessions:read', 'sessions:write'], dev: true } };
      return refusal(401, 'auth.unauthenticated', 'the token is not valid');
    }
    if (isPath(req, 'v1', 'dev', 'tokens') && req.method === 'POST') {
      if (req.authorization !== `Bearer ${OPERATOR}`) return refusal(403, 'auth.forbidden', 'an operator mints development tokens');
      if (mintRefused) return refusal(400, 'req.invalid', 'not a development token');
      return { status: 201, body: { token: MINTED, subject: 'dev-ana', audience: 'customer' } };
    }
    return refusal(404, 'not_found.route', 'no such route here');
  });
}

/** The minted token is nowhere a person, a log or another tab could see it. */
function expectHidden(token: string, seen: Seen[]) {
  expect(document.body.innerHTML).not.toContain(token);
  expect(window.location.href).not.toContain(token);
  expect(location.history?.join(' ') ?? '').not.toContain(token);
  for (const r of seen) expect(r.url).not.toContain(token);
  expect(consoleText()).not.toContain(token);
  expect(JSON.stringify({ ...window.localStorage })).not.toContain(token);
  expect(JSON.stringify({ ...window.sessionStorage })).not.toContain(token);
}

beforeEach(() => {
  resetLiveEnvMock();
  resetLiveMocks();
  setToken('');
  forgetActing();
  try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ }
  consoleText = captureConsole();
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  forgetActing();
  setToken('');
});

describe('the mode', () => {
  it('is on for a development node or while acting, off where the node says it is not, unknown while it refuses to say', () => {
    expect(devModeOf({ who: { subject: 'a', audience: 'employee', scopes: [], attributes: {}, dev: true }, isError: false })).toBe('on');
    expect(devModeOf({ who: { subject: 'a', audience: 'employee', scopes: [], attributes: {} }, isError: false })).toBe('off');
    expect(devModeOf({ isError: true })).toBe('unknown');
    // where `me` refuses, the public capabilities say it
    expect(devModeOf({ isError: true }, undefined, true)).toBe('on');
    expect(devModeOf({ isError: true }, undefined, false)).toBe('off');
    expect(devModeOf({ isError: false })).toBe('pending');
    expect(devModeOf({ isError: true }, { subject: 'dev-ana', audience: 'customer' })).toBe('on');
    expect([offersSignIn('on'), offersSignIn('unknown'), offersSignIn('off'), offersSignIn('pending')]).toEqual([true, true, false, false]);
  });

  it('asks the node only for what was given, and names a subject as the node would make it', () => {
    expect(mintBody({ audience: ' customer ', name: 'Ana', subject: ' ' })).toEqual({ audience: 'customer', name: 'Ana' });
    expect(mintBody({ audience: 'player', subject: 'p-7' })).toEqual({ audience: 'player', subject: 'p-7' });
    expect(devSubjectOf('Ana Lee')).toBe('dev-ana-lee');
  });
});

describe('acting as someone, on the API source', () => {
  it('mints through the operator\'s door with the operator\'s token, speaks with the minted one, says so in the bar, and Back returns', async () => {
    setToken(OPERATOR);
    const seen = devNode();
    renderAt('/?source=api&peek=sign-in');
    const dialog = await screen.findByRole('dialog', { name: 'Sign in' });
    fireEvent.change(await within(dialog).findByLabelText('Audience'), { target: { value: 'customer' } });
    fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Ana' } });
    const before = seen.length;
    fireEvent.click(within(dialog).getByRole('button', { name: 'Act as' }));

    // the bar says who, with the way back; the drawer closed
    const acting = await within(bar()).findByRole('group', { name: 'Acting as customer dev-ana (Ana)' });
    expect(within(acting).getByText('Acting as customer · Ana')).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Sign in' })).toBeNull());
    expect(await within(bar()).findByRole('button', { name: /^Acting as customer dev-ana \(Ana\): act as someone else, or back to operator$/ })).toBeTruthy();

    const mint = seen.slice(before).find((r) => isPath(r, 'v1', 'dev', 'tokens'))!;
    expect(mint.method).toBe('POST');
    expect(mint.authorization).toBe(`Bearer ${OPERATOR}`);
    expect(mint.body).toEqual({ audience: 'customer', name: 'Ana' });
    // the client speaks as them now; the operator's door (the admin views) and storage keep the operator's
    await waitFor(() => expect(seen.slice(before).some((r) => isPath(r, 'v1', 'me') && r.authorization === `Bearer ${MINTED}`)).toBe(true));
    const after = seen.slice(seen.indexOf(mint) + 1);
    expect(after.filter((r) => r.segments[2] === 'admin').length).toBeGreaterThan(0);
    expect(after.filter((r) => r.segments[2] === 'admin').every((r) => r.authorization === `Bearer ${OPERATOR}`)).toBe(true);
    expect(getToken()).toBe(OPERATOR);
    expect(getActingToken()).toBe(MINTED);
    expectHidden(MINTED, seen);

    fireEvent.click(within(acting).getByRole('button', { name: 'Back to operator' }));
    await waitFor(() => expect(within(bar()).queryByRole('group', { name: /^Acting as/ })).toBeNull());
    expect(getActingToken()).toBe('');
    expect(await within(bar()).findByRole('button', { name: 'Signed in as employee pat: act as someone, sign in or out' })).toBeTruthy();
    expect(seen.at(-1)!.authorization).toBe(`Bearer ${OPERATOR}`);
    expectHidden(MINTED, seen);
  });

  it('a mint the node refuses changes nothing, and the drawer says why', async () => {
    setToken(OPERATOR);
    devNode({ mintRefused: true });
    renderAt('/?source=api&peek=sign-in');
    const dialog = await screen.findByRole('dialog', { name: 'Sign in' });
    fireEvent.change(await within(dialog).findByLabelText('Audience'), { target: { value: 'anonymous' } });
    fireEvent.change(within(dialog).getByLabelText('Subject'), { target: { value: 'x' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Act as' }));
    expect(await within(dialog).findByText('The node did not mint it: not a development token')).toBeTruthy();
    expect(getActingToken()).toBe('');
    expect(within(bar()).queryByRole('group', { name: /^Acting as/ })).toBeNull();
  });

  it('Act as needs an audience and a name or a subject', async () => {
    setToken(OPERATOR);
    devNode();
    renderAt('/?source=api&peek=sign-in');
    const dialog = await screen.findByRole('dialog', { name: 'Sign in' });
    const go = await within(dialog).findByRole('button', { name: 'Act as' }) as HTMLButtonElement;
    expect(go.disabled).toBe(true);
    fireEvent.change(within(dialog).getByLabelText('Audience'), { target: { value: 'customer' } });
    expect(go.disabled).toBe(true);
    fireEvent.change(within(dialog).getByLabelText('Subject'), { target: { value: 'dev-ana' } });
    expect(go.disabled).toBe(false);
  });

  it('a page refused to who the console acts as offers Back to operator', async () => {
    setToken(OPERATOR);
    const seen = devNode();
    renderAt(`/apps/${SESSION.app}/sessions/${SESSION.id}?source=api&peek=sign-in`);
    const dialog = await screen.findByRole('dialog', { name: 'Sign in' });
    fireEvent.change(await within(dialog).findByLabelText('Audience'), { target: { value: 'customer' } });
    fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Ana' } });
    seen.length = 0;
    // from now on the node refuses every read
    vi.unstubAllGlobals();
    stubNode((req) => {
      if (isPath(req, 'v1', 'me')) return { status: 200, body: { subject: 'dev-ana', audience: 'customer', scopes: [], dev: true } };
      if (isPath(req, 'v1', 'dev', 'tokens')) return { status: 201, body: { token: MINTED, subject: 'dev-ana', audience: 'customer' } };
      return refusal(403, 'auth.forbidden', 'not a participant of this session');
    });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Act as' }));
    const alert = await screen.findByText('You are acting as customer dev-ana (Ana), and the node does not let them read this.');
    const panel = alert.closest('[role="alert"]') as HTMLElement;
    fireEvent.click(within(panel).getByRole('button', { name: 'Back to operator' }));
    await waitFor(() => expect(getActingToken()).toBe(''));
  });

  it("a session's views stay the operator's reads while the console acts as someone", async () => {
    setToken(OPERATOR);
    const seen = devNode();
    renderAt(`/apps/${SESSION.app}/sessions/${SESSION.id}?source=api&peek=sign-in`);
    const dialog = await screen.findByRole('dialog', { name: 'Sign in' });
    fireEvent.change(await within(dialog).findByLabelText('Audience'), { target: { value: 'customer' } });
    fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Ana' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Act as' }));
    await within(bar()).findByRole('group', { name: /^Acting as customer/ });
    seen.length = 0;
    fireEvent.click(within(bar()).getByRole('button', { name: /Read again now$/ }));
    await waitFor(() => expect(seen.some((r) => r.url.includes('/view/overview'))).toBe(true));
    const views = seen.filter((r) => r.url.includes(`/sessions/${SESSION.id}/`));
    expect(views.map((r) => r.authorization)).toEqual(views.map(() => `Bearer ${OPERATOR}`));
  });
});

describe('acting as someone, on the mock', () => {
  it('the Overview\'s participants: Act as switches to that participant; the bar says so; Back returns', async () => {
    renderAt(`/apps/${SESSION.app}/sessions/${SESSION.id}?source=mock`);
    const views = await screen.findAllByRole('button', { name: /^Act as .+, / }, { timeout: 4000 });
    const name = views[0]!.getAttribute('aria-label')!;
    const [, who, audience] = /^Act as (.+), (\S+)$/.exec(name)!;
    fireEvent.click(views[0]!);
    const acting = await within(bar()).findByRole('group', { name: `Acting as ${audience} ${who}` });
    expect(getActingToken()).toBe(''); // the mock mints nothing
    fireEvent.click(within(acting).getByRole('button', { name: 'Back to operator' }));
    await waitFor(() => expect(within(bar()).queryByRole('group', { name: /^Acting as/ })).toBeNull());
  });
});

describe('the session writes on the API source', () => {
  const app = 'support';
  const sid = 'sess-7f3a';
  const answered = (seen: Seen[]) => seen.find((r) => r.method === 'POST' && r.segments[8] === 'calls');

  it('a post is the root\'s user message, as whoever the console is', async () => {
    const seen = stubNode(() => ({ status: 202, body: { message_id: 'm-1', seq: 4, to_agent: 'a-front' } }));
    setToken(OPERATOR);
    await sessionWrites.api.post(app, sid, 'front', 'Where is it now?');
    setActingToken(MINTED);
    await sessionWrites.api.post(app, sid, 'front', 'And now?');
    expect(seen.map((r) => [r.method, r.segments.slice(1).join('/'), r.authorization, r.body])).toEqual([
      ['POST', `v1/apps/${app}/sessions/${sid}/roots/front/messages`, `Bearer ${OPERATOR}`, { kind: 'user_msg', payload: { text: 'Where is it now?' } }],
      ['POST', `v1/apps/${app}/sessions/${sid}/roots/front/messages`, `Bearer ${MINTED}`, { kind: 'user_msg', payload: { text: 'And now?' } }],
    ]);
  });

  it('an answer finds the actor holding the call, then posts the answer to it: an approval {approved, note}, a client call {result} or {error}', async () => {
    const seen = stubNode((req) => (req.method === 'GET'
      ? { status: 200, body: { calls: [{ agent_id: 'a-lookup', call_id: 'call_1', tool: 'lookup_order', reason: 'approval' }] } }
      : { status: 202, body: { message_id: 'm-2', seq: 9 } }));
    setActingToken(MINTED);
    await sessionWrites.api.answer(app, sid, 'call_1', { approved: true, note: 'fine' });
    expect(seen[0]!.segments.slice(1).join('/')).toBe(`v1/apps/${app}/sessions/${sid}/calls`);
    const post = answered(seen)!;
    expect(post.segments.slice(1).join('/')).toBe(`v1/apps/${app}/sessions/${sid}/agents/a-lookup/calls/call_1`);
    expect(post.authorization).toBe(`Bearer ${MINTED}`);
    expect(post.body).toEqual({ approved: true, note: 'fine' });

    seen.length = 0;
    await sessionWrites.api.answer(app, sid, 'call_1', { result: { order: 'A-1' } });
    expect(answered(seen)!.body).toEqual({ result: { order: 'A-1' } });
    seen.length = 0;
    await sessionWrites.api.answer(app, sid, 'call_1', { error: 'declined in the console' });
    expect(answered(seen)!.body).toEqual({ error: 'declined in the console' });
  });

  it('an answer that names the actor holding the call posts to it at once: an operator, whom the node lists no waiting calls', async () => {
    const seen = stubNode((req) => (req.method === 'GET' ? { status: 200, body: { calls: [] } } : { status: 202, body: { message_id: 'm-3', seq: 10 } }));
    setToken(OPERATOR);
    await sessionWrites.api.answer(app, sid, 'call_1', { approved: true }, 'a-front');
    expect(seen.map((r) => [r.method, r.segments.slice(1).join('/'), r.authorization])).toEqual([
      ['POST', `v1/apps/${app}/sessions/${sid}/agents/a-front/calls/call_1`, `Bearer ${OPERATOR}`],
    ]);
  });

  it('the node\'s refusal reaches the caller as its envelope', async () => {
    stubNode((req) => (req.method === 'GET'
      ? { status: 200, body: { calls: [{ agent_id: 'a-lookup', call_id: 'call_1', tool: 'lookup_order', reason: 'approval' }] } }
      : refusal(400, 'req.invalid', 'an approval needs approved')));
    await expect(sessionWrites.api.answer(app, sid, 'call_1', { result: 1 })).rejects.toMatchObject({ code: 'req.invalid', reason: 'an approval needs approved' });
  });

  it('a self-entered role is joined as whoever the console is; an invitation is the operator\'s', async () => {
    const seen = stubNode(() => ({ status: 201, body: { participant: { id: 'p-9', subject: 'dev-ana', audience: 'customer', role: 'customer', joined_at: '2026-11-11T10:00:00Z' } } }));
    setToken(OPERATOR);
    setActingToken(MINTED);
    await sessionWrites.api.join(app, sid, 'customer', { subject: 'dev-ana', audience: 'customer', name: 'Ana' }, 'self');
    await sessionWrites.api.join(app, sid, 'employee', { subject: 'dev-sam', audience: 'employee' }, 'invite');
    expect(seen.map((r) => [r.segments.slice(1).join('/'), r.authorization, r.body])).toEqual([
      [`v1/apps/${app}/sessions/${sid}/participants`, `Bearer ${MINTED}`, { role: 'customer', name: 'Ana' }],
      [`v1/apps/${app}/sessions/${sid}/participants`, `Bearer ${OPERATOR}`, { role: 'employee', subject: 'dev-sam', audience: 'employee' }],
    ]);
  });
});
