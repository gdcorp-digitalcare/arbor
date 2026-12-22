/*
 * A revision's page (docs/2026-11-07-design-console-pages.md §3.7.4: `…/revisions/rN`, and
 * `…/revisions/draft`, the same page in two states). It reads
 * view/revisions/{rN} (docs/2026-11-08-design-console-views.md §4; data/revisionsViews.ts).
 *
 *   head      the eyebrow `App · Revision` (`App · Draft`), the title `r2`
 *             with the release it pins as a tag and the labels and ingresses
 *             pointing at it, one fact line (published when and by whom, the
 *             parent, the build's digest short, the sessions pinned, the
 *             release as a link to its drawer, Releases with its count), the
 *             publisher's note, the intro (what a revision is; the draft's,
 *             what the draft is); the draft's head carries Publish and Discard
 *   warnings  what it was published with (the draft: what publishing warns
 *             of, and what refuses it)
 *   the tree  the dominant: the configuration's flat keys grouped by their
 *             first segment into collapsible groups, each folded into a tree
 *             (pages/app/configTree.ts); `role.*` is the Access group, each
 *             role read as a sentence beside what the release declares. A
 *             key's row: the key in the mono, its value short (a long or
 *             object value behind the row's chevron, in a read-only
 *             JsonInput), the document its value comes from as a quiet tag
 *             (default, environment, override), and a mark where it differs
 *             from the parent (the draft: staged). The chevron opens the
 *             key's facts: its sentence, the default beside an override, the
 *             parent's value, Settings for a key this environment sets, the
 *             prompt's text for a `prompt.<id>`, and how to change it: a
 *             prompt for a coding agent with its `arbor settings set` line
 *             (the kit's AgentPrompt). The tree's head carries *How do I
 *             change this?* (ChangeGuide, ?peek=change:config).
 *             *Only changes* keeps the rows that differ. `?key=` highlights a
 *             key and opens it (the search over keys lands here)
 *   foot      Releases, the child list, with its count
 *
 * Drawers (?peek=): release:<v> (depth three: the release's head and files,
 * Open page), prompt:<id> (the text), publish and discard (the draft's).
 *
 * What a source leaves out (the API's view/configuration carries no publish
 * facts, build, labels, ingresses, sessions, warnings, roles or prompts, and
 * no key's origin or sentence) the page leaves out rather than drawing blank.
 *
 * Responsive: at 768 the origin tag moves under the value; at 390 a key's
 * row keeps its key and value on the first line and the tags under them.
 */
