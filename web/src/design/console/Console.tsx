/*
 * The console, at Vite's base (/ui/; mounted by main.tsx, which keeps /kit for
 * the kit's story page). Its pages render in the kit's Shell: the Bar (the
 * breadcrumb, environment › Apps › app › Sessions › session with every list a
 * crumb of its own and the environment's dot, name and health its first; the
 * page's refresh indicator, the palette's trigger, the source switch) and the
 * level's Rail (its nav). A path no page answers renders the not-found page;
 * a child page a built page links to but that is not built yet (an ingress's,
 * a run's, a case's, a candidate's, a probe's) renders a line saying so inside
 * the same shell. The bar's "you" is who the node takes this browser for; on a
 * development node it opens the sign-in drawer (SignIn.tsx, `?peek=sign-in`:
 * act as someone, or a token), the bar carries a quiet Development node mark,
 * and while the console acts as someone the bar says so with the way back
 * (identity.ts). On any other node the chip only names who you are. /join
 * redeems an invite (Join.tsx), outside the shell, on a development node only.
 *
 * The kit's Rail and Breadcrumb render plain links (they know no router);
 * clicks on a link under the base are handed to wouter here, carrying
 * ?source=, so moving between pages keeps the page and the source.
 */
import type { MouseEvent, ReactNode } from 'react';
import { Route, Switch, useLocation, useParams, useSearch } from 'wouter';
import { Bar, Button, EnvCrumb, Id, PaletteTrigger, Panel, Rail, Shell, Status, Tag, Text, useShellState, type Crumb, type StatusTone, type Vital, useScheme, applyTheme } from '..';
import { formatMoney, formatPercent, formatVersion, sessionName } from '../values/format';

/** The rail's head on the environment level: the build's short form, the whole version on hover. */
function VersionHead({ version }: { version: string }) {
  return <span title={`arbor ${version}`}><Text size="xs" tone="tertiary" mono>arbor {formatVersion(version)}</Text></span>;
}
import { environment } from '../story/shells/fixture';
import { SourceSwitch } from '../data/SourceSwitch';
import { ViewRefresh } from '../data/ViewRefresh';
import { overviewLoaders } from '../data/session';
import { appOverviewLoaders } from '../data/app';
import { useView } from '../data/useView';
import { waitingOn, type SessionOverviewView } from '../data/views';
import type { AppOverviewView } from '../data/appViews';
import { Overview } from '../pages/session/Overview';
import { Topology } from '../pages/session/Topology';
import { Actor } from '../pages/session/Actor';
import { Ledger } from '../pages/session/Ledger';
import { Activity } from '../pages/session/Activity';
import { LedgerTurn } from '../pages/session/LedgerTurn';
import { Chat } from '../pages/session/Chat';
import { Diagnostics } from '../pages/session/Diagnostics';
import { AppOverview } from '../pages/app/Overview';
import { AppSessions } from '../pages/app/Sessions';
import { AppDeployments } from '../pages/app/Deployments';
import { AppOperations } from '../pages/app/Operations';
import { OpsBar } from '../pages/app/OpsBar';
import { AppSettings } from '../pages/app/Settings';
import { Revisions } from '../pages/app/Revisions';
import { Revision } from '../pages/app/Revision';
import { Release, Releases } from '../pages/app/Releases';
import { envHomeLoaders } from '../data/env';
import type { EnvHomeView } from '../data/envViews';
import { EnvOverview } from '../pages/environment/Overview';
import { EnvApps } from '../pages/environment/Apps';
import { EnvNodes } from '../pages/environment/Nodes';
import { EnvSettings } from '../pages/environment/Settings';
import { EnvSpend } from '../pages/environment/Spend';
import { AppSpend } from '../pages/app/Spend';
import { AppQuality } from '../pages/app/quality/Quality';
import { AppEvals } from '../pages/app/quality/Evals';
import { AppEval } from '../pages/app/quality/Eval';
import { AppMonitors } from '../pages/app/quality/Monitors';
import { AppMonitor } from '../pages/app/quality/Monitor';
import { AppExperiments } from '../pages/app/quality/Experiments';
import { AppExperiment } from '../pages/app/quality/Experiment';
import { AppExperimentCandidates, AppExperimentCases } from '../pages/app/quality/ExperimentChildren';
import { AppBenchmarks } from '../pages/app/quality/Benchmarks';
import { AppBenchmark } from '../pages/app/quality/Benchmark';
import { AppProbes } from '../pages/app/quality/Probes';
import { SessionQuality } from '../pages/session/Quality';
import { APP_ROW, ENV_ROW, HOME, SESSION_ROW, href, routes, routeOf } from './paths';
import { SignInDrawer, actingWords, useSignIn } from './SignIn';
import { Join } from './Join';
import { offersSignIn, useActAs, useMe, youOf, type Acting } from './identity';
import s from './Console.module.css';

