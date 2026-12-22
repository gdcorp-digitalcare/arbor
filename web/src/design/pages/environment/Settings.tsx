/*
 * The environment's Settings (docs/2026-11-07-design-console-pages.md §3.6): Administer the
 * environment. Question: how is this environment configured, and where do I
 * change a given thing? It reads one view, views/settings
 * (docs/2026-11-08-design-console-views.md §3; data/settingsViews.ts), from the current source.
 * Everything from the view is deployment configuration: read-only, with
 * *How do I change this?* on its tab opening the change guide (the CLI line,
 * or the flag, or the route where no command exists, to copy).
 *
 * The page template (the kit's PageHead):
 *
 *   head        the eyebrow `Environment`, the title `Settings` (the page's
 *               name; the environment's name and health are the breadcrumb's
 *               first crumb, so the title carries no state), one fact line
 *               saying plainly where the configuration came from (the settings
 *               file the nodes started from and when, or, with none, their
 *               flags and environment variables; the last change, what and by
 *               whom), the page's intro. No action bar.
 *   search      one box over the view's tabs' rows (a key, a model, a
 *               subject): each tab's count says how many match, and a tab with
 *               none says where the matches are.
 *   tabs        the kit's Tabs, the choice in the URL (`?tab=`; a path under
 *               /settings, `providers/anthropic`, opens its tab with its row
 *               marked): Model providers, Prices, Connections (the recipes),
 *               Access, Secrets, Tunables, Modules. Each tab's label carries
 *               its count (what it counts named in its intro's counter) and the
 *               hazard's mark when it holds something to fix (a circuit open,
 *               a model unpriced, an invite about to lapse, a tunable not yet
 *               on every node). Each panel opens with its own intro (the kit's
 *               PageIntro, the page's one look: what this is, in two
 *               sentences at most), then its counter with *How do I change
 *               this?* at the right where the tab is changed outside the
 *               console (the change guide's drawer, ?peek=change:<tab>), then
 *               its rows.
 *   connections the recipes, read on their own (GET /v1/admin/recipes,
 *               pages/settings/Recipes.tsx): how an outside service
 *               authorizes a connection, the callback URL to register at it,
 *               the admin's light verbs (a put in a drawer form, delete,
 *               register). Not in the search: views/settings does not carry
 *               them.
 *   secrets     the secret plane at the environment's scope
 *               (GET /v1/admin/secrets?scope=env, pages/settings/Secrets.tsx):
 *               the records, never a value; put, rotate and delete as light
 *               forms. Not in the search either.
 *
 * Responsive (a container query on the page's root):
 *   1440, 1024  the tabs on one line; the tables whole
 *   860 (768)   a model provider's models under its name; the price table
 *               loses the cache columns
 *   520 (390)   the tab strip scrolls inside itself; each row on two lines (its
 *               name and its value; the rest under them); the descriptions go
 */
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { useParams } from 'wouter';
import { Button, ChangeGuide, CodeList, Icon, Label, PageHead, Cyanotype, PageIntro, Status, TabPanel, Tabs, Tag, Text, TextInput, Time, Tooltip, type ChangeStep, type TabItem } from '../..';
import { Alert, Search } from '../../icons';
import { cn } from '../../cn';
import { formatDuration, formatRelative } from '../../values/format';
import { useQueryState } from '../../console/query';
import { useView } from '../../data/useView';
import { envSettingsLoaders } from '../../data/settings';
import type { EnvPriceRow, EnvProvider, EnvSettingsView, EnvTunable } from '../../data/settingsViews';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { EnvRecipes } from '../settings/Recipes';
import { SecretsSection } from '../settings/Secrets';
import { ENV_SCOPE } from '../../data/planeViews';
import s from './Settings.module.css';

export function EnvSettings() {
  const q = useView(['env.settings'], envSettingsLoaders);
  const { '*': child } = useParams<{ '*'?: string }>();
  if (q.isPending) return <ViewLoading what="the settings" />;
  if (q.isError) return <ViewFailed what="The environment's settings" error={q.error} source={q.source} />;
  return <EnvSettingsBody view={q.data} child={child} recipes={<EnvRecipes asOf={q.data.asOf} />} secrets={<SecretsSection scope={ENV_SCOPE} under={false} asOf={q.data.asOf} lead="A configuration names one as secret:<name> (or secret:env/<name> to pin it to this environment); an app's, a partition's or a participant's secret of the same name is found first. Each app's own are on its Settings." />} />;
}

/** The tabs, in their order, each the `?tab=` value. */
export const TABS = ['providers', 'prices', 'connections', 'access', 'secrets', 'tunables', 'modules'] as const;
export type TabName = (typeof TABS)[number];

