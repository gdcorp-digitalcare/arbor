// The app's Deployments as an operator meets it: on the mock, the app's head
// with no action bar, the ingresses as cards in their order (each its marks,
// note, routing, numbers, entrances and who may enter, the outbound target's
// dead letters, the schedules), the draft's pending move on the card it would
// change, the CLI's recipes under them; a split drawn with its weights and
// observed shares, a share off its weight marked; on the API source, the
// node's view/deployments drawn.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import care from '../../../data/api/__fixtures__/view-app-deployments-care.json';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppDeployments, AppDeploymentsBody, INTRO, NODE, addressLine, addressesOf, admitWords, drifts, operationsOf, recipeOf, specWords, whoMayEnter } from '../Deployments';
import { resetLiveAppMocks } from '../../../data/mock/app';
import { resetLiveSessionsMocks } from '../../../data/mock/sessions';
import { appDeploymentsView } from '../../../data/mock/deployments';
import type { DeploymentsView } from '../../../data/deploymentsViews';

function renderAt(search: string, name = 'support') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${name}/deployments${search}` });
  window.history.replaceState(null, '', `/apps/${name}/deployments${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppDeployments name={name} /></Router>
    </QueryClientProvider>,
  );
}

function renderBody(view: DeploymentsView) {
  const { hook, searchHook } = memoryLocation({ path: '/apps/support/deployments' });
  return render(<Router hook={hook} searchHook={searchHook}><AppDeploymentsBody view={view} /></Router>);
}

const card = (name: string) => screen.getByRole('article', { name });