// the stored theme on <html> as the module loads, before the console's first paint
applyTheme();

export default function Console() {
  const [, navigate] = useLocation();
  const search = useSearch();
  const scheme = useScheme();

  const onClickCapture = (e: MouseEvent<HTMLDivElement>) => {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const a = (e.target as HTMLElement).closest('a[href]');
    if (!a || a.getAttribute('target')) return;
    const route = routeOf(a.getAttribute('href') ?? '');
    if (route === undefined) return;
    e.preventDefault();
    navigate(withSource(route, search));
  };

  return (
    <div className={`${s.root} ground`} data-scheme={scheme} data-ground="rings" onClickCapture={onClickCapture}>
      <Switch>
        <Route path={`/join`}><Join /></Route>
        {/* a session is its app's: its addresses are under the app, matched before the app's own pages */}
        <Route path={`/apps/:app/sessions/:id`}><SessionLevel /></Route>
        <Route path={`/apps/:app/sessions/:id/:page`}><SessionLevel /></Route>
        <Route path={`/apps/:app/sessions/:id/:page/*`}><SessionLevel /></Route>
        <Route path={`/apps/:app`}><AppLevel /></Route>
        <Route path={`/apps/:app/:page`}><AppLevel /></Route>
        <Route path={`/apps/:app/:page/*`}><AppLevel /></Route>
        <Route path={`/:page?`}><EnvLevel /></Route>
        <Route><NotFound /></Route>
      </Switch>
    </div>
  );
}

/** The query keys that travel with the operator between pages: the data source. */
const CARRIED = ['source'] as const;

/** A route with the current ?source= carried onto it, unless it names its own. */
function withSource(route: string, search: string): string {
  const now = new URLSearchParams(search);
  const [path, qs = ''] = route.split('?');
  const q = new URLSearchParams(qs);
  for (const k of CARRIED) {
    const v = now.get(k);
    if (v && !q.has(k)) q.set(k, v);
  }
  const out = q.toString();
  return out ? `${path}?${out}` : path!;
}

/**
 * Who the bar says I am, at every level: the node's answer for this browser
 * (identity.ts; the kit's fixture on the mock source). On a development node,
 * or while the node will not say what it is, a button that opens the sign-in
 * drawer; on any other node the deployment signs people in, so the chip is
 * only a name.
 */
function useYou(): { you: { audience: string; subject?: string }; onYou?: () => void; youLabel?: string } {
  const me = useMe();
  const signIn = useSignIn();
  const you = youOf(me);
  if (!offersSignIn(me.dev)) return { you };
  const youLabel = me.acting
    ? `Acting as ${actingWords(me.acting)}: act as someone else, or back to operator`
    : me.who
      ? `Signed in as ${you.audience} ${you.subject}: ${me.dev === 'on' ? 'act as someone, sign in or out' : 'sign in or out'}`
      : 'Not signed in: sign in';
  return { you, onYou: signIn.show, youLabel };
}

/**
 * The bar's right end at every level: while the console acts as someone, who
 * and the way back (obvious, the one thing in the bar in the warning's ink); on
 * a development node its quiet mark; the developer's source switch; the
 * palette's trigger.
 */
function BarEnd() {
  const me = useMe();
  return (
    <span className={s.barEnd}>
      {me.acting && <ActingMark acting={me.acting} />}
      {/* acting says it is a development node already: the mark gives its room to the breadcrumb */}
      {me.dev === 'on' && !me.acting && <span className={s.devMark}><Tag>Development node</Tag></span>}
      <span className={s.switches}><SourceSwitch /></span>
      <PaletteTrigger />
    </span>
  );
}

