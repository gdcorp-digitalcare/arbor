// The API source for an app's Revisions views, on the node's catalog views
// (GET /v1/admin/apps/{app}/view/…: operators' routes, read through the
// operator's door, infra/api.ts; docs/console-handoff.md "Catalog views for
// the console"), each mapped here to the page's shape (wire.ts →
// revisionsViews.ts):
//
//   a revision's page   view/configuration?revision=N (the draft's:
//                       ?draft=true): the configuration tree and its diff
//                       against the parent. It carries no publish facts (when,
//                       by whom, the build), no labels, ingresses or sessions,
//                       no warnings, roles or prompts: each is left absent.
//   Releases            view/releases: every release with the revisions
//                       pinning it; no SDK, size or declarations.
//   a release           view/release-tree?release=V: the build's digest, its
//                       size and its files; no manifest, no file text, no
//                       publish facts.
//
//   the list            view/revisions (docs/console-handoff.md "Console views,
//                       third pass" §5): the draft, the unpublished releases,
//                       every revision with its counts; no benchmark profile
//                       (the quality module's), no file count on a release
//                       move, no staging per key (the draft keeps one author).
//   Compare             view/compare?a=N&b=M: two published revisions' key
//                       diff (credentials redacted) and, when their releases
//                       differ, the files; the draft is not a side it takes.
//
// Every view carries its as_of, the "now" a relative time is read against;
// the moment the body arrived stands in only where one does not. A key's
// origin (the settings document its value comes from) is view/configuration's
// on each node, where the view read the documents.
import { api } from '../../../infra/api';
import { ViewError } from '../errors';
import {
  REVISIONS_ROUTES,
  type CompareView, type ConfigKey, type FileChange, type KeyValue, type SettingsOrigin, type ReleaseRow, type ReleaseView, type ReleasesView, type RevisionRow, type RevisionView, type RevisionsView,
} from '../revisionsViews';
import type { WireConfigChange, WireSourceNode } from './wire';
import type { WireCompare, WireConfigNodeO as WireConfigNode, WireConfigurationO as WireConfiguration, WireReleaseTreeO as WireReleaseTree, WireReleasesO as WireReleases, WireRevisions } from './appWire';
import { rev, targetWords } from './words';

const now = () => new Date().toISOString();
/** The app and the environment the view names (`env`, on every catalog view since the fix pass). */
const appOf = (name: string, env: string) => ({ name, environment: env });

/* The configuration tree, flattened to the page's keys. */

/** Every leaf of the tree in the schema's order, each with the home it holds. */
function leavesOf(nodes: readonly WireConfigNode[], out: WireConfigNode[] = []): WireConfigNode[] {
  for (const n of nodes) {
    if (n.fields) leavesOf(n.fields, out);
    else out.push(n);
  }
  return out;
}

/** The home of a key the tree does not list (a removed map entry): the deepest node above it, as the schema inherits it. */
function homeAbove(nodes: readonly WireConfigNode[], key: string): ConfigKey['home'] {
  let home: ConfigKey['home'] = 'any';
  let level: readonly WireConfigNode[] | undefined = nodes;
  while (level) {
    const above: WireConfigNode | undefined = level.find((n) => key.startsWith(`${n.key}.`));
    if (!above) break;
    home = above.home;
    level = above.fields;
  }
  return home;
}

const present = (v: KeyValue | undefined): v is KeyValue => v !== undefined && v !== null;

/**
 * A revision's keys: every leaf it sets (a value from its pinned settings or
 * a default), in the schema's order, each marked against the parent by the
 * diff; a key the parent had and the revision does not, as removed. The
 * hundreds of schema leaves nothing sets are left out.
 */
function revisionKeys(w: WireConfiguration): ConfigKey[] {
  const diff = new Map(w.diff.map((c) => [c.key, c]));
  const keys: ConfigKey[] = [];
  const seen = new Set<string>();
  for (const n of leavesOf(w.fields)) {
    const c = diff.get(n.key);
    if (!present(n.effective) && !c) continue;
    seen.add(n.key);
    keys.push(keyOf(n, c));
  }
  for (const c of w.diff) {
    if (!seen.has(c.key)) keys.push({ key: c.key, home: homeAbove(w.fields, c.key), ...changeOf(c) });
  }
  return keys;
}

function changeOf(c: WireConfigChange): Pick<ConfigKey, 'change' | 'before' | 'effective'> {
  return {
    change: c.change,
    ...(c.change !== 'added' ? { before: c.from } : {}),
    ...(c.change !== 'removed' ? { effective: c.to } : {}),
  };
}

