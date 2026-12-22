// view/ledger, view/ledger/{step} and view/ledger/{step}/trace
// (docs/2026-11-08-design-console-views.md §5; the card, docs/2026-11-07-design-console-pages.md §3.8.5): the
// session's steps across every actor, a step's commit, the turn's trace with
// the step's span named. Its own file beside views.ts (the conventions are §1's:
// cost in micro-dollars, instants as ISO strings, a list in its natural order,
// here step order, oldest first; the page pages it from now backwards).
//
// The page writes every sentence (`consumed user_msg · replied`) from the
// structure given here (§1, plain-words sources), led by the behavior's own
// line where it wrote one (`summary`, the `arbor.summary` note).
import type { Lane } from '../values/ActorName';
import type { ActorKind } from '../KindMark';
import type { Iso, ServedPath, SessionHeadFacts } from './views';

export interface SessionLedgerView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  /** Which path served the read, so what the next costs (data/follow.ts); a forward read's replaces the held one. */
  served?: ServedPath;
  /**
   * When the page read this view (ms since the epoch: the read's time, the
   * query's). The node may serve the view the book it has in hand, built at
   * `asOf`; set on the node's source only, since the mock's `asOf` is its own.
   */
  readAt?: number;
  /**
   * The session's head and its labels, which every page of the session draws
   * (SessionHead), and its step count for the Stand. Not in §5's row: a child
   * page keeps the session's head, so its view carries it rather than reading
   * the overview beside it (as view/topology does).
   */
  head: SessionHeadFacts;
  labels: { key: string; value: string }[];
  steps: { count: number };
  /**
   * The actors as lanes, in lane order (the tree's reading order): when each
   * began (the step that spawned it; 0, the session's boot) and, once closed,
   * the step it closed at, so the margin draws a lane only while it lives. An
   * addition to §5's row (the console's): the lanes and the actor filter.
   */
  actors: LedgerActor[];
  /** Every step, oldest first (the page shows the newest at the bottom). */
  rows: LedgerStep[];
  /** The turns the rows are steps of, whole wherever they fall (S11, view/activity's turn summaries), in the order they began. */
  turns?: LedgerTurnSummary[];
  /** The grade windows on this session: an eval's verdict on a slice of one actor's steps (the bracket along its lane). */
  grades: GradeWindow[];
  /**
   * Whether the read follows the session (a live tail): `following` while it
   * runs, `reconnecting` when the stream dropped, `ended` once closed. An
   * addition to §5's row (the console's): the tail's foot line.
   */
  tail: 'following' | 'reconnecting' | 'ended';
}

export interface LedgerActor {
  name: string;
  lane: Lane;
  kind: ActorKind;
  instanced: boolean;
  /** The step that spawned it (0: there from the session's boot). */
  from: number;
  /** The step it closed at; none: still open. */
  closedAt?: number;
  /** Its parent, by name, when it was spawned (the margin draws its branch off the parent's lane and its merge back). */
  parent?: string;
}

/** The step's one kind, its row's icon and word: what mattered most in it. */
export type StepKind =
  | 'consumed' | 'called' | 'held' | 'replied' | 'sent' | 'spawned' | 'bound'
  | 'remembered' | 'parked' | 'failed' | 'closed' | 'refused';

/**
 * One step, as the timeline draws it. `step` numbers the session's steps in
 * commit order (the cards' *step 20*); `turnStep` is the kernel's number
 * within the turn (`StepCommit.Step`), so both are said (2026-11-09-proposal-console-model.md §2.7,
 * LEVEL?: the view says which).
 */
