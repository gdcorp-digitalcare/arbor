// The Revisions API mappers against bodies a real node sent (the design-kit
// node, 2026-11-09: care, examples/care-ts, r2 on release 0.1.0-dev.1, r3 on
// 0.1.0-dev.2, no draft staged; the catalog views recaptured with their as_of
// and the configuration's origins), and the draft's mapping against a body
// written to the handoff's shape (no app on the node had a draft).
import { afterEach, describe, expect, it, vi } from 'vitest';
import { compare, compareOf, release, releaseOf, releasesOf, revision, revisionOf, revisionsList, revisionsListOf } from '../revisions';
import type { WireCompare, WireConfigurationO as WireConfiguration, WireReleaseTreeO as WireReleaseTree, WireReleasesO as WireReleases, WireRevisions } from '../appWire';
import revisionsJson from '../__fixtures__/view-revisions-care.json';
import compare12 from '../__fixtures__/view-compare-care-1-2.json';
import compare23 from '../__fixtures__/view-compare-care-2-3.json';
import configuration from '../__fixtures__/view-configuration.json';
import releasesJson from '../__fixtures__/view-releases.json';
import tree from '../__fixtures__/view-release-tree.json';

/** The app the fixtures are of; a path is written with it as a placeholder, so ui/ui_test.go reads it as the route it is. */
const APP = 'care';

const CONFIG = configuration as unknown as WireConfiguration;
const RELEASES = releasesJson as unknown as WireReleases;
const TREE = tree as unknown as WireReleaseTree;
const LIST = revisionsJson as unknown as WireRevisions;
const C12 = compare12 as unknown as WireCompare;
const C23 = compare23 as unknown as WireCompare;
const AT = '2026-11-09T23:00:00.000Z';

describe('view/configuration as a revision\'s page', () => {
  const v = revisionOf(CONFIG, AT);

  it('heads it rN on its release, the parent the revision before, and invents none of the publish facts', () => {
    // the view's own moment, not the body's arrival
    expect(v.asOf).toBe(CONFIG.as_of);
    expect(revisionOf({ ...CONFIG, as_of: undefined }, AT).asOf).toBe(AT);
    // the environment the view names (`env`), never the console's host
    expect(v.app).toEqual({ name: 'care', environment: 'local' });
    expect(revisionOf({ ...CONFIG, env: 'staging' }, AT).app.environment).toBe('staging');
    expect(v.head).toEqual({ number: 'r2', state: 'published', release: '0.1.0-dev.1', parent: 'r1' });
    expect(v.roles).toBeUndefined();
    expect(v.prompts).toBeUndefined();
    expect(v.routes).toEqual({ publish: 'draft.publish', discard: 'draft.discard' });
  });

  it('lists every key the revision sets, in the schema\'s order, and none of the leaves nothing sets', () => {
    expect(v.keys).toHaveLength(47);
    expect(v.keys.every((k) => k.effective !== null && k.effective !== undefined)).toBe(true);
    expect(v.keys.map((k) => k.key).slice(0, 2)).toEqual(['app.budget.session_micros', 'app.budget.soft_pct']);
    expect(v.keys.find((k) => k.key === 'app.caps')).toBeUndefined();
  });

  it('marks each key the diff names against the parent, and keeps the bundle\'s default beside a key', () => {
    const changed = v.keys.filter((k) => k.change);
    expect(changed.map((k) => k.key).sort()).toEqual(CONFIG.diff.map((c) => c.key).sort());
    expect(changed.every((k) => k.change === 'added' && k.before === undefined)).toBe(true);
    expect(v.keys.find((k) => k.key === 'app.budget.session_micros')).toEqual({ key: 'app.budget.session_micros', type: 'int', home: 'any', origin: 'environment', effective: 500000, change: 'added' });
    const soft = v.keys.find((k) => k.key === 'app.budget.soft_pct')!;
    expect(soft.change).toBeUndefined();
    expect(soft.default).toEqual(soft.effective);
  });

  it('names the document each key the environment sets comes from; a bundle default has none; no sentence: the view carries none', () => {
    const role = v.keys.find((k) => k.key === 'role.user')!;
    expect(role).toMatchObject({ home: 'any', origin: 'environment', effective: ['anonymous', 'customer', 'employee'] });
    expect(role.type).toBeUndefined();
    expect(v.keys.filter((k) => k.origin === 'environment').map((k) => k.key).sort()).toEqual(CONFIG.diff.map((c) => c.key).sort());
    expect(v.keys.find((k) => k.key === 'app.budget.soft_pct')!.origin).toBeUndefined();
    expect(v.keys.some((k) => k.description !== undefined)).toBe(false);
    expect(v.keys.find((k) => k.key === 'model.fast.model')!.home).toBe('environment');
  });

  it('reads a changed and a removed key, a removed map entry under the home of the field above it', () => {
    const w: WireConfiguration = {
      ...CONFIG,
      diff: [
        { key: 'app.budget.session_micros', change: 'changed', from: 250000, to: 500000 },
        { key: 'model.gone.model', change: 'removed', from: 'qwen', to: null },
      ],
    };
    const keys = revisionOf(w, AT).keys;
    expect(keys.find((k) => k.key === 'app.budget.session_micros')).toMatchObject({ change: 'changed', before: 250000, effective: 500000 });
    expect(keys.at(-1)).toEqual({ key: 'model.gone.model', home: 'environment', change: 'removed', before: 'qwen' });
  });
});