import { useEffect, useMemo, useRef, useState } from 'react';
import {
  AgentPrompt, ChangeGuide, Drawer, DrawerBody, DrawerHead, EntityRef, Icon, IdTag, JsonInput, Label, Switch, Tag, Text, Title, TreeBranch, type TagTone,
} from '../..';
import { Alert, ChevronDown, ChevronRight } from '../../icons';
import { cn } from '../../cn';
import { formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { revisionLoaders } from '../../data/revisions';
import type { ConfigKey, KeyValue, RevisionView, SettingsOrigin } from '../../data/revisionsViews';
import { routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { accessSentence, groupsOf, isLong, jsonOf, placed, shortValue, type ConfigGroup, type TreeItem } from './configTree';
import { DiscardForm, DraftVerbs, Fact, PEEK, PageHead, Parts, PublishForm, RouteLink, VIA_CLI, revisionsRoutes, stageSteps } from './RevisionsCommon';
import { ReleaseDrawer } from './Releases';
import s from './Revisions.module.css';

export function Revision({ name, number }: { name: string; number: string }) {
  const q = useView(['app.revision', name, number], revisionLoaders(name, number));
  if (q.isPending) return <ViewLoading what={`revision ${number}`} />;
  if (q.isError) return <ViewFailed what={number === 'draft' ? 'The draft' : `Revision ${number}`} error={q.error} source={q.source} />;
  return <RevisionBody view={q.data} />;
}

const ONLY = 'only';

/** The page's intro, a revision's and the draft's (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'A revision is a fixed snapshot of the app: the release of its code it pins and its configuration. Sessions opened on it keep it until they close.';
export const DRAFT_INTRO = 'The draft is the working copy: changes staged here are published together as the next revision, and nothing changes for any session until then.';

export function RevisionBody({ view }: { view: RevisionView }) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const onlyChanges = q.get(ONLY) === 'changes';
  const highlight = q.get('key') ?? undefined;
  const h = view.head;
  const app = view.app.name;
  const draft = h.state === 'draft';
  const close = () => q.close(PEEK);
  const changed = view.keys.filter((k) => k.change).length;
  const release = /^release:(.+)$/.exec(peek)?.[1];
  const prompt = /^prompt:(.+)$/.exec(peek)?.[1];
  const groups = useMemo(() => groupsOf(view.keys, { onlyChanges }), [view.keys, onlyChanges]);
  return (
    <div className={s.page}>
      <PageHead
        plate="app.revision"
        eyebrow={draft ? 'App · Draft' : 'App · Revision'}
        title={draft ? 'Draft' : h.number}
        marks={<>
          <Tag name="code" mono>{h.release}</Tag>
          {h.labels?.map((l) => <Tag key={l} name="label" mono>{l}</Tag>)}
          {h.ingresses?.map((i) => <EntityRef key={i} kind="ingress" app={app} id={i}><Tag tone="accent">{i}</Tag></EntityRef>)}
        </>}
        facts={<>
          {h.at && h.by && (draft
            ? <span>last staged by <Fact>{h.by}</Fact> {formatRelative(new Date(h.at), new Date(view.asOf))}</span>
            : <span>published <Fact>{formatRelative(new Date(h.at), new Date(view.asOf))}</Fact> by <Fact>{h.by}</Fact></span>)}
          {h.parent
            ? <span>{draft ? 'based on' : 'parent'} <EntityRef kind="revision" app={app} id={h.parent} weight="medium" /></span>
            : <span>the first revision</span>}
          <span>release <EntityRef kind="release" app={app} id={h.release} weight="medium" peek={() => q.set({ [PEEK]: `release:${h.release}` })} /></span>
          {h.build && <span className={s.factTag}>build <IdTag id={h.build.replace(/^sha256:/, '')} copy={false} /></span>}
          {!draft && h.sessions && <span><Fact>{h.sessions.pinned}</Fact> sessions pinned, <Fact>{h.sessions.running}</Fact> running</span>}
          {draft && h.next && <span>publishes as <Fact>{h.next}</Fact></span>}
          <span><RouteLink to={revisionsRoutes.releases(app)}>{h.releases !== undefined ? `Releases (${h.releases})` : 'Releases'}</RouteLink></span>
        </>}
        note={h.note}
        intro={draft ? DRAFT_INTRO : INTRO}
        actionsLabel="Draft actions"
        actions={draft && h.next ? <DraftVerbs next={h.next} blocked={(h.blocks ?? []).length > 0} onPublish={() => q.set({ [PEEK]: 'publish' })} onDiscard={() => q.set({ [PEEK]: 'discard' })} /> : undefined}
      />
      {((h.warnings ?? []).length > 0 || (h.blocks ?? []).length > 0) && (
        <ul className={s.notes} aria-label={draft ? 'Before publishing' : 'Published with'}>
          {(h.blocks ?? []).map((b) => <li key={b} className={s.blockNote}><Text size="sm" tone="bad">Refuses to publish: {b}</Text></li>)}
          {(h.warnings ?? []).map((w) => <li key={w} className={s.warnNote}><span className={s.warnIcon}><Icon icon={Alert} size="sm" /></span><Text size="sm" tone="secondary">{draft ? w : `Published with a warning: ${w}`}</Text></li>)}
        </ul>
      )}
      <section className={s.block} aria-labelledby="rev-config">
        <div className={s.blockHead}>
          <div className={s.blockHeadStart}>
            <Title level="section" id="rev-config">Configuration</Title>
            <Text size="sm" tone="tertiary" tnum>
              {view.keys.filter((k) => k.change !== 'removed').length} keys{h.parent ? ` · ${changed} ${draft ? 'staged' : 'changed'} against ${h.parent}` : ''}
            </Text>
          </div>
          <span className={s.blockHeadEnd}>
            {h.parent && <Switch checked={onlyChanges} onChange={(on) => q.set({ [ONLY]: on ? 'changes' : null }, { replace: true })} label={<Text size="sm">Only changes</Text>} />}
            <ChangeGuide
              title={`Change ${app}'s configuration`}
              how={<>A key is changed by staging it into the draft with the Arbor CLI, then publishing the draft as the next revision; your coding agent can do both. A key this environment sets is changed on <RouteLink to={routes.appPage(app, 'settings')}>Settings</RouteLink> instead.</>}
              steps={stageSteps(app, view.app.environment)}
              open={peek === 'change:config'}
              onOpen={() => q.set({ [PEEK]: 'change:config' })}
              onClose={close}
            />
          </span>
        </div>
        {groups.length === 0
          ? <Text tone="tertiary">{onlyChanges ? 'no key differs from the parent' : 'no keys'}</Text>
          : <div className={s.groups}>{groups.map((g) => <Group key={g.name} group={g} view={view} highlight={highlight} onPrompt={(id) => q.set({ [PEEK]: `prompt:${id}` })} />)}</div>}
      </section>
      <section className={s.foot} aria-label="Releases">
        <Text as="p" tone="secondary">
          <Label>Releases</Label>{' '}
          <RouteLink to={revisionsRoutes.releases(app)}>{h.releases !== undefined ? `${h.releases} ${h.releases === 1 ? 'release' : 'releases'}` : 'every release'}</RouteLink>
          {' '}· this {draft ? 'draft' : 'revision'} pins <EntityRef kind="release" app={app} id={h.release} weight="medium" />
        </Text>
      </section>
      <ReleaseDrawer app={app} version={release} onClose={close} />
      <Drawer open={!!prompt} onClose={close}>
        <DrawerHead kind="Prompt" title={prompt ?? ''} />
        <DrawerBody>{prompt && <PromptBody view={view} id={prompt} />}</DrawerBody>
      </Drawer>
      {draft && h.next && (
        <>
          <Drawer open={peek === 'publish'} onClose={close}>
            <DrawerHead kind="Draft" title={`Publish the draft as ${h.next}`} />
            {peek === 'publish' && <PublishForm app={app} next={h.next} changes={changed} route={view.routes.publish} onDone={close} />}
          </Drawer>
          <Drawer open={peek === 'discard'} onClose={close}>
            <DrawerHead kind="Draft" title="Discard the draft" />
            {peek === 'discard' && <DiscardForm app={app} changes={changed} route={view.routes.discard} onDone={close} />}
          </Drawer>
        </>
      )}
    </div>
  );
}

/* A group: its head (a disclosure) and its tree. */

/** Whether a group holds a key. */
const holds = (items: readonly TreeItem[], key: string): boolean => items.some((i) => (i.kind === 'leaf' ? i.key.key === key : holds(i.children, key)));

function Group({ group: g, view, highlight, onPrompt }: { group: ConfigGroup; view: RevisionView; highlight?: string; onPrompt: (id: string) => void }) {
  const [open, setOpen] = useState(true);
  const shown = open || (highlight !== undefined && holds(g.items, highlight));
  const id = `group-${g.name}`;
  const draft = view.head.state === 'draft';
  const access = g.name === 'role';
  const mapped = new Set(view.keys.filter((k) => k.key.startsWith('role.')).map((k) => k.key.slice('role.'.length)));
  const unmapped = access && view.roles ? view.roles.filter((r) => r.declared && !mapped.has(r.name)) : [];
  return (
    <section className={s.group} aria-labelledby={id} data-group={g.name}>
      <button type="button" className={s.groupHead} aria-expanded={shown} onClick={() => setOpen((o) => !o)}>
        <Icon icon={shown ? ChevronDown : ChevronRight} size="sm" />
        <span id={id} className={s.groupTitle}><Text weight="medium">{g.title}</Text></span>
        <Text mono size="xs" tone="tertiary">{g.name}.*</Text>
        <span className={s.groupCount}>
          <Text size="xs" tone="tertiary" tnum>{g.count} {g.count === 1 ? 'key' : 'keys'}</Text>
          {g.changed > 0 && <Text size="xs" tone="accent" weight="medium" tnum>{g.changed} {draft ? 'staged' : 'changed'}</Text>}
        </span>
      </button>
      {shown && (
        <ul className={s.tree}>
          {placed(g.items).map(({ item, ancestors, last }) => (
            item.kind === 'node'
              ? (
                <li key={`node:${ancestors.length}:${item.label}:${item.children.length}`} className={s.treeRow}>
                  <span className={s.treeLine}>
                    <TreeBranch ancestors={ancestors} last={last} />
                    <span className={s.nodeLabel}><Text mono size="sm" tone="secondary">{item.label}</Text></span>
                  </span>
                </li>
              )
              : <KeyRow key={item.key.key} label={item.label} k={item.key} ancestors={ancestors} last={last} view={view} highlighted={item.key.key === highlight} onPrompt={onPrompt} />
          ))}
        </ul>
      )}
      {shown && unmapped.length > 0 && (
        <Text as="p" size="xs" tone="warn">Declared by the release, not in the role map: {unmapped.map((r) => r.name).join(', ')}</Text>
      )}
    </section>
  );
}

const ORIGIN: Record<SettingsOrigin, string> = { default: 'default', environment: 'environment', override: 'override' };

const CHANGE: Record<NonNullable<ConfigKey['change']>, { tone: TagTone; word: string; draftWord: string }> = {
  added: { tone: 'accent', word: 'added', draftWord: 'staged' },
  changed: { tone: 'accent', word: 'changed', draftWord: 'staged' },
  removed: { tone: 'bad', word: 'removed', draftWord: 'removed' },
};

/** A value as the recipe writes it: a string bare, anything else as compact JSON, quoted for the shell where it has to be. */
function recipeValue(v: KeyValue | undefined): string {
  const raw = typeof v === 'string' ? v : JSON.stringify(v ?? null);
  return /^[\w.:@/${}-]+$/.test(raw) ? raw : `'${raw.replace(/'/g, `'\\''`)}'`;
}

function KeyRow({ label, k, ancestors, last, view, highlighted, onPrompt }: {
  label: string; k: ConfigKey; ancestors: boolean[]; last: boolean; view: RevisionView; highlighted: boolean; onPrompt: (id: string) => void;
}) {
  const [open, setOpen] = useState(highlighted);
  const row = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (!highlighted) return;
    setOpen(true);
    row.current?.scrollIntoView?.({ block: 'center' });
  }, [highlighted]);
  const draft = view.head.state === 'draft';
  const removed = k.change === 'removed';
  const role = k.key.startsWith('role.') ? k.key.slice('role.'.length) : undefined;
  const declared = role !== undefined ? view.roles?.find((r) => r.name === role) : undefined;
  const detailId = `key-${k.key}`;
  return (
    <li ref={row} className={s.treeRow} data-changed={k.change} data-highlight={highlighted || undefined}>
      <span className={s.treeLine}>
        <TreeBranch ancestors={ancestors} last={last} />
        <span className={s.keyCells}>
          <button type="button" className={s.keyToggle} aria-expanded={open} aria-controls={open ? detailId : undefined} aria-label={k.key} title={k.description} onClick={() => setOpen((o) => !o)}>
            <Icon icon={open ? ChevronDown : ChevronRight} size="xs" />
            <span className={cn(s.keyName, removed && s.struck)}><Text mono size="sm">{label}</Text></span>
          </button>
          <span className={s.keyValue}><Text mono size="xs" tone={removed ? 'tertiary' : 'primary'} truncate>{removed ? shortValue(k.before) : shortValue(k.effective)}</Text></span>
          <span className={s.keyTags}>
            {k.origin && <Tag>{ORIGIN[k.origin]}</Tag>}
            {k.change && <Tag tone={CHANGE[k.change].tone}>{draft ? CHANGE[k.change].draftWord : CHANGE[k.change].word}</Tag>}
          </span>
          {role !== undefined && !removed && (
            <span className={s.sentence}>
              <Text size="xs" tone="secondary">{accessSentence(role, k.effective)}</Text>
              {view.roles && (declared?.declared
                ? <Text size="xs" tone="tertiary">· declared by the release{declared.note ? `, ${declared.note}` : ''}</Text>
                : <Text size="xs" tone="warn">· the release declares no such role</Text>)}
            </span>
          )}
        </span>
      </span>
      {open && <KeyDetail id={detailId} k={k} view={view} depth={ancestors.length + 1} onPrompt={onPrompt} />}
    </li>
  );
}

function KeyDetail({ id, k, view, depth, onPrompt }: { id: string; k: ConfigKey; view: RevisionView; depth: number; onPrompt: (id: string) => void }) {
  const removed = k.change === 'removed';
  const value = removed ? k.before : k.effective;
  const promptId = k.key.startsWith('prompt.') ? k.key.slice('prompt.'.length) : undefined;
  const parent = view.head.parent;
  return (
    <div id={id} className={s.keyDetail} data-depth={depth}>
      <Text as="p" mono size="xs" tone="secondary">{k.key}</Text>
      {k.description && <Text as="p" size="xs" tone="tertiary">{k.description}</Text>}
      {isLong(value)
        ? <JsonInput label={removed ? `Value in ${parent ?? 'the parent'}` : 'Value'} value={jsonOf(value)} onChange={() => {}} readOnly lines={Math.min(14, jsonOf(value).split('\n').length)} />
        : <dl className={s.facts}><dt><Label>{removed ? `In ${parent}` : 'Value'}</Label></dt><dd><Text mono size="xs">{jsonOf(value)}</Text></dd></dl>}
      <dl className={s.facts}>
        {k.change === 'changed' && parent && (
          <><dt><Label>In {parent}</Label></dt><dd>{isLong(k.before) ? <Text size="xs" tone="tertiary">{shortValue(k.before)} (Compare shows it whole)</Text> : <Text mono size="xs" tone="tertiary">{jsonOf(k.before)}</Text>}</dd></>
        )}
        {k.origin && k.origin !== 'default' && k.default !== undefined && (
          <><dt><Label>Default</Label></dt><dd><Text mono size="xs" tone="tertiary">{jsonOf(k.default)}</Text></dd></>
        )}
        {(k.type || k.home === 'environment') && (
          <><dt><Label>Type</Label></dt><dd><Text size="xs" tone="tertiary">{[k.type, k.home === 'environment' ? 'set by an environment' : ''].filter(Boolean).join(', ')}</Text></dd></>
        )}
      </dl>
      <span className={s.detailVerbs}>
        {promptId && view.prompts?.[promptId] && (
          <button type="button" className={s.textButton} onClick={() => onPrompt(promptId)}>Read the prompt</button>
        )}
        {k.home === 'environment'
          ? <Text size="xs" tone="tertiary">This environment sets it: <RouteLink to={routes.appPage(view.app.name, 'settings')}>Settings</RouteLink></Text>
          : !removed && (
            <span className={s.keyPrompt}>
              <AgentPrompt
                lead="To change it, ask your coding agent"
                prompt={`In the Arbor app ${view.app.name}, stage a new value for ${k.key} into the ${view.app.environment} environment's draft (it is ${shortValue(k.effective)} now), without publishing it. ${VIA_CLI}`}
                command={`arbor settings set ${k.key}=${recipeValue(k.effective)} --env ${view.app.environment}`}
              />
            </span>
          )}
      </span>
    </div>
  );
}

function PromptBody({ view, id }: { view: RevisionView; id: string }) {
  const p = view.prompts?.[id];
  if (!p) return <Text tone="tertiary">This revision has no prompt {id}.</Text>;
  return (
    <div className={s.compareBody}>
      <Text as="p" tone="secondary">
        <Parts>
          <span><Text mono size="sm">{p.pointer}</Text></span>
          {p.version && <span>version <Fact>{p.version}</Fact></span>}
          {p.by && <span>by <Fact>{p.by}</Fact></span>}
          {p.at && <span>{formatRelative(new Date(p.at), new Date(view.asOf))}</span>}
        </Parts>
      </Text>
      {p.tag && <Text as="p" size="xs" tone={p.tag.now === p.version ? 'tertiary' : 'warn'}>The tag {p.tag.tag} names {p.tag.now} now; a session opened on this revision reads the tag's version when it opens.</Text>}
      <div className={s.promptText}><Text as="p" size="base">{p.text}</Text></div>
    </div>
  );
}
