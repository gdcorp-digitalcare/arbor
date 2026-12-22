// An app's Sessions view (docs/2026-11-08-design-console-views.md §4 view/sessions; the card,
// docs/2026-11-07-design-console-pages.md §3.7.2), under §1's conventions: cost in micro-dollars,
// instants as ISO strings, the list in its natural order (newest first, by
// when it opened) with trouble as a count beside it, paged with `limit` and
// `after` answering `next` as the CLI's lists do. Kept apart from appViews.ts,
// whose Overview lists only the live sessions' first page.
//
// What the card did not name and the model (docs/2026-11-09-proposal-console-model.md §2.1, §2.2)
// does, each marked "added" below: the caller's own key (ExternalID, a column
// and matched by the search), live or replay (Kind: replays hidden unless
// asked for, a mark on the row), a closed session's outcome (its state word)
// and end reason, the placement (a column only when the environment has more
// than one), the archive's time on an archived row, the retention in the fact
// line, and what the row's drawer draws (the session Overview's above the fold).
import type { AppNeedsMeItem, AppState } from './appViews';
import type { Iso, SessionKind, SessionOutcome } from './views';

/**
 * A session's state as the list says it. The kernel's status is running,
 * closing, closed or archived (domain.Session.Status); the view derives the
 * rest from it (2026-11-09-proposal-console-model.md §2.1's CODE note), and names the derivation:
 *   running   status running (or closing), stepped within the live window, nothing below
 *   idle      status running, no step within the live window, nothing held
 *   waiting   status running with a held call on a human (an approval or a client tool)
 *   parked    status running with a root the runtime parked (the wire's `parked`)
 *   closed    status closed; its word on the row is the outcome's status
 *   archived  status archived (the rows moved to the archive file; the session row stays as the index)
 * A failed actor is a needs-me item, not a state: its session keeps its state.
 */
export type SessionsState = 'running' | 'idle' | 'waiting' | 'parked' | 'closed' | 'archived';

/** The chips' order, the card's: the live states, then the ended ones. */
export const SESSIONS_STATES: readonly SessionsState[] = ['running', 'waiting', 'parked', 'idle', 'closed', 'archived'];

/** A time range on when a session opened. */
export type OpenedWithin = '24h' | '7d' | '30d';

/** An outcome's status, for the filter (domain.Outcome.Status). */
export type OutcomeStatus = 'succeeded' | 'failed' | 'cancelled' | 'closed';

/**
 * What the list is filtered by (the card's filter bar). Every field is
 * optional; none is the default list: every state but archived, live
 * sessions only (no replays), any ingress, revision, partition and time.
 */
export interface SessionsQuery {
  /** The states asked for; none or empty: every state but archived (archived rows come only when asked). */
  states?: SessionsState[];
  /** Only the sessions with something waiting on a human (a held call, a failed actor, a park). */
  needsMe?: boolean;
  /** Added (Session.Kind): include replays an eval made; off by default, so a replay reached by a link reads as one. */
  replays?: boolean;
  ingress?: string;
  revision?: string;
  /** Definition.Partition: the key (tenant, customer) a session belongs to. */
  partition?: string;
  /** Added (Outcome.Status): an ended session's outcome; open sessions do not match. */
  outcome?: OutcomeStatus;
  /** Opened within the range before asOf. */
  openedWithin?: OpenedWithin;
  /**
   * Free text: a session matches when its label contains it (any case), its id
   * starts with it, or (added) its external id contains it (any case).
   */
  text?: string;
  /** Added for the row's drawer: this one session by id, whatever the other filters say. */
  id?: string;
  /** How many rows a page holds (the CLI's --limit); the default 25. */
  limit?: number;
  /** The cursor a previous page answered as `next` (the CLI's --after). */
  after?: string;
}

/** The rows a page holds when the query names no limit. */
export const SESSIONS_PAGE = 25;