/** Acting as someone, in the bar while it lasts: who, and Back to operator. */
function ActingMark({ acting }: { acting: Acting }) {
  const act = useActAs();
  return (
    <span className={s.acting} role="group" aria-label={`Acting as ${actingWords(acting)}`}>
      <span className={s.actingWho}><Status tone="warn" size="sm">Acting as {acting.audience} · {acting.name ?? acting.subject}</Status></span>
      <Button size="sm" onClick={() => void act.back()}>Back to operator</Button>
    </span>
  );
}

/** The environment's health as the chip says it: a steady dot and the word. */
const HEALTH: Record<EnvHomeView['head']['health'], { tone: StatusTone; word: string }> = {
  healthy: { tone: 'ok', word: 'Healthy' },
  degraded: { tone: 'warn', word: 'Degraded' },
};

/* The environment level: its row, its vitals, its breadcrumb; the page by its segment (the Overview also at /overview). */

/** A level's page segment that is not in its row: the not-found page, outside the shell (the level's reads are not made). */
function EnvLevel() {
  const { page: segment = '' } = useParams<{ page?: string }>();
  const page = segment === 'overview' ? '' : segment;
  return ENV_ROW.some((r) => r.page === page) ? <EnvPage page={page} /> : <NotFound />;
}

function EnvPage({ page }: { page: string }) {
  const you = useYou();
  const row = ENV_ROW.find((r) => r.page === page);
  // the shell reads views/home for the crumb, the rail's head and the vitals; the Overview reads the same one (one cached read)
  const q = useView(['env.home'], envHomeLoaders);
  const view = q.data;
  const state = useShellState('console.env');
  const name = view?.head.name ?? environment.name;

  return (
    <Shell
      railWidth={state.width}
      collapsed={state.collapsed}
      current={row?.label}
      bar={<Bar crumbs={envCrumbsOf(name, view ? HEALTH[view.head.health] : undefined, row && page !== '' ? row.label : undefined)} {...you} vitals={envVitalsOf(view)} status={<ViewRefresh />} trigger={<BarEnd />} />}
      rail={
        <Rail
          label="Environment"
          head={<VersionHead version={view?.head.version ?? environment.version} />}
          items={ENV_ROW.map((r) => ({ label: r.label, href: href(routes.envPage(r.page)), current: r.page === page }))}
          collapsed={state.collapsed}
          onToggle={state.onToggle}
          width={state.width}
          onResize={state.onResize}
        />
      }
    >
      {page === '' ? <EnvOverview /> : page === 'apps' ? <EnvApps /> : page === 'nodes' ? <EnvNodes /> : page === 'spend' ? <EnvSpend /> : page === 'settings' ? <EnvSettings /> : <NotFound />}
      <SignInDrawer />
    </Shell>
  );
}

/**
 * The environment as the trail's first crumb (owner review 2026-11-10: its
 * name shows once, here, folded with the chip's dot and health), a link to
 * its Overview; on the narrow bar its dot alone.
 */
function envCrumb(name: string, health?: { tone: StatusTone; word: string }): Crumb {
  return {
    label: <EnvCrumb name={name} {...(health ? { health } : {})} />,
    href: href(HOME),
    name: `the environment ${name}`,
    short: <EnvCrumb name={name} {...(health ? { health } : {})} dotOnly />,
  };
}

/** The environment's trail: the environment, then the page when it is not the Overview (`local › Apps`). */
function envCrumbsOf(name: string, health: { tone: StatusTone; word: string } | undefined, page?: string): Crumb[] {
  const env = envCrumb(name, health);
  return page ? [env, { label: page }] : [{ ...env, href: undefined }];
}

/** An app's trail: the environment, Apps (the list it is found in), the app, then its page and the page's children, each a link but the last. */
function appCrumbsOf(env: string, app: string, page: string, child: string): Crumb[] {
  const row = APP_ROW.find((r) => r.page === page);
  const out: Crumb[] = [envCrumb(env), { label: 'Apps', href: href(routes.envPage('apps')) }, { label: app, name: app, href: href(routes.app(app)) }];
  if (page && row) {
    out.push({ label: row.label, href: href(routes.appPage(app, page)) });
    const parts = child.split('/').filter(Boolean);
    parts.forEach((p, i) => {
      out.push({ label: segmentLabel(decodeURIComponent(p)), href: href(routes.appPage(app, `${page}/${parts.slice(0, i + 1).join('/')}`)) });
    });
  }
  // the last is where the operator is: no link
  const last = out[out.length - 1]!;
  out[out.length - 1] = { ...last, href: undefined };
  return out;
}

