/*
 * An app's Revisions (docs/2026-11-07-design-console-pages.md §3.7.4): what the app runs, what
 * is about to change, what changed before. One lifecycle on one page: the
 * draft pinned above as the working copy, then the published history (git's
 * shape: the working copy, then the commits). It reads view/revisions
 * (docs/2026-11-08-design-console-views.md §4; data/revisionsViews.ts).
 *
 *   head        the kit's PageHead: the eyebrow `App · Revisions`, the app's
 *               name, Publish as rN (the one primary) and Discard at the title
 *               row's right, the draft's verbs, each a light form in a drawer
 *               (?peek=publish, discard), one fact line (what is live, how
 *               many revisions and releases), the intro (what a revision is)
 *   the draft   on its surface: its base, release and staging in a line, each
 *               staged key (its mark, the key, before → after, who staged it,
 *               when and through what: a promote names its experiment and
 *               candidate), its warnings and blocks, the ingress moves it
 *               carries; or "nothing staged". Its head carries *How do I
 *               change this?* (the kit's ChangeGuide at ?peek=change:draft:
 *               stage, review, publish, each a prompt for a coding agent with
 *               its command). Then the unpublished releases
 *               line, to Releases, and the search over keys, which lands in
 *               the draft's tree (or latest's) with the key highlighted
 *   history     newest first, a row each: a box to pick it for Compare, rN
 *               (to its page), its note, its labels and the ingresses serving
 *               it, published when and by whom, the release it pins, the
 *               minified diff, the sessions pinned (and how many still run),
 *               the benchmark profile. Compare, with two picked, opens the
 *               key-level diff in a drawer (?peek=compare:r1..r2)
 *
 * Not here (the card): the ingresses' traffic (Deployments), what this
 * environment supplies (Settings), the experiments (Quality).
 *
 * Responsive (a container query on the page's root):
 *   1440  a revision's row on one grid: the box, the number, the text, the
 *         sessions and the profile, the time
 *   768   the sessions and the profile drop under the text
 *   390   two lines a revision (number, age and note; release and change
 *         count); the draft's changes the key over the values
 */
import { useMemo, useState } from 'react';
import {
  ChangeGuide, Drawer, DrawerBody, DrawerHead, EntityRef, Icon, IconButton, JsonInput, Label, Tag, Text, TextInput, Time, Title,
} from '../..';
import { Alert, ChevronDown, ChevronRight, Search } from '../../icons';
import { cn } from '../../cn';
import { formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { compareLoaders, revisionsLoaders } from '../../data/revisions';
import type { CompareView, DraftSummary, KeyChange, RevisionRow, RevisionsView } from '../../data/revisionsViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { changeLine, changedValue, isLong, jsonOf, shortValue } from './configTree';
import { DiscardForm, DraftVerbs, Fact, PEEK, PageHead, Parts, PublishForm, RouteLink, revisionsRoutes, stageSteps } from './RevisionsCommon';
import s from './Revisions.module.css';

export function Revisions({ name }: { name: string }) {
  const q = useView(['app.revisions', name], revisionsLoaders(name));
  if (q.isPending) return <ViewLoading what="the revisions" />;
  if (q.isError) return <ViewFailed what="The app's revisions" error={q.error} source={q.source} />;
  return <RevisionsBody view={q.data} />;
}

export function RevisionsBody({ view }: { view: RevisionsView }) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const app = view.app.name;
  const latest = view.revisions.find((r) => r.labels.includes('latest')) ?? view.revisions[0];
  const d = view.draft;
  const close = () => q.close(PEEK);
  const compare = /^compare:([^.]+)\.\.(.+)$/.exec(peek);
  return (
    <div className={s.page}>
      <PageHead
        plate="app.revisions"
        eyebrow="App · Revisions"
        title={app}
        facts={<>
          <span>environment <Fact>{view.app.environment}</Fact></span>
          {latest && <span>latest <Fact>→ {latest.number}</Fact></span>}
          <span><Fact>{view.revisions.length}</Fact> {view.revisions.length === 1 ? 'revision' : 'revisions'}</span>
          <span><RouteLink to={revisionsRoutes.releases(app)}>Releases</RouteLink></span>
        </>}
        intro={INTRO}
        actionsLabel="Draft actions"
        actions={d && <DraftVerbs next={d.next} blocked={d.blocks.length > 0} onPublish={() => q.set({ [PEEK]: 'publish' })} onDiscard={() => q.set({ [PEEK]: 'discard' })} />}
      />
      <DraftBlock view={view} guide={peek === 'change:draft'} onGuide={(open) => (open ? q.set({ [PEEK]: 'change:draft' }) : close())} />
      <div className={s.lines}>
        <Unpublished view={view} />
        <KeySearch view={view} />
      </div>
      <History view={view} onCompare={(a, b) => q.set({ [PEEK]: `compare:${a}..${b}` })} />
      <Drawer open={peek === 'publish' && !!d} onClose={close}>
        <DrawerHead kind="Draft" title={`Publish the draft as ${d?.next ?? ''}`} />
        {d && peek === 'publish' && <PublishForm app={app} next={d.next} changes={d.changes.length} route={view.routes.publish} onDone={close} />}
      </Drawer>
      <Drawer open={peek === 'discard' && !!d} onClose={close}>
        <DrawerHead kind="Draft" title="Discard the draft" />
        {d && peek === 'discard' && <DiscardForm app={app} changes={d.changes.length} route={view.routes.discard} onDone={close} />}
      </Drawer>
      <Drawer open={!!compare} onClose={close}>
        <DrawerHead kind="Revisions" title={compare ? `Compare ${compare[1]} → ${compare[2]}` : 'Compare'} />
        <DrawerBody>{compare && <CompareBody app={app} a={compare[1]!} b={compare[2]!} />}</DrawerBody>
      </Drawer>
    </div>
  );
}