const TAB_LABEL: Record<TabName, string> = {
  providers: 'Model providers', prices: 'Prices', connections: 'Connections', access: 'Access', secrets: 'Secrets', tunables: 'Tunables', modules: 'Modules',
};

/** The sections a path under /settings may name (the attention's links, the old anchors), each to its tab. */
const PATH_TAB: Record<string, TabName> = {
  providers: 'providers', prices: 'prices', recipes: 'connections', connections: 'connections', access: 'access', secrets: 'secrets', tunables: 'tunables', modules: 'modules', reference: 'modules',
};

/** A path under /settings (`providers/anthropic`) as the tab and the row it names. */
export function targetOf(child: string | undefined): { tab?: TabName; row?: string } {
  const [first, second] = (child ?? '').split('/').filter(Boolean).map(decodeURIComponent);
  const tab = first ? PATH_TAB[first] : undefined;
  return tab ? { tab, ...(second ? { row: second } : {}) } : {};
}

/** The tab by the query, else the path's, else the first. */
export function tabOf(query: string | null, child: string | undefined): TabName {
  if (query && (TABS as readonly string[]).includes(query)) return query as TabName;
  return targetOf(child).tab ?? 'providers';
}

/**
 * The page over its view. The plane's tabs read routes of their own (the
 * recipes, the secrets), so the page hands them in: drawn over a view alone,
 * those tabs say so.
 */
export function EnvSettingsBody({ view, child, recipes, secrets }: { view: EnvSettingsView; child?: string; recipes?: ReactNode; secrets?: ReactNode }) {
  const q = useQueryState();
  const [find, setFind] = useState('');
  const target = targetOf(child);
  const tab = tabOf(q.get('tab'), child);
  const match = useMemo(() => matcher(find), [find]);
  const counts = useMemo(() => countsOf(view, match), [view, match]);
  const heads = contentsOf(view);
  const choose = (t: string) => q.set({ tab: t }, { replace: true });
  useEffect(() => {
    if (!target.row) return;
    document.querySelector('[data-mark]')?.scrollIntoView?.({ block: 'center' });
  }, [target.row]);
  const searching = find.trim() !== '';
  const items: TabItem[] = TABS.map((t) => ({
    value: t,
    label: TAB_LABEL[t],
    ...(searching ? (counts[t] !== undefined ? { count: counts[t] } : {}) : heads[t].count !== undefined ? { count: heads[t].count } : {}),
    ...(heads[t].hazard ? { hazard: heads[t].hazard } : {}),
  }));
  const elsewhere = searching && counts[tab] === 0 ? TABS.filter((t) => (counts[t] ?? 0) > 0) : [];
  const mark = target.tab === tab ? target.row : undefined;
  return (
    <div className={s.page}>
      <Head view={view} />
      <div className={s.find}>
        <TextInput icon={Search} value={find} onChange={(e) => setFind(e.target.value)} placeholder="Find a setting: a model provider, a model, a key, a person" aria-label="Find a setting" />
      </div>
      <div className={s.tabbed}>
        <Tabs label="Settings" id="settings" items={items} value={tab} onChange={choose} />
        <TabPanel id="settings" value={tab}>
          {elsewhere.length > 0 && (
            <p className={s.elsewhere}>
              <Text size="sm" tone="secondary">Nothing here matches. Matches in</Text>
              {elsewhere.map((t) => <Button key={t} size="sm" variant="tertiary" onClick={() => choose(t)}>{`${TAB_LABEL[t]} (${counts[t]})`}</Button>)}
            </p>
          )}
          {tab === 'providers' && <Providers view={view} match={match} mark={mark} />}
          {tab === 'prices' && <Prices view={view} match={match} />}
          {tab === 'connections' && <Panel name="connections" intro={CONNECTIONS_INTRO}>{recipes ?? <Text tone="tertiary">The recipes are read on their own route.</Text>}</Panel>}
          {tab === 'access' && <Access view={view} match={match} />}
          {tab === 'secrets' && <Panel name="secrets" intro={SECRETS_INTRO}>{secrets ?? <Text tone="tertiary">The secrets are read on their own route.</Text>}</Panel>}
          {tab === 'tunables' && <Tunables view={view} match={match} mark={mark} />}
          {tab === 'modules' && <Modules view={view} match={match} />}
        </TabPanel>
      </div>
    </div>
  );
}

/** The search: every word of the box in the row's text, case aside. */
export function matcher(find: string): (...parts: (string | undefined)[]) => boolean {
  const words = find.toLowerCase().split(/\s+/).filter(Boolean);
  return (...parts) => {
    if (words.length === 0) return true;
    const hay = parts.filter(Boolean).join(' ').toLowerCase();
    return words.every((w) => hay.includes(w));
  };
}
type Match = ReturnType<typeof matcher>;