/** A path segment as a crumb says it: a list's name capitalised (`releases` → Releases), an id or a name as itself. */
const LISTS: Record<string, string> = {
  releases: 'Releases', draft: 'Draft', evals: 'Evals', monitors: 'Monitors', experiments: 'Experiments', candidates: 'Candidates',
  cases: 'Cases', benchmarks: 'Benchmarks', probes: 'Probes', runs: 'Runs',
};
const segmentLabel = (seg: string) => LISTS[seg] ?? seg;

/** The environment row's vitals (docs/2026-11-07-design-console-pages.md §3.1): spend today · error rate · steps per second. */
function envVitalsOf(view: EnvHomeView | undefined): Vital[] {
  if (!view) return [];
  const t = view.turnsToday;
  return [
    { name: 'Spend today', value: formatMoney(view.spendToday.spent) },
    { name: 'Error rate', value: t.turns > 0 ? formatPercent(t.failed / t.turns) : '—' },
    { name: 'Steps per second', value: view.steps.perSecond.toFixed(1) },
  ];
}

/* The app level: its row, its vitals, its breadcrumb; the page by its segment. */

function AppLevel() {
  const { page = '' } = useParams<{ page?: string }>();
  return APP_ROW.some((r) => r.page === page) ? <AppPage /> : <NotFound />;
}

function AppPage() {
  const you = useYou();
  const { app = '', page = '', '*': childPath } = useParams<{ app: string; page?: string; '*'?: string }>();
  const row = APP_ROW.find((r) => r.page === page);
  // the shell reads the app's overview for the crumbs and the vitals; the Overview page reads the same one (one cached read)
  const q = useView(['app.overview', app], appOverviewLoaders(app));
  const view = q.data;
  const state = useShellState('console.app');
  const env = view?.head.environment ?? environment.name;
  // what waits on the reader is counted on the rail's Operations; the thin operations bar is above every app page but the Overview (which has its own) and Operations itself
  const needs = view ? waitingOn(view.needsMe).length : 0;
  const barred = page !== '' && page !== 'operations';

  return (
    <Shell
      railWidth={state.width}
      collapsed={state.collapsed}
      current={row?.label}
      bar={<Bar crumbs={appCrumbsOf(env, app, page, childPath ?? '')} {...you} vitals={appVitalsOf(view)} status={<ViewRefresh />} trigger={<BarEnd />} />}
      rail={
        <Rail
          label="App"
          head={<Text size="xs" tone="tertiary">in {env}</Text>}
          items={APP_ROW.map((r) => ({ label: r.label, href: href(r.page ? routes.appPage(app, r.page) : routes.app(app)), current: r.page === page, ...(needs > 0 && r.page === 'operations' ? { count: needs, hazard: true } : {}) }))}
          collapsed={state.collapsed}
          onToggle={state.onToggle}
          width={state.width}
          onResize={state.onResize}
        />
      }
    >
      {barred && view && <div className={s.appBar}><OpsBar view={view} thin /></div>}
      {page === '' ? <AppOverview name={app} /> : page === 'operations' && !childPath ? <AppOperations name={app} /> : page === 'sessions' ? <AppSessions name={app} /> : page === 'revisions' ? <RevisionsSection app={app} child={childPath ?? ''} /> : page === 'deployments' ? (childPath ? <Unbuilt what="The ingress's page" /> : <AppDeployments name={app} />) : page === 'quality' ? <QualitySection app={app} child={childPath ?? ''} /> : page === 'spend' && !childPath ? <AppSpend name={app} /> : page === 'settings' && !childPath ? <AppSettings name={app} /> : <NotFound />}
      <SignInDrawer />
    </Shell>
  );
}

/**
 * Revisions and its children (docs/2026-11-07-design-console-pages.md §3.7.4) by the path under
 * it: '' the list, `releases` and `releases/{v}`, else a revision (`rN`, or
 * `draft`).
 */
function RevisionsSection({ app, child }: { app: string; child: string }): ReactNode {
  const [first = '', ...rest] = child.split('/').filter(Boolean).map(decodeURIComponent);
  if (first === '') return <Revisions name={app} />;
  if (first === 'releases') return rest.length === 0 ? <Releases name={app} /> : rest.length === 1 ? <Release name={app} version={rest[0]!} /> : <NotFound />;
  return rest.length === 0 ? <Revision name={app} number={first} /> : <NotFound />;
}