export interface LedgerStep {
  step: number;
  /** Its position in the session's ledger (`TurnStep.Pos`): the fork point. */
  pos: number;
  at: Iso;
  actor: string;
  /** The turn (`StepCommit.Epoch`) and the step's number in it. */
  epoch: number;
  turnStep: number;
  /** It ended its turn (`Step.Done`). */
  final: boolean;
  kind: StepKind;
  /**
   * What it consumed: each message's kind, who sent it (an actor, or a
   * participant outside: `from` null, `speaker` named) and the step that sent
   * it, so the margin draws the edge from the send to this consume.
   */
  consumed: LedgerConsumed[];
  /** The recorded tool call, if any (a model call is every agent step's and is the drawer's). */
  call?: LedgerCall;
  /** Every call the step recorded, when it recorded several (the node's; the coding mock's). */
  calls?: LedgerCall[];
  /**
   * The model call the step made, if any, in short: its model, what it said,
   * which tools it asked for, its tokens (the node's `model`, served in K1).
   */
  model?: LedgerModel;
  /**
   * The call results the step recorded, whichever step made the call (the
   * node's `results`): a loop's tool runs land in the step after the
   * model's, a held call's answer in the step it woke.
   */
  results?: LedgerResult[];
  /** What woke the turn, on its first step (the node's `woke`); none on every later step. */
  woke?: LedgerWoke;
  /** The step's notes' types (`arbor.state`, `loop.call_requested`, `loop.call_answered`): the node's. */
  notes?: string[];
  /**
   * What the behavior said of its own step (S8, the `arbor.summary` note):
   * a short line the actor wrote (`ran go test ./...: exit 1`). When given,
   * it leads the step's sentence and the structural words follow it.
   */
  summary?: string;
  /** What it sent, in order: to an actor, or to the outside (`to` null: a reply on the outbox). */
  sent: LedgerSent[];
  /** The bindings it made (`Step.Subscribe`, a peer bound by `@root:<def>`), as addressed. */
  bound: string[];
  /** The memory keys it remembered (the memory module's notes the step wrote). */
  remembered: string[];
  /** The state keys it changed (the drawer has the values): the *state* filter. */
  changed: string[];
  /** The marks the timeline draws on it (held, failed, park, cap, label set, refusal, spawn, close). */
  marks: StepMark[];
  /** micro-dollars, what it added to the meter */
  cost: number;
  /** A fork may be taken here (`LedgerEntry.ForkPoint`): where *Fork from here* is offered. */
  forkPoint: boolean;
  /**
   * Whom its calls acted for (the participants a bound actor acts for: the
   * wire's `acted_for`, subjects; the mock's, names); none: the app.
   */
  actedFor?: string[];
  /** The act of the Activity page that tells the step: its activity and the act's key (none for a step of a quiet run). */
  activity?: { id: string; key?: string };
  /** It changed its actor's state (the node's `changed`: whether, not which keys; the mock's `changed` names the keys). */
  stateChanged?: boolean;
  /** The pending messages it withdrew (a timer taken back), each never delivered. */
  withdrawn?: { kind: string; seq: number; fromStep?: number; preview?: string }[];
  /** Its write closed its actor. */
  closed?: boolean;
}

/**
 * A turn of the ledger's page (S11): one claim of one actor, whole wherever
 * it falls; what woke it, how it ended, its steps, its span, its cost, and
 * the activity it belongs to.
 */
export interface LedgerTurnSummary {
  /** The actor, by name (its id: `agent`). */
  actor: string;
  agent?: string;
  activity?: string;
  epoch: number;
  woke?: LedgerWoke;
  outcome: 'replied' | 'waiting' | 'handed' | 'failed' | 'running' | 'done';
  steps: number;
  firstStep: number;
  lastStep: number;
  startedAt: Iso;
  endedAt?: Iso;
  /** micro-dollars */
  cost: number;
}

/**
 * A credentialed record of a step (docs/console-handoff.md "Connections,
 * N3"): an `arbor:http` exchange or an MCP call that carried a connection's
 * token, or a tool call's result that acted for someone. Never the token:
 * whose it was (`holder`), the connection, whom it acted for.
 */
export interface CredentialedRecord {
  kind: 'http.exchange' | 'mcp.call' | 'call';
  /** What it was: the tool, the server's tool, the request. */
  what?: string;
  /** The participant it acted for (a name where known, else the subject); none: the app's. */
  actedFor?: string;
  connection?: string;
  /** Whose token: `participant`, `app`, `partition`. */
  holder?: string;
}

export type CallState = 'done' | 'held' | 'approved' | 'denied' | 'answered' | 'failed';

export interface LedgerConsumed {
  kind: string;
  /** The sending actor; null: from outside (a participant, the kernel's boot). */
  from: string | null;
  /** The participant who spoke, when it came from outside. */
  speaker?: string;
  /** The step that sent it; none: from outside. */
  fromStep?: number;
  /** Its inbox seq (the node's). */
  seq?: number;
  /** Its text or content in short (≤ 160 characters, as the step read shows it): S7. */
  preview?: string;
  /** The held call it answered (a client event's call_answer), or the join a child's report answered: S13. */
  answers?: string;
}

/** What woke a turn (the node's `woke`): a message, a held call's answer, a timer, the boot, a stop. */
export interface LedgerWoke {
  kind: 'message' | 'answer' | 'timer' | 'boot' | 'stop';
  /** An answer's or a held call's timeout's call. */
  callId?: string;
  /** The answered call's tool, when the page holds its row. */
  tool?: string;
  /** A message's or a stop's sender, by name; none: the outside. */
  from?: string;
  /** On a serving actor's turn, the hold it serves: the call and the asker's step that sent it (S13). */
  serves?: { callId: string; step?: number };
}