/* The rows each tab holds that the search reads, so a tab can say how many match. */

const providerRows = (v: EnvSettingsView, m: Match) => v.providers.filter((p) => m(p.name, p.api, p.host, p.baseRef, p.credential, p.note, ...p.models.map((x) => x.id)));
const priceRows = (v: EnvSettingsView, m: Match) => v.prices.rows.filter((r) => m(r.provider, r.model, FROM_WORD[r.from]));
const audienceRows = (v: EnvSettingsView, m: Match) => v.access.audiences.filter((x) => m(x.audience, ...x.scopes, x.operator ? 'operator' : ''));
const identityRows = (v: EnvSettingsView, m: Match) => v.access.identities.filter((i) => m(i.subject, i.name, i.audience, ...Object.entries(i.attributes ?? {}).flat()));
const inviteRows = (v: EnvSettingsView, m: Match) => v.access.invites.filter((i) => m(i.subject, i.name, i.audience, 'invite pending'));
const tunableRows = (v: EnvSettingsView, m: Match) => v.tunables.rows.filter((t) => m(t.key, t.value, t.description, t.set ? 'set' : ''));
const moduleRows = (v: EnvSettingsView, m: Match) => v.reference.modules.filter((x) => m(x.name, x.what, x.kind));

/** How many of each tab's rows the search matches; none for the tabs that read their own routes. */
export function countsOf(v: EnvSettingsView, m: Match): Partial<Record<TabName, number>> {
  return {
    providers: providerRows(v, m).length,
    prices: priceRows(v, m).length,
    access: audienceRows(v, m).length + (v.access.issuer.builtIn ? identityRows(v, m).length + inviteRows(v, m).length : 0),
    tunables: tunableRows(v, m).length,
    modules: moduleRows(v, m).length,
  };
}

/* The head. */


/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
// one sentence: each tab opens with its own intro in the same note, so the page's stays short (the two never stack:
// the search and the tab strip sit between them)
export const INTRO = 'How this environment is set up, tab by tab; a tab with the warning mark holds something to fix.';

/** Where the configuration came from, in a sentence: the settings file the nodes started from, or their flags and environment. */
export function bootWords(src: EnvSettingsView['source'], now: Date): string {
  const files = bootFiles(src);
  const when = src.bootedAt ? ` ${formatRelative(new Date(src.bootedAt), now)}` : '';
  if (files.length === 0) return `The nodes started${when} from their command-line flags and environment variables, with no settings file.`;
  return `The nodes started${when} from the settings ${files.length === 1 ? 'file' : 'files'} ${files.join(', ')} and their flags.`;
}

function Head({ view }: { view: EnvSettingsView }) {
  const now = new Date(view.asOf);
  const src = view.source;
  const files = bootFiles(src);
  return (
    <PageHead
      banner={<Cyanotype page="env.settings" />}
      eyebrow="Environment"
      title="Settings"
      facts={(
        <Text as="p" tone="secondary">
          <Parts>
            <span>
              {files.length > 0
                ? <>started from <Fact>{files.join(', ')}</Fact></>
                : <>started from its flags and environment variables (no settings file)</>}
              {src.bootedAt ? ` ${formatRelative(new Date(src.bootedAt), now)}` : ''}
            </span>
            {src.changed && <span>last changed <Fact>{formatRelative(new Date(src.changed.at), now)}</Fact>{src.changed.by && <> by <Fact>{src.changed.by}</Fact></>}: {src.changed.what}</span>}
            {src.publicUrl && <span>public URL <Fact>{src.publicUrl}</Fact></span>}
            <span>version <Fact>{view.head.version}</Fact></span>
          </Parts>
        </Text>
      )}
      intro={<PageIntro>{INTRO}</PageIntro>}
    />
  );
}

/** The files the nodes booted with: the view's list, else the one file. */
const bootFiles = (src: EnvSettingsView['source']): string[] => src.files ?? (src.file ? [src.file] : []);

function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/** A value's parts on one line with a middot between them; a part that starts a line has its middot clipped. */
function Parts({ children }: { children: ReactNode }) {
  return <span className={s.parts}><span className={s.partsIn}>{children}</span></span>;
}

/* Each tab's count for its label, and its hazard. */

/** An invite lapses soon inside a day. */
const SOON_MS = 24 * 60 * 60 * 1000;

const plural = (n: number, one: string, many: string = `${one}s`) => `${n} ${n === 1 ? one : many}`;

