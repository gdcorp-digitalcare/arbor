// The Revisions section as an operator meets it, on the mock: the list (the
// draft as the working copy, its verbs and their logs, the unpublished line,
// the search over keys, the history, Compare's drawer), a revision's page (the
// configuration tree's groups, origins and change marks, Access as sentences,
// only changes, ?key=, the release's drawer), Releases (the list, a release's
// drawer, its page); the tree's own rules; and the API source's refusal.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import type { ReactNode } from 'react';
import { Revisions, RevisionsBody } from '../Revisions';
import { Revision, RevisionBody } from '../Revision';
import { Release, Releases, ReleasesBody } from '../Releases';
import { accessSentence, changeLine, changedValue, groupsOf, isLong, placed, shortValue } from '../configTree';
import { releasesView, revisionView, revisionsView } from '../../../data/mock/revisions';
import type { ConfigKey } from '../../../data/revisionsViews';
import configuration from '../../../data/api/__fixtures__/view-configuration.json';
import releasesJson from '../../../data/api/__fixtures__/view-releases.json';
import tree from '../../../data/api/__fixtures__/view-release-tree.json';
import revisionsJson from '../../../data/api/__fixtures__/view-revisions-care.json';
import compareJson from '../../../data/api/__fixtures__/view-compare-care-1-2.json';
import compare23Json from '../../../data/api/__fixtures__/view-compare-care-2-3.json';

/** The app the fixtures are of; a path is written with it as a placeholder, so ui/ui_test.go reads it as the route it is. */
const APP = 'care';

function wrap(path: string, node: ReactNode) {
  const { hook, searchHook } = memoryLocation({ path });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}>{node}</Router>
    </QueryClientProvider>,
  );
}

const BASE = '/apps/support/revisions';

