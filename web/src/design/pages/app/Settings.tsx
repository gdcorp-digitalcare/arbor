/*
 * An app's Settings (docs/2026-11-07-design-console-pages.md §3.7.7): what this environment
 * supplies the app. Question: what does this deployment supply to this app and
 * permit it, models, credentials, endpoints, capabilities, schedules,
 * independent of any revision? It reads one view, view/settings
 * (docs/2026-11-08-design-console-views.md §4; data/settingsViews.ts), from the current source.
 * The keys here are the environment's (their home is the environment): a put
 * makes no revision, and the next publish pins them. The revisioned keys are
 * Revisions'.
 *
 *   head        the eyebrow `App · Settings`, the title row (the app's name
 *               and its state), one fact line (environment, ingress → rN, the
 *               document's version and its last put), the intro (the kit's
 *               PageIntro: what this environment supplies the app, live and
 *               outside any revision; the revisioned keys are Revisions').
 *   drift       the card's dominant hazard first: how many keys differ from
 *               what latest pinned (`2 keys changed since r2 was published;
 *               the next publish pins them`), and the refused tally beside it.
 *   the groups  the card's five, in its order. Models, Endpoints and Policy
 *               are the Revision page's tree (configTree.ts, the Revisions
 *               module's rows): a key's value, its setter as a quiet tag (boot,
 *               put, pause; since on hover), *Change…*, and under a drifted key
 *               what latest pinned. Capabilities: each module the release
 *               declares, granted or refused (refused in the bad ink: sessions
 *               cannot open), and those granted but not declared.
 *               Schedules: each with its spec, its ingress and root, its
 *               state, its next tick, and Pause or Resume (the one light verb,
 *               logged until wired). Policy also says where sessions are
 *               placed (read-only, the Go main's).
 *   connections the signed-in person's connections of the app (pages/settings/
 *               Connections.tsx): each declared connection, connected or not,
 *               its scopes, Connect and Revoke on its row.
 *   secrets     the secret plane at the app's scope and under it (pages/
 *               settings/Secrets.tsx): the records, never a value; put,
 *               rotate and delete as light forms.
 *   the drawer  *Change…* (?peek=change:<key>): a prompt for a coding agent
 *               first (the kit's AgentPrompt, the put it runs disclosed), then
 *               the recipe with the current
 *               values filled in. The environment document is put whole
 *               (`arbor settings replace --kind environment`), so the drawer
 *               gives the document as a file, the key to edit named, and the
 *               command; a credential stays its reference. It says why this is
 *               not `arbor settings set`: that stages a revision.
 *
 * Responsive (the Revisions module's container, `revisions`): at 768 a key's
 * tags go under its value and a schedule's state under its name; at 390 a
 * capability or a schedule is a stack.
 */