/** The document a node's effective value comes from, in the page's word; none: the bundle's default, or nothing. */
const ORIGIN: Record<NonNullable<WireConfigNode['origin']>, SettingsOrigin> = { defaults: 'default', environment: 'environment', overrides: 'override' };
const originOf = (n: WireConfigNode): Pick<ConfigKey, 'origin'> => (n.origin && ORIGIN[n.origin] ? { origin: ORIGIN[n.origin] } : {});

function keyOf(n: WireConfigNode, c?: WireConfigChange): ConfigKey {
  return {
    key: n.key,
    ...(n.type ? { type: n.type } : {}),
    home: n.home,
    ...(c?.change === 'removed' ? {} : originOf(n)),
    ...(c?.change === 'removed' ? {} : { effective: n.effective ?? null }),
    ...(present(n.default) ? { default: n.default } : {}),
    ...(c ? { change: c.change, ...(c.change !== 'added' ? { before: c.from } : {}) } : {}),
  };
}

/**
 * The draft's keys: the live configuration's leaves with the draft's pending
 * value beside each key it changes. The page reads a draft's key as its
 * pending value against what runs now (before).
 */
function draftKeys(w: WireConfiguration): ConfigKey[] {
  const diff = new Map(w.diff.map((c) => [c.key, c]));
  const keys: ConfigKey[] = [];
  const seen = new Set<string>();
  for (const n of leavesOf(w.fields)) {
    const c = diff.get(n.key);
    if (!n.changed && !c) {
      if (present(n.effective)) keys.push(keyOf(n));
      continue;
    }
    seen.add(n.key);
    // a staged key's value is the draft's: the node's origin is the live value's, so it is not said
    const kind = c?.change ?? (n.pending === null ? 'removed' : present(n.effective) ? 'changed' : 'added');
    keys.push({
      key: n.key,
      ...(n.type ? { type: n.type } : {}),
      home: n.home,
      ...(kind !== 'removed' ? { effective: n.pending ?? c?.to ?? null } : {}),
      ...(present(n.default) ? { default: n.default } : {}),
      change: kind,
      ...(kind !== 'added' ? { before: c ? c.from : n.effective ?? null } : {}),
    });
  }
  for (const c of w.diff) {
    if (!seen.has(c.key)) keys.push({ key: c.key, home: homeAbove(w.fields, c.key), ...changeOf(c) });
  }
  return keys;
}

/** view/configuration as a revision's page (or the draft's). */
export function revisionOf(w: WireConfiguration, arrived: string = now()): RevisionView {
  const d = w.draft;
  const parent = d ? rev(d.base_revision) : rev(w.previous ?? undefined);
  const note = d?.note;
  return {
    asOf: w.as_of ?? arrived,
    app: appOf(w.app, w.env),
    head: {
      number: d ? 'draft' : rev(w.revision ?? undefined),
      state: d ? 'draft' : 'published',
      release: w.release,
      ...(note ? { note } : {}),
      ...(parent ? { parent } : {}),
    },
    keys: d ? draftKeys(w) : revisionKeys(w),
    routes: { publish: REVISIONS_ROUTES.publish, discard: REVISIONS_ROUTES.discard },
  };
}

/* The list. */

/** view/revisions as the Revisions page. */
export function revisionsListOf(w: WireRevisions): RevisionsView {
  const d = w.draft;
  return {
    asOf: w.as_of,
    app: appOf(w.app, w.env),
    ...(d ? {
      draft: {
        base: rev(d.base_revision),
        baseMoved: d.base_moved,
        ...(d.release ? { release: d.release } : {}),
        next: rev(d.next),
        ...(d.staged_by ? { stagedBy: d.staged_by } : {}),
        stagedAt: d.staged_at,
        ...(d.note ? { note: d.note } : {}),
        changes: d.changes.map((c) => ({
          key: c.key, kind: c.change,
          ...(c.change !== 'added' ? { before: c.from } : {}),
          ...(c.change !== 'removed' ? { after: c.to } : {}),
        })),
        warnings: d.warnings.map((x) => x.message),
        blocks: d.blocks.map((x) => x.message),
        ingressMoves: d.ingress_moves.map((m) => ({ ingress: m.ingress, ...(m.from ? { from: targetWords(m.from) } : {}), ...(m.to ? { to: targetWords(m.to) } : {}) })),
      },
    } : {}),
    unpublished: w.unpublished.map((u) => ({ version: u.version, at: u.created_at, ...(u.created_by ? { by: u.created_by } : {}) })),
    revisions: w.revisions.map((r): RevisionRow => ({
      number: rev(r.number),
      release: r.release,
      publishedAt: r.published_at,
      ...(r.published_by ? { publishedBy: r.published_by } : {}),
      ...(r.note ? { note: r.note } : {}),
      labels: r.labels,
      ingresses: r.ingresses,
      sessions: { pinned: r.sessions.pinned, running: r.sessions.running },
      changes: {
        added: r.changes.added, changed: r.changes.changed, removed: r.changes.removed,
        ...(r.changes.release ? { release: { from: r.changes.release.from, to: r.changes.release.to } } : {}),
        ...(r.changes.first ? { first: true } : {}),
      },
      warnings: r.warnings,
    })),
    keys: { in: w.keys.in, keys: w.keys.keys },
    routes: { publish: REVISIONS_ROUTES.publish, discard: REVISIONS_ROUTES.discard },
  };
}