describe('view/configuration?draft=true as the draft\'s page', () => {
  const draft: WireConfiguration = {
    env: 'local', app: 'care', revision: null, release: '0.1.0-dev.1', settings_version: 1, previous: null,
    draft: { version: 3, base_revision: 2, release: '', note: 'a smarter front' },
    fields: [{
      key: 'app', path: 'app', type: 'object', home: 'any', fields: [
        { key: 'app.budget.session_micros', path: 'app.budget.session_micros', type: 'int', home: 'any', default: null, override: 500000, effective: 500000, pending: 750000, changed: true },
        { key: 'app.budget.soft_pct', path: 'app.budget.soft_pct', type: 'int', home: 'any', default: 80, override: null, effective: 80 },
        { key: 'app.caps', path: 'app.caps', type: 'list', home: 'any', default: null, override: null, effective: null, pending: [{ kind: 'steps', limit: 40 }], changed: true },
        { key: 'app.tools.mock', path: 'app.tools.mock', type: 'enum', home: 'any', default: 'off', override: 'on', effective: 'on', pending: null, changed: true },
      ],
    }],
    diff: [
      { key: 'app.budget.session_micros', change: 'changed', from: 500000, to: 750000 },
      { key: 'app.caps', change: 'added', from: null, to: [{ kind: 'steps', limit: 40 }] },
      { key: 'app.tools.mock', change: 'removed', from: 'on', to: null },
    ],
  };
  const v = revisionOf(draft, AT);

  it('heads it the draft, based on its base revision, with its note; no staging facts, no next number', () => {
    expect(v.head).toEqual({ number: 'draft', state: 'draft', release: '0.1.0-dev.1', note: 'a smarter front', parent: 'r2' });
  });

  it('reads each staged key as its pending value against what runs now', () => {
    expect(v.keys).toEqual([
      { key: 'app.budget.session_micros', type: 'int', home: 'any', effective: 750000, change: 'changed', before: 500000 },
      { key: 'app.budget.soft_pct', type: 'int', home: 'any', effective: 80, default: 80 },
      { key: 'app.caps', type: 'list', home: 'any', effective: [{ kind: 'steps', limit: 40 }], change: 'added' },
      { key: 'app.tools.mock', type: 'enum', home: 'any', default: 'off', change: 'removed', before: 'on' },
    ]);
  });
});