/* The draft: the working copy, pinned above the history. */

const MARK: Record<KeyChange['kind'], { sign: string; word: string }> = {
  added: { sign: '+', word: 'added' },
  changed: { sign: '~', word: 'changed' },
  removed: { sign: '−', word: 'removed' },
};

/** What staged a change, in words. */
function viaOf(c: DraftSummary['changes'][number]): string {
  if (c.via === 'promote' && c.promote) return `promote of ${c.promote.candidate} of “${c.promote.experiment}”`;
  return c.via === 'release' ? 'arbor ingress set' : 'arbor settings set';
}

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'A revision is a published snapshot of the app: a release of its code and its configuration, numbered r1, r2 and on. A change is staged in the draft first and published as the next revision.';

/** How a change reaches the draft and is published: the change guide, at ?peek=change:draft. */
function DraftGuide({ view, open, onGuide }: { view: RevisionsView; open: boolean; onGuide: (open: boolean) => void }) {
  return (
    <ChangeGuide
      title={`Change ${view.app.name}'s configuration`}
      how={<>A key is changed by staging it into the draft with the Arbor CLI, then publishing the draft as the next revision; your coding agent can do both. A key the environment sets is changed on <RouteLink to={routes.appPage(view.app.name, 'settings')}>Settings</RouteLink> instead.</>}
      steps={stageSteps(view.app.name, view.app.environment)}
      open={open}
      onOpen={() => onGuide(true)}
      onClose={() => onGuide(false)}
    />
  );
}