/** Each tab's count (what its label shows) and its hazard if any; the plane's tabs count on their own. */
export function contentsOf(view: EnvSettingsView): Record<TabName, { count?: number; hazard?: string }> {
  const now = Date.parse(view.asOf);
  const open = view.providers.filter((p) => p.breaker.state === 'open');
  const unpriced = view.prices.rows.filter((r) => r.from === 'unpriced').length;
  const lapsing = view.access.invites.filter((i) => i.expiresAt !== undefined && Date.parse(i.expiresAt) - now < SOON_MS).length;
  const drifting = view.tunables.rows.filter((t) => t.drift.length > 0).length;
  return {
    providers: { count: view.providers.length, ...(open.length > 0 ? { hazard: `${open.map((p) => p.name).join(', ')}: calls failing (circuit open)` } : {}) },
    prices: { count: view.prices.rows.length - unpriced, ...(unpriced > 0 ? { hazard: `${plural(unpriced, 'model')} with no price` } : {}) },
    connections: {},
    access: { count: view.access.audiences.length, ...(lapsing > 0 ? { hazard: `${plural(lapsing, 'invite')} lapsing within a day` } : {}) },
    secrets: {},
    tunables: { count: view.tunables.rows.filter((t) => t.set).length, ...(drifting > 0 ? { hazard: `${plural(drifting, 'tunable')} not yet on every node` } : {}) },
    modules: { count: view.reference.modules.length },
  };
}

/* A tab's panel: its intro, its counter and its change guide, its lists. */

const CONNECTIONS_INTRO = 'A connection recipe tells Arbor how an outside service lets a person or an app connect to it, by OAuth or an MCP server\'s own sign-in. Register the callback URL below at each service before anyone connects.';
const SECRETS_INTRO = 'Secrets are values a configuration names instead of holding, such as API keys and tokens; these are the environment\'s own. Put, rotate or delete one here; a value is never shown.';

/** The change guide's drawer, in the URL so it deep-links: `?peek=change:<tab>`. */
const PEEK = 'peek';
const PEEK_CHANGE = 'change:';

/** A tab's change guide: its drawer's title, the one sentence on how it is changed, the steps. */
interface Guide { title: string; how: ReactNode; steps: ChangeStep[] }

function Panel({ name, intro, counter, note, children, guide }: {
  name: TabName; intro: ReactNode; counter?: ReactNode; note?: ReactNode; children: ReactNode; guide?: Guide;
}) {
  const q = useQueryState();
  const peek = `${PEEK_CHANGE}${name}`;
  // the tab names the panel, so the panel carries no title of its own: its intro, its counter, its rows
  return (
    <section className={s.block} id={`settings-${name}`} aria-label={TAB_LABEL[name]}>
      <PageIntro>{intro}</PageIntro>
      {(counter || note || guide) && (
        <div className={s.blockHead}>
          <span className={s.blockHeadStart}>{counter}{note}</span>
          {guide && <ChangeGuide {...guide} open={q.get(PEEK) === peek} onOpen={() => q.set({ [PEEK]: peek })} onClose={() => q.close(PEEK)} />}
        </div>
      )}
      {children}
    </section>
  );
}

/** A counter that names what it counts and matches what is listed: `3 model providers`, `2 of 4 model providers`. */
export function counterWords(shown: number, total: number, one: string, many: string = `${one}s`): string {
  return shown === total ? plural(total, one, many) : `${shown} of ${plural(total, one, many)}`;
}

function Counter({ children }: { children: ReactNode }) {
  return <Text size="sm" tone="tertiary" tnum>{children}</Text>;
}

/** Nothing in a list matches the search. */
const NoMatch = () => <Text tone="tertiary">nothing here matches</Text>;

/* Model providers. */

const API_WORD: Record<EnvProvider['api'], string> = { responses: 'responses', chat: 'chat', anthropic: 'anthropic' };

/** A price per million tokens: `$3`, `$0.10`, `free`. */
export const perMillion = (v: number) => (v === 0 ? 'free' : `$${v < 1 ? v.toFixed(2) : String(Math.round(v * 100) / 100)}`);

const FROM_WORD: Record<EnvPriceRow['from'], string> = { sheet: 'the sheet', 'built-in': 'the built-in sheet', provider: "the provider's own", unpriced: 'nothing: unpriced' };

const PROVIDERS_INTRO = 'A model provider is a service the nodes call to run models (Anthropic, an AI gateway, a local Ollama), registered with a reference to its key, never the key. Apps ask for its models by name.';

