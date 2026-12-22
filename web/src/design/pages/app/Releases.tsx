/*
 * Releases, a child of Revisions (docs/2026-11-07-design-console-pages.md §3.7.4:
 * `…/revisions/releases` and `…/revisions/releases/{version}`), read-only: a
 * release is a semver on a build, and a revision pins one. It reads
 * view/revisions/releases and …/releases/{v} (docs/2026-11-08-design-console-views.md §4).
 * Both heads are the kit's PageHead (RevisionsCommon.tsx) with an intro: what
 * a release is, and what one release's page shows.
 *
 *   the list     every release newest first, a row each: the version (opens
 *                its drawer, ?peek=release:<v>), built when and by whom, the
 *                artifact's size and the build's digest short, the SDK, the
 *                revisions pinning it (or "not in a revision", marked), what
 *                changed from the release before in a line, what it declares
 *                (roots, schedules, uses), and "contract changed" where it did
 *   the drawer   depth three, so a release opens as a drawer first (§2): its
 *                head, what the bundle declares, the file list; Open page
 *   the page     the same head and declarations, then the files with their
 *                change against the previous release, each opening its source
 *
 * What a source leaves out (the API's view/releases carries no SDK, size or
 * declarations; view/release-tree no manifest, file text or publish facts),
 * the page leaves out rather than drawing blank.
 *
 * Responsive: at 768 a release's row puts its facts under its version; at
 * 390 two lines (version and when; the revisions and the change line).
 */
