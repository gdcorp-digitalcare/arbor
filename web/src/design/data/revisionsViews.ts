// An app's Revisions views, as docs/2026-11-08-design-console-views.md §4 names them
// (view/revisions, view/revisions/{rN} and /draft, view/revisions/compare,
// view/revisions/releases and …/releases/{v}), under §1's conventions:
// instants as ISO strings, a list in its natural order (newest first), trouble
// as a count beside it. The card is docs/2026-11-07-design-console-pages.md §3.7.4; what a field
// adds for the card beyond §4's line says so ("Added for the card").
//
// A configuration is flat keys (catalog.SettingsSchema's paths; domain.Flatten:
// a leaf is any non-object value, and a `prompt.<id>` is a leaf whatever it
// holds). The view sends the keys flat; the console builds the tree by
// splitting on `.` (pages/app/configTree.ts). A value is JSON, sent parsed.
import type { Iso } from './views';

/** A route a Revisions verb would call, by its name in the route table (httpapi/server.go). */
export type RevisionsVerbRoute = 'draft.publish' | 'draft.discard';

/**
 * Which of the app's three settings documents a key's effective value comes
 * from (catalog.SettingsDoc.Kind): the deploy's defaults, what this
 * environment supplies (the console never names the kind `environment` as a
 * document; it says where the value is set), the overrides.
 */
export type SettingsOrigin = 'default' | 'environment' | 'override';

/** Where a key may live (catalog.SchemaField.Home): any document, or the environment's (and the overrides). */
export type SettingsHome = 'any' | 'environment';

/** A JSON value as a key holds it. */
export type KeyValue = string | number | boolean | null | KeyValue[] | { [k: string]: KeyValue };

/** One key's difference between two configurations. */
export interface KeyChange {
  key: string;
  kind: 'added' | 'changed' | 'removed';
  /** Absent on an added key. */
  before?: KeyValue;
  /** Absent on a removed key. */
  after?: KeyValue;
}

/** What changed from the revision before, in counts (the row's minified diff). */
export interface ChangeCounts {
  added: number;
  changed: number;
  removed: number;
  /** The release bumped, and how many files changed between the two (none: the view does not count them); absent: the release is unchanged. */
  release?: { from: string; to: string; files?: number };
  /** The app's first revision: nothing came before, and every key counts as added. */
  first?: boolean;
}

/** view/revisions (docs/2026-11-08-design-console-views.md §4; the card, docs/2026-11-07-design-console-pages.md §3.7.4). */
export interface RevisionsView {
  asOf: Iso;
  /** Added for the app head: the app's name and environment, as the Overview's head names them. */
  app: { name: string; environment: string };
  /** The working copy, or none (nothing staged). */
  draft?: DraftSummary;
  /** Releases no revision pins yet, newest first (the card's unpublished line, linking to Releases). */
  unpublished: { version: string; at: Iso; by?: string }[];
  /** Every published revision, newest first. */
  revisions: RevisionRow[];
  /**
   * Added for the card's search over keys: every key of the configuration the
   * search lands in (the draft's, or latest's with nothing staged), so the box
   * suggests as it is typed; the tree it lands in is that page's.
   */
  keys: { in: string; keys: string[] };
  routes: { publish: RevisionsVerbRoute; discard: RevisionsVerbRoute };
}

/** The draft: one per app, the next revision being edited (catalog.Draft). */
export interface DraftSummary {
  /** The revision it was started from (BaseRevision), and whether a revision was published since (stale). */
  base: string;
  baseMoved: boolean;
  /** The release it would publish (Release); none: its base revision's. */
  release?: string;
  /** The number publishing would mint (`r3`): the card's "a publish mints a revision and says which". Added for the card. */
  next: string;
  /** Staged by, when (UpdatedBy, UpdatedAt): the latest staging. */
  stagedBy?: string;
  stagedAt: Iso;
  note?: string;
  /**
   * The keys it would change against its base, each with who staged it and
   * when, and what staged it (`arbor settings set`, `arbor ingress set`, an
   * experiment's promote). Added for the card ("who staged what when"): the
   * catalog's draft keeps one UpdatedBy for the whole document.
   */
  changes: (KeyChange & { by?: string; at?: Iso; via?: 'settings set' | 'release' | 'promote'; promote?: { experiment: string; candidate: string } })[];
  /** What publishing would warn about (the review's warnings), in plain words. */
  warnings: string[];
  /** What would refuse the publish (the review's blocks); a non-empty list disables Publish. */
  blocks: string[];
  /** Ingress moves it carries (Ingresses): this ingress would follow the new revision; a target in words (`r2`, `label latest`); none: added (from) or removed (to). */
  ingressMoves: { ingress: string; from?: string; to?: string }[];
}