function Providers({ view, match, mark }: { view: EnvSettingsView; match: Match; mark?: string }) {
  const now = new Date(view.asOf);
  const providers = providerRows(view, match);
  const first = view.providers[0];
  return (
    <Panel
      name="providers"
      intro={PROVIDERS_INTRO}
      counter={<Counter>{counterWords(providers.length, view.providers.length, 'model provider')}</Counter>}
      guide={{
        title: 'Change the model providers',
        how: 'A model provider is added or changed with the Arbor CLI, by an operator, its key given as a reference (secret:<name> or ${NAME}) and never as the key itself.',
        steps: [
          { what: `Add a model provider, or change one: this is ${first?.name ?? 'one'} as it is now, to edit and run.`, command: `arbor admin provider set ${first?.name ?? '<name>'} --api ${first?.api ?? 'responses'}${first?.baseRef ? ` --base-url '${first.baseRef}'` : ''}${first?.credential && first.credential !== '[redacted]' ? ` --api-key '${first.credential}'` : ''}` },
          { what: 'Ask it for its models again, after the provider adds or drops one.', command: `arbor admin provider refresh ${first?.name ?? '<name>'}` },
        ],
      }}
    >
      {providers.length === 0 ? <NoMatch /> : (
        <ul className={s.list} aria-label="Model providers">
          {providers.map((p) => {
            const offered = p.models.filter((m) => m.offered);
            return (
              <li key={p.name} className={s.provider} data-mark={p.name === mark || undefined} data-breaker={p.breaker.state}>
                <span className={s.pName}>
                  <Text weight="medium">{p.name}</Text>
                  <Tooltip label="the wire API the node speaks to it"><span tabIndex={0}><Tag mono>{API_WORD[p.api] ?? p.api}</Tag></span></Tooltip>
                  {p.breaker.state === 'open' && <Status tone="bad" size="sm" pulse>Calls failing</Status>}
                </span>
                <span className={s.pWhere}>
                  <Text size="sm" tone="secondary" mono>{p.baseRef ?? p.host ?? "the API's home"}</Text>
                  {p.baseRef && p.host && <Text size="xs" tone="tertiary" mono>{p.host}</Text>}
                </span>
                <span className={s.pKey}>
                  {p.credential
                    ? <Tooltip label={p.credential === '[redacted]' ? 'a literal key, never shown: put it as a reference instead' : 'the reference the node resolves; its value is never shown'}><span tabIndex={0}><Text size="sm" tone={p.credential === '[redacted]' ? 'warn' : 'secondary'} mono>{p.credential}</Text></span></Tooltip>
                    : <Text size="sm" tone="tertiary">no key</Text>}
                  {p.headers.length > 0 && <Text size="xs" tone="tertiary">headers {p.headers.join(', ')}</Text>}
                </span>
                <span className={s.pModels}>
                  <Text size="sm">{offered.map((m) => m.id).join(', ') || 'none offered'}</Text>
                  <Text size="xs" tone="tertiary">
                    {plural(offered.length, 'model')} offered{p.models.length > offered.length ? ` of ${p.models.length}` : ''}
                    {' · '}{p.listing === 'unavailable' ? 'it cannot list its models: these are the ones an operator named' : p.listedAt ? `listed ${formatRelative(new Date(p.listedAt), now)}` : 'never listed'}
                  </Text>
                  {p.breaker.state === 'open' && p.breaker.since && <Text size="xs" tone="bad">failing since <Time form="relative" at={p.breaker.since} now={view.asOf} size="xs" />: the nodes have stopped its calls for a while (circuit open) and fall back or wait</Text>}
                </span>
                {p.note && <span className={s.pNote}><Text size="xs" tone="tertiary">{p.note}</Text></span>}
              </li>
            );
          })}
        </ul>
      )}
    </Panel>
  );
}

/* Prices: the price sheet, its own tab. */