function DraftBlock({ view, guide, onGuide }: { view: RevisionsView; guide: boolean; onGuide: (open: boolean) => void }) {
  const d = view.draft;
  const app = view.app.name;
  if (!d) {
    return (
      <section className={s.block} aria-labelledby="rev-draft">
        <div className={s.blockHead}>
          <div className={s.blockHeadStart}><Title level="section" id="rev-draft">Draft</Title><Text tone="tertiary">nothing staged</Text></div>
          <DraftGuide view={view} open={guide} onGuide={onGuide} />
        </div>
      </section>
    );
  }
  return (
    <section className={cn(s.block, s.draft)} aria-labelledby="rev-draft" data-staged="">
      <div className={s.blockHead}>
        <div className={s.blockHeadStart}>
          <Title level="section" id="rev-draft">Draft</Title>
          <Text size="sm" weight="medium" tone="accent" tnum>{d.changes.length} staged {d.changes.length === 1 ? 'change' : 'changes'}</Text>
        </div>
        <span className={s.blockHeadEnd}>
          <RouteLink to={revisionsRoutes.revision(app, 'draft')}>Open the draft</RouteLink>
          <DraftGuide view={view} open={guide} onGuide={onGuide} />
        </span>
      </div>
      <Text as="p" tone="secondary">
        <Parts>
          <span>based on <EntityRef kind="revision" app={app} id={d.base} weight="medium" />{d.baseMoved && <> <Tag tone="warn">stale</Tag></>}</span>
          {d.release && <span>release <EntityRef kind="release" app={app} id={d.release} weight="medium" /></span>}
          <span>last staged{d.stagedBy && <> by <Fact>{d.stagedBy}</Fact></>} {formatRelative(new Date(d.stagedAt), new Date(view.asOf))}</span>
        </Parts>
      </Text>
      <ul className={s.changes} aria-label="Staged changes">
        {d.changes.map((c) => (
          <li key={c.key} className={s.change}>
            <span className={cn(s.sign, s[c.kind])} title={MARK[c.kind].word} aria-label={MARK[c.kind].word}>{MARK[c.kind].sign}</span>
            <a className={s.keyLink} href={href(`${revisionsRoutes.revision(app, 'draft')}?key=${encodeURIComponent(c.key)}`)}><Text mono size="sm">{c.key}</Text></a>
            <ChangeValues change={c} />
            {c.via && c.at && (
              <span className={s.staged}>
                <Text size="xs" tone="tertiary">{c.by && <>{c.by} · </>}{viaOf(c)} · <Time form="relative" at={c.at} now={view.asOf} size="xs" /></Text>
              </span>
            )}
          </li>
        ))}
      </ul>
      {(d.blocks.length > 0 || d.warnings.length > 0 || d.ingressMoves.length > 0) && (
        <ul className={s.notes} aria-label="Before publishing">
          {d.blocks.map((b) => <li key={b} className={s.blockNote}><Text size="sm" tone="bad">Refuses to publish: {b}</Text></li>)}
          {d.warnings.map((w) => (
            <li key={w} className={s.warnNote}><span className={s.warnIcon}><Icon icon={Alert} size="sm" /></span><Text size="sm" tone="secondary">{w}</Text></li>
          ))}
          {d.ingressMoves.map((m) => (
            <li key={m.ingress}><Text size="sm" tone="secondary">Publishing moves the ingress <Text weight="medium"><EntityRef kind="ingress" app={app} id={m.ingress} weight="medium" /></Text> {m.from ?? 'nothing'} → {m.to ?? 'removed'}</Text></li>
          ))}
        </ul>
      )}
    </section>
  );
}

/* The lines under the draft: the unpublished releases, the search over keys. */

function Unpublished({ view }: { view: RevisionsView }) {
  const app = view.app.name;
  if (view.unpublished.length === 0) return null;
  return (
    <Text as="p" tone="secondary">
      <Label>Unpublished</Label>{' '}
      {view.unpublished.map((u, i) => (
        <span key={u.version}>
          {i > 0 && ', '}
          <a className={s.inlineLink} href={href(`${revisionsRoutes.releases(app)}?${PEEK}=${encodeURIComponent(`release:${u.version}`)}`)}>{u.version}</a>
          {' '}released{u.by && <> by {u.by}</>} {formatRelative(new Date(u.at), new Date(view.asOf))}, not in a revision
        </span>
      ))}
    </Text>
  );
}

/** How many keys the search suggests. */
const SUGGESTED = 8;

function KeySearch({ view }: { view: RevisionsView }) {
  const [text, setText] = useState('');
  const { navigate } = useQueryState();
  const app = view.app.name;
  const t = text.trim().toLowerCase();
  const hits = useMemo(() => (t ? view.keys.keys.filter((k) => k.toLowerCase().includes(t)).slice(0, SUGGESTED) : []), [t, view.keys.keys]);
  const target = (key: string) => `${revisionsRoutes.revision(app, view.keys.in)}?key=${encodeURIComponent(key)}`;
  return (
    <form className={s.search} role="search" aria-label="Find a key" onSubmit={(e) => {
      e.preventDefault();
      if (hits[0]) navigate(target(hits[0]));
    }}>
      <TextInput size="sm" icon={Search} mono placeholder="find a key: triage.model" aria-label={`Find a key in the ${view.keys.in === 'draft' ? 'draft' : view.keys.in}`} value={text} onChange={(e) => setText(e.target.value)} />
      {t && (
        hits.length === 0
          ? <Text size="xs" tone="tertiary">no key has “{text.trim()}”</Text>
          : (
            <ul className={s.hits} aria-label="Matching keys">
              {hits.map((k) => <li key={k}><a className={s.keyLink} href={href(target(k))}><Text mono size="xs">{k}</Text></a></li>)}
            </ul>
          )
      )}
    </form>
  );
}