import { useMemo, useState, type ReactNode } from 'react';
import {
  AgentPrompt, Button, Drawer, DrawerBody, DrawerDocument, DrawerFact, DrawerFacts, DrawerFoot, DrawerHead, DrawerSection, EntityRef, Icon, Label, Status, Tag, Text, Time, Tooltip, TreeBranch, type StatusTone,
} from '../..';
import { Alert, ChevronDown, ChevronRight, Copy, Pause, Play } from '../../icons';
import { formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { appSettingsLoaders } from '../../data/settings';
import type { ConfigKey } from '../../data/revisionsViews';
import {
  driftOf, refusedOf,
  type AppCapability, type AppSchedule, type AppSettingsKey, type AppSettingsPage, type ServedSchedule, type SettingsSetBy,
} from '../../data/settingsViews';
import { routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { groupsOf, jsonOf, placed, shortValue, type TreeItem } from './configTree';
import { Fact, PEEK, PageHead, RouteLink, VIA_CLI, would } from './RevisionsCommon';
import rs from './Revisions.module.css';
import { AppConnections } from '../settings/Connections';
import { SecretsSection } from '../settings/Secrets';
import { appScope } from '../../data/planeViews';
import s from './Settings.module.css';

export function AppSettings({ name }: { name: string }) {
  const q = useView(['app.settings', name], appSettingsLoaders(name));
  if (q.isPending) return <ViewLoading what="the settings" />;
  if (q.isError) return <ViewFailed what="The app's settings" error={q.error} source={q.source} />;
  return <AppSettingsBody view={q.data} />;
}

/** The card's five groups, in its order. */
export const GROUPS = ['models', 'endpoints', 'capabilities', 'schedules', 'policy'] as const;
export type GroupName = (typeof GROUPS)[number];
const GROUP_TITLE: Record<GroupName, string> = { models: 'Models', endpoints: 'Endpoints', capabilities: 'Capabilities', schedules: 'Schedules', policy: 'Policy' };

/** The group a key belongs to: the models (`model.*`, `actor.*.model.*`, `app.model.*`), the endpoints (`http.*`), the capabilities, the schedules, and the rest is policy. */
export function groupOf(key: string): GroupName {
  if (/^(model\.|app\.model\.|actor\.[^.]+\.model\.)/.test(key)) return 'models';
  if (key.startsWith('http.')) return 'endpoints';
  if (key.startsWith('capability.')) return 'capabilities';
  if (key.startsWith('schedule.')) return 'schedules';
  return 'policy';
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** The drift line: `2 keys changed since r2 was published; the next publish pins them`, or that nothing differs. */
export function driftLine(view: Pick<AppSettingsPage, 'keys' | 'latest'>): string {
  if (!view.latest) return 'Nothing is published yet: no revision pins these keys';
  const n = driftOf(view.keys).length;
  if (n === 0) return `Every key is as ${view.latest.revision} pinned it`;
  return `${n} ${n === 1 ? 'key' : 'keys'} changed since ${view.latest.revision} was published; the next publish pins ${n === 1 ? 'it' : 'them'}`;
}

/** The refused tally: `all 4 declared modules granted`, or `1 declared module refused: sessions cannot open`. */
export function refusedLine(caps: readonly AppCapability[]): string {
  const declared = caps.filter((c) => c.declared).length;
  const refused = refusedOf(caps).length;
  if (refused === 0) return `all ${declared} declared ${declared === 1 ? 'module' : 'modules'} granted`;
  return `${refused} declared ${refused === 1 ? 'module' : 'modules'} refused: sessions cannot open`;
}

/** The file `arbor settings replace --kind environment` takes: the app's name and the document's keys, flat, a credential as its reference. */
export function documentOf(view: Pick<AppSettingsPage, 'head' | 'keys'>): string {
  const doc: Record<string, unknown> = { name: view.head.name };
  for (const k of view.keys) doc[k.key] = k.value;
  return JSON.stringify(doc, null, 2);
}

/** The file's name and the put that writes it. */
export const fileOf = (app: string) => `${app}.environment.json`;
export const putLine = (app: string, env: string) => `arbor settings replace ${fileOf(app)} --kind environment --env ${env}`;

const PEEK_CHANGE = 'change:';

/** The keys that differ from what latest pinned; none while nothing is published (nothing pins them). */
const driftIn = (view: Pick<AppSettingsPage, 'latest'>, keys: readonly AppSettingsKey[]) => (view.latest ? driftOf(keys) : []);

/** The revision latest names, for the words that read a key against it. */
const pinOf = (view: Pick<AppSettingsPage, 'latest'>) => view.latest?.revision ?? '';

export function AppSettingsBody({ view }: { view: AppSettingsPage }) {
  const q = useQueryState();
  const peek = q.get(PEEK) ?? '';
  const changing = peek.startsWith(PEEK_CHANGE) ? peek.slice(PEEK_CHANGE.length) : undefined;
  const key = changing ? view.keys.find((k) => k.key === changing) : undefined;
  const onChange = (k: string) => q.set({ [PEEK]: `${PEEK_CHANGE}${k}` });
  const byGroup = useMemo(() => {
    const out: Record<GroupName, AppSettingsKey[]> = { models: [], endpoints: [], capabilities: [], schedules: [], policy: [] };
    for (const k of view.keys) out[groupOf(k.key)].push(k);
    return out;
  }, [view.keys]);
  const drifted = driftIn(view, view.keys).length;
  const refused = refusedOf(view.capabilities ?? []).length;
  const h = view.head;
  return (
    <div className={rs.page}>
      <PageHead
        plate="app.settings"
        eyebrow="App · Settings"
        title={h.name}
        marks={<Status tone={APP_STATE[h.state].tone}>{APP_STATE[h.state].word}</Status>}
        facts={<>
          <span>environment <Fact>{h.environment}</Fact></span>
          {h.live ? <span>ingress <EntityRef kind="ingress" app={h.name} id={h.live.ingress} weight="medium" /> → <EntityRef kind="revision" app={h.name} id={h.live.revision} weight="medium" /></span> : <span>nothing published</span>}
          {view.document
            ? <>
              <span><Fact>{view.keys.length}</Fact> keys, version <Fact>{view.document.version}</Fact></span>
              <span>last put <Fact>{formatRelative(new Date(view.document.updatedAt), new Date(view.asOf))}</Fact>{view.document.updatedBy && <> by <Fact>{view.document.updatedBy}</Fact></>}</span>
            </>
            // the node has no environment document for the app: nothing was ever put
            : <span>no environment document yet</span>}
        </>}
        intro={<>What {h.environment} supplies {h.name} whatever revision runs: models, endpoints, credentials, capabilities and schedules. A change here is live and makes no revision; the keys that change by revision are on <RouteLink to={routes.appPage(h.name, 'revisions')}>Revisions</RouteLink>.</>}
      />
      <div className={s.lead}>
        <p className={s.drift} role="status" data-drift={drifted > 0 || undefined} data-refused={refused > 0 || undefined}>
          <span className={s.driftMain}>
            {drifted > 0 && <Icon icon={Alert} size="sm" />}
            <Text weight="medium" tone={drifted > 0 ? 'warn' : 'secondary'}>{driftLine(view)}</Text>
          </span>
          {view.capabilities && <Text size="sm" tone={refused > 0 ? 'bad' : 'tertiary'} weight={refused > 0 ? 'medium' : undefined}>{refusedLine(view.capabilities)}</Text>}
          {drifted > 0 && view.latest && <Text size="xs" tone="tertiary">{view.latest.revision} published {formatRelative(new Date(view.latest.publishedAt), new Date(view.asOf))}{view.latest.publishedBy ? ` by ${view.latest.publishedBy}` : ''}</Text>}
        </p>
      </div>
      <div className={rs.groups}>
        <KeyGroup name="models" keys={byGroup.models} view={view} onChange={onChange} />
        <KeyGroup name="endpoints" keys={byGroup.endpoints} view={view} onChange={onChange} />
        <Capabilities view={view} onChange={onChange} />
        <Schedules view={view} onChange={onChange} />
        <KeyGroup name="policy" keys={byGroup.policy} view={view} onChange={onChange}>
          {view.placement && (
            <Text as="p" size="xs" tone="tertiary">
              Sessions are placed at <Text size="xs" tone="secondary" weight="medium">{view.placement.at}</Text> by {view.placement.placer === 'custom' ? "the deployment's own placer" : 'app'}: the Go main's, read-only.
            </Text>
          )}
        </KeyGroup>
      </div>
      <AppConnections app={h.name} asOf={view.asOf} />
      <SecretsSection scope={appScope(h.name)} under asOf={view.asOf} lead={`${h.name}'s own and those under it (a partition's, a participant's): a configuration's secret:<name> finds the nearest. The environment's are on its Settings.`} />
      <Drawer open={changing !== undefined} onClose={() => q.close(PEEK)}>
        <DrawerHead kind="Setting" title={changing ? `Change ${changing}` : 'Change'} />
        {changing && (key ? <ChangeBody view={view} k={key} /> : <DrawerBody><Text tone="tertiary">{h.name} has no key {changing} in what {h.environment} supplies it.</Text></DrawerBody>)}
      </Drawer>
    </div>
  );
}

const APP_STATE: Record<AppSettingsPage['head']['state'], { tone: StatusTone; word: string }> = {
  serving: { tone: 'ok', word: 'Serving' },
  paused: { tone: 'warn', word: 'Paused' },
  unpublished: { tone: 'neutral', word: 'Unpublished' },
};

/* A group: its head (a disclosure, the Revision page's) and its body. */

function GroupShell({ name, count, drifted, pin, children }: { name: GroupName; count: string; drifted: number; pin: string; children: ReactNode }) {
  const [open, setOpen] = useState(true);
  const id = `settings-group-${name}`;
  return (
    <section className={rs.group} aria-labelledby={id} data-group={name}>
      <button type="button" className={rs.groupHead} aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        <Icon icon={open ? ChevronDown : ChevronRight} size="sm" />
        <span id={id} className={rs.groupTitle}><Text weight="medium">{GROUP_TITLE[name]}</Text></span>
        <span className={rs.groupCount}>
          <Text size="xs" tone="tertiary" tnum>{count}</Text>
          {drifted > 0 && <Text size="xs" tone="warn" weight="medium" tnum>{drifted} changed since {pin}</Text>}
        </span>
      </button>
      {open && children}
    </section>
  );
}

/** A group's keys as the Revision page's tree: configTree over the keys, under one root so the group's first segments branch. */
export function treeOf(keys: readonly AppSettingsKey[]): { items: TreeItem[]; byKey: Map<string, AppSettingsKey> } {
  const byKey = new Map(keys.map((k) => [`g.${k.key}`, k]));
  const config: ConfigKey[] = keys.map((k) => ({
    key: `g.${k.key}`, type: k.type, home: 'environment', origin: 'environment', effective: k.value,
    ...(same(k.value, k.pinned) ? {} : { change: 'changed' as const, before: k.pinned }),
    ...(k.description ? { description: k.description } : {}),
  }));
  const items = groupsOf(config)[0]?.items ?? [];
  // one branch for the whole group (`http`) says nothing the group's title does not: start under it
  const only = items.length === 1 ? items[0] : undefined;
  return { items: only && only.kind === 'node' ? only.children : items, byKey };
}

function KeyGroup({ name, keys, view, onChange, children }: { name: GroupName; keys: AppSettingsKey[]; view: AppSettingsPage; onChange: (key: string) => void; children?: ReactNode }) {
  const { items, byKey } = useMemo(() => treeOf(keys), [keys]);
  const drifted = driftIn(view, keys).length;
  return (
    <GroupShell name={name} pin={pinOf(view)} count={`${keys.length} ${keys.length === 1 ? 'key' : 'keys'}`} drifted={drifted}>
      {keys.length === 0
        ? <Text as="p" size="sm" tone="tertiary">{view.head.environment} sets nothing here for {view.head.name}</Text>
        : (
          <ul className={rs.tree}>
            {placed(items).map(({ item, ancestors, last }) => (
              item.kind === 'node'
                ? (
                  <li key={`node:${ancestors.length}:${item.label}:${item.children.length}`} className={rs.treeRow}>
                    <span className={rs.treeLine}>
                      <TreeBranch ancestors={ancestors} last={last} />
                      <span className={rs.nodeLabel}><Text mono size="sm" tone="secondary">{item.label}</Text></span>
                    </span>
                  </li>
                )
                : <KeyRow key={item.key.key} label={item.label} k={byKey.get(item.key.key)!} ancestors={ancestors} last={last} view={view} onChange={onChange} />
            ))}
          </ul>
        )}
      {children}
    </GroupShell>
  );
}

const SET_BY: Record<SettingsSetBy, { word: string; long: string }> = {
  boot: { word: 'boot', long: "the node's --settings, at boot" },
  put: { word: 'put', long: "an operator's put" },
  pause: { word: 'pause', long: "a schedule's pause" },
};

/** A key's setter in words: what set it, else who put the document last (an override's replaces it). */
export function setterOf(k: AppSettingsKey): { word: string; long: string } {
  if (k.setBy) return SET_BY[k.setBy];
  if (k.origin === 'override') return { word: 'override', long: `an override${k.by ? ` put by ${k.by}` : ''}` };
  return { word: k.by ?? 'put', long: k.by ? `the document's last put, by ${k.by}` : "the document's last put" };
}

/** A key's setter as a quiet tag, who and when on hover. */
function SetBy({ k, asOf }: { k: AppSettingsKey; asOf: string }) {
  const by = setterOf(k);
  return (
    <Tooltip label={`set by ${by.long}, ${formatRelative(new Date(k.since), new Date(asOf))}`}>
      <span tabIndex={0}><Tag>{by.word}</Tag></span>
    </Tooltip>
  );
}

function ChangeButton({ k, onChange }: { k: string; onChange: (key: string) => void }) {
  return <button type="button" className={rs.textButton} aria-label={`Change ${k}`} onClick={() => onChange(k)}>Change…</button>;
}

function KeyRow({ label, k, ancestors, last, view, onChange }: {
  label: string; k: AppSettingsKey; ancestors: boolean[]; last: boolean; view: AppSettingsPage; onChange: (key: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const drifted = !!view.latest && !same(k.value, k.pinned);
  const pin = pinOf(view);
  const detailId = `key-${k.key}`;
  return (
    <li className={rs.treeRow} data-drift={drifted || undefined}>
      <span className={rs.treeLine}>
        <TreeBranch ancestors={ancestors} last={last} />
        <span className={rs.keyCells}>
          <button type="button" className={rs.keyToggle} aria-expanded={open} aria-controls={open ? detailId : undefined} aria-label={k.key} title={k.description} onClick={() => setOpen((o) => !o)}>
            <Icon icon={open ? ChevronDown : ChevronRight} size="xs" />
            <span className={rs.keyName}><Text mono size="sm">{label}</Text></span>
          </button>
          <span className={rs.keyValue}><Text mono size="xs" tone={k.type === 'secret' ? 'secondary' : 'primary'} truncate>{shortValue(k.value)}</Text></span>
          <span className={rs.keyTags}>
            <SetBy k={k} asOf={view.asOf} />
            <ChangeButton k={k.key} onChange={onChange} />
          </span>
          {drifted && (
            <span className={rs.sentence}>
              <Text size="xs" tone="warn" weight="medium">changed since {pin}</Text>
              <Text size="xs" tone="tertiary">{k.pinned === undefined ? `${pin} pinned no such key` : <>{pin} pinned <Text size="xs" tone="secondary" mono>{shortValue(k.pinned)}</Text></>}</Text>
              <Text size="xs" tone="tertiary">· put <Time form="relative" at={k.since} now={view.asOf} size="xs" /></Text>
            </span>
          )}
        </span>
      </span>
      {open && (
        <div id={detailId} className={rs.keyDetail} data-depth={ancestors.length + 1}>
          <Text as="p" mono size="xs" tone="secondary">{k.key}</Text>
          {k.description && <Text as="p" size="xs" tone="tertiary">{k.description}</Text>}
          <dl className={rs.facts}>
            <dt><Label>Value</Label></dt><dd><Text mono size="xs">{jsonOf(k.value)}</Text></dd>
            {view.latest && <><dt><Label>In {pin}</Label></dt><dd><Text mono size="xs" tone="tertiary">{k.pinned === undefined ? 'not pinned' : jsonOf(k.pinned)}</Text></dd></>}
            {k.default !== undefined && <><dt><Label>Default</Label></dt><dd><Text mono size="xs" tone="tertiary">{jsonOf(k.default)}</Text></dd></>}
            <dt><Label>Set by</Label></dt><dd><Text size="xs" tone="tertiary">{setterOf(k).long}, {formatRelative(new Date(k.since), new Date(view.asOf))}</Text></dd>
            {k.type && <><dt><Label>Type</Label></dt><dd><Text size="xs" tone="tertiary">{k.type}</Text></dd></>}
          </dl>
        </div>
      )}
    </li>
  );
}

/* Capabilities: declared by the release, granted or refused by the environment. */

/** What a grant permits, in words: `hosts orders.example, track.example`, `scopes sessions:read`. */
export function grantWords(c: AppCapability): string {
  const parts = [
    c.hosts && `hosts ${c.hosts.join(', ')}`,
    c.scopes && `scopes ${c.scopes.join(', ')}`,
    c.apps && `on ${c.apps.join(', ')}`,
  ].filter(Boolean);
  if (parts.length > 0) return parts.join(' · ');
  return c.kind === 'resource' ? 'no capability key: granted' : 'nothing granted';
}

function Capabilities({ view, onChange }: { view: AppSettingsPage; onChange: (key: string) => void }) {
  const caps = view.capabilities;
  if (!caps) return null;
  const refused = refusedOf(caps).length;
  const pin = pinOf(view);
  const keyOf = (c: AppCapability) => view.keys.find((k) => k.key.startsWith(`capability.${c.module}.`))?.key;
  return (
    <GroupShell name="capabilities" pin={pin} count={`${caps.length} modules`} drifted={driftIn(view, view.keys.filter((k) => k.key.startsWith('capability.'))).length}>
      <ul className={s.rows} aria-label="Capabilities">
        {caps.map((c) => {
          const bad = c.declared && !c.granted;
          const key = keyOf(c);
          return (
            <li key={c.module} className={s.cap} data-refused={bad || undefined}>
              <span className={s.capName}>
                <Text size="sm" weight="medium" mono>{c.module}</Text>
                {c.kind && <Text size="xs" tone="tertiary">{c.kind === 'host' ? 'host module' : 'resource module'}</Text>}
              </span>
              <span className={s.capState}>
                {c.granted ? <Tag>granted</Tag> : <Tag tone="bad">refused</Tag>}
                <Text size="xs" tone={c.declared ? 'secondary' : 'tertiary'}>{c.declared ? `declared by ${pin ? `${pin}'s` : 'the'} release` : 'not declared: unused'}</Text>
              </span>
              <span className={s.capWhat}>
                {bad
                  ? <Text size="sm" tone="bad" weight="medium">{c.detail ? `${c.detail}: sessions cannot open` : `the release declares it and ${view.head.environment} refuses it: sessions cannot open`}</Text>
                  : <Text size="sm" tone="secondary">{grantWords(c)}</Text>}
              </span>
              <span className={s.capVerb}>{key && <ChangeButton k={key} onChange={onChange} />}</span>
            </li>
          );
        })}
      </ul>
      {refused === 0 && <Text as="p" size="xs" tone="tertiary">The one place what this app may use lives: what its release declares, as far as {view.head.environment} grants it.</Text>}
    </GroupShell>
  );
}

/* Schedules: each armed by its keys, with its run; Pause and Resume the light verb. */

/** A spec in words: `0 6 * * * UTC`, `every 15m`. */
export const specWords = (spec: AppSchedule['spec']) => ('cron' in spec ? `${spec.cron} UTC` : `every ${spec.every}`);

/** A schedule's route for a verb, its app and name filled in. */
export const scheduleRoute = (template: string, app: string, name: string) => template.replace('{app}', encodeURIComponent(app)).replace('{name}', encodeURIComponent(name));

function Schedules({ view, onChange }: { view: AppSettingsPage; onChange: (key: string) => void }) {
  // the verb is logged until wired; the row shows what was asked so the operator sees it took
  const [asked, setAsked] = useState<Record<string, boolean>>({});
  const toggle = (sc: ServedSchedule) => {
    const pausing = !(asked[sc.name] ?? sc.paused);
    const route = scheduleRoute(pausing ? view.routes.pause : view.routes.resume, view.head.name, sc.name);
    // TODO: schedules.pause / schedules.resume
    would(route, pausing ? 'pause the schedule' : 'resume the schedule', { app: view.head.name, name: sc.name });
    setAsked((a) => ({ ...a, [sc.name]: pausing }));
  };
  return (
    <GroupShell name="schedules" pin={pinOf(view)} count={`${view.schedules.length} ${view.schedules.length === 1 ? 'schedule' : 'schedules'}`} drifted={driftIn(view, view.keys.filter((k) => k.key.startsWith('schedule.'))).length}>
      {view.schedules.length === 0
        ? <Text as="p" size="sm" tone="tertiary">The release declares no schedule</Text>
        : (
          <ul className={s.rows} aria-label="Schedules">
            {view.schedules.map((sc) => {
              const paused = asked[sc.name] ?? sc.paused;
              const specKey = view.keys.find((k) => k.key === `schedule.${sc.name}.spec`)?.key;
              return (
                <li key={sc.name} className={s.sched} data-paused={paused || undefined} data-failing={sc.failing > 0 || undefined}>
                  <span className={s.schedName}>
                    <Text size="sm" weight="medium">{sc.name}</Text>
                    <Text size="xs" tone="tertiary">
                      {sc.spec ? <Text size="xs" tone="tertiary" mono>{specWords(sc.spec)}</Text> : 'no spec'}
                      {sc.ingress && <> → <EntityRef kind="ingress" app={view.head.name} id={sc.ingress} /></>}{sc.root && <> › {sc.root}</>} · overlap {sc.overlap}
                    </Text>
                    {sc.reason && <Text size="xs" tone="tertiary">{sc.reason}</Text>}
                  </span>
                  <span className={s.schedState}>
                    {paused
                      ? <Text size="xs" tone="tertiary" weight="medium">paused{asked[sc.name] !== undefined && asked[sc.name] !== sc.paused ? ' (asked)' : ''}: its ticks pass without firing</Text>
                      : sc.failing > 0 ? (
                        <>
                          <span className={s.bad}><Icon icon={Alert} size="xs" /><Text size="xs" tone="bad" weight="medium">failed its last {sc.failing} {sc.failing === 1 ? 'tick' : 'ticks'}</Text></span>
                          {sc.last?.error && <Text size="xs" tone="tertiary" mono>{sc.last.error}</Text>}
                        </>
                      )
                      : sc.last ? <Text size="xs" tone="tertiary">went through <Time form="relative" at={sc.last.at} now={view.asOf} size="xs" /></Text>
                      : <Text size="xs" tone="tertiary">not fired yet</Text>}
                    {asked[sc.name] === false && sc.paused && <Text size="xs" tone="tertiary">resumed (asked)</Text>}
                  </span>
                  <span className={s.schedNext}>{!paused && sc.next ? <Text size="xs" tone="tertiary">next <Time form="relative" at={sc.next} now={view.asOf} size="xs" /></Text> : <Text size="xs" tone="tertiary">—</Text>}</span>
                  <span className={s.schedVerbs}>
                    <Button size="sm" icon={paused ? Play : Pause} onClick={() => toggle(sc)}>{paused ? 'Resume' : 'Pause'}</Button>
                    {specKey && <ChangeButton k={specKey} onChange={onChange} />}
                  </span>
                </li>
              );
            })}
          </ul>
        )}
    </GroupShell>
  );
}

/* The Change… drawer: the recipe with the current values filled in. */

function ChangeBody({ view, k }: { view: AppSettingsPage; k: AppSettingsKey }) {
  const app = view.head.name;
  const env = view.head.environment;
  const file = documentOf(view);
  const put = putLine(app, env);
  const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
  const copy = (text: string) => { void clipboard?.writeText(text).catch(() => {}); };
  const drifted = !!view.latest && !same(k.value, k.pinned);
  return (
    <>
      <DrawerBody>
        {k.description && <DrawerSection><Text as="p" size="sm" tone="tertiary">{k.description}</Text></DrawerSection>}
        <DrawerSection title="Its value">
          <DrawerFacts>
            <DrawerFact name="Now"><Text mono size="xs">{jsonOf(k.value)}</Text></DrawerFact>
            {view.latest && <DrawerFact name={`In ${view.latest.revision}`}><Text mono size="xs" tone={drifted ? 'warn' : 'tertiary'}>{k.pinned === undefined ? 'not pinned' : jsonOf(k.pinned)}</Text></DrawerFact>}
            <DrawerFact name="Set by"><Text size="xs" tone="tertiary">{setterOf(k).long}, {formatRelative(new Date(k.since), new Date(view.asOf))}</Text></DrawerFact>
          </DrawerFacts>
        </DrawerSection>
        <DrawerSection title="How">
          <AgentPrompt
            prompt={`In the Arbor app ${app}, change ${k.key} in what the ${env} environment supplies it, live and without making a revision: get the environment document (\`arbor settings get --kind environment --json\`), change ${k.key} in it, and write it back whole with \`arbor settings replace --kind environment\` (not \`arbor settings set\`, which stages a revision).${k.type === 'secret' ? ' A credential stays a secret reference, never the value.' : ''} ${VIA_CLI}`}
            command={put}
          />
          <Text as="p" size="sm" tone="secondary">
            This writes what {env} supplies {app}, live: no revision is made, the sessions open now keep what they pinned, and the next publish pins it. The document is put whole, so save it as <Text size="sm" mono>{fileOf(app)}</Text>, change <Text size="sm" mono weight="medium">{k.key}</Text> in it, and put it back.{k.type === 'secret' ? ' A credential stays a reference (secret:<ref> or ${NAME}): never the value.' : ''}
          </Text>
        </DrawerSection>
        <DrawerDocument label={fileOf(app)} value={file} lines={Math.min(18, file.split('\n').length)} />
        <DrawerSection title="The put">
          <span className={s.recipeLine}>
            <span className={s.recipeText}><Text size="xs" tone="secondary" mono>{put}</Text></span>
          </span>
          <Text as="p" size="xs" tone="tertiary">
            Not <Text size="xs" mono>arbor settings set</Text>: that stages the key into the draft, and publishing the draft makes a revision.
          </Text>
        </DrawerSection>
      </DrawerBody>
      {clipboard && (
        <DrawerFoot label="Change actions">
          <Button icon={Copy} onClick={() => copy(file)}>Copy the document</Button>
          <Button icon={Copy} onClick={() => copy(put)}>Copy the put</Button>
        </DrawerFoot>
      )}
    </>
  );
}