import { useState, type ReactNode } from 'react';
import { Drawer, DrawerBody, DrawerHead, Icon, IdTag, Label, Tag, Text, Time, Title } from '../..';
import { ChevronDown, ChevronRight } from '../../icons';
import { cn } from '../../cn';
import { formatBytes, formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { releaseLoaders, releasesLoaders } from '../../data/revisions';
import type { ReleaseRow, ReleaseView, ReleasesView } from '../../data/revisionsViews';
import { href } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { Fact, PEEK, PageHead, Parts, RouteLink, revisionsRoutes } from './RevisionsCommon';
import s from './Revisions.module.css';

const digestOf = (build: string) => build.replace(/^sha256:/, '');

export function Releases({ name }: { name: string }) {
  const q = useView(['app.releases', name], releasesLoaders(name));
  if (q.isPending) return <ViewLoading what="the releases" />;
  if (q.isError) return <ViewFailed what="The app's releases" error={q.error} source={q.source} />;
  return <ReleasesBody view={q.data} />;
}

/** The pages' intros (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'A release is a version of the app\'s code, built from its project and tagged when it is deployed. A revision pins one release together with a configuration.';
export const RELEASE_INTRO = 'One version of the app\'s code: what it declares and the files it was built from. The revisions that pin it run exactly this.';

export function ReleasesBody({ view }: { view: ReleasesView }) {
  const q = useQueryState();
  const app = view.app.name;
  const open = /^release:(.+)$/.exec(q.get(PEEK) ?? '')?.[1];
  const unpinned = view.releases.filter((r) => r.revisions?.length === 0).length;
  return (
    <div className={s.page}>
      <PageHead
        plate="app.releases"
        eyebrow="App · Releases"
        title={app}
        facts={<>
          <span><Fact>{view.releases.length}</Fact> {view.releases.length === 1 ? 'release' : 'releases'}</span>
          {unpinned > 0 && <span><Fact>{unpinned}</Fact> not in a revision</span>}
          <span>a child of <RouteLink to={revisionsRoutes.list(app)}>Revisions</RouteLink></span>
        </>}
        intro={INTRO}
      />
      <section className={s.block} aria-labelledby="rel-list">
        <Title level="section" id="rel-list">Releases</Title>
        {view.releases.length === 0 ? <Text tone="tertiary">nothing released yet</Text> : (
          <ol className={s.releases}>
            {view.releases.map((r) => <ReleaseItem key={r.version} app={app} row={r} now={view.asOf} onOpen={() => q.set({ [PEEK]: `release:${r.version}` })} />)}
          </ol>
        )}
      </section>
      <ReleaseDrawer app={app} version={open} onClose={() => q.close(PEEK)} />
    </div>
  );
}

/** The revisions pinning a release as links, or "not in a revision", marked. */
function Pinned({ app, revisions }: { app: string; revisions: string[] }) {
  if (revisions.length === 0) return <Tag tone="warn">not in a revision</Tag>;
  return (
    <span className={s.pinned}>
      <Text size="xs" tone="tertiary">in</Text>
      {revisions.map((n, i) => <span key={n}>{i > 0 && ', '}<RouteLink to={revisionsRoutes.revision(app, n)}>{n}</RouteLink></span>)}
    </span>
  );
}

/** What a release declares, in a line. */
function declaresLine(d: NonNullable<ReleaseRow['declares']>): string {
  const part = (word: string, xs: string[]) => (xs.length > 0 ? `${word} ${xs.join(', ')}` : `no ${word}`);
  return [part('roots', d.roots), part('schedules', d.schedules), part('uses', d.uses)].join(' · ');
}

function ReleaseItem({ app, row: r, now, onOpen }: { app: string; row: ReleaseRow; now: string; onOpen: () => void }) {
  return (
    <li className={s.rel}>
      <span className={s.relVersion}>
        <button type="button" className={s.versionButton} onClick={onOpen} aria-label={`Open release ${r.version}`}><Text size="md" weight="medium" mono>{r.version}</Text></button>
      </span>
      <span className={s.relMain}>
        <span className={s.revLine}>
          {r.revisions && <Pinned app={app} revisions={r.revisions} />}
          {r.contractChanged && <Tag tone="warn">contract changed</Tag>}
          {(r.change || r.declares) && <Text size="xs" tone="secondary">{r.change ? r.change.line : 'the first release'}</Text>}
        </span>
        {r.declares && (
          <span className={s.revLine}>
            <Text size="xs" tone="tertiary">{declaresLine(r.declares)}</Text>
          </span>
        )}
      </span>
      <span className={s.relBuild}>
        <IdTag id={digestOf(r.build)} copy={false} />
        {(r.bytes !== undefined || r.sdk) && <Text size="xs" tone="tertiary" tnum>{[r.bytes !== undefined ? formatBytes(r.bytes) : '', r.sdk ? `sdk ${r.sdk}` : ''].filter(Boolean).join(' · ')}</Text>}
      </span>
      <span className={s.revWhen}>
        {r.at && <Time form="relative" at={r.at} now={now} size="xs" />}
        {r.by && <Text size="xs" tone="tertiary">by {r.by}</Text>}
      </span>
    </li>
  );
}

/* A release: the drawer stops at the file list; the page adds the sources. */

/** The release's drawer (`?peek=release:<v>`): the kind and the version in the head, Open page to its page; its summary as the body. */
export function ReleaseDrawer({ app, version, onClose }: { app: string; version?: string; onClose: () => void }) {
  return (
    <Drawer open={!!version} onClose={onClose}>
      {version && (
        <>
          <DrawerHead kind="Release" title={version} page={{ href: href(revisionsRoutes.release(app, version)) }} />
          <DrawerBody><ReleaseDrawerBody app={app} version={version} /></DrawerBody>
        </>
      )}
    </Drawer>
  );
}

export function ReleaseDrawerBody({ app, version }: { app: string; version: string }) {
  const q = useView(['app.release', app, version], releaseLoaders(app, version));
  if (q.isPending) return <ViewLoading what={`release ${version}`} />;
  if (q.isError) return <ViewFailed what={`Release ${version}`} error={q.error} source={q.source} />;
  return <ReleaseSummary view={q.data} />;
}

/** The release's head and what it declares, then its files: the drawer's whole, the page's top. */
export function ReleaseSummary({ view, sources }: { view: ReleaseView; sources?: boolean }) {
  const r = view.release;
  const m = view.manifest;
  const app = view.app.name;
  return (
    <div className={s.releaseBody}>
      <Text as="p" tone="secondary">
        <Parts>
          {r.at && <span>built <Fact>{formatRelative(new Date(r.at), new Date(view.asOf))}</Fact>{r.by && <> by <Fact>{r.by}</Fact></>}</span>}
          <span className={s.factTag}>build <IdTag id={digestOf(r.build)} copy={false} /></span>
          {r.sdk && <span>sdk <Fact>{r.sdk}</Fact></span>}
          {r.bytes !== undefined && <span><Fact>{formatBytes(r.bytes)}</Fact></span>}
          {r.revisions && <span><Pinned app={app} revisions={r.revisions} /></span>}
          {view.previous && <span>after <Fact>{view.previous}</Fact></span>}
        </Parts>
      </Text>
      {(r.change || r.contractChanged) && (
        <Text as="p" size="sm" tone="secondary">{r.change?.line}{r.contractChanged && <> · <Text size="sm" tone="warn">its contract changed: clients bound to the previous one need the new package</Text></>}</Text>
      )}
      {m && (
      <section className={s.subBlock} aria-label="Declares">
        <Label as="h3">Declares</Label>
        <dl className={s.manifest}>
          <Decl name="Roots">{m.roots.join(', ')}</Decl>
          <Decl name="Actors">
            <ul className={s.actors}>
              {m.actors.map((a) => (
                <li key={a.name}>
                  <Text size="sm" weight="medium">{a.name}</Text>{' '}
                  <Text size="xs" tone="tertiary">{a.kind}{a.model ? ` on ${a.model}` : ''}{a.tools.length > 0 ? ` · ${a.tools.join(', ')}` : ''}</Text>
                </li>
              ))}
            </ul>
          </Decl>
          <Decl name="Roles">{m.roles.join(', ')}</Decl>
          <Decl name="Uses">{m.uses.join(', ')}</Decl>
          <Decl name="Schedules">{m.schedules.map((x) => `${x.name} (${x.posts})`).join(', ') || 'none'}</Decl>
          <Decl name="Labels">{m.labels.map((l) => `${l.name}: ${l.type}${l.required ? ', required' : ''}`).join(' · ') || 'none'}</Decl>
          <Decl name="Exposed">{m.exposed.join(', ')}</Decl>
          <Decl name="Endpoints">{m.http.join(', ') || 'none'}</Decl>
          <Decl name="Imports">{m.imports.join(', ') || 'none'}</Decl>
        </dl>
      </section>
      )}
      <section className={s.subBlock} aria-label="Files">
        <Label as="h3">Files{view.previous ? ` · against ${view.previous}` : ''}</Label>
        <ul className={s.files}>
          {view.files.map((f) => <FileRow key={f.path} file={f} sources={!!sources} />)}
        </ul>
      </section>
    </div>
  );
}

function Decl({ name, children }: { name: string; children: ReactNode }) {
  return <><dt><Label>{name}</Label></dt><dd><Text size="sm" tone="secondary">{children}</Text></dd></>;
}

const FILE_MARK = { added: '+', changed: '~', removed: '−' } as const;

function FileRow({ file: f, sources }: { file: ReleaseView['files'][number]; sources: boolean }) {
  const [open, setOpen] = useState(false);
  const head = (
    <>
      <span className={cn(s.sign, f.change && s[f.change])} aria-label={f.change ?? 'unchanged'} title={f.change ?? 'unchanged'}>{f.change ? FILE_MARK[f.change] : ''}</span>
      <Text mono size="xs">{f.path}</Text>
      <Text size="xs" tone="tertiary" tnum>{formatBytes(f.bytes)}{f.change ? ` · +${f.plus ?? 0} −${f.minus ?? 0}` : ''}</Text>
    </>
  );
  if (!sources || f.source === undefined) return <li className={s.file}>{head}</li>;
  return (
    <li className={s.fileOpen}>
      <button type="button" className={s.file} aria-expanded={open} onClick={() => setOpen((o) => !o)} aria-label={`${f.path} source`}>
        <Icon icon={open ? ChevronDown : ChevronRight} size="xs" />
        {head}
      </button>
      {open && <pre className={s.source}>{f.source}</pre>}
    </li>
  );
}

/* The release's page. */

export function Release({ name, version }: { name: string; version: string }) {
  const q = useView(['app.release', name, version], releaseLoaders(name, version));
  if (q.isPending) return <ViewLoading what={`release ${version}`} />;
  if (q.isError) return <ViewFailed what={`Release ${version}`} error={q.error} source={q.source} />;
  return <ReleaseBody view={q.data} />;
}

export function ReleaseBody({ view }: { view: ReleaseView }) {
  const app = view.app.name;
  return (
    <div className={s.page}>
      <PageHead
        plate="app.release"
        eyebrow="App · Release"
        title={view.release.version}
        facts={<>
          <span>of <Fact>{app}</Fact></span>
          <span>in <RouteLink to={revisionsRoutes.releases(app)}>Releases</RouteLink></span>
        </>}
        intro={RELEASE_INTRO}
      />
      <ReleaseSummary view={view} sources />
    </div>
  );
}