/* The history. */

function History({ view, onCompare }: { view: RevisionsView; onCompare: (a: string, b: string) => void }) {
  const [picked, setPicked] = useState<string[]>([]);
  const app = view.app.name;
  const order = view.revisions.map((r) => r.number);
  const toggle = (n: string) => setPicked((p) => (p.includes(n) ? p.filter((x) => x !== n) : [...p.slice(-1), n]));
  // older → newer, whichever was picked first
  const pair = [...picked].sort((a, b) => order.indexOf(b) - order.indexOf(a));
  return (
    <section className={s.block} aria-labelledby="rev-history">
      <div className={s.blockHead}>
        <Title level="section" id="rev-history">History</Title>
        <span className={s.compare}>
          <Text size="xs" tone="tertiary">{picked.length < 2 ? 'pick two to compare' : `${pair[0]} → ${pair[1]}`}</Text>
          <button type="button" className={s.textButton} disabled={picked.length < 2} onClick={() => onCompare(pair[0]!, pair[1]!)}>Compare</button>
        </span>
      </div>
      {view.revisions.length === 0 ? <Text tone="tertiary">nothing published yet</Text> : (
        <ol className={s.history}>
          {view.revisions.map((r) => (
            <RevisionItem key={r.number} app={app} row={r} now={view.asOf} picked={picked.includes(r.number)} onPick={() => toggle(r.number)} />
          ))}
        </ol>
      )}
    </section>
  );
}

function RevisionItem({ app, row: r, now, picked, onPick }: { app: string; row: RevisionRow; now: string; picked: boolean; onPick: () => void }) {
  const b = r.benchmarks;
  return (
    <li className={s.rev}>
      <span className={s.pick}>
        <input type="checkbox" className={s.checkbox} checked={picked} onChange={onPick} aria-label={`Pick ${r.number} to compare`} />
      </span>
      <a className={s.revNumber} href={href(revisionsRoutes.revision(app, r.number))}><Text size="md" weight="medium">{r.number}</Text></a>
      <span className={s.revMain}>
        <span className={s.revLine}>
          {r.note ? <Text tone="secondary" truncate>“{r.note}”</Text> : <Text tone="tertiary">no note</Text>}
          {r.labels.map((l) => <Tag key={l} name="label" mono>{l}</Tag>)}
          {r.ingresses.length > 0 && <span className={s.serving}><Text size="xs" tone="tertiary">serving</Text>{r.ingresses.map((i) => <Tag key={i} tone="accent">{i}</Tag>)}</span>}
        </span>
        <span className={s.revLine}>
          <Tag name="code" mono>{r.release}</Tag>
          <Text size="xs" tone="secondary">{changeLine(r.changes)}</Text>
          {r.warnings > 0 && <Text size="xs" tone="warn">{r.warnings} {r.warnings === 1 ? 'warning' : 'warnings'}</Text>}
        </span>
      </span>
      <span className={s.revSessions}>
        <Text size="xs" tone="secondary" tnum>{r.sessions.pinned} sessions</Text>
        <Text size="xs" tone={r.sessions.running > 0 ? 'warn' : 'tertiary'} tnum>{r.sessions.running} running</Text>
      </span>
      {b ? (
        <a className={s.revBench} href={href(routes.appPage(app, 'quality/benchmarks'))} aria-label={`benchmarks on ${r.number}: ${b.green} green, ${b.yellow} yellow, ${b.red} red, ${b.notRun} not run`}>
          <Text size="xs" tone="ok" tnum>{b.green} green</Text>
          <Text size="xs" tone={b.yellow > 0 ? 'warn' : 'tertiary'} tnum>{b.yellow} yellow</Text>
          <Text size="xs" tone={b.red > 0 ? 'bad' : 'tertiary'} tnum>{b.red} red</Text>
          <Text size="xs" tone="tertiary" tnum>{b.notRun} not run</Text>
        </a>
      ) : <span className={s.revBench} />}
      <span className={s.revWhen}>
        <Time form="relative" at={r.publishedAt} now={now} size="xs" />
        {r.publishedBy && <Text size="xs" tone="tertiary">by {r.publishedBy}</Text>}
      </span>
    </li>
  );
}