/** A call's result a step recorded, in short (the node's `results[]`). */
export interface LedgerResult {
  callId: string;
  tool: string;
  /** What it returned in short; its error's words when it failed. */
  preview?: string;
  /** It came back a failure. */
  error?: boolean;
  /** ms, how long the call took on the loop's clock. */
  durationMs?: number;
}

/** A step's model call in short (S7). */
export interface LedgerModel {
  provider?: string;
  model?: string;
  /** What it said, in short. */
  textPreview?: string;
  /** The tools it asked for, in order. */
  toolCalls?: string[];
  tokensIn?: number;
  tokensOut?: number;
}

export interface LedgerSent {
  kind: string;
  /** The addressee; null: the outside (the outbox). */
  to: string | null;
  /** It created `to` (`Send.Spawn`). */
  spawn?: boolean;
  /** How it was addressed when not by name (`@root:archivist`). */
  via?: string;
  /** Its ledger position (the node's). */
  pos?: number;
  /** Its text or content in short (S7). */
  preview?: string;
  /** A send dated later is a timer: when it wakes its addressee. */
  deliverAt?: Iso;
}

/**
 * A mark: something the operator must see on the step. `open` marks what still
 * waits on a human (the held call unanswered, the failure not retried): the
 * page's *needs me only* filter. The detail is plain words from the event
 * (a park's reason, the label set, the refused message's kind).
 */
export interface StepMark {
  kind: 'held' | 'failed' | 'park' | 'cap' | 'label' | 'refusal' | 'spawn' | 'close';
  detail: string;
  open?: boolean;
  /** A held mark's call (the node's): the step that staged the hold and the step whose call it is. */
  callId?: string;
  /** The actor that serves the held call, by name, when the hold names one of the session's (a `ws_` call's workspace): the node's `served_by`. */
  servedBy?: string;
}

/** One eval's grade on a slice of one actor's steps. */
export interface GradeWindow {
  eval: string;
  actor: string;
  from: number;
  to: number;
  /** 0 to 1 */
  grade: number;
  /** Below it, the grade reads as failing. */
  threshold?: number;
}

/* view/ledger/{step}: the drawer's Commit tab. */

export interface LedgerStepDetail {
  step: number;
  pos: number;
  at: Iso;
  actor: string;
  lane: Lane;
  kind: ActorKind;
  instanced: boolean;
  epoch: number;
  turnStep: number;
  final: boolean;
  /** micro-dollars */
  cost: number;
  /** The node that committed it (`StepCommit.Node`). */
  node: string;
  forkPoint: boolean;
  marks: StepMark[];
  /** The messages it took in (`Step.Consumed`), whole. */
  consumed: LedgerMessage[];
  /** The model call the step made, if any: its model, tokens and cost. */
  model?: { name: string; provider: string; tokens: { input: number; output: number }; cost: number };
  /** The recorded tool call and its result (`Step.Recorded`), if any. */
  call?: RecordedCall;
  /** What it sent (`Step.Send`), whole. */
  sent: LedgerSentMessage[];
  /** The state it committed: the keys that changed against the step before, and the whole new state. */
  state: { changed: StateChange[]; after: unknown };
  /** The labels it set (`Step.Labels`). */
  labels: { key: string; value: string }[];
  /** The behavior's typed notes (`Step.Notes`). */
  notes: { type: string; body: unknown }[];
  /** The step row as the ledger holds it, for the raw disclosure. */
  raw: unknown;
  /** Whom it acted for and through which connection, record by record; none: the app's, no credential. */
  credentialed?: CredentialedRecord[];
}

export interface LedgerMessage {
  seq: number;
  id: string;
  kind: string;
  from: string | null;
  speaker?: string;
  fromStep?: number;
  at: Iso;
  payload: unknown;
}

export interface RecordedCall {
  tool: string;
  state: CallState;
  arguments: unknown;
  /** The answer it recorded; none while held. */
  result?: unknown;
  /** micro-dollars */
  cost: number;
  /** While held, or once answered: what it waited for, since when, who was asked, who answered. */
  held?: { reason: 'approval' | 'client' | 'external'; since: Iso; to?: string; by?: string };
  /** A tool's retries behind the one call (`CostCall.Attempts`). */
  attempts?: number;
}

