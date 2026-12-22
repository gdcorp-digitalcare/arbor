// An app's views, as docs/2026-11-08-design-console-views.md §4 names them, under §1's
// conventions (cost in micro-dollars, instants as ISO strings, a list in its
// natural order with trouble as a count beside it: the page, not the view,
// puts the sessions that need me first). Kept apart from views.ts, the
// session's, which shares only its needs-me items and its instant type.
import type { Iso, NeedsMeItem } from './views';

/**
 * A route an app page's verb would call, by its name in the route table
 * (httpapi/server.go), as views.ts names the session's: a page wires the shape
 * before the mutation, and never quotes a path.
 */
export type AppVerbRoute = 'sessions.open' | 'call.answer' | 'agent.unpark' | 'caps.set';

/**
 * serving: an ingress resolves to a revision; paused: every ingress is paused
 * (Deployments' verb, not the Overview's; the mock's); unpublished: no revision
 * yet, the `latest` label names none (the node's word: no ingress pauses on main).
 */
export type AppState = 'serving' | 'paused' | 'unpublished';

/** A session's state as the app's lists say it: waiting is running with something held on a human. */
export type AppSessionState = 'running' | 'idle' | 'waiting' | 'parked';

/** view/overview for an app (docs/2026-11-08-design-console-views.md §4; the card, docs/2026-11-07-design-console-pages.md §3.7.1). */
export interface AppOverviewView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  head: {
    /** The app's name: its address and its title (an app is named, not numbered). */
    name: string;
    /** The environment's name, the breadcrumb's first crumb and the rail's head. */
    environment: string;
    /** Added for the card: the head's state word. */
    state: AppState;
    /** Added for the card ("what is live: latest → r2, published 3 d ago, by whom"): the default ingress, what it resolves to, and that revision's publish. */
    live?: { ingress: string; revision: string; release: string; publishedAt: Iso; publishedBy?: string };
    /** Added for the fact line: how many revisions and releases the app has, and when its first was published (none: unpublished). */
    revisions: number;
    releases: number;
    since?: Iso;
    /** The app's one-line summary, plain text (the bundle's declared `summary`, else its About's first sentence: usecase.AppSummaryOf); none: nothing to say. */
    summary?: string;
  };
  /**
   * The capability sheet of what latest runs, as Markdown, with the release (and revision) it is of, and its actors in
   * its order (roots first), each with its declared description when it has one; none: there is no sheet to read.
   */
  sheet?: { markdown: string; release?: string; revision?: string; actors?: AppSheetActor[] };
  /**
   * The view does not carry the sheet at all (the node's view/overview: the
   * sheet is its own route, sheet.get), so its absence says nothing of the
   * release; the page leaves the block out rather than say it ships none.
   */
  sheetUnread?: true;
  /**
   * Added for the Open a session verb (its light form: an ingress and a root):
   * the app's ingresses and the roots the live release exposes.
   */
  ingresses: { name: string; kind: 'http' | 'a2a'; target: string; public: boolean }[];
  roots: string[];
  /** Live sessions (running, idle, waiting on a human, parked), most recent activity first; `count` is all of them, `rows` the first page. */
  sessions: { count: number; openedToday: number; rows: AppSessionRow[] };
  /** What is waiting on a human across the app's sessions, each naming its session; oldest first. */
  needsMe: AppNeedsMeItem[];
  /** Spend today, from the operator's midnight: the sum, the same span of yesterday, and the hours so far (index 0 is 00:00), in micro-dollars. */
  spendToday: { spent: number; prior: number; hourly: number[] };
  /** Added for the card's grid (the hub's figures, scoped to the app): turns today and how many failed. */
  turnsToday: { turns: number; failed: number };
  /** Added: steps committed today (the Stand's trees), and the rate over the last minute (docs/2026-11-08-design-console-views.md §6: a steps counter is a gap). */
  steps: { today: number; perSecond: number };
  /** Added for the below-the-fold list: the ingresses' recent changes, newest first. */
  deployments: AppDeployment[];
  /** Added for the Revisions line: the draft, or none. */
  draft?: { changes: number; stagedBy?: string; stagedAt: Iso };
}

/** An actor of the app's sheet (usecase.AppSheetActor): its kind, its place, its definition's description (`describe`). */
export interface AppSheetActor {
  name: string;
  kind: string;
  place: string;
  description?: string;
}

/** One live session as the Overview lists it. */
export interface AppSessionRow {
  id: string;
  /** The caller's name for it (the wire's `external_id`); none: listed by its id. */
  label?: string;
  state: AppSessionState;
  /** How many items of needsMe are this session's. */
  waiting: number;
  /** How many participants have joined it. */
  participants: number;
  /** micro-dollars */
  spent: number;
  lastActivity: Iso;
}

/** A needs-me item of the session's view, with the session it is in. */
export type AppNeedsMeItem = NeedsMeItem & { session: { id: string; label?: string } };

/** One change to an ingress's target. */
export interface AppDeployment {
  ingress: string;
  /** The revision it moved to (`r2`), or its target in words where it follows a label (`label latest`). */
  revision: string;
  /** none: the node's move does not say (a move to a label). */
  release?: string;
  at: Iso;
  /** none: the node did not record who. */
  by?: string;
}

/**
 * The routes the app Overview's verbs call, by name:
 *   sessions.open  POST  …/apps/{app}/ingress/{ingress}/gateways/{gateway}/sessions  (anyone with sessions:create; through @arbor/client)
 *   call.answer, agent.unpark, caps.set: the session's (data/views.ts OVERVIEW_ROUTES)
 */
export const APP_OVERVIEW_ROUTES = {
  open: 'sessions.open',
  answer: 'call.answer',
  unpark: 'agent.unpark',
  caps: 'caps.set',
} as const satisfies Record<string, AppVerbRoute>;