function Prices({ view, match }: { view: EnvSettingsView; match: Match }) {
  const now = new Date(view.asOf);
  const prices = priceRows(view, match);
  const priced = view.prices.rows.filter((r) => r.from !== 'unpriced').length;
  const unpriced = view.prices.rows.length - priced;
  const put = view.prices.put;
  return (
    <Panel
      name="prices"
      intro={`The price sheet says what each model costs in dollars per million tokens; a model with no price counts as free, so its spend reads low. ${put ? `This sheet was put ${formatRelative(new Date(put.at), now)}${put.by ? ` by ${put.by}` : ''}.` : 'No sheet has been put, so these are Arbor\'s built-in prices.'}`}
      counter={<Counter>{prices.length === view.prices.rows.length ? `${plural(priced, 'model')} priced${unpriced ? `, ${unpriced} not` : ''}` : counterWords(prices.length, view.prices.rows.length, 'model')}</Counter>}
      guide={{
        title: 'Change the prices',
        how: 'The price sheet is one document, read and put back with the Arbor CLI; every node picks up the new prices, with no deploy and no restart.',
        steps: [
          { what: 'Read the sheet into a file.', command: 'arbor admin price get > prices.yaml' },
          { what: 'Edit the file: each price is dollars per million tokens, by model provider and model.' },
          { what: 'Put it back.', command: 'arbor admin price set prices.yaml' },
        ],
      }}
    >
      {prices.length === 0 ? <NoMatch /> : (
        <table className={s.table} aria-label="Prices">
          <thead>
            <tr>
              <th scope="col"><Label>Model provider · model</Label></th>
              <th className={s.num} scope="col"><Label>Input</Label></th>
              <th className={s.num} scope="col"><Label>Output</Label></th>
              <th className={cn(s.num, s.cCache)} scope="col"><Label>Cached input</Label></th>
              <th className={s.cFrom} scope="col"><Label>Priced by</Label></th>
              <th className={cn(s.num, s.cSince)} scope="col"><Label>Since</Label></th>
            </tr>
          </thead>
          <tbody>
            {prices.map((r) => (
              <tr key={`${r.provider}/${r.model}`} data-from={r.from}>
                <td><Text size="sm" tone="tertiary">{r.provider} · </Text><Text size="sm" mono>{r.model}</Text></td>
                <td className={s.num}><Text size="sm" tnum>{r.price ? perMillion(r.price.input) : '—'}</Text></td>
                <td className={s.num}><Text size="sm" tnum>{r.price ? perMillion(r.price.output) : '—'}</Text></td>
                <td className={cn(s.num, s.cCache)}><Text size="sm" tone="tertiary" tnum>{r.price ? perMillion(r.price.cacheRead ?? r.price.input) : '—'}</Text></td>
                <td className={s.cFrom}><Text size="sm" tone={r.from === 'unpriced' ? 'warn' : 'secondary'}>{FROM_WORD[r.from]}</Text></td>
                <td className={cn(s.num, s.cSince)}>{r.since ? <Time form="relative" at={r.since} now={view.asOf} size="xs" /> : <Text size="xs" tone="tertiary">—</Text>}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Panel>
  );
}

/* Access. */

const FROM_ROW: Record<EnvSettingsView['access']['audiences'][number]['from'], string> = { default: 'the defaults', flag: '--audience-scopes', reserved: 'reserved' };

function Access({ view, match }: { view: EnvSettingsView; match: Match }) {
  const a = view.access;
  const now = Date.parse(view.asOf);
  const audiences = audienceRows(view, match);
  const identities = identityRows(view, match);
  const invites = inviteRows(view, match);
  const flagRows = a.audiences.filter((x) => x.from === 'flag').map((x) => `${x.audience}=${x.scopes.join('+')}`).join(',');
  const intro = `Who may use this environment's console and API: each sign-in carries an audience (employee, customer…), and each audience its scopes, what it may do.${a.issuer.builtIn ? ' This environment signs people in itself, so its people and invites are here too.' : ' The operator audiences may run the console.'}`;
  return (
    <Panel
      name="access"
      intro={intro}
      counter={<Counter>{[counterWords(audiences.length, a.audiences.length, 'audience'), ...(a.issuer.builtIn ? [counterWords(identities.length, a.identities.length, 'person', 'people'), counterWords(invites.length, a.invites.length, 'invite')] : [])].join(' · ')}</Counter>}
      note={<Tooltip label="the authenticators a sign-in is tried against, in order"><span tabIndex={0}><Text size="sm" tone="tertiary">sign-in: {a.issuer.chain.join(' → ')}</Text></span></Tooltip>}
      guide={{
        title: 'Change who may sign in',
        how: "The audiences and their scopes are the nodes' start-up flags, so a change is a flag and a restart of every node.",
        steps: [
          { what: 'Edit these flags to say which audiences are operators and what each may do, then restart every node with them.', command: `--operator-audiences ${a.operatorAudiences.join(',')}${flagRows ? ` --audience-scopes ${flagRows}` : ''}` },
          ...(a.issuer.builtIn ? [{ what: 'Invite someone to an audience. The invite code in its answer is shown once.', command: 'arbor admin identity invite --audience employee --name "<name>"' }] : []),
        ],
      }}
    >
      {audiences.length === 0 && identities.length === 0 && invites.length === 0 ? <NoMatch /> : null}
      {audiences.length > 0 && (
        <table className={s.table} aria-label="Audiences">
          <thead>
            <tr>
              <th scope="col"><Label>Audience</Label></th>
              <th className={s.cWide} scope="col"><Label>Scopes (what it may do)</Label></th>
              <th className={s.cFrom} scope="col"><Label>Set by</Label></th>
            </tr>
          </thead>
          <tbody>
            {audiences.map((x) => (
              <tr key={x.audience}>
                <td><span className={s.cellLine}><Text size="sm" weight="medium">{x.audience}</Text>{x.operator && <Tag tone="accent">operator</Tag>}</span></td>
                <td className={s.cWide}><CodeList items={x.scopes} label={`${x.audience}'s scopes`} /></td>
                <td className={s.cFrom}><Text size="sm" tone="tertiary">{FROM_ROW[x.from]}</Text></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {a.issuer.builtIn && identities.length > 0 && (
        <div className={s.sub}>
          <span className={s.subHead}><Label>People</Label><Text size="xs" tone="tertiary">{plural(identities.length, 'person', 'people')} the built-in issuer signs in, newest first</Text></span>
          <ul className={s.list} aria-label="People">
            {identities.map((i) => (
              <li key={i.subject} className={s.row} data-revoked={i.revokedAt ? true : undefined}>
                <span className={s.rMain}>
                  <Text size="sm" weight="medium">{i.name ?? i.subject}</Text>
                  <Text size="xs" tone="tertiary" mono>{i.subject}</Text>
                </span>
                <span className={s.rMid}>
                  <Tag>{i.audience}</Tag>
                  {Object.keys(i.attributes ?? {}).length > 0 && <CodeList items={Object.entries(i.attributes ?? {}).map(([k, v]) => `${k}=${v}`)} label="Attributes" size="xs" />}
                </span>
                <span className={s.rEnd}>
                  {i.revokedAt
                    ? <Text size="xs" tone="bad">revoked <Time form="relative" at={i.revokedAt} now={view.asOf} size="xs" /></Text>
                    : i.redeemedAt ? <Text size="xs" tone="tertiary">signed in first <Time form="relative" at={i.redeemedAt} now={view.asOf} size="xs" /></Text>
                    : <Text size="xs" tone="tertiary">never signed in</Text>}
                  {i.created.by && <Text size="xs" tone="tertiary">invited by {i.created.by}</Text>}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
      {a.issuer.builtIn && invites.length > 0 && (
        <div className={s.sub}>
          <span className={s.subHead}><Label>Pending invites</Label><Text size="xs" tone="tertiary">{plural(invites.length, 'invite')} not yet redeemed, soonest to lapse first</Text></span>
          <ul className={s.list} aria-label="Pending invites">
            {invites.map((i) => {
              const left = i.expiresAt !== undefined ? Date.parse(i.expiresAt) - now : undefined;
              return (
                <li key={i.subject} className={s.row}>
                  <span className={s.rMain}>
                    <Text size="sm" weight="medium">{i.name ?? i.subject}</Text>
                    <Text size="xs" tone="tertiary" mono>{i.subject}</Text>
                  </span>
                  <span className={s.rMid}><Tag>{i.audience}</Tag></span>
                  <span className={s.rEnd}>
                    {left !== undefined && <Text size="xs" tone={left < SOON_MS ? 'warn' : 'tertiary'} weight={left < SOON_MS ? 'medium' : undefined}>{left > 0 ? `lapses in ${formatDuration(left) ?? 'a moment'}` : 'lapsed'}</Text>}
                    <Text size="xs" tone="tertiary">invited{i.created.by ? ` by ${i.created.by}` : ''} <Time form="relative" at={i.created.at} now={view.asOf} size="xs" /></Text>
                  </span>
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </Panel>
  );
}

/* Tunables. */

function Tunables({ view, match, mark }: { view: EnvSettingsView; match: Match; mark?: string }) {
  const rows = tunableRows(view, match);
  const set = view.tunables.rows.filter((t) => t.set).length;
  const example = view.tunables.rows.find((t) => t.set) ?? view.tunables.rows[0];
  const intro = 'A tunable is a setting of the nodes themselves, not of any app, such as how long an idle actor keeps its place. Most never need setting; a warning in a row means a node has not picked up its value yet.';
  return (
    <Panel
      name="tunables"
      intro={intro}
      counter={<Counter>{rows.length === view.tunables.rows.length ? `${plural(view.tunables.rows.length, 'tunable')}, ${set} set` : counterWords(rows.length, view.tunables.rows.length, 'tunable')}</Counter>}
      guide={view.tunables.writable && example ? {
        title: 'Set a tunable',
        how: 'A tunable is set for every node with the CLI, as an operator.',
        steps: [
          { what: `Set the new value (here ${example.key}, at its current value). Most tunables apply while the nodes run; one marked at boot only waits for their next restart.`, command: `arbor admin tunable set ${example.key} ${example.value}` },
          { what: 'Hand it back to each node\'s boot configuration.', command: `arbor admin tunable unset ${example.key}` },
        ],
      } : {
        title: 'Set a tunable',
        how: 'Here the tunables are fixed by each node\'s flags, because the nodes run with the static tunables store, so a change is a flag and a restart.',
        steps: [
          { what: 'To set tunables while the nodes run, start them with the fleet store instead.', command: '--tunables fleet' },
          { what: 'Or change the tunable\'s flag on each node and restart it.' },
        ],
      }}
    >
      {rows.length === 0 ? <NoMatch /> : (
        <table className={s.table} aria-label="Tunables">
          <thead>
            <tr>
              <th scope="col"><Label>Key</Label></th>
              <th scope="col"><Label>Value</Label></th>
              <th className={s.cWide} scope="col"><Label>What it tunes</Label></th>
              <th className={cn(s.num, s.cSince)} scope="col"><Label>Set</Label></th>
            </tr>
          </thead>
          <tbody>
            {rows.map((t) => <TunableRow key={t.key} t={t} asOf={view.asOf} marked={t.key === mark} />)}
          </tbody>
        </table>
      )}
    </Panel>
  );
}

function TunableRow({ t, asOf, marked }: { t: EnvTunable; asOf: string; marked: boolean }) {
  return (
    <tr data-set={t.set ? true : undefined} data-mark={marked || undefined}>
      <td>
        <span className={s.cellStack}>
          <Text size="sm" mono weight={t.set ? 'medium' : undefined}>{t.key}</Text>
          {!t.live && <Text size="2xs" tone="tertiary">at boot only</Text>}
        </span>
      </td>
      <td>
        <span className={s.cellStack}>
          <Text size="sm" mono tone={t.set ? 'primary' : 'tertiary'}>{t.value}</Text>
          {t.set && <Text size="2xs" tone="tertiary">default {t.default}</Text>}
        </span>
      </td>
      <td className={s.cWide}>
        <span className={s.cellStack}>
          <Text size="sm" tone="secondary">{t.description}</Text>
          {t.drift.length > 0 && (
            <span className={s.hazard}>
              <Icon icon={Alert} size="xs" />
              <Text size="xs" tone="warn" weight="medium">{t.drift.map((d) => d.node).join(', ')} still {t.drift.length === 1 ? 'runs' : 'run'} {t.drift[0]!.value}: {t.live ? 'not picked up yet' : 'a restart applies it'}</Text>
            </span>
          )}
        </span>
      </td>
      <td className={cn(s.num, s.cSince)}>{t.set ? <Text size="xs" tone="tertiary">{t.set.at ? <Time form="relative" at={t.set.at} now={asOf} size="xs" /> : 'set'}{t.set.by ? ` by ${t.set.by}` : ''}</Text> : <Text size="xs" tone="tertiary">default</Text>}</td>
    </tr>
  );
}

/* Modules: the reference. */

function Modules({ view, match }: { view: EnvSettingsView; match: Match }) {
  const r = view.reference;
  const modules = moduleRows(view, match);
  return (
    <Panel
      name="modules"
      intro="A resource module is a capability built into Arbor that an app can use: memory, documents, coding workspaces, schedules, outbound webhooks. These are the ones this environment's nodes offer; an app declares the ones it uses."
      counter={<Counter>{counterWords(modules.length, r.modules.length, 'module')}</Counter>}
      guide={{
        title: 'Change the modules',
        how: 'The modules are built into the nodes, so they change only with a new Arbor version; an app chooses the ones it uses in its bundle, and what arbor:http may reach is the nodes\' flag.',
        steps: [
          { what: 'List every configuration key an app may set, with where it is set and what it does.', command: `arbor settings schema --env ${view.head.name}` },
          { what: 'Let arbor:http reach these addresses beyond the public internet: edit the flag and restart every node with it.', command: `--http-allow ${r.httpAllow.join(',') || '<cidr or host:port>'}` },
        ],
      }}
    >
      {modules.length === 0 ? <NoMatch /> : (
        <ul className={s.list} aria-label="Modules">
          {modules.map((m) => (
            <li key={m.name} className={s.row}>
              <span className={s.rMain}><Text size="sm" weight="medium" mono>{m.name}</Text></span>
              <span className={s.rMid}><Tag>{m.kind === 'host' ? 'host module' : 'resource module'}</Tag>{m.operator && <Tag tone="accent">operators only</Tag>}</span>
              <span className={s.rWide}>
                {m.what && <Text size="sm" tone="secondary">{m.what}</Text>}
                {m.name === 'arbor:http' && <Text size="xs" tone="tertiary">beyond the public internet: {r.httpAllow.length > 0 ? r.httpAllow.join(', ') : 'nothing'}</Text>}
              </span>
            </li>
          ))}
        </ul>
      )}
      {r.features.length > 0 && (
        <p className={s.features}>
          <Label>Features</Label>
          <CodeList items={r.features.map((f) => (f.on ? f.name : `${f.name} off`))} label="Features" />
        </p>
      )}
      <Text as="p" size="sm" tone="tertiary">
        The settings schema holds {r.schemaKeys} keys; what each app is granted of these modules is on the app's Settings.
      </Text>
    </Panel>
  );
}