export interface LedgerSentMessage {
  kind: string;
  to: string | null;
  spawn?: boolean;
  via?: string;
  payload: unknown;
  /** A send dated later is a timer (`Send.At`): when it wakes its addressee. */
  wakesAt?: Iso;
}

/** A key of the state: added, removed or changed, with its values. */
export interface StateChange {
  key: string;
  change: 'added' | 'removed' | 'changed';
  before?: unknown;
  after?: unknown;
}

/* view/ledger/{step}/trace: the drawer's Trace tab. */

export interface StepTrace {
  /** The turn that made the step: its trace is the turn's. */
  epoch: number;
  traceId: string;
  /** The step's own span (`turn.step`), which the page highlights. */
  stepSpan: string;
  /** The turn's spans in start order, each with its parent; the root first. */
  spans: TraceSpan[];
}

export interface TraceSpan {
  id: string;
  parent?: string;
  /** `arbor.<layer>.<operation>` (`arbor.turn.step`, `arbor.llm.generate`). */
  name: string;
  /** What it was about, when the name alone does not say (`lookup_order`, `qwen3-30b`). */
  subject?: string;
  /** ms from the trace's start */
  start: number;
  /** ms */
  duration: number;
  status: 'ok' | 'error';
  /** The error's words, when it failed. */
  error?: string;
  /** The session-wide step it belongs to, for the turn's step spans. */
  step?: number;
}

/*
 * What the page reads: the views above as the node serves them
 * (GET /v1/apps/{app}/sessions/{id}/view/ledger, docs/console-handoff.md "Console
 * views, third pass" §1). The mock gives the whole shapes above and is one of
 * these; the node's view lacks some parts (each named below), which the page
 * then leaves out rather than drawing them empty.
 */

/**
 * A recorded call as a row gives it: the tool and its state, whether it
 * still waits on a human; in short, what it was called with and what came
 * back (S7, served in K1).
 */
export interface LedgerCall {
  tool: string;
  state: CallState;
  callId?: string;
  open?: boolean;
  /** Its arguments in short (`go test ./...`). */
  argsPreview?: string;
  /** Its result in short, once recorded (on this page); its error's words when it failed. */
  resultPreview?: string;
  /** It came back an error. */
  error?: boolean;
  /** ms, from the call to its result. */
  durationMs?: number;
  /** The session step that recorded its result, when the page holds it (S5). */
  resultStep?: number;
}

/** A step as either source gives it. The node's row lacks the bindings, the memory keys and the state keys a step changed; it may record several calls. */
export interface LedgerStepRead extends Omit<LedgerStep, 'bound' | 'remembered' | 'changed'> {
  bound?: string[];
  remembered?: string[];
  changed?: string[];
  /** Every call the step recorded (the node's; the mock gives the one `call`). */
  calls?: LedgerCall[];
  /** The position a fork from here takes (`fork_at`); none: `pos`. */
  forkAt?: number;
}

/** A grade window; the node's names the actors it judged, or none. */
export interface GradeWindowRead extends Omit<GradeWindow, 'actor'> {
  actor?: string;
}

/** Where the next older page ends: the session step it ends before (the node's `next.before_step`, the first step of the page after it). */
export interface LedgerCursor {
  beforeStep: number;
}

/** One read of the view: a page before a cursor (none: the newest), the page that holds a step, or what is newer than a ledger position. At most one of the three. */
export interface LedgerRead {
  before?: LedgerCursor;
  around?: number;
  after?: number;
  /** With `after`: the print of the overlay the page holds (`newer.state`), sent back as served. */
  state?: string;
  /** A view at least as new as this ledger position (`at_least`): the viewer's own write (data/atLeast.ts). */
  atLeast?: number;
}

/** Where the steps after a page are read from: the node's `newer` (`?after=`), and whether steps lie past the page. */
export interface LedgerForward {
  after: number;
  /** The print of what the view was overlaid with (opaque: compared, never parsed), sent back with `after`. */
  state?: string;
  more: boolean;
}

/** The timeline as either source gives it. The node's has no live tail (no follow), and pages back by `older`. */
export interface SessionLedgerRead extends Omit<SessionLedgerView, 'rows' | 'grades' | 'tail'> {
  rows: LedgerStepRead[];
  grades: GradeWindowRead[];
  tail?: SessionLedgerView['tail'];
  /** Older steps are on the page before this one. */
  older?: LedgerCursor;
  /** Later steps are past this page: where the forward read starts. */
  newer?: LedgerForward;
}

/** An actor of the step read's roster (S4), in tree order. */
export interface RosterActor {
  id: string;
  name: string;
  kind: string;
  parentId?: string;
  instanced: boolean;
}