/**
 * Quality and its children (docs/2026-11-07-design-console-pages.md §3.7.5) by the path under
 * it: '' the hub, `evals` and `evals/{eval}`, `monitors` and `monitors/{id}`,
 * `experiments`, `experiments/{id}` with its `candidates` and `cases`,
 * `benchmarks` and `benchmarks/{id}`, `probes`. The run, the cell, the case
 * and a candidate are drawers on their owners' pages; their own pages
 * (`…/runs/{n}`, `…/cases/{n}`, `…/candidates/{cN}`) are not built.
 */
function QualitySection({ app, child }: { app: string; child: string }): ReactNode {
  const [first = '', ...rest] = child.split('/').filter(Boolean).map(decodeURIComponent);
  if (first === '') return <AppQuality name={app} />;
  if (first === 'evals') return rest.length === 0 ? <AppEvals name={app} /> : rest.length === 1 ? <AppEval name={app} ev={rest[0]!} /> : <NotFound />;
  if (first === 'monitors') return rest.length === 0 ? <AppMonitors name={app} /> : rest.length === 1 ? <AppMonitor name={app} id={rest[0]!} /> : <NotFound />;
  if (first === 'experiments') {
    if (rest.length === 0) return <AppExperiments name={app} />;
    if (rest.length === 1) return <AppExperiment name={app} id={rest[0]!} />;
    if (rest.length === 2 && rest[1] === 'candidates') return <AppExperimentCandidates name={app} id={rest[0]!} />;
    if (rest.length === 2 && rest[1] === 'cases') return <AppExperimentCases name={app} id={rest[0]!} />;
    return <Unbuilt what={rest[1] === 'runs' ? "The run's page (its drawer is on the experiment)" : rest[1] === 'cases' ? "The case's page (its drawer is on the Cases)" : "The candidate's page (its drawer is on the experiment)"} />;
  }
  if (first === 'benchmarks') return rest.length === 0 ? <AppBenchmarks name={app} /> : rest.length === 1 ? <AppBenchmark name={app} id={rest[0]!} /> : <Unbuilt what={rest[1] === 'runs' ? "The run's page (its drawer is on the benchmark)" : "The case's page (its drawer is on the benchmark)"} />;
  if (first === 'probes') return rest.length === 0 ? <AppProbes name={app} /> : <Unbuilt what="The probe's page" />;
  return <NotFound />;
}

/** The app row's vitals (docs/2026-11-07-design-console-pages.md §3.7): live sessions · needs me · spend today. */
function appVitalsOf(view: AppOverviewView | undefined): Vital[] {
  if (!view) return [];
  const n = waitingOn(view.needsMe).length;
  return [
    { name: 'Live sessions', value: String(view.sessions.count) },
    { name: 'Needs me', value: String(n), ...(n > 0 ? { tone: 'warn' as const } : {}) },
    { name: 'Spend today', value: formatMoney(view.spendToday.spent) },
  ];
}

/* The session level: its row, its vitals, its breadcrumb; the page by its segment. */

function SessionLevel() {
  const { page = '' } = useParams<{ page?: string }>();
  return SESSION_ROW.some((r) => r.page === page) ? <SessionPage /> : <NotFound />;
}