/* Compare. */

const fileKind = (c: string): FileChange['kind'] => (c === 'added' || c === 'removed' ? c : 'changed');

/** view/compare as the Compare drawer. */
export function compareOf(w: WireCompare): CompareView {
  return {
    a: { number: rev(w.a.revision), release: w.a.release },
    b: { number: rev(w.b.revision), release: w.b.release },
    keys: w.keys.map((c) => ({
      key: c.key, kind: c.change,
      ...(c.change !== 'added' ? { before: c.from } : {}),
      ...(c.change !== 'removed' ? { after: c.to } : {}),
    })),
    // the node's list is always there (`[]` for one release); the page's is the file diff of two releases
    ...(w.a.release !== w.b.release ? { files: w.files.map((f) => ({ path: f.path, kind: fileKind(f.change), plus: f.plus, minus: f.minus })) } : {}),
  };
}

/** A compare side: a published revision `rN`, as the view's number; the draft is not one. */
function compareSide(field: 'a' | 'b', n: string): string {
  const m = /^r([1-9]\d*)$/.exec(n);
  if (!m) throw new ViewError({ code: 'req.invalid.params', reason: `compare names two published revisions (rN), not ${n}`, details: [{ field, code: 'format' }] });
  return m[1]!;
}

/* Releases. */

export function releasesOf(w: WireReleases, arrived: string = now()): ReleasesView {
  return {
    asOf: w.as_of ?? arrived,
    app: appOf(w.app, w.env),
    releases: w.releases.map((r): ReleaseRow => ({
      version: r.version,
      at: r.created_at,
      by: r.created_by,
      build: r.digest,
      revisions: r.revisions.map((n) => rev(n)),
    })),
  };
}

/** The tree's files, depth first in its order (directories first, then files, each by name). */
function filesOf(nodes: readonly WireSourceNode[], out: ReleaseView['files'] = []): ReleaseView['files'] {
  for (const n of nodes) {
    if (n.kind === 'dir') filesOf(n.children ?? [], out);
    else out.push({ path: n.path, bytes: n.size });
  }
  return out;
}

/** view/release-tree as a release's page (and its drawer). */
export function releaseOf(w: WireReleaseTree, arrived: string = now()): ReleaseView {
  return {
    asOf: w.as_of ?? arrived,
    app: appOf(w.app, w.env),
    release: { version: w.release, build: w.digest, bytes: w.size },
    files: filesOf(w.tree),
  };
}

/* The loaders. */

/** A page's revision segment as the view's query: `draft`, or `rN`. */
function configurationQuery(number: string): string {
  if (number === 'draft') return 'draft=true';
  const m = /^r([1-9]\d*)$/.exec(number);
  if (!m) throw new ViewError({ code: 'req.invalid.params', reason: `a revision is written rN or draft, not ${number}`, details: [{ field: 'revision', code: 'format' }] });
  return `revision=${m[1]}`;
}

export async function revisionsList(name: string): Promise<RevisionsView> {
  return revisionsListOf(await api<WireRevisions>(`/v1/admin/apps/${encodeURIComponent(name)}/view/revisions`));
}

export async function revision(name: string, number: string): Promise<RevisionView> {
  const q = configurationQuery(number);
  return revisionOf(await api<WireConfiguration>(`/v1/admin/apps/${encodeURIComponent(name)}/view/configuration?${q}`));
}

export async function compare(name: string, a: string, b: string): Promise<CompareView> {
  const qa = compareSide('a', a);
  const qb = compareSide('b', b);
  return compareOf(await api<WireCompare>(`/v1/admin/apps/${encodeURIComponent(name)}/view/compare?a=${qa}&b=${qb}`));
}

export async function releases(name: string): Promise<ReleasesView> {
  return releasesOf(await api<WireReleases>(`/v1/admin/apps/${encodeURIComponent(name)}/view/releases`));
}

export async function release(name: string, version: string): Promise<ReleaseView> {
  return releaseOf(await api<WireReleaseTree>(`/v1/admin/apps/${encodeURIComponent(name)}/view/release-tree?release=${encodeURIComponent(version)}`));
}