/** A consumed message; the node's row has its kind, sequence and sender, not its id, time or payload. */
export interface LedgerMessageRead extends Omit<LedgerMessage, 'id' | 'at' | 'payload'> {
  id?: string;
  at?: Iso;
  payload?: unknown;
}

/** A sent message; the node's row has its kind, addressee and position, not its payload. */
export interface LedgerSentMessageRead extends Omit<LedgerSentMessage, 'payload'> {
  payload?: unknown;
  /** Its ledger position. */
  pos?: number;
}

/** A recorded call whole; the node's step read has its arguments and result, not its cost. */
export interface RecordedCallRead extends Omit<RecordedCall, 'arguments' | 'cost'> {
  arguments?: unknown;
  cost?: number;
  callId?: string;
  open?: boolean;
  /** The session step that recorded its result, when a later step did. */
  resultStep?: number;
}

/** The step's model call: the node's names the provider record (absent on older calls) and the API that served it. */
export interface ModelCallRead {
  name: string;
  provider?: string;
  api?: string;
  tokens?: { input: number; output: number };
  cost: number;
  /** ms, from the call's exchange when it is kept. */
  latency?: number;
  purpose?: string;
  /** Its exchange's ref (GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}): absent when the node keeps no exchanges. */
  exchange?: string;
  /** What it answered, from the step's entries as recorded: its text and the tool calls it asked for. */
  text?: string;
  toolCalls?: { name: string; arguments?: unknown; callId?: string }[];
  tokensCached?: number;
}

/** The state the node's step read gives: whether it changed, its hash, and the document only while it is still the actor's. */
export interface StepStateRead {
  changed: boolean;
  sha256?: string;
  document?: unknown;
  /** The hash it had before the step (the node's, since H2). */
  before?: string;
}

/**
 * A step's commit as either source gives it. The node's
 * (view/ledger/{step}) has the payloads, the calls whole, the model calls,
 * the notes' bodies and the entries as recorded; not the node that
 * committed it, the labels it set, the state's diff against the step before,
 * or the other actors' names (the page's timeline row gives those).
 */
export interface LedgerStepDetailRead extends Omit<LedgerStepDetail, 'node' | 'state' | 'labels' | 'notes' | 'consumed' | 'sent' | 'call' | 'model' | 'lane' | 'kind' | 'instanced'> {
  node?: string;
  lane?: LedgerStepDetail['lane'];
  kind?: LedgerStepDetail['kind'];
  instanced?: boolean;
  state?: LedgerStepDetail['state'] | StepStateRead;
  labels?: LedgerStepDetail['labels'];
  notes: { type: string; body?: unknown }[];
  consumed: LedgerMessageRead[];
  sent: LedgerSentMessageRead[];
  call?: RecordedCallRead;
  /** Every call the step recorded (the node's). */
  calls?: RecordedCallRead[];
  model?: ModelCallRead;
  /** Every model call the step made (the node's). */
  models?: ModelCallRead[];
  forkAt?: number;
  /** Every actor of the session by id (S3): the step page names senders and addressees by them. */
  names?: Record<string, string>;
  /** The session's actors in tree order (S4). */
  roster?: RosterActor[];
}

/*
 * A model call as made: GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}
 * (domain.Exchange), the request sent and the response that came back, kept
 * while the node's `exchanges` tunable is `artifacts` (its default). The
 * step's drawer reads it for a model call's Request and Response panes.
 */

/** One item of a model call's window or answer, in words: who said it and what. */
export interface ExchangeItem {
  role: 'system' | 'user' | 'assistant' | 'call' | 'result' | 'reasoning' | 'other';
  text?: string;
  /** A call's or a result's tool. */
  name?: string;
  /** A call's arguments, a result's output, or an item this does not model, whole. */
  value?: unknown;
}

export interface ModelExchange {
  ref: string;
  at?: Iso;
  purpose?: string;
  model?: string;
  provider?: string;
  /** The request: the system prompt, the window of items, the tools offered. */
  instructions?: string;
  items: ExchangeItem[];
  tools: { name: string; description?: string }[];
  /** The response: its text, its items, the tool calls it asked for, why it stopped. */
  response: { text?: string; items: ExchangeItem[]; toolCalls: { name: string; arguments?: unknown }[]; finish?: string; finishDetail?: string };
  usage?: { input: number; output: number; cacheRead?: number; cacheWrite?: number; reasoning?: number };
  /** micro-dollars */
  cost?: number;
  latency?: number;
  error?: { code: string; reason: string };
  /** The exchange whole, for the raw disclosure. */
  raw: unknown;
}
