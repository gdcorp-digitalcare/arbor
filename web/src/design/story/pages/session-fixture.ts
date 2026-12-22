/*
 * The session page's fixture, shared by its variants so they differ only in
 * how the page is laid out. The same session as the layouts' (the Terminal's
 * and the Workbench's): support-main on r2, five actors, front with its three
 * children and archivist front's sibling, 36 steps, $0.0023 of a $0.1000 cap,
 * one call held for approval, one actor failed. Invented, in the console's
 * shapes. Costs are per step in micro-dollars, oldest first, so Ring and Core
 * can draw where the money went.
 */
import type { Lane } from '../../values/ActorName';
import type { StatusTone } from '../../Status';

export const SESSION = {
  id: '0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00',
  label: 'support-main',
  app: 'support',
  revision: 'r2',
  code: '0.1.0-dev.1',
  ingress: 'latest',
  gateway: 'front',
  placed: 'store-east · postgres',
  created: new Date(2026, 10, 7, 16, 3, 20),
  elapsed: 85_000,
  spent: 2300,
  cap: 100_000,
  steps: 36,
  /** The session's 36 steps' costs, oldest first: cheap boots, a costly run of turns in the middle, the held call free. */
  costs: [10, 10, 20, 40, 60, 90, 120, 150, 120, 80, 60, 50, 40, 40, 30, 30, 0, 0, 0, 60, 80, 110, 140, 160, 130, 90, 70, 50, 40, 30, 30, 20, 20, 10, 10, 0] as const,
  /** Marks on the core: the held call at step 20, the failure at 32, now at 36. */
  held: { step: 20, actor: 'lookup-order', call: 'lookup_order', since: new Date(2026, 10, 7, 16, 4, 20, 28) },
  failed: { step: 32, actor: 'draft-reply', reason: 'model returned no tool call' },
  now: new Date(2026, 10, 7, 16, 4, 45, 871),
  you: { audience: 'employee', subject: 'local' },
};

export interface Actor {
  name: string;
  id: string;
  tone: StatusTone;
  state: string;
  own: number;
  inclusive: number;
  calls: number;
  tokens: readonly [number, number];
  lane: Lane;
  /** A child of front; archivist and front are the session's roots. */
  child: boolean;
  /** Its own steps' costs, oldest first (its ledger as rings and as a core). */
  costs: readonly number[];
  definition: string;
}

export const ACTORS: Actor[] = [
  { name: 'front', id: 'b7c45e4d-0a1e-4b8c-9d21-6f3e8a7c1b05', tone: 'live', state: 'Running', own: 1200, inclusive: 2300, calls: 24, tokens: [12_000, 1800], lane: 1, child: false, definition: 'urn:arbor:support:r2:front-desk',
    costs: [10, 20, 40, 60, 90, 120, 150, 120, 80, 60, 50, 40, 60, 80, 110, 60, 30, 20, 10, 10, 10, 10, 10, 0] },
  { name: 'triage', id: '578e5605-3c2d-4f1a-8e6b-0d9c7a5b3e12', tone: 'ok', state: 'Done', own: 700, inclusive: 700, calls: 9, tokens: [5000, 1400], lane: 2, child: true, definition: 'urn:arbor:support:r2:triage',
    costs: [20, 60, 140, 160, 130, 90, 60, 30, 10] },
  { name: 'lookup-order', id: 'd862e5db-7e4f-4a3b-b1c0-2f8d6e4a9c33', tone: 'warn', state: 'Waiting on approval', own: 300, inclusive: 300, calls: 3, tokens: [2000, 473], lane: 3, child: true, definition: 'urn:arbor:support:r2:lookup-order',
    costs: [40, 160, 100] },
  { name: 'draft-reply', id: 'be62f103-9a8b-4c7d-a6e5-4b3c2d1e0f44', tone: 'bad', state: 'Failed', own: 100, inclusive: 100, calls: 1, tokens: [993, 164], lane: 4, child: true, definition: 'urn:arbor:support:r2:draft-reply',
    costs: [100] },
  { name: 'archivist', id: '91c0aa17-5d6e-4f70-8a9b-c0d1e2f3a455', tone: 'neutral', state: 'Closed', own: 0, inclusive: 0, calls: 0, tokens: [0, 0], lane: 5, child: false, definition: 'urn:arbor:support:r2:archivist',
    costs: [] },
];

export interface Event {
  step: number;
  time: Date;
  actor: string;
  lane: Lane;
  head: string;
  detail: string;
  held?: boolean;
  bad?: boolean;
  /** An illustrative payload, for a folded view. */
  payload?: string;
}

const t = (sec: number, ms: number) => new Date(2026, 10, 7, 16, 4, sec, ms);

export const ACTIVITY: Event[] = [
  { step: 31, time: t(17, 389), actor: 'front', lane: 1, head: 'turn 4', detail: 'consumed user_msg, replied', payload: '{ "consumed": ["user_msg"], "sent": ["child_report?"], "state": { "turn": 4 } }' },
  { step: 32, time: t(17, 480), actor: 'triage', lane: 2, head: 'turn 1', detail: 'consumed boot' },
  { step: 20, time: t(20, 28), actor: 'lookup-order', lane: 3, head: 'called', detail: 'lookup_order', held: true, payload: '{ "tool": "lookup_order", "args": { "order": "A-20481" }, "held": "approval" }' },
  { step: 33, time: t(29, 534), actor: 'triage', lane: 2, head: 'remembered', detail: 'order_note' },
  { step: 32, time: t(32, 414), actor: 'draft-reply', lane: 4, head: 'failed:', detail: 'model returned no tool call', bad: true },
  { step: 36, time: t(45, 871), actor: 'front', lane: 1, head: 'turn 5', detail: 'consumed child_report, replied', payload: '{ "consumed": ["child_report"], "sent": ["reply"], "state": { "turn": 5 } }' },
];

export interface Message {
  speaker: { audience: string; subject: string } | { actor: string; lane: Lane };
  time: Date;
  text: string;
}

export const CONVERSATION: Message[] = [
  { speaker: { audience: 'customer', subject: 'Ana' }, time: t(10, 0), text: 'Hi, my order from Tuesday still has not arrived. Can you tell me where it is?' },
  { speaker: { actor: 'front', lane: 1 }, time: t(17, 389), text: "I am sorry about the wait, Ana. I am checking with the carrier now and will have an answer in a moment." },
];