/** One published revision as the list shows it (catalog.Revision and what points at it). */
export interface RevisionRow {
  /** `rN`. */
  number: string;
  release: string;
  publishedAt: Iso;
  publishedBy?: string;
  note?: string;
  /** The labels naming it (`latest`, `stable`). */
  labels: string[];
  /** The ingresses serving it now (directly, by a label, or by a split's share). */
  ingresses: string[];
  /** The sessions pinned to it, and how many of them still run (a running session on an old revision is the thing one forgets). */
  sessions: { pinned: number; running: number };
  /** Against the revision before; the first revision counts every key as added. */
  changes: ChangeCounts;
  /** Its benchmark profile (the heat map's row, docs/2026-11-08-design-console-views.md §4.1): how many benchmarks scored green, yellow, red, or did not run on it. Absent: view/revisions does not carry it (the quality module's). */
  benchmarks?: { green: number; yellow: number; red: number; notRun: number };
  /** Added for the card (docs/2026-11-09-proposal-console-model.md §3.6, Requirements): how many warnings it was published with. */
  warnings: number;
}

/** view/revisions/{rN} and view/revisions/draft: the revision's page. */
export interface RevisionView {
  asOf: Iso;
  app: { name: string; environment: string };
  head: {
    /** `rN`, or `draft`. */
    number: string;
    state: 'published' | 'draft';
    release: string;
    /** The release's build digest (catalog.Release.Digest). Absent: view/configuration does not carry it. */
    build?: string;
    /** Published (or for the draft, last staged) when and by whom. Absent: view/configuration carries neither. */
    at?: Iso;
    by?: string;
    note?: string;
    /** The revision before it (the draft: its base), whose configuration the tree's change marks are against; none for the first. */
    parent?: string;
    /** Absent (with ingresses, sessions, warnings): view/configuration does not carry them. */
    labels?: string[];
    ingresses?: string[];
    sessions?: { pinned: number; running: number };
    /** The warnings it was published with (Requirements), in plain words; for the draft, the review's warnings. */
    warnings?: string[];
    /** The draft only: what would refuse the publish. */
    blocks?: string[];
    /** The draft only: the number publishing mints. */
    next?: string;
    /** Added for the card's Releases link: how many releases the app has. Absent: view/configuration does not count them. */
    releases?: number;
  };
  /** Every key of the configuration it pinned, flat, in the schema's order; and the parent's keys it no longer has, as removed. */
  keys: ConfigKey[];
  /** The roles the release declares (Manifest.Session.Roles), beside the role map: a role the map admits but the release does not declare, or the reverse, reads differently. */
  roles?: { name: string; declared: boolean; note?: string }[];
  /** The prompts the `prompt.<id>` keys point at, by id: the text the drawer shows (catalog.Prompt). Absent, with roles: view/configuration carries neither. */
  prompts?: Record<string, PromptRef>;
  routes: { publish: RevisionsVerbRoute; discard: RevisionsVerbRoute };
}

/** One key of a configuration. */
export interface ConfigKey {
  key: string;
  /** The schema field's type (catalog.SchemaField.Type): string, int, bool, enum, duration, list, map, secret. Absent: a map's entry the schema types by nothing (`role.user`, `var.X`). */
  type?: string;
  home: SettingsHome;
  /** The document its effective value comes from; absent on a removed key. */
  origin?: SettingsOrigin;
  /** The value sessions on it run with; absent on a removed key. */
  effective?: KeyValue;
  /** The deploy's default, when the effective value comes from another document and a default exists. */
  default?: KeyValue;
  /** Against the parent (for the draft: the pending value against its base). */
  change?: KeyChange['kind'];
  before?: KeyValue;
  /** The schema's sentence for it (catalog.SchemaField.Description), for its hover. */
  description?: string;
}