function SessionPage() {
  const you = useYou();
  const { app = '', id = '', page = '', '*': childPath } = useParams<{ app: string; id: string; page?: string; '*'?: string }>();
  const row = SESSION_ROW.find((r) => r.page === page);
  // the shell reads the overview's view for the crumbs and the vitals; the Overview page reads the same one (one cached read)
  const q = useView(['session.overview', app, id], overviewLoaders(app, id));
  const view = q.data;
  const state = useShellState('console.session');

  return (
    <Shell
      railWidth={state.width}
      collapsed={state.collapsed}
      current={row?.label}
      bar={<Bar crumbs={sessionCrumbsOf(app, id, view, page, childPath ?? '')} {...you} vitals={vitalsOf(view)} status={<ViewRefresh />} trigger={<BarEnd />} />}
      rail={
        <Rail
          label="Session"
          head={<Text size="xs" tone="tertiary">{view ? `in ${view.head.app} · ${view.head.revision}` : 'in the session'}</Text>}
          items={SESSION_ROW.map((r) => ({ label: r.label, href: href(r.page ? routes.sessionPage(app, id, r.page) : routes.session(app, id)), current: r.page === page }))}
          collapsed={state.collapsed}
          onToggle={state.onToggle}
          width={state.width}
          onResize={state.onResize}
        />
      }
    >
      {page === '' ? <Overview app={app} id={id} /> : page === 'topology' && !childPath ? <Topology app={app} id={id} /> : page === 'topology' && /^actors\/[^/]+$/.test(childPath ?? '') ? <Actor app={app} id={id} name={decodeURIComponent(childPath!.slice('actors/'.length))} /> : page === 'activity' && !childPath ? <Activity app={app} id={id} />: page === 'ledger' && !childPath ? <Ledger app={app} id={id} /> : page === 'ledger' && /^turns\/[^/]+\/\d+$/.test(childPath ?? '') ? <LedgerTurn app={app} id={id} actor={decodeURIComponent(childPath!.split('/')[1]!)} epoch={Number(childPath!.split('/')[2])} /> : page === 'chat' && !childPath ? <Chat app={app} id={id} /> : page === 'quality' && !childPath ? <SessionQuality app={app} id={id} /> : page === 'diagnostics' && !childPath ? <Diagnostics app={app} id={id} /> : <NotFound />}
      <SignInDrawer />
    </Shell>
  );
}

/**
 * environment › Apps › app › Sessions › session, then the session's page and
 * an actor under Topology: the app from the address, the session's name from
 * the view (its id alone until it is read); every crumb a link but the last.
 */
function sessionCrumbsOf(app: string, id: string, view: SessionOverviewView | undefined, page: string = '', child: string = ''): Crumb[] {
  const out: Crumb[] = [
    envCrumb(view?.head.environment ?? environment.name),
    { label: 'Apps', href: href(routes.envPage('apps')) },
    { label: app, name: app, href: href(routes.app(app)) },
    { label: 'Sessions', href: href(routes.appPage(app, 'sessions')) },
  ];
  if (view) {
    out.push({ label: <span className={s.named}>{view.head.label ?? 'session'}<Id id={view.head.id} /></span>, name: sessionName(view.head), href: href(routes.session(app, id)) });
  } else {
    out.push({ label: <Id id={id} />, name: id, href: href(routes.session(app, id)) });
  }
  const row = SESSION_ROW.find((r) => r.page === page);
  if (page && row) {
    out.push({ label: row.label, href: href(routes.sessionPage(app, id, page)) });
    const actor = /^actors\/([^/]+)$/.exec(child);
    if (page === 'topology' && actor) out.push({ label: decodeURIComponent(actor[1]!), href: href(routes.actor(app, id, decodeURIComponent(actor[1]!))) });
  }
  const last = out[out.length - 1]!;
  out[out.length - 1] = { ...last, href: undefined };
  return out;
}

/** The row's vitals (docs/2026-11-07-design-console-pages.md §3.8.2): spent of cap · steps · needs me. */
function vitalsOf(view: SessionOverviewView | undefined): Vital[] {
  if (!view) return [];
  const { spend, steps, needsMe } = view;
  return [
    { name: 'Spent', value: spend.cap !== undefined ? `${formatMoney(spend.spent)} of ${formatMoney(spend.cap)}` : formatMoney(spend.spent) },
    { name: 'Steps', value: String(steps.count) },
    { name: 'Needs me', value: String(waitingOn(needsMe).length), ...(waitingOn(needsMe).length > 0 ? { tone: 'warn' as const } : {}) },
  ];
}

/** A child page a built page links to that is not built yet (an ingress's, a run's, a case's, a candidate's, a probe's). */
function Unbuilt({ what }: { what: string }): ReactNode {
  return (
    <div className={s.unbuilt}>
      <Panel title="Not built yet">
        <Text as="p">{what} is not built yet.</Text>
      </Panel>
    </div>
  );
}

/** A path no page answers: say so, and the two ways back in. */
export function NotFound(): ReactNode {
  const [location] = useLocation();
  return (
    <div className={s.notFound} role="region" aria-label="Page not found">
      <Panel title="Page not found">
        <Text as="p">There is no page at <Text as="span" mono>{href(location)}</Text>.</Text>
        <Text as="p">Go to the <a className={s.link} href={href(HOME)}>Overview</a> or the <a className={s.link} href={href(routes.envPage('apps'))}>Apps</a>.</Text>
      </Panel>
    </div>
  );
}