describe('Revisions, the list', () => {
  it('the head: the eyebrow, the app, the fact line, the draft\'s verbs in the action bar', async () => {
    wrap(`${BASE}?source=mock`, <Revisions name="support" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Revisions');
    expect(header.querySelector('p')!.textContent).toMatch(/environment local.*latest → r2.*2 revisions.*Releases/);
    const bar = within(header).getByRole('group', { name: 'Draft actions' });
    expect(within(bar).getAllByRole('button').map((b) => b.textContent)).toEqual(['Publish as r3', 'Discard']);
    expect(within(bar).getByRole('button', { name: 'Publish as r3' }).className).toMatch(/primary/);
  });

  it('the draft first: its line, each staged key with who, how and when, its warning and the ingress move', () => {
    wrap(BASE, <RevisionsBody view={revisionsView()} />);
    const draft = screen.getByRole('region', { name: /^Draft/ });
    expect(draft.hasAttribute('data-staged')).toBe(true);
    expect(within(draft).getByText('3 staged changes')).toBeTruthy();
    expect(draft.textContent).toMatch(/based on r2.*release 0\.1\.0-dev\.1.*last staged by richard 2h ago/);
    const rows = within(within(draft).getByRole('list', { name: 'Staged changes' })).getAllByRole('listitem');
    expect(rows.map((r) => r.querySelector('a')!.textContent)).toEqual(['prompt.triage', 'actor.triage.model.reasoning', 'app.caps']);
    expect(rows[0]!.textContent).toMatch(/store:triage@v4→store:triage@v5/);
    expect(rows[0]!.textContent).toMatch(/richard · promote of c3 of “faster transfers” · 2h ago/);
    expect(rows[1]!.textContent).toMatch(/medium→high.*arbor settings set/);
    // a long list that changed says how many of its items did
    expect(within(rows[2]!).getByText('1 of 2 items changed')).toBeTruthy();
    // a key lands in the draft's tree with the key highlighted
    expect(rows[0]!.querySelector('a')!.getAttribute('href')).toMatch(/\/revisions\/draft\?key=prompt\.triage$/);
    expect(within(draft).getByText(/the budget stops a session first/)).toBeTruthy();
    expect(within(draft).getByText(/Publishing moves the ingress/).textContent).toBe('Publishing moves the ingress canary r2 → r3');
  });

  it('nothing staged: the draft says so and the action bar is gone', () => {
    wrap(BASE, <RevisionsBody view={{ ...revisionsView(), draft: undefined }} />);
    expect(within(screen.getByRole('region', { name: /^Draft/ })).getByText('nothing staged')).toBeTruthy();
    expect(screen.queryByRole('group', { name: 'Draft actions' })).toBeNull();
  });

  it('Publish: a note or nothing, then the verb logs draft.publish', () => {
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    wrap(`${BASE}?peek=publish`, <RevisionsBody view={revisionsView()} />);
    const drawer = screen.getByRole('dialog', { name: 'Publish the draft as r3' });
    fireEvent.change(within(drawer).getByRole('textbox'), { target: { value: 'faster transfers' } });
    fireEvent.click(within(drawer).getByRole('button', { name: 'Publish as r3' }));
    expect(info).toHaveBeenCalledWith('[console] publish the draft → draft.publish', { app: 'support', note: 'faster transfers' });
    info.mockRestore();
  });

  it('Discard: one confirmation, then the verb logs draft.discard', () => {
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    wrap(`${BASE}?peek=discard`, <RevisionsBody view={revisionsView()} />);
    const drawer = screen.getByRole('dialog', { name: 'Discard the draft' });
    expect(within(drawer).getByText(/Drops the draft's 3 staged changes/)).toBeTruthy();
    fireEvent.click(within(drawer).getByRole('button', { name: 'Discard the draft' }));
    expect(info).toHaveBeenCalledWith('[console] discard the draft → draft.discard', { app: 'support' });
    info.mockRestore();
  });

  it('the unpublished line names the release no revision pins, to its drawer on Releases', () => {
    wrap(BASE, <RevisionsBody view={revisionsView()} />);
    const link = screen.getByRole('link', { name: '0.1.0-dev.2' });
    expect(link.getAttribute('href')).toMatch(/\/revisions\/releases\?peek=release%3A0\.1\.0-dev\.2$/);
    expect(link.parentElement!.textContent).toMatch(/released by local 40m ago, not in a revision/);
  });

  it('the search over keys suggests matching keys, each into the draft\'s tree', () => {
    wrap(BASE, <RevisionsBody view={revisionsView()} />);
    const search = screen.getByRole('search', { name: 'Find a key' });
    fireEvent.change(within(search).getByRole('textbox'), { target: { value: 'triage.model' } });
    const hits = within(within(search).getByRole('list', { name: 'Matching keys' })).getAllByRole('link');
    expect(hits.map((h) => h.textContent)).toEqual(['actor.triage.model.reasoning', 'actor.triage.model.max_tokens']);
    expect(hits[0]!.getAttribute('href')).toMatch(/\/revisions\/draft\?key=actor\.triage\.model\.reasoning$/);
    fireEvent.change(within(search).getByRole('textbox'), { target: { value: 'nope' } });
    expect(within(search).getByText('no key has “nope”')).toBeTruthy();
  });

  it('the history: newest first, each its number, note, labels, serving ingresses, release, change line, sessions, profile, when', () => {
    wrap(BASE, <RevisionsBody view={revisionsView()} />);
    const history = screen.getByRole('region', { name: 'History' });
    const rows = within(history).getAllByRole('listitem');
    expect(rows.map((r) => r.querySelector('a')!.textContent)).toEqual(['r2', 'r1']);
    const r2 = rows[0]!;
    expect(r2.querySelector('a')!.getAttribute('href')).toMatch(/\/revisions\/r2$/);
    expect(r2.textContent).toContain('“escalate role; triage prompt v4; a bigger pool”');
    expect(r2.textContent).toContain('label:latest');
    expect(r2.textContent).toMatch(/servinglatestcanarypartners/);
    expect(r2.textContent).toContain('code:0.1.0-dev.1');
    expect(r2.textContent).toContain('+1 key · ~2 keys · release 0.1.0-dev.0 → 0.1.0-dev.1, 3 files');
    expect(r2.textContent).toMatch(/41 sessions11 running/);
    expect(within(r2).getByRole('link', { name: /benchmarks on r2: 3 green, 1 yellow, 0 red, 1 not run/ }).getAttribute('href')).toMatch(/\/quality\/benchmarks$/);
    expect(r2.textContent).toMatch(/3d ago.*by richard/);
    expect(rows[1]!.textContent).toContain('the first revision · 49 keys');
    expect(rows[1]!.textContent).toContain('1 warning');
  });

  it('Compare: two picked, then the key-level diff in a drawer, and the files when the releases differ', async () => {
    // an earlier test's ?source= is remembered, and the drawer's read would write it back over the entry under test
    try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ }
    const { hook, searchHook, history } = memoryLocation({ path: BASE, record: true });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}><RevisionsBody view={revisionsView()} /></Router></QueryClientProvider>);
    const compare = screen.getByRole('button', { name: 'Compare' }) as HTMLButtonElement;
    expect(compare.disabled).toBe(true);
    fireEvent.click(screen.getByRole('checkbox', { name: 'Pick r2 to compare' }));
    fireEvent.click(screen.getByRole('checkbox', { name: 'Pick r1 to compare' }));
    expect(compare.disabled).toBe(false);
    fireEvent.click(compare);
    // older → newer, whichever was picked first
    expect(history.join(' ')).toMatch(/[?&]peek=compare%3Ar1\.\.r2(&|$| )/);
    view.unmount();
    wrap(`${BASE}?peek=compare:r1..r2&source=mock`, <RevisionsBody view={revisionsView()} />);
    const drawer = screen.getByRole('dialog', { name: 'Compare r1 → r2' });
    const keys = await within(drawer).findByRole('list', { name: 'Keys' });
    const rows = Array.from(keys.children) as HTMLElement[];
    expect(rows.map((r) => [r.getAttribute('data-kind'), r.querySelector('[class*="mono"]')!.textContent])).toEqual([
      ['changed', 'app.budget.session_micros'],
      ['added', 'role.escalate'],
      ['changed', 'prompt.triage'],
    ]);
    expect(rows[0]!.textContent).toMatch(/80000→100000/);
    // a long value opens read-only in the JSON editor
    fireEvent.click(within(rows[1]!).getByRole('button', { name: "Show role.escalate's values" }));
    expect(within(rows[1]!).getByText('After')).toBeTruthy();
    const files = within(drawer).getByRole('region', { name: 'Files' });
    expect(within(files).getAllByRole('listitem').map((f) => f.textContent)).toEqual(['~app.ts+1 −1', '~actors/triage.ts+1 −0', '~sheet.md+1 −0']);
  });
});