/** view/sessions for an app. */
export interface SessionsView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  head: {
    /** The app's name, the title. */
    name: string;
    environment: string;
    state: AppState;
    /** The default ingress and the revision it resolves to: the fact line's `ingress latest → r2`; none: nothing published. */
    live?: { ingress: string; revision: string };
    /**
     * Added (catalog app.retention, 2026-11-09-proposal-console-model.md: "how long do we keep
     * sessions"): days after closing a session is archived, and after archiving
     * purged; none: never.
     */
    retention: { archiveAfterDays?: number; purgeAfterDays?: number };
    /** Added for the fact line: when the app's oldest listed session opened; none: no session yet. */
    since?: Iso;
  };
  /**
   * The state counts for the chips (the card's *12 running · 3 waiting · 1
   * parked*), counted under every filter but the states themselves, so a chip
   * says how many rows choosing it would give; and how many of those wait on a
   * human (the needs-me switch).
   */
  counts: Record<SessionsState, number> & { needsMe: number };
  /** Added for the filter bar's choices: the values the app's sessions carry. */
  facets: { ingresses: string[]; revisions: string[]; partitions: string[] };
  /** Added (Session.Placement, 2026-11-09-proposal-console-model.md's LEVEL? note): how many placements the environment has; the column shows only past one. */
  placements: number;
  /** How many sessions match the query, across every page. */
  total: number;
  /** This page, newest first (by when each opened). */
  rows: SessionsRow[];
  /** The cursor for the next page; none: this is the last. */
  next?: string;
  /** The matched sessions by when they opened, for the strip above the list; none on a read by id. */
  opened?: SessionsOpened;
}

/**
 * The sessions the view matched, counted by when each opened (console ask A7):
 * under every filter but the state, never the paging, so the buckets and
 * `older` add up to the total of the chips' counts.
 */
export interface SessionsOpened {
  /** The start of the first bucket, and the view's moment. */
  from: Iso;
  to: Iso;
  /** A bucket's width in seconds; every bucket is present, zeros included, the last partial. */
  stepSeconds: number;
  buckets: { at: Iso; counts: Record<SessionsState, number> }[];
  /** Matches opened before `from`: in no bucket. */
  older: number;
  /** Present only when the view read just its newest sessions: buckets before it are incomplete. */
  completeFrom?: Iso;
}

/** One session as the list shows it, with what its drawer draws. */
export interface SessionsRow {
  id: string;
  /** Its name; empty: it has none (the node's view names none), and the page names it by its id. */
  label: string;
  /** Added (Session.ExternalID): the calling system's own key for it (a ticket number); none: the caller gave none. */
  externalId?: string;
  state: SessionsState;
  /** Added (Session.Kind). */
  kind: SessionKind;
  /** A replay's origin: the session it replays and the step its prefix ends at (none: the view does not count it). */
  replayOf?: { session: string; step?: number };
  /** Added (domain.Outcome): how it ended (status, end reason, the root's summary); null while open. */
  outcome: SessionOutcome | null;
  /** What waits on a human in it, as the session's view gives each item (the drawer's needs me, with its verbs); its length is the row's needs-me count. */
  needsMe: AppNeedsMeItem[];
  participants: {
    count: number;
    /** Up to three, for the row's stack of marks: the most recently active (the node's view: the three who joined last). */
    first: string[];
  };
  /** Empty: the app's sessions are not partitioned. */
  partition: string;
  /** The ingress it was opened through (empty: none recorded) (its `arbor.ingress` label) and the exposed root it addresses. */
  ingress: string;
  root: string;
  revision: string;
  release: string;
  /** Session.Placement, from its id. */
  placement: string;
  /** micro-dollars */
  spent: number;
  /** micro-dollars; none: no money cap (the drawer's *of $0.1000*) */
  cap?: number;
  steps: number;
  opened: Iso;
  lastActivity: Iso;
  /** When it closed; none while open. */
  closedAt?: Iso;
  /** Added (Session.Archive.At): when it was archived; none unless archived. */
  archivedAt?: Iso;
}