/** A prompt a `prompt.<id>` key resolves to. */
export interface PromptRef {
  id: string;
  /** The pointer as the key holds it (`store:triage@v4`, `file:prompts/archivist.md`). */
  pointer: string;
  version?: string;
  /** A tag the pointer follows, and the version that tag names now (the GAP: a tag moves under a running revision's next session). */
  tag?: { tag: string; now: string };
  by?: string;
  at?: Iso;
  text: string;
}

/** view/revisions/compare?a=rN&b=rM: the full diff of two revisions. */
export interface CompareView {
  a: { number: string; release: string };
  b: { number: string; release: string };
  /** Key by key, in the schema's order. */
  keys: KeyChange[];
  /** The file diff, when the releases differ. */
  files?: FileChange[];
}

/** A file's difference between two releases. */
export interface FileChange {
  path: string;
  kind: 'added' | 'changed' | 'removed';
  /** Lines added and removed. */
  plus: number;
  minus: number;
}

/** view/revisions/releases: every release, newest first. */
export interface ReleasesView {
  asOf: Iso;
  app: { name: string; environment: string };
  releases: ReleaseRow[];
}

/** One release as the list shows it (catalog.Release, its build). */
export interface ReleaseRow {
  version: string;
  /** Built when and by whom. Absent: view/release-tree carries neither. */
  at?: Iso;
  by?: string;
  /** The build's digest (catalog.Build.Digest). */
  build: string;
  /** The SDK it built against. Absent: no served view carries it. */
  sdk?: string;
  /** Added for the card's list (size/digest short): the compiled artifact's size in bytes. Absent: view/releases does not carry it (view/release-tree gives the sources' size). */
  bytes?: number;
  /** The revisions pinning it; empty: not in a revision. Absent: view/release-tree does not say. */
  revisions?: string[];
  /** Against the previous release, in counts; absent on the first. */
  change?: { files: number; line: string };
  /** Added for the list's summary of what the bundle declares: its roots, schedules and resource modules (`uses`). */
  declares?: { roots: string[]; schedules: string[]; uses: string[] };
  /** The build's contract hash changed from the previous release's (docs/2026-11-09-proposal-console-model.md §3.2, the GAP): clients bound to the old one break. */
  contractChanged?: boolean;
}

/** view/revisions/releases/{v}: the release's page (and its drawer, which stops at the file list). */
export interface ReleaseView {
  asOf: Iso;
  app: { name: string; environment: string };
  release: ReleaseRow;
  /** The release before it, which the file diff is against; none for the first. */
  previous?: string;
  /** What the bundle declares (domain.Manifest). Absent: view/release-tree does not carry it. */
  manifest?: {
    roots: string[];
    actors: { name: string; kind: 'actor' | 'agent' | 'relay' | 'a2a'; model?: string; tools: string[]; endsSession?: boolean }[];
    roles: string[];
    uses: string[];
    schedules: { name: string; posts: string }[];
    labels: { name: string; type: string; required?: boolean }[];
    exposed: string[];
    http: string[];
    imports: string[];
  };
  /** The build's sources, with each file's change against the previous release. A file's source absent: view/release-tree lists the files, not their text. */
  files: { path: string; bytes: number; change?: FileChange['kind']; plus?: number; minus?: number; source?: string }[];
}

/**
 * The routes the Revisions verbs call, by name:
 *   draft.publish  POST    …/apps/{app}/draft/publish  (settings:write): turns the draft into the next revision, with an optional note
 *   draft.discard  DELETE  …/apps/{app}/draft          (settings:write): drops the draft
 */
export const REVISIONS_ROUTES = {
  publish: 'draft.publish',
  discard: 'draft.discard',
} as const satisfies Record<string, RevisionsVerbRoute>;