describe('view/revisions as the list', () => {
  const v = revisionsListOf(LIST);

  it('heads it on the view\'s moment and the environment it names; no draft staged, no release unpublished', () => {
    expect(v.asOf).toBe(LIST.as_of);
    expect(v.app).toEqual({ name: 'care', environment: 'local' });
    expect(v.draft).toBeUndefined();
    expect(v.unpublished).toEqual([]);
    expect(v.keys).toEqual({ in: 'latest', keys: LIST.keys.keys });
  });

  it('lists every revision newest first as rN, with what serves it, its sessions and its counts; no benchmark profile', () => {
    expect(v.revisions.map((r) => r.number)).toEqual(['r3', 'r2', 'r1']);
    expect(v.revisions[0]).toEqual({
      number: 'r3', release: '0.1.0-dev.2', publishedAt: LIST.revisions[0]!.published_at, publishedBy: 'arbor-node',
      labels: ['latest'], ingresses: ['latest'], sessions: { pinned: 1, running: 1 },
      changes: { added: 0, changed: 0, removed: 0, release: { from: '0.1.0-dev.1', to: '0.1.0-dev.2' } }, warnings: 0,
    });
    expect(v.revisions[1]!.changes).toEqual({ added: 17, changed: 0, removed: 0 });
    expect(v.revisions[2]!.changes.first).toBe(true);
    expect(v.revisions.every((r) => r.benchmarks === undefined)).toBe(true);
  });

  it('a staged draft: its base and next as rN, its changes as key changes, its review in words, its ingress moves', () => {
    const w: WireRevisions = { ...LIST, draft: {
      base_revision: 3, base_moved: false, next: 4, staged_at: '2026-11-10T01:00:00Z', staged_by: 'richard',
      changes: [{ key: 'app.budget.session_micros', change: 'changed', from: 500000, to: 750000 }, { key: 'var.X', change: 'added', from: null, to: 'y' }],
      warnings: [{ field: 'var.Y', code: 'unset', message: 'var.Y is unset' }], blocks: [],
      ingress_moves: [{ ingress: 'latest', from: { kind: 'revision', revision: 3 }, to: { kind: 'revision', revision: 4 } }],
    } };
    expect(revisionsListOf(w).draft).toEqual({
      base: 'r3', baseMoved: false, next: 'r4', stagedBy: 'richard', stagedAt: '2026-11-10T01:00:00Z',
      changes: [
        { key: 'app.budget.session_micros', kind: 'changed', before: 500000, after: 750000 },
        { key: 'var.X', kind: 'added', after: 'y' },
      ],
      warnings: ['var.Y is unset'], blocks: [],
      ingressMoves: [{ ingress: 'latest', from: 'r3', to: 'r4' }],
    });
  });
});

describe('view/compare as Compare', () => {
  it('r1 → r2: the sides as rN on one release, every key r2 added with its value, and no files', () => {
    const v = compareOf(C12);
    expect(v.a).toEqual({ number: 'r1', release: '0.1.0-dev.1' });
    expect(v.b).toEqual({ number: 'r2', release: '0.1.0-dev.1' });
    expect(v.keys).toHaveLength(17);
    expect(v.keys[0]).toEqual({ key: 'app.budget.session_micros', kind: 'added', after: 500000 });
    expect(v.keys.every((k) => k.kind === 'added' && !('before' in k))).toBe(true);
    // the node sends `files: []` for one release; the page's file diff is two releases'
    expect(C12.files).toEqual([]);
    expect(v.files).toBeUndefined();
  });

  it('r2 → r3: the release moved and no key or file changed: both lists as the node sends them, empty', () => {
    expect([C23.keys, C23.files]).toEqual([[], []]);
    const v = compareOf(C23);
    expect(v.keys).toEqual([]);
    expect(v.a.release).not.toBe(v.b.release);
    expect(v.files).toEqual([]);
  });

  it('a file\'s change and its line counts; a changed and a removed key', () => {
    const v = compareOf({ ...C23, keys: [{ key: 'a', change: 'changed', from: 1, to: 2 }, { key: 'b', change: 'removed', from: 'x', to: null }], files: [{ path: 'app.ts', change: 'changed', plus: 2, minus: 1, diff: '' }] });
    expect(v.keys).toEqual([{ key: 'a', kind: 'changed', before: 1, after: 2 }, { key: 'b', kind: 'removed', before: 'x' }]);
    expect(v.files).toEqual([{ path: 'app.ts', kind: 'changed', plus: 2, minus: 1 }]);
  });
});