describe('the app Deployments on the mock', () => {
  beforeEach(() => { resetLiveAppMocks(); resetLiveSessionsMocks(); });

  it('the head: the eyebrow, the name and its steady state, the fact line, what an ingress is, no verb', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Deployments');
    expect(within(header).getByText('Serving').closest('[data-pulse]')).toBeNull();
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    expect(INTRO).toMatch(/^An ingress is a named, fixed way into the app/);
    expect(Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent))
      .toEqual(['environment local', 'ingress latest → r2', '3 ingresses', '2 revisions']);
    // the card names no verb on this page
    expect(header.querySelector('button')).toBeNull();
    expect(screen.queryByRole('group', { name: 'App actions' })).toBeNull();
  });

  it('the cards: one per ingress in the view\'s order, each its kind, public or private, the system\'s mark and its note', async () => {
    renderAt('?source=mock');
    const list = await screen.findByRole('list', { name: 'Ingresses' });
    expect(within(list).getAllByRole('article').map((a) => a.getAttribute('aria-labelledby'))).toEqual(['ingress-latest', 'ingress-canary', 'ingress-partners']);
    const latest = card('latest');
    expect(within(latest).getByText('http')).toBeTruthy();
    expect(within(latest).getByText('public')).toBeTruthy();
    expect(within(latest).getByText("the system's")).toBeTruthy();
    expect(within(latest).getByText('The public web chat, on the newest revision.')).toBeTruthy();
    expect(within(card('canary')).getByText('private')).toBeTruthy();
    expect(within(card('partners')).getByText('A2A')).toBeTruthy();
    expect(within(card('partners')).queryByText("the system's")).toBeNull();
    // the name is the way to the ingress's page
    expect(within(latest).getByRole('link', { name: 'latest' }).getAttribute('href')).toMatch(/\/apps\/support\/deployments\/latest$/);
  });

  it('the routing: latest follows its label to r2 with its release, each piece captioned and said as a sentence; canary fixed on r2; no split, so no shares', async () => {
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Ingresses' });
    const routes = within(card('latest')).getByRole('group', { name: 'latest routes' });
    expect(routes.textContent).toMatch(/^latestingress.*follows.*latestlabel.*r2revision.*0\.1\.0-dev\.1release$/);
    expect(within(routes).getByRole('link', { name: 'r2' }).getAttribute('href')).toMatch(/\/apps\/support\/revisions\/r2$/);
    expect(within(card('latest')).getByText(/^This ingress points at the revision labelled/).textContent)
      .toBe('This ingress points at the revision labelled latest, currently r2 (release 0.1.0-dev.1).');
    expect(within(card('canary')).getByText(/^This ingress points at revision/).textContent).toMatch(/^This ingress points at revision r2 \(release 0\.1\.0-dev\.1\), fixed/);
    const canary = within(card('canary')).getByRole('group', { name: 'canary routes' });
    expect(within(canary).getAllByRole('listitem')).toHaveLength(1);
    expect(canary.textContent).not.toMatch(/follows|%/);
    expect(within(card('partners')).getByRole('group', { name: 'partners routes' }).textContent).toContain('r1');
  });

  it('the numbers: open now, opened today, steps per second; last moved and made, by whom', async () => {
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Ingresses' });
    const view = appDeploymentsView();
    const traffic = within(card('latest')).getByRole('group', { name: 'latest traffic' });
    expect(traffic.textContent).toContain(`Open now${view.ingresses[0]!.traffic.open}`);
    expect(traffic.textContent).toContain('Opened today');
    expect(traffic.textContent).toContain('Steps per second');
    expect(card('latest').textContent).toMatch(/moved r1 → r2 3d ago by richard/);
    expect(card('latest').textContent).toMatch(/made 12d ago by local/);
    // partners has not moved since it was made
    expect(card('partners').textContent).not.toMatch(/moved r/);
  });

  it('how you reach it: the address a client uses, copyable, on the node\'s public origin; A2A\'s card and endpoint per root', async () => {
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Ingresses' });
    const reach = (name: string) => Array.from(within(card(name)).getByRole('list', { name: `How to reach ${name}` }).querySelectorAll('code'), (c) => c.textContent);
    const ORIGIN = appDeploymentsView().origin!;
    expect(ORIGIN).toMatch(/^https:/);
    expect(reach('latest')).toEqual([
      `POST ${ORIGIN}/v1/apps/support/ingress/latest/sessions {"root": "front"}`,
      `POST ${ORIGIN}/v1/apps/support/ingress/latest/roots/front/instances {"session": "<session>", "key": "<key>"}`,
    ]);
    expect(reach('partners')).toEqual([
      `GET ${ORIGIN}/v1/apps/support/ingress/partners/roots/front/agent-card.json`,
      `POST ${ORIGIN}/v1/apps/support/ingress/partners/roots/front/a2a`,
    ]);
    expect(card('latest').textContent).not.toContain(NODE);
    // the address leads the card: before the drawing
    const latest = card('latest');
    const address = within(latest).getByRole('list', { name: 'How to reach latest' });
    expect(address.compareDocumentPosition(within(latest).getByRole('group', { name: 'latest routes' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('the facts: the roots and who they are for, the private line, the outbound target\'s undelivered pushes, the schedules', async () => {
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Ingresses' });
    const latest = card('latest');
    expect(within(latest).getByText('Roots (every one)')).toBeTruthy();
    expect(within(latest).getByRole('img', { name: 'instanced agent' })).toBeTruthy();
    expect(within(latest).getByRole('img', { name: 'relay' })).toBeTruthy();
    expect(within(latest).getByText('customer')).toBeTruthy();
    expect(within(latest).getByText('no role speaks to it: schedules and services only')).toBeTruthy();
    expect(within(latest).getByText('billing-hook')).toBeTruthy();
    // plain words; the runtime's term on the title
    expect(within(latest).getByText(/^3 deliveries not delivered, the oldest/).closest('[title]')!.getAttribute('title')).toMatch(/^dead-lettered/);
    const schedules = within(latest).getByRole('list', { name: 'Schedules' });
    const [digest, check] = within(schedules).getAllByRole('listitem');
    expect(digest!.textContent).toMatch(/^daily-digest0 6 \* \* \* UTC → archivist.*went through/);
    expect(check!.textContent).toMatch(/stale-checkevery 15m → front.*failed its last 4 ticks.*unavailable\.model/);
    expect(within(latest).getByRole('link', { name: 'Settings' }).getAttribute('href')).toMatch(/\/apps\/support\/settings$/);
    // canary is private: only operators and services open sessions through it
    expect(within(card('canary')).getByText(/Private: only operators and services may open sessions here/)).toBeTruthy();
    expect(within(card('canary')).queryByRole('list', { name: 'Schedules' })).toBeNull();
    expect(within(card('partners')).getByText('carrier')).toBeTruthy();
  });

  it('the draft\'s pending move: one line on canary\'s card, to the draft on Revisions; the others have none', async () => {
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Ingresses' });
    const canary = card('canary');
    expect(within(canary).getByText(/^The draft moves this to/).textContent).toBe('The draft moves this to r3');
    expect(within(canary).getByRole('link', { name: 'Review the draft' }).getAttribute('href')).toMatch(/\/apps\/support\/revisions$/);
    expect(within(card('latest')).queryByText(/^The draft moves this to/)).toBeNull();
    expect(within(card('partners')).queryByText(/^The draft moves this to/)).toBeNull();
  });

  it('what you can do: each operation the CLI supports, a sentence, a prompt for a coding agent and the command it runs; the picker and a card\'s link choose the ingress', async () => {
    renderAt('?source=mock');
    const can = await screen.findByRole('region', { name: 'What you can do' });
    const titles = () => Array.from(can.querySelectorAll('ol > li'), (li) => li.querySelector('span > span')!.textContent);
    // latest is the system's: it is never removed
    expect(titles()).toEqual(['Point it at another revision or label', 'Split new sessions between revisions', 'Add an ingress', 'Make it private, or change its kind', 'Change or stop its outbound webhook']);
    const prompts = within(can).getAllByRole('group', { name: 'Ask your coding agent' });
    expect(prompts).toHaveLength(5);
    expect(prompts[0]!.querySelector('p')!.textContent).toMatch(/^In the Arbor app support, point the ingress latest in the local environment at revision r1/);
    expect(prompts[0]!.querySelector('p')!.textContent).toMatch(/Arbor CLI.*arbor docs/);
    // the command is disclosed under the prompt
    expect(prompts[0]!.querySelector('details code')!.textContent).toBe('arbor ingress set latest --env local --revision 1');
    // a card's link picks its ingress; canary may be removed, by its own command, with --yes
    fireEvent.click(within(card('canary')).getByRole('button', { name: 'What can I do with it?' }));
    expect(within(within(can).getByRole('radiogroup', { name: 'Ingress' })).getByRole('radio', { name: 'canary' }).getAttribute('aria-checked')).toBe('true');
    expect(titles()).toContain('Remove it');
    expect(within(can).getByText(/cannot be undone, so the command asks for --yes/)).toBeTruthy();
    expect(within(can).getAllByText('arbor ingress rm canary --env local --yes').length).toBeGreaterThan(0);
  });
});

describe('a split, drawn', () => {
  it('each edge its weight and observed share; one past the tolerance marked', () => {
    const base = appDeploymentsView();
    const canary = base.ingresses[1]!;
    const view: DeploymentsView = {
      ...base,
      ingresses: [{
        ...canary,
        target: { kind: 'split', routes: [
          { revision: 'r2', release: '0.1.0-dev.1', weight: 0.5, observed: 0.69 },
          { via: 'stable', revision: 'r1', release: '0.1.0-dev.0', weight: 0.5, observed: 0.31 },
        ] },
      }],
    };
    renderBody(view);
    const routes = screen.getByRole('group', { name: 'canary routes' });
    const [a, b] = within(routes).getAllByRole('listitem');
    expect(a!.textContent).toMatch(/^50 % · 69 %observed share off its weight.*r2/);
    expect(a!.hasAttribute('data-drift')).toBe(true);
    expect(b!.textContent).toMatch(/^50 % · 31 %.*stable.*r1/);
    expect(within(screen.getByRole('region', { name: 'What you can do' })).getByText(/arbor ingress set canary --env \S+ --split r2=50,stable=50 --public/)).toBeTruthy();
    expect(screen.getByText(/^This ingress splits new sessions/).textContent).toBe('This ingress splits new sessions: 50 % to r2 (release 0.1.0-dev.1) and 50 % to the label stable, now r1 (release 0.1.0-dev.0).');
  });
});

describe('the words', () => {
  it('a role\'s admits, who may enter, a spec, the drift rule, the recipe', () => {
    expect(admitWords({ role: 'carrier', admits: [{ audience: 'partner', attrs: { org: 'carrier' } }] })).toBe('the partner audience with org carrier');
    expect(admitWords({ role: 'x', admits: [{ audience: 'customer' }, { attrs: { team: 'ops' } }] })).toBe('the customer audience, or anyone with team ops');
    expect(admitWords(undefined)).toBe('admits no one');
    const v = appDeploymentsView();
    expect(whoMayEnter(v.ingresses[0]!)).toEqual([{ role: 'customer', root: 'front' }, { role: 'employee', root: 'front' }]);
    expect(specWords({ cron: '0 6 * * *' })).toBe('0 6 * * * UTC');
    expect(specWords({ every: '15m' })).toBe('every 15m');
    expect(drifts({ revision: 'r2', release: 'x', weight: 0.5, observed: 0.58 })).toBe(false);
    expect(drifts({ revision: 'r2', release: 'x', weight: 0.5, observed: 0.62 })).toBe(true);
    expect(drifts({ revision: 'r2', release: 'x' })).toBe(false);
    expect(recipeOf(v.ingresses[2]!, 'prod')).toBe('arbor ingress set partners --env prod --revision 1');
  });

  it('the addresses, as the route table has them', () => {
    const http = { name: 'web chat', kind: 'http' as const, entrances: { all: true, roots: [{ root: 'desk', kind: 'agent' as const }] } };
    expect(addressesOf('my app', http).map((a) => addressLine(a))).toEqual([`POST ${NODE}/v1/apps/my%20app/ingress/web%20chat/sessions {"root": "desk"}`]);
    expect(addressesOf('my app', http).map((a) => addressLine(a, 'https://node.example'))).toEqual([`POST https://node.example/v1/apps/my%20app/ingress/web%20chat/sessions {"root": "desk"}`]);
    expect(addressesOf('a', { ...http, kind: 'a2a' }).map((x) => `${x.method} ${x.path}`)).toEqual(['GET /v1/apps/a/ingress/web%20chat/roots/desk/agent-card.json', 'POST /v1/apps/a/ingress/web%20chat/roots/desk/a2a']);
  });

  it('every operation\'s prompt names the app, the ingress and the environment, and points at the CLI and its docs', () => {
    const v = appDeploymentsView();
    for (const ing of v.ingresses) {
      for (const o of operationsOf('support', 'local', ing, 2)) {
        expect(o.prompt).toMatch(/Arbor app support/);
        expect(o.prompt).toMatch(/the local environment/);
        expect(o.prompt).toMatch(/arbor docs/);
        if (o.title !== 'Add an ingress') expect(o.prompt).toContain(`ingress ${ing.name}`);
      }
    }
  });
});

describe('the app Deployments on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/deployments and draws latest\'s card on it, the recipe on the environment the view names', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(care), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api', 'care');
    expect(await screen.findByRole('article', { name: 'latest' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(within(card('latest')).getByText('front')).toBeTruthy();
    expect(within(card('latest')).getByText(/^This ingress points at the revision labelled/).textContent).toMatch(/labelled latest, currently r3 \(release 0\.1\.0-dev\.2\)\.$/);
    // the roles per root, as the view names them (each its admits on hover), so no app-wide role map sentence
    const roots = within(card('latest')).getByRole('list', { name: 'Roots reached through latest' });
    expect(roots.textContent).toMatch(/front.*for\s*user/);
    expect(within(card('latest')).queryByText(/^Who may take part, by the app's roles/)).toBeNull();
    // the node has no public URL: the placeholder, and the note that says so
    expect(within(card('latest')).getByText(/<node> is your node's address/)).toBeTruthy();
    expect(within(screen.getByRole('region', { name: 'What you can do' })).getByText('arbor ingress set latest --env local --label latest --private')).toBeTruthy();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${'care'}/view/deployments`);
  });
});
