/*
 * The shell round's fixture: the aggregate hierarchy an operator moves through,
 * with the nav each level owns and its three vitals. Shared by the three shell
 * variants so they differ only in how the hierarchy is navigated. Invented
 * data in the console's shapes; nothing here is read from a node; the levels are the environment, an app, a session.
 *
 * The rules the variants share (decided 2026-11-07):
 *   - a level shows its own nav and its own three vitals, and one line of its
 *     parent's; never the parent's nav
 *   - a breadcrumb is always the way up; a segment with a bounded set of
 *     siblings (apps, revisions, ingresses, actors) opens a list, one with an
 *     unbounded set (sessions, eval runs) opens the palette scoped to it
 *   - one palette (⌘K) from every level: jump anywhere, then the current
 *     entity's simple verbs (approve, terminate, fork from here: the UI's own);
 *     the complex compositions (an experiment, its variants) are the CLI's and
 *     the agent's, and the console hands them a reference, not a command
 *   - the environment level has no sessions list: aggregates, and what needs me
 */

export type Level = 'environment' | 'app' | 'session';

export interface Vital { name: string; value: string; tone?: 'ok' | 'warn' | 'bad' }

export const environment = {
  name: 'local',
  version: '0.1.0-dev.1',
  you: { subject: 'local', audience: 'employee', scopes: ['admin:write', 'sessions:read_all'] },
  /** The environment row (docs/2026-11-07-design-console-pages.md §3.1–3.6) and its three vitals. */
  nav: ['Overview', 'Apps', 'Spend', 'Nodes', 'Settings'],
  vitals: [
    { name: 'Spend today', value: '$0.61' },
    { name: 'Error rate', value: '0.4%' },
    { name: 'Steps per second', value: '3.2' },
  ] satisfies Vital[],
  apps: [
    { name: 'support', live: 3, month: '$8.10', ingress: 'latest → r2' },
    { name: 'rpg', live: 0, month: '$0.22', ingress: 'latest → r31' },
  ],
  /** What needs me, across apps: the operator's inbox. */
  inbox: [
    { app: 'support', session: '0ee431f0', what: 'lookup-order held lookup_order for approval', since: '2m' },
    { app: 'support', session: '7a1c09e2', what: 'triage failed: model returned no tool call', since: '14m' },
    { app: 'support', session: '3f8d2b11', what: 'parked on budget: $0.1000 of $0.1000', since: '1h' },
    { app: 'rpg', session: 'nightly', what: 'schedule missed its 02:00 tick', since: '9h' },
  ],
};

export const app = {
  name: 'support',
  /** The app row (§3.7) and its three vitals. */
  nav: ['Overview', 'Operations', 'Sessions', 'Deployments', 'Revisions', 'Quality', 'Spend', 'Settings'],
  vitals: [
    { name: 'Live sessions', value: '3' },
    { name: 'Needs me', value: '2', tone: 'warn' as const },
    { name: 'Spend today', value: '$0.18' },
  ] satisfies Vital[],
  revisions: ['r2', 'r1'],
  ingresses: ['latest', 'canary'],
  /** Recent sessions, for the palette scoped to the sessions crumb. */
  sessions: [
    { id: '0ee431f0', label: 'support-main', state: 'Running', spend: '$0.0023' },
    { id: '9c0b77a4', label: 'support-solo', state: 'Done', spend: '$0.0008' },
    { id: '51e2d8f0', label: 'support-nightly', state: 'Closed', spend: '$0.0101' },
  ],
};

export const session = {
  id: '0ee431f0',
  label: 'support-main',
  state: 'Running',
  /** Where the placer put it: the store its rows are written to (a fact, never a level). */
  placed: 'store-east · postgres',
  /** The session row (§3.8) and its three vitals. */
  nav: ['Overview', 'Topology', 'Activity', 'Chat', 'Ledger', 'Quality', 'Diagnostics'],
  vitals: [
    { name: 'Spent', value: '$0.0023 of $0.1000' },
    { name: 'Steps', value: '36' },
    /** Held calls, failed actors and parks together (§3.8.2): the held call at step 20 and draft-reply's failure. */
    { name: 'Needs me', value: '2', tone: 'warn' as const },
  ] satisfies Vital[],
  actors: ['front', 'triage', 'lookup-order', 'draft-reply', 'archivist'],
};

/** The palette's rows, as it opens on the session: jumps first, then the entity's simple verbs; `ref` is what "copy reference" hands to the CLI or an agent. */
export interface Command { name: string; hint: string; /** the reference "copy reference" hands over */ ref?: string; /** a draft the owner retired: the old variants still read it, the hybrid does not */ cli?: string }

export const palette = {
  jumps: [
    { kind: 'session', name: 'support-main', hint: 'support · Running' },
    { kind: 'session', name: 'support-solo', hint: 'support · Done' },
    { kind: 'app', name: 'support', hint: '3 live' },
    { kind: 'revision', name: 'r2', hint: 'support · code 0.1.0-dev.1' },
  ],
  commands: <Command[]>[
    { name: 'Approve held call', hint: 'lookup-order · lookup_order' },
    { name: 'Terminate session', hint: 'asks first' },
    { name: 'Fork from here', hint: 'step 36' },
    { name: 'Open tiles', hint: 'every actor side by side' },
    { name: 'Copy reference', hint: 'for the CLI or an agent', ref: 'support/0ee431f0@36' },
  ],
};