describe('view/releases as Releases', () => {
  it('lists each release with its build, when and by whom, and the revisions pinning it as rN; nothing the view lacks', () => {
    const v = releasesOf(RELEASES, AT);
    expect(v.asOf).toBe(RELEASES.as_of);
    expect(v.app).toEqual({ name: 'care', environment: 'local' });
    expect(v.releases).toEqual([
      { version: '0.1.0-dev.2', at: RELEASES.releases[0]!.created_at, by: 'arbor-node', build: RELEASES.releases[0]!.digest, revisions: ['r3'] },
      { version: '0.1.0-dev.1', at: RELEASES.releases[1]!.created_at, by: 'arbor-node', build: RELEASES.releases[1]!.digest, revisions: ['r1', 'r2'] },
    ]);
    // the check counts go out snake_case now
    expect(RELEASES.releases[0]!.check).toEqual({ blocking: 0, warnings: 0 });
  });
});

describe('view/release-tree as a release', () => {
  it('heads it with its digest and the sources\' size, and lists its files depth first; no manifest, no text', () => {
    const v = releaseOf(TREE, AT);
    expect(v.asOf).toBe(TREE.as_of);
    expect(v.app).toEqual({ name: 'care', environment: 'local' });
    expect(v.release).toEqual({ version: '0.1.0-dev.1', build: TREE.digest, bytes: 3635 });
    expect(v.files).toEqual([{ path: 'app.ts', bytes: 3635 }]);
    expect(v.manifest).toBeUndefined();
    expect(v.previous).toBeUndefined();
  });

  it('walks directories before files, as the tree orders them', () => {
    const v = releaseOf({ ...TREE, tree: [
      { name: 'actors', path: 'actors', kind: 'dir', size: 30, children: [{ name: 'front.ts', path: 'actors/front.ts', kind: 'ts', size: 30 }] },
      { name: 'app.ts', path: 'app.ts', kind: 'ts', size: 10 },
    ] }, AT);
    expect(v.files.map((f) => f.path)).toEqual(['actors/front.ts', 'app.ts']);
  });
});

describe('the loaders', () => {
  afterEach(() => vi.restoreAllMocks());
  const stub = (body: unknown) => vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }));
  const pathOf = (spy: ReturnType<typeof stub>) => String(spy.mock.calls[0]![0]);

  it('reads a revision by its number, the draft by draft=true, a release by its version', async () => {
    let spy = stub(CONFIG);
    expect((await revision('care', 'r2')).head.number).toBe('r2');
    expect(pathOf(spy)).toBe(`/v1/admin/apps/${APP}/view/configuration?revision=2`);
    vi.restoreAllMocks();
    spy = stub(CONFIG);
    await revision('care', 'draft');
    expect(pathOf(spy)).toBe(`/v1/admin/apps/${APP}/view/configuration?draft=true`);
    vi.restoreAllMocks();
    spy = stub(TREE);
    await release('care', '0.1.0-dev.1');
    expect(pathOf(spy)).toBe(`/v1/admin/apps/${APP}/view/release-tree?release=0.1.0-dev.1`);
  });

  it('reads the list on view/revisions', async () => {
    const spy = stub(LIST);
    expect((await revisionsList('care')).revisions).toHaveLength(3);
    expect(pathOf(spy)).toBe(`/v1/admin/apps/${APP}/view/revisions`);
  });

  it('compares by the revisions\' numbers, and refuses the draft as a side without asking the node', async () => {
    const spy = stub(C12);
    expect((await compare('care', 'r1', 'r2')).keys).toHaveLength(17);
    expect(pathOf(spy)).toBe(`/v1/admin/apps/${APP}/view/compare?a=1&b=2`);
    vi.restoreAllMocks();
    const none = stub(C12);
    await expect(compare('care', 'r2', 'draft')).rejects.toMatchObject({ code: 'req.invalid.params' });
    expect(none).not.toHaveBeenCalled();
  });

  it('refuses a segment that is neither rN nor draft without asking the node', async () => {
    const spy = stub(CONFIG);
    await expect(revision('care', 'latest')).rejects.toMatchObject({ code: 'req.invalid.params' });
    expect(spy).not.toHaveBeenCalled();
  });
});