/** A change's values on one line: before → after; a long list that changed says how many of its items did. */
function ChangeValues({ change: c }: { change: KeyChange }) {
  if (c.kind === 'changed' && isLong(c.after)) {
    return <span className={s.values}><Text size="xs" weight="medium">{changedValue(c.before, c.after)}</Text></span>;
  }
  return (
    <span className={s.values}>
      {c.kind !== 'added' && <Text mono size="xs" tone="tertiary">{shortValue(c.before)}</Text>}
      {c.kind === 'changed' && <Text size="xs" tone="tertiary">→</Text>}
      {c.kind !== 'removed' && <Text mono size="xs" weight="medium">{shortValue(c.after)}</Text>}
    </span>
  );
}

/* Compare: the key-level diff of two revisions, and the files when their releases differ. */

function CompareBody({ app, a, b }: { app: string; a: string; b: string }) {
  const q = useView(['app.revisions.compare', app, a, b], compareLoaders(app, a, b));
  if (q.isPending) return <ViewLoading what="the diff" />;
  if (q.isError) return <ViewFailed what="The diff" error={q.error} source={q.source} />;
  return <CompareDiff view={q.data} />;
}

export function CompareDiff({ view }: { view: CompareView }) {
  const counts = (k: KeyChange['kind']) => view.keys.filter((c) => c.kind === k).length;
  return (
    <div className={s.compareBody}>
      <Text as="p" tone="secondary">
        <Parts>
          <span><Fact>{counts('added')}</Fact> added</span>
          <span><Fact>{counts('changed')}</Fact> changed</span>
          <span><Fact>{counts('removed')}</Fact> removed</span>
          <span>{view.a.release === view.b.release ? <>release <Fact>{view.a.release}</Fact> unchanged</> : <>release <Fact>{view.a.release} → {view.b.release}</Fact></>}</span>
        </Parts>
      </Text>
      {view.keys.length === 0 ? <Text tone="tertiary">the two configurations are the same</Text> : (
        <ul className={s.diff} aria-label="Keys">
          {view.keys.map((c) => <DiffRow key={c.key} change={c} />)}
        </ul>
      )}
      {view.files && (
        <section className={s.subBlock} aria-label="Files">
          <Label as="h3">Files</Label>
          {view.files.length === 0 && <Text size="sm" tone="tertiary">no file changed between the two releases</Text>}
          <ul className={s.files}>
            {view.files.map((f) => (
              <li key={f.path} className={s.file}>
                <span className={cn(s.sign, s[f.kind])} aria-label={MARK[f.kind].word} title={MARK[f.kind].word}>{MARK[f.kind].sign}</span>
                <Text mono size="xs">{f.path}</Text>
                <Text size="xs" tone="tertiary" tnum>+{f.plus} −{f.minus}</Text>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}

function DiffRow({ change: c }: { change: KeyChange }) {
  const long = isLong(c.before) || isLong(c.after);
  const [open, setOpen] = useState(false);
  return (
    <li className={s.diffRow} data-kind={c.kind}>
      <span className={s.diffHead}>
        <span className={cn(s.sign, s[c.kind])} aria-label={MARK[c.kind].word} title={MARK[c.kind].word}>{MARK[c.kind].sign}</span>
        <Text mono size="sm">{c.key}</Text>
        {long && <IconButton size="sm" icon={open ? ChevronDown : ChevronRight} label={open ? `Hide ${c.key}'s values` : `Show ${c.key}'s values`} onClick={() => setOpen((o) => !o)} aria-expanded={open} />}
      </span>
      <span className={s.diffIndent}><ChangeValues change={c} /></span>
      {long && open && (
        <span className={s.diffJson}>
          {c.kind !== 'added' && <JsonInput label="Before" value={jsonOf(c.before)} onChange={() => {}} readOnly lines={Math.min(12, jsonOf(c.before).split('\n').length)} />}
          {c.kind !== 'removed' && <JsonInput label="After" value={jsonOf(c.after)} onChange={() => {}} readOnly lines={Math.min(12, jsonOf(c.after).split('\n').length)} />}
        </span>
      )}
    </li>
  );
}