describe('a revision\'s page', () => {
  it('the head: the eyebrow, r2 with its release, label and ingresses; the fact line; the note; no verbs', async () => {
    wrap(`${BASE}/r2?source=mock`, <Revision name="support" number="r2" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'r2' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Revision');
    expect(Array.from(title.parentElement!.children).slice(1).map((t) => t.textContent)).toEqual(['code:0.1.0-dev.1', 'label:latest', 'latest', 'canary', 'partners']);
    const line = header.querySelector('p')!;
    expect(line.textContent).toMatch(/published 3d ago by richard.*parent r1.*release 0\.1\.0-dev\.1.*build.*a41f7c2e.*41 sessions pinned, 11 running.*Releases \(3\)/);
    // the release is its page's address, a plain click peeks its drawer here
    const release = within(line).getByRole('link', { name: '0.1.0-dev.1' });
    expect(release.getAttribute('href')).toMatch(/\/revisions\/releases\/0\.1\.0-dev\.1$/);
    expect(release.hasAttribute('data-peek')).toBe(true);
    expect(within(line).getByRole('link', { name: 'r1' }).getAttribute('href')).toMatch(/\/revisions\/r1$/);
    expect(within(header).getByText('“escalate role; triage prompt v4; a bigger pool”')).toBeTruthy();
    expect(within(header).queryByRole('group')).toBeNull();
  });

  it('the tree: the groups in the schema\'s order, role.* as Access, each with its count and changes', () => {
    wrap(`${BASE}/r2`, <RevisionBody view={revisionView('support', 'r2')!} />);
    const config = screen.getByRole('region', { name: 'Configuration' });
    expect(within(config).getByText('50 keys · 3 changed against r1')).toBeTruthy();
    const heads = Array.from(config.querySelectorAll('[data-group] > button'));
    expect(heads.map((b) => b.querySelector('[id^="group-"]')!.textContent)).toEqual(['App-wide', 'Access', 'Models', 'Actors', 'Prompts', 'Tools', 'Vars', 'Schedules', 'Capabilities', 'Endpoints']);
    expect(heads[1]!.textContent).toMatch(/Accessrole\.\*3 keys1 changed/);
    // a group folds
    fireEvent.click(heads[2]!);
    expect(heads[2]!.getAttribute('aria-expanded')).toBe('false');
    expect(within(config).queryByRole('button', { name: 'model.smart.model' })).toBeNull();
  });

  it('a key\'s row: its key, its value short, the document it comes from, and its change mark', () => {
    wrap(`${BASE}/r2`, <RevisionBody view={revisionView('support', 'r2')!} />);
    const row = (key: string) => screen.getByRole('button', { name: key }).closest('li')!;
    const budget = row('app.budget.session_micros');
    expect(budget.getAttribute('data-changed')).toBe('changed');
    expect(Array.from(budget.querySelectorAll('[class*="keyTags"] > span'), (t) => t.textContent)).toEqual(['override', 'changed']);
    expect(within(budget).getByText('session_micros')).toBeTruthy();
    expect(within(budget).getByText('100000')).toBeTruthy();
    expect(row('model.smart.model').textContent).toMatch(/claude-sonnet-5environment$/);
    expect(row('app.steps.cap').textContent).toMatch(/2000default$/);
    // a one-child chain folds into one step of the tree
    expect(within(row('actor.archivist.lifetime.max')).getByText('archivist.lifetime.max')).toBeTruthy();
    // a long value reads by its size
    expect(within(row('app.caps')).getByText('2 items')).toBeTruthy();
  });

  it('Access: each role as a sentence beside what the release declares', () => {
    wrap(`${BASE}/r2`, <RevisionBody view={revisionView('support', 'r2')!} />);
    const escalate = screen.getByRole('button', { name: 'role.escalate' }).closest('li')!;
    expect(escalate.textContent).toContain('escalate admits attribute tier=enterprise');
    expect(escalate.textContent).toContain('declared by the release, seated at triage');
    expect(escalate.getAttribute('data-changed')).toBe('added');
    expect(screen.getByRole('button', { name: 'role.customer' }).closest('li')!.textContent).toContain('customer admits the customer and anonymous audiences');
  });

  it('a key opens on its facts: the long value read-only, the parent\'s value, the default, the recipe; an environment\'s key points at Settings', () => {
    wrap(`${BASE}/r2`, <RevisionBody view={revisionView('support', 'r2')!} />);
    fireEvent.click(screen.getByRole('button', { name: 'app.caps' }));
    const caps = screen.getByRole('button', { name: 'app.caps' }).closest('li')!;
    const editor = within(caps).getByRole('textbox', { name: 'Value' }) as HTMLTextAreaElement;
    expect(editor.readOnly).toBe(true);
    expect(JSON.parse(editor.value)).toHaveLength(2);
    // how to change it: a prompt for a coding agent first, the command it runs under it
    expect(within(caps).getByRole('group', { name: 'To change it, ask your coding agent' }).querySelector('p')!.textContent).toMatch(/^In the Arbor app support, stage a new value for app\.caps into the local environment's draft/);
    expect(caps.querySelector('details code')!.textContent).toMatch(/^arbor settings set app\.caps='\[.*\]' --env local$/);
    fireEvent.click(screen.getByRole('button', { name: 'app.budget.session_micros' }));
    const budget = screen.getByRole('button', { name: 'app.budget.session_micros' }).closest('li')!;
    expect(budget.textContent).toMatch(/In r180000/);
    expect(budget.textContent).toMatch(/Default50000/);
    expect(budget.textContent).toContain('arbor settings set app.budget.session_micros=100000 --env local');
    fireEvent.click(screen.getByRole('button', { name: 'http.orders.url' }));
    const url = screen.getByRole('button', { name: 'http.orders.url' }).closest('li')!;
    expect(within(url).getByRole('link', { name: 'Settings' }).getAttribute('href')).toMatch(/\/apps\/support\/settings$/);
    expect(url.textContent).not.toContain('arbor settings set');
  });

  it('only changes keeps the rows that differ from the parent', () => {
    wrap(`${BASE}/r2?only=changes`, <RevisionBody view={revisionView('support', 'r2')!} />);
    const config = screen.getByRole('region', { name: 'Configuration' });
    expect((within(config).getByRole('switch') as HTMLInputElement).checked).toBe(true);
    expect(within(config).getAllByRole('button', { expanded: false }).map((b) => b.getAttribute('aria-label')).filter(Boolean))
      .toEqual(['app.budget.session_micros', 'role.escalate', 'prompt.triage']);
  });

  it('?key= highlights a key and opens it', () => {
    wrap(`${BASE}/draft?key=actor.triage.model.reasoning`, <RevisionBody view={revisionView('support', 'draft')!} />);
    const row = screen.getByRole('button', { name: 'actor.triage.model.reasoning' }).closest('li')!;
    expect(row.hasAttribute('data-highlight')).toBe(true);
    expect(screen.getByRole('button', { name: 'actor.triage.model.reasoning' }).getAttribute('aria-expanded')).toBe('true');
  });

  it('the draft\'s page: Draft, its staging, its verbs, its pending keys marked staged', () => {
    wrap(`${BASE}/draft`, <RevisionBody view={revisionView('support', 'draft')!} />);
    const title = screen.getByRole('heading', { level: 1, name: 'Draft' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Draft');
    const header = title.closest('header')!;
    expect(header.querySelector('p')!.textContent).toMatch(/last staged by richard 2h ago.*based on r2.*publishes as r3/);
    expect(within(header).getAllByRole('button').map((b) => b.textContent)).toContain('Publish as r3');
    expect(screen.getByText('50 keys · 3 staged against r2')).toBeTruthy();
    const prompt = screen.getByRole('button', { name: 'prompt.triage' }).closest('li')!;
    expect(prompt.textContent).toMatch(/store:triage@v5overridestaged$/);
  });

  it('a prompt key opens its text in a drawer, and says what its tag names now', () => {
    wrap(`${BASE}/r2?peek=prompt:front`, <RevisionBody view={revisionView('support', 'r2')!} />);
    const drawer = screen.getByRole('dialog', { name: 'front' });
    expect(drawer.textContent).toMatch(/store:front@stable.*version v6.*by richard/);
    expect(within(drawer).getByText(/The tag stable names v6 now/)).toBeTruthy();
    expect(within(drawer).getByText(/You are the front desk/)).toBeTruthy();
  });

  it('the release opens as a drawer (its head and files, Open page); the foot leads to Releases', async () => {
    wrap(`${BASE}/r2?peek=release:0.1.0-dev.1&source=mock`, <RevisionBody view={revisionView('support', 'r2')!} />);
    const drawer = screen.getByRole('dialog', { name: '0.1.0-dev.1' });
    expect(within(drawer).getByRole('link', { name: 'Open page' }).getAttribute('href')).toMatch(/\/revisions\/releases\/0\.1\.0-dev\.1$/);
    const files = await within(drawer).findByRole('region', { name: 'Files' });
    expect(within(files).getAllByRole('listitem')).toHaveLength(7);
    expect(within(screen.getByRole('region', { name: 'Releases' })).getByRole('link', { name: '3 releases' }).getAttribute('href')).toMatch(/\/revisions\/releases$/);
  });

  it('a revision the app does not have is the error state', async () => {
    wrap(`${BASE}/r9?source=mock`, <Revision name="support" number="r9" />);
    const alert = await screen.findByRole('alert');
    expect(within(alert).getByText(/not_found\.revision/)).toBeTruthy();
  });
});

describe('Releases', () => {
  it('the list: newest first, each its version, the revisions pinning it, the change line, what it declares, its build, when', async () => {
    wrap(`${BASE}/releases?source=mock`, <Releases name="support" />);
    const list = await screen.findByRole('region', { name: 'Releases' });
    const rows = within(list).getAllByRole('listitem');
    expect(rows.map((r) => r.querySelector('button')!.textContent)).toEqual(['0.1.0-dev.2', '0.1.0-dev.1', '0.1.0-dev.0']);
    expect(rows[0]!.textContent).toMatch(/not in a revision.*contract changed.*2 files · a new tool \(check_warranty\)/);
    expect(rows[0]!.textContent).toContain('roots front, archivist · schedules nightly-digest · uses memory, artifacts, schedules');
    expect(rows[0]!.textContent).toMatch(/5e0c1a7f.*KB · sdk 0\.9\.4.*40m ago.*by local/);
    expect(within(rows[1]!).getByRole('link', { name: 'r2' }).getAttribute('href')).toMatch(/\/revisions\/r2$/);
    expect(rows[2]!.textContent).toContain('the first release');
  });

  it('a release opens as its drawer: the head, what it declares, the files against the one before', async () => {
    wrap(`${BASE}/releases?peek=release:0.1.0-dev.2&source=mock`, <ReleasesBody view={releasesView()} />);
    const drawer = screen.getByRole('dialog', { name: '0.1.0-dev.2' });
    const declares = await within(drawer).findByRole('region', { name: 'Declares' });
    expect(declares.textContent).toMatch(/Actorsfront agent on fast.*triage agent on smart · lookup_order, issue_refund, check_warranty.*archivist relay/);
    const files = within(within(drawer).getByRole('region', { name: 'Files' })).getAllByRole('listitem');
    expect(files.filter((f) => f.querySelector('[aria-label="added"], [aria-label="changed"]')).map((f) => f.textContent)).toEqual([
      expect.stringMatching(/^~actors\/triage\.ts/),
      expect.stringMatching(/^\+tools\/warranty\.ts/),
    ]);
    // the drawer stops at the file list: no sources
    expect(drawer.querySelector('pre')).toBeNull();
  });

  it('a release\'s page adds the sources, a file opening on its text', async () => {
    wrap(`${BASE}/releases/0.1.0-dev.2?source=mock`, <Release name="support" version="0.1.0-dev.2" />);
    expect(await screen.findByRole('heading', { level: 1, name: '0.1.0-dev.2' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'tools/warranty.ts source' }));
    expect(document.querySelector('pre')!.textContent).toContain("tool('check_warranty'");
  });
});

describe('the configuration tree', () => {
  const k = (key: string, change?: ConfigKey['change']): ConfigKey => ({ key, type: 'string', home: 'any', origin: 'default', effective: 'x', ...(change ? { change } : {}) });

  it('groups by the first segment in the order the keys come, folding one-child chains', () => {
    const groups = groupsOf([k('app.steps.cap'), k('app.steps.grace'), k('role.a'), k('app.caps'), k('actor.t.model.reasoning'), k('actor.t.caps')]);
    expect(groups.map((g) => [g.name, g.title, g.count])).toEqual([['app', 'App-wide', 3], ['role', 'Access', 1], ['actor', 'Actors', 2]]);
    const actor = groups[2]!;
    expect(actor.items).toHaveLength(1);
    expect(actor.items[0]).toMatchObject({ kind: 'node', label: 't' });
    expect(placed(actor.items).map((p) => [p.item.label, p.ancestors, p.last])).toEqual([
      ['t', [], true], ['model.reasoning', [false], false], ['caps', [false], true],
    ]);
  });

  it('only changes drops unchanged keys and empty groups, but counts every key', () => {
    const groups = groupsOf([k('app.a'), k('app.b', 'changed'), k('role.x')], { onlyChanges: true });
    expect(groups.map((g) => [g.name, g.count, g.changed, g.items.length])).toEqual([['app', 2, 1, 1]]);
  });

  it('short values, long values, a changed list, the change line, the access sentence', () => {
    expect(shortValue(['a', 'b'])).toBe('a, b');
    expect(shortValue([{ a: 1 }])).toBe('1 item');
    expect(shortValue({ a: 1, b: 2 })).toBe('2 keys');
    expect(isLong('x'.repeat(57))).toBe(true);
    expect(changedValue([{ a: 1 }, { b: 2 }], [{ a: 1 }, { b: 3 }])).toBe('1 of 2 items changed');
    expect(changeLine({ added: 0, changed: 0, removed: 1 })).toBe('−1 key · release unchanged');
    // the node's view counts no files on a release move
    expect(changeLine({ added: 0, changed: 0, removed: 0, release: { from: 'a', to: 'b' } })).toBe('no keys changed · release a → b');
    expect(changeLine({ added: 49, changed: 0, removed: 0, first: true })).toBe('the first revision · 49 keys');
    expect(accessSentence('dm', [{ attrs: { groups: 'rpg-dm' } }, 'employee'])).toBe('dm admits the employee audience and attribute groups=rpg-dm');
    expect(accessSentence('none', [])).toBe('none admits no one');
  });
});

describe('the API source', () => {
  // the node's catalog views, as a real node sent them (data/api/__fixtures__), answered by a stubbed fetch
  const answer = (routes: Record<string, unknown>) => vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const path = new URL(String(input), 'http://console.test').pathname;
    const body = routes[path];
    return body
      ? new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
      : new Response(JSON.stringify({ code: 'not_found.route', reason: path }), { status: 404 });
  });
  afterEach(() => vi.restoreAllMocks());
  const CARE = '/apps/care/revisions';

  it('the list reads view/revisions: every revision newest first, its release move, no benchmark profile the view lacks', async () => {
    answer({ [`/v1/admin/apps/${APP}/view/revisions`]: revisionsJson });
    wrap(`${CARE}?source=api`, <Revisions name="care" />);
    const history = await screen.findByRole('region', { name: 'History' });
    const rows = within(history).getAllByRole('listitem');
    expect(rows.map((r) => r.querySelector('a')!.textContent)).toEqual(['r3', 'r2', 'r1']);
    expect(rows[0]!.textContent).toMatch(/release 0\.1\.0-dev\.1 → 0\.1\.0-dev\.2(?!,)/);
    expect(rows[0]!.textContent).toMatch(/by arbor-node/);
    expect(rows[2]!.textContent).toMatch(/the first revision/);
    expect(history.textContent).not.toMatch(/green|not run/);
    // nothing staged: how a change gets here is the change guide's
    expect(within(screen.getByRole('region', { name: 'Draft' })).getByRole('button', { name: 'How do I change this?' })).toBeTruthy();
  });

  it('the change guide, deep-linked (?peek=change:draft): stage, review, publish, each a prompt with its command on the environment the view names', async () => {
    answer({ [`/v1/admin/apps/${APP}/view/revisions`]: revisionsJson });
    wrap(`${CARE}?peek=change:draft&source=api`, <Revisions name="care" />);
    const guide = await screen.findByRole('dialog', { name: 'Change care\'s configuration' });
    expect(within(guide).getAllByRole('group', { name: 'Ask your coding agent' })).toHaveLength(3);
    expect(Array.from(guide.querySelectorAll('details code'), (c) => c.textContent)).toEqual(['arbor settings set <key>=<value> --env local', 'arbor draft review --env local', 'arbor draft publish --env local --note "<what it is for>"']);
  });

  it('Compare reads view/compare by the two revisions\' numbers and draws the keys r2 added', async () => {
    const spy = answer({ [`/v1/admin/apps/${APP}/view/revisions`]: revisionsJson, [`/v1/admin/apps/${APP}/view/compare`]: compareJson });
    wrap(`${CARE}?peek=compare:r1..r2&source=api`, <Revisions name="care" />);
    const drawer = await screen.findByRole('dialog', { name: 'Compare r1 → r2' });
    const keys = await within(drawer).findByRole('list', { name: 'Keys' });
    expect(keys.children).toHaveLength(compareJson.keys.length);
    expect(Array.from(keys.children).every((r) => r.getAttribute('data-kind') === 'added')).toBe(true);
    expect(drawer.textContent).toMatch(/release 0\.1\.0-dev\.1 unchanged/);
    expect(within(drawer).queryByRole('region', { name: 'Files' })).toBeNull();
    expect(spy.mock.calls.map((c) => String(c[0]))).toContain(`/v1/admin/apps/${APP}/view/compare?a=1&b=2`);
  });

  it('Compare across a release move with no file changed says so, from the node\'s empty list', async () => {
    answer({ [`/v1/admin/apps/${APP}/view/revisions`]: revisionsJson, [`/v1/admin/apps/${APP}/view/compare`]: compare23Json });
    wrap(`${CARE}?peek=compare:r2..r3&source=api`, <Revisions name="care" />);
    const drawer = await screen.findByRole('dialog', { name: 'Compare r2 → r3' });
    const files = await within(drawer).findByRole('region', { name: 'Files' });
    expect(files.textContent).toMatch(/no file changed between the two releases/);
    expect(within(drawer).getByText('the two configurations are the same')).toBeTruthy();
  });

  it('a revision\'s page reads view/configuration and draws its keys, with none of the facts the view lacks', async () => {
    const spy = answer({ [`/v1/admin/apps/${APP}/view/configuration`]: configuration });
    wrap(`${CARE}/r2?source=api`, <Revision name="care" number="r2" />);
    expect(await screen.findByRole('heading', { level: 1, name: 'r2' })).toBeTruthy();
    expect(String(spy.mock.calls[0]![0])).toBe(`/v1/admin/apps/${APP}/view/configuration?revision=2`);
    const facts = screen.getByRole('heading', { level: 1 }).closest('header')!.querySelector('p')!.textContent!;
    expect(facts).toMatch(/parent r1.*release 0\.1\.0-dev\.1.*Releases$/);
    expect(facts).not.toMatch(/published|build|sessions pinned/);
    const config = screen.getByRole('region', { name: 'Configuration' });
    expect(config.textContent).toMatch(new RegExp(`47 keys · ${configuration.diff.length} changed against r1`));
    expect(within(config).getByRole('button', { name: 'role.user' })).toBeTruthy();
    // the keys the environment sets carry their origin
    expect(within(config).getAllByText('environment').length).toBeGreaterThan(0);
  });

  it('Releases reads view/releases: each release, its build, when, by whom, and the revisions pinning it', async () => {
    answer({ [`/v1/admin/apps/${APP}/view/releases`]: releasesJson });
    wrap(`${CARE}/releases?source=api`, <Releases name="care" />);
    const list = await screen.findByRole('region', { name: 'Releases' });
    const rows = within(list).getAllByRole('listitem');
    expect(rows.map((r) => r.querySelector('button')!.textContent)).toEqual(['0.1.0-dev.2', '0.1.0-dev.1']);
    expect(within(rows[1]!).getByRole('link', { name: 'r2' })).toBeTruthy();
    expect(rows[1]!.textContent).toMatch(/e614e1c2.*by arbor-node/);
    expect(rows[1]!.textContent).not.toMatch(/sdk|the first release/);
  });

  it('a release\'s page reads view/release-tree: its digest, size and files, no declarations', async () => {
    answer({ [`/v1/admin/apps/${APP}/view/release-tree`]: tree });
    wrap(`${CARE}/releases/0.1.0-dev.1?source=api`, <Release name="care" version="0.1.0-dev.1" />);
    expect(await screen.findByRole('heading', { level: 1, name: '0.1.0-dev.1' })).toBeTruthy();
    expect(screen.queryByRole('region', { name: 'Declares' })).toBeNull();
    const files = within(screen.getByRole('region', { name: 'Files' })).getAllByRole('listitem');
    expect(files.map((f) => f.textContent)).toEqual([expect.stringMatching(/^app\.ts/)]);
  });
});
