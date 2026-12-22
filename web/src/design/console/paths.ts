// The console's addresses, under Vite's base (/ui/). Two forms: `route` is what
// wouter matches and navigates to (the router adds the base), `href` is what a
// plain <a> carries (the kit's Rail and Breadcrumb render plain links; Console
// hands their clicks to the router).
const BASE = import.meta.env.BASE_URL.replace(/\/$/, '');

/** The environment's Overview: the console's home. */
export const HOME = '/';

/** A session's address, under its app. */
const sessionBase = (app: string, id: string) => `/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}`;

export const routes = {
  home: HOME,
  /** An environment page by its segment (docs/2026-11-07-design-console-pages.md §3.1–3.6); '' is the Overview. */
  envPage: (page: string) => (page ? `/${page}` : HOME),
  /** A console page a view names by its own path (`/nodes`, `/apps/support/settings`: data/envViews.ts AttentionItem.routes). */
  page: (path: string) => (path.startsWith('/') ? path : `/${path}`),
  app: (app: string) => `/apps/${encodeURIComponent(app)}`,
  appPage: (app: string, page: string) => `/apps/${encodeURIComponent(app)}/${page}`,
  /** The app's Quality section (docs/2026-11-07-design-console-pages.md §3.7.5) by the path under it: '' the hub, `evals`, `evals/{eval}`, `monitors/{id}`, `experiments/{id}` (and its `candidates`, `cases`), `benchmarks/{id}`, `probes`. */
  quality: (app: string, path: string = '') => `/apps/${encodeURIComponent(app)}/quality${path ? `/${path.split('/').map(encodeURIComponent).join('/')}` : ''}`,
  /** A session's Overview: a session is its app's (`/apps/{app}/sessions/{id}`), as its routes on the node are. */
  session: (app: string, id: string) => sessionBase(app, id),
  sessionPage: (app: string, id: string, page: string) => `${sessionBase(app, id)}/${page}`,
  actor: (app: string, id: string, name: string) => `${sessionBase(app, id)}/topology/actors/${encodeURIComponent(name)}`,
  /** A revision's page (`r2`, `draft`). */
  revision: (app: string, n: string) => `/apps/${encodeURIComponent(app)}/revisions/${encodeURIComponent(n)}`,
  /** A release's page by its version. */
  release: (app: string, v: string) => `/apps/${encodeURIComponent(app)}/revisions/releases/${encodeURIComponent(v)}`,
  /** The app's Deployments; with an ingress, that card highlighted (the ingress has no page of its own yet). */
  deployments: (app: string, ingress?: string) => `/apps/${encodeURIComponent(app)}/deployments${ingress ? `?ingress=${encodeURIComponent(ingress)}` : ''}`,
  /** Nodes; with a placement, its row in Placements highlighted; with a node, its drawer open. */
  nodes: (q: { placement?: string; node?: string } = {}) => `/nodes${q.placement ? `?placement=${encodeURIComponent(q.placement)}` : q.node ? `?node=${encodeURIComponent(q.node)}` : ''}`,
  /** The app's Sessions; with a partition, filtered to it. */
  sessions: (app: string, partition?: string) => `/apps/${encodeURIComponent(app)}/sessions${partition ? `?partition=${encodeURIComponent(partition)}` : ''}`,
  step: (app: string, id: string, step: number) => `${sessionBase(app, id)}/ledger?step=${step}`,
  /** A turn's page: an actor's turn (its epoch) and every step of it. */
  turn: (app: string, id: string, actor: string, epoch: number) => `${sessionBase(app, id)}/ledger/turns/${encodeURIComponent(actor)}/${epoch}`,
  /** The Ledger at a step: the step lit and scrolled to. */
  ledgerAt: (app: string, id: string, step: number) => `${sessionBase(app, id)}/ledger?at=${step}`,
  /** The Activity page; with an activity, scrolled to it and marked (and with an act, that act by its served key (S22); never an index). */
  activity: (app: string, id: string, at?: { activity: string; act?: string }) => `${sessionBase(app, id)}/activity${at ? `?activity=${encodeURIComponent(at.activity)}${at.act !== undefined ? `&act=${encodeURIComponent(at.act)}` : ''}` : ''}`,
  /** The session's Quality with a grade's drawer open, by the quality module's grade key. */
  sessionGrade: (app: string, id: string, grade: string) => `${sessionBase(app, id)}/quality?peek=${encodeURIComponent(`grade:${grade}`)}`,
};

/** A route as an href: Vite's base before it. */
export const href = (route: string) => `${BASE}${route}`;

/** The route an href names, when it is the console's (under the base); undefined otherwise. */
export function routeOf(h: string): string | undefined {
  if (h !== BASE && !h.startsWith(`${BASE}/`) && !h.startsWith(`${BASE}?`)) return undefined;
  const r = h.slice(BASE.length);
  return r === '' ? HOME : r.startsWith('?') ? `${HOME}${r}` : r;
}

/** The session row (docs/2026-11-07-design-console-pages.md §3.8.2), each with its path segment. */
export const SESSION_ROW = [
  { label: 'Overview', page: '' },
  { label: 'Topology', page: 'topology' },
  { label: 'Activity', page: 'activity' },
  { label: 'Chat', page: 'chat' },
  { label: 'Ledger', page: 'ledger' },
  { label: 'Quality', page: 'quality' },
  { label: 'Diagnostics', page: 'diagnostics' },
] as const;

/** The environment row (docs/2026-11-07-design-console-pages.md §3.6, agreed 2026-11-07), each with its path segment; the Overview also answers at /overview. */
export const ENV_ROW = [
  { label: 'Overview', page: '' },
  { label: 'Apps', page: 'apps' },
  { label: 'Spend', page: 'spend' },
  { label: 'Nodes', page: 'nodes' },
  { label: 'Settings', page: 'settings' },
] as const;

/** The app row (docs/2026-11-07-design-console-pages.md §3.7), each with its path segment. */
export const APP_ROW = [
  { label: 'Overview', page: '' },
  { label: 'Operations', page: 'operations' },
  { label: 'Sessions', page: 'sessions' },
  { label: 'Deployments', page: 'deployments' },
  { label: 'Revisions', page: 'revisions' },
  { label: 'Quality', page: 'quality' },
  { label: 'Spend', page: 'spend' },
  { label: 'Settings', page: 'settings' },
] as const;
