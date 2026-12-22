// The wire of the session's journal views (docs/console-handoff.md "Console
// views, third pass" §1 and §2): view/ledger, view/chat, view/diagnostics
// with a turn's spans, and the actor's view/topology/actors/{name}. The Go is
// the truth (usecase/session_ledger.go, session_chat.go,
// session_diagnostics.go, session_actor.go); the shared parts (the head, an
// actor's topology row) are wire.ts's.
import type { WireActor, WireCapLine, WireNeed, WireSessionHead, WireSessionSpend, WireSessionSteps } from './wire';

/** The head every journal view carries: the session's, with the environment's name. */
export type WireJournalHead = WireSessionHead & { env?: string };

/** domain.Speaker: the participant who spoke and the role they spoke in. */
export interface WireSpeaker {
  participant: string;
  role: string;
  /** The participant's name, when it gave one (S13). */
  name?: string;
}

/* view/ledger (usecase.SessionLedgerView). */

export interface WireLedgerActor {
  id: string;
  name: string;
  kind: string;
  instanced: boolean;
  parent_id?: string;
  created_at: string;
  closed_at?: string;
  /** The session step that spawned it, when this page holds it. */
  spawned_step?: number;
  /** The session step it closed at, when this page holds it. */
  closed_step?: number;
}

export interface WireLedgerConsumed {
  kind: string;
  seq: number;
  from_agent?: string;
  speaker?: WireSpeaker;
  from_step?: number;
  /** S13: the held call this message answered (a client event's call_answer), or the join a child's report answered. */
  answers?: string;
  /** S7: its text, else its payload as compact JSON, at most 160 characters. */
  preview?: string;
}

export interface WireLedgerCall {
  tool: string;
  call_id: string;
  state: 'done' | 'held' | 'approved' | 'denied' | 'answered' | 'failed';
  /** Still held for a human. */
  open?: boolean;
  /** S7: its arguments in short; its result in short when this page holds it (this row or a later row of its actor's), `error` instead when it failed; how long it took. */
  args_preview?: string;
  result_preview?: string;
  duration_ms?: number;
  error?: string;
  /** S5: the session step that recorded its result, when the page holds it (the call then reads done, or answered). */
  result_step?: number;
}

/** S9: a call's result the step recorded (its `function_call_result` items), whichever row made the call. */
export interface WireLedgerResult {
  call_id: string;
  tool: string;
  preview?: string;
  error?: string;
  duration_ms?: number;
}

/** S10: what woke the turn, on its first step, read off the messages it consumed. */
export interface WireLedgerWoke {
  kind: 'message' | 'answer' | 'timer' | 'boot' | 'stop';
  call_id?: string;
  tool?: string;
  /** A message's sender (absent: the outside), a stop's. */
  from_agent?: string;
  /** S13: on a serving actor's turn, the hold it serves: the call and the asker's step that sent it. */
  serves?: { call_id: string; step?: number };
}

export interface WireLedgerSent {
  kind: string;
  pos: number;
  to_agent?: string;
  /** To the outside: an outbox entry. */
  outbox?: boolean;
  spawn?: boolean;
  via?: string;
  /** A message's due time when later than its sending (a timer). */
  deliver_at?: string;
  /** S7: what was sent in short; none on a spawn (its payload is the child's id, `to_agent`). */
  preview?: string;
}

/** A pending message the step took back (Step.Withdraw): a timer it no longer wants, a held call's timeout once answered. */
export interface WireLedgerWithdrawn {
  kind: string;
  seq: number;
  pos: number;
  from_step?: number;
  preview?: string;
}

/** domain.Bound: a binding the step wrote. */
export interface WireBound {
  binding?: string;
  address: string;
  actor: string;
  types?: string[];
  op: string;
}

export interface WireLedgerMark {
  kind: 'held' | 'failed' | 'park' | 'cap' | 'refusal' | 'spawn';
  /** The event's kind (`turn_crashed`, `park`, `spawn`); a hold's its request kind (`approval_requested`, `call_waiting`). */
  detail: string;
  open?: boolean;
  /** A held mark's call: the step that staged the hold and the step whose call it is may both carry one. */
  call_id?: string;
  /** S10: a held mark's serving actor (its id), when the hold's correlation is one of the session's actors. */
  served_by?: string;
}

export interface WireLedgerRow {
  session_step: number;
  pos: number;
  at: string;
  /** The stepping actor's id; `actor` its display name. */
  agent: string;
  actor: string;
  epoch: number;
  step: number;
  final: boolean;
  kind: 'failed' | 'parked' | 'refused' | 'held' | 'spawned' | 'replied' | 'sent' | 'called' | 'consumed';
  /** S10: on a turn's first step that consumed something. */
  woke?: WireLedgerWoke;
  consumed: WireLedgerConsumed[];
  calls: WireLedgerCall[];
  /** S9: never null; absent only on a capture from before K1. */
  results?: WireLedgerResult[];
  sent: WireLedgerSent[];
  /** The pending messages it withdrew; absent on a capture from before the withdrawal wave. */
  withdrawn?: WireLedgerWithdrawn[];
  marks: WireLedgerMark[];
  /** The behavior's notes' types (`arbor.state`, `loop.tools_changed`). */
  notes: string[];
  cost_micros: number;
  fork_point: boolean;
  /** The position POST …/fork takes. */
  fork_at?: number;
  /** S2: the subjects its calls acted for (domain.ActedForOf), always a list on a node since AV; absent on an older capture. */
  acted_for?: string[];
  /** What its commit recorded, read off its row and write: it changed its actor's state, the bindings it wrote, the memory notes it wrote or deleted, it closed its actor. */
  changed?: boolean;
  bound?: WireBound[];
  remembered?: { key: string; op: string; scope: string }[];
  closed?: boolean;
  /** The act of view/activity that tells the step: its activity and the act's key (absent for a step of a quiet run). */
  activity?: { id: string; key?: string };
  /** S7: the step's model call in short (`tokens_in` the prompt with its cache reads and writes). */
  model?: { provider?: string; model: string; text_preview?: string; tool_calls: string[]; tokens_in: number; tokens_out: number };
  /** S8: the behavior's own line for the step, its `arbor.summary` note (≤ 120 characters). */
  summary?: string;
}

export interface WireLedgerGrade {
  eval: string;
  version: number;
  actors?: string[];
  from_pos: number;
  to_pos: number;
  from_step?: number;
  to_step?: number;
  value: number | null;
  threshold?: number;
}

/** S12: the next (older) page's cursor, `?before_step=`: the session step the older page ends before, this page's first. */
export interface WireLedgerNext {
  before_step: number;
}

/** S11: a turn the page's rows are steps of, whole wherever it falls (view/activity's turn summary, with its actor and activity). */
export interface WireLedgerTurn extends WireActivityTurn {
  agent: string;
  actor: string;
  activity?: string;
}

export interface WireSessionLedger {
  as_of: string;
  /** Which path served the read (S25); absent from a node that does not say. */
  served?: { by: 'fold' | 'reference'; cause?: string };
  head: WireJournalHead;
  labels: { key: string; value: string }[];
  steps: { count: number };
  actors: WireLedgerActor[];
  /** Oldest first within the page. */
  rows: WireLedgerRow[];
  /** S11: absent on a capture from before AV. */
  turns?: WireLedgerTurn[];
  grades: WireLedgerGrade[];
  /** Absent at the end: no step is before the page. */
  next?: WireLedgerNext;
  /** Where to read on from (`?after=` with `&state=`, the overlay's print, opaque); `more` when steps lie past the page. Absent on a page that holds nothing older. */
  newer?: { after: number; state?: string; more?: boolean };
}

/* view/ledger/{step} (usecase.SessionStepView). */

export interface WireStepConsumed extends WireLedgerConsumed {
  pos: number;
  at: string;
  payload?: unknown;
}

export interface WireStepSent extends WireLedgerSent {
  at: string;
  payload?: unknown;
}

export interface WireStepCall {
  tool: string;
  call_id: string;
  state: WireLedgerCall['state'];
  open?: boolean;
  arguments?: unknown;
  /** Its result, when a later step of the actor recorded it (within the 1000 rows after the step's write). */
  result?: unknown;
  result_step?: number;
  attempts?: number;
}

export interface WireStepModel {
  model: string;
  /** The fleet's provider record the config named; absent on calls recorded before the record was kept. */
  provider?: string;
  /** The API that served it (`chat`, `responses`). */
  api?: string;
  tokens?: { input: number; output: number; cache_read?: number; cache_write?: number; reasoning?: number };
  cost_micros: number;
  priced: boolean;
  exchange?: string;
  latency_ms?: number;
  purpose?: string;
}

export interface WireSessionStep {
  as_of: string;
  head: WireJournalHead;
  labels: { key: string; value: string }[];
  steps: { count: number };
  /** The step's view/ledger row. */
  row: WireLedgerRow;
  /** S3: every actor of the session by id; absent on a capture from before AV. */
  names?: Record<string, string>;
  /** S4: the session's actors in tree order with their kinds. */
  roster?: WireRosterActor[];
  consumed: WireStepConsumed[];
  sent: WireStepSent[];
  calls: WireStepCall[];
  model: WireStepModel[];
  /** Whether it changed; the document only while it is still the actor's. */
  state: { changed: boolean; sha256?: string; document?: unknown; release?: string; before?: string };
  notes: { type: string; body?: unknown }[];
  /** The step's entries raw. */
  recorded: unknown[];
}

/** S4: an actor of the session's roster, in tree order. */
export interface WireRosterActor {
  id: string;
  name: string;
  kind: string;
  parent_id?: string;
  instanced: boolean;
}

/* GET /v1/apps/{app}/sessions/{id}/exchanges/{ref} (domain.Exchange): a model call as made. */

export interface WireExchange {
  v: number;
  ref?: string;
  at?: string;
  agent_id?: string;
  epoch?: number;
  purpose?: string;
  served?: { provider?: string; model?: string };
  /** The request as sent: instructions, items, tools, the stream flag. */
  request?: unknown;
  /** The response: items, text, finish, usage. */
  response?: unknown;
  usage?: { input: number; output: number; cache_read?: number; cache_write?: number; reasoning?: number };
  cost?: { total_micros?: number; priced?: boolean };
  latency_ms?: number;
  streamed?: boolean;
  error?: { code: string; reason: string; retryable?: boolean };
}

/* view/topology/actors/{name} (usecase.SessionActorView). */

/** The topology's row of an actor, which now carries its inbox's waiting count for a ledger reader. */
export type WireActorRow = WireActor & { inbox?: { waiting: number } };

/** An edge of the topology: ids at both ends. */
export interface WireTopologyEdge {
  kind: 'peer' | 'subscription';
  from: string;
  to: string;
  via: string;
}

export interface WireActorInboxMessage {
  seq: number;
  kind: string;
  from_agent?: string;
  speaker?: WireSpeaker;
  at: string;
}

export interface WireSessionActorView {
  as_of: string;
  head: WireJournalHead;
  labels: { key: string; value: string }[];
  steps?: WireSessionSteps;
  /** The session's: its money cap line only. */
  spend?: WireSessionSpend;
  actor: WireActorRow;
  definition_urn: string;
  spawned: { step?: number; at: string };
  turns: { count: number; failed: number };
  needs: WireNeed[];
  /** Its own spend after each of its steps in the tail. */
  series?: number[];
  /** Its own cap lines. */
  caps?: WireCapLine[];
  inbox?: { waiting: number; messages?: WireActorInboxMessage[]; refuses?: string[]; refused?: { count: number; role: string; at: string } };
  outbox?: { by_kind: Record<string, number>; since?: string };
  /** Ids throughout: the parent's, the children's, the edges' ends. */
  bindings: { parent?: { id: string; hears: string[] }; children: string[]; peers: WireTopologyEdge[]; subscriptions: WireTopologyEdge[] };
  claim?: { holder?: string; epoch: number; expires_at?: string; live: boolean };
  /** Durations as Go writes them (`6h0m0s`). */
  lifetime: { max: string; idle?: string; on_crash: string; max_retries: number; retry_wakes: number; max_lifetime_at?: string };
  state?: { document: unknown; release?: string; step?: number };
  /** The tail's (500 rows): its cost, steps, held and failed marks (a hold counted once), its newest twenty rows. */
  ledger?: { cost_micros: number; steps: number; held: number; failed: number; recent: WireLedgerRow[] };
  /** Every actor of the session by id (each id the page names: its parent, children, edges, senders, the ledger's rows); a Go map, so in no tree order. */
  names: Record<string, string>;
  /** The session's actors in tree order with their parents (S4): what an actor's key is read from (keysOf). */
  roster?: WireRosterActor[];
  /** A ledger reader's: who it sent to and heard from in the tail, most messages first. */
  correspondents?: { sent_to: WireCorrespondent[]; heard_from: WireCorrespondent[] };
}

export interface WireCorrespondent {
  id: string;
  name: string;
  messages: number;
}

/* view/chat (usecase.SessionChatView). */

/** domain.Admit as it marshals: an audience, or an audience with attributes. */
export type WireAdmit = string | { audience: string; attrs?: Record<string, string> };

export interface WireChatItem {
  id: string;
  pos: number;
  at: string;
  what: 'said' | 'reply' | 'message' | 'call' | 'held' | 'refused' | 'failed' | 'joined' | 'left';
  kind: string;
  session_step?: number;
  from_agent?: string;
  to_agent?: string;
  speaker?: WireSpeaker;
  text?: string;
  payload?: unknown;
  tool?: string;
  detail?: { code: string; reason?: string };
}

export interface WireSessionChat {
  as_of: string;
  head: WireJournalHead;
  labels: { key: string; value: string }[];
  steps: WireSessionSteps;
  dev: { on: boolean };
  you: { subject: string; audience: string };
  roles: { name: string; admits: WireAdmit[]; join: 'self' | 'invite'; max?: number }[];
  /** `agent` a singleton root's actor id; none an instanced root's. */
  roots: { name: string; agent?: string; kind: string; instanced: boolean; refuses: string[]; post: string }[];
  actors: { id: string; name: string; kind: string; instanced: boolean; root: boolean }[];
  /** The overview's participants. */
  participants: { id: string; subject: string; audience: string; role: string; name?: string; joined_at: string; left_at?: string; last_active_at?: string; you?: boolean }[];
  conversations: { root: string; agent: string; items: WireChatItem[] }[];
  /** `actor` an actor id. */
  streams: { actor: string; inbox: WireChatItem[]; outbox: WireChatItem[] }[];
  /** Absent on the page that holds the first step (it takes the opening with it). A hold is the `call_waiting` row, `what: held`, `tool` from its payload. */
  next?: WireLedgerNext;
}

/* view/diagnostics and a turn's spans (usecase.SessionDiagnosticsView, SessionTraceView). */

export interface WireDiagTurn {
  /** Absent on a row no span here shows (`lost`, or a turn another node ran). */
  trace_id?: string;
  agent: string;
  actor: string;
  epoch: number;
  started_at: string;
  duration_ms?: number;
  session_steps: number[];
  cost_micros: number;
  /** How it ended: its turn_crashed row's reason, else its span's turn.exit when not final, else error for a span in error, else ok. */
  status: 'ok' | 'crash' | 'watchdog' | 'lease_lost' | 'stale' | 'shutdown' | 'stopped' | 'error' | 'lost';
  /** A turn that did not end ok: its turn_crashed row's error, else its span's status message. */
  error?: string;
  node?: string;
  /** How many spans the trace holds. */
  spans: number;
}

export interface WireDiagLog {
  id: string;
  at: string;
  level: string;
  agent?: string;
  actor?: string;
  msg: string;
  epoch?: number;
  /** The step in its turn, as the line carries it; `session_step` across the session, when the tail holds it. */
  step?: number;
  session_step?: number;
  source?: string;
  trace_id?: string;
  attrs: Record<string, string>;
}

export interface WireDiagExchange {
  ref: string;
  kind: string;
  at: string;
  agent: string;
  actor: string;
  epoch: number;
  session_step: number;
  model?: string;
  tokens?: { input: number; output: number; cache_read?: number; cache_write?: number; reasoning?: number };
  cost_micros: number;
}

export interface WireDiagDelivery {
  ingress: string;
  /** The URL as pinned. */
  target?: string;
  agent: string;
  position: number;
  delivered: number;
  attempts: number;
  dead_letters: number;
  last_at?: string;
  last_error?: string;
}

export interface WireSessionDiagnostics {
  as_of: string;
  head: WireJournalHead;
  labels: { key: string; value: string }[];
  steps: WireSessionSteps;
  actors: { id: string; name: string; kind: string; instanced: boolean }[];
  counts: { turns: number; failed_turns: number; p95_ms: number; logs: number; warnings: number; errors: number; exchanges: number };
  turns: WireDiagTurn[];
  logs: WireDiagLog[];
  exchanges: WireDiagExchange[];
  /** An operator's (the outbound read's floor). */
  deliveries: WireDiagDelivery[];
  /** The log reader's cursor. */
  next?: { after: string };
}

export interface WireDiagSpan {
  span_id: string;
  parent_id?: string;
  name: string;
  subject?: string;
  start_ms: number;
  duration_ms: number;
  /** The OTEL status: unset, ok or error. */
  status: string;
  /** The span's status description, when it ended in error. */
  error?: string;
  session_step?: number;
  attributes: Record<string, string>;
}

export interface WireSessionTrace {
  trace_id: string;
  spans: WireDiagSpan[];
}

/*
 * view/activity (usecase.SessionActivityView, docs/2026-11-08-design-console-views.md "Session
 * Activity"): the session told as activities, an actor's busy periods, each
 * made of acts the node writes as sentences. The Go is the truth
 * (usecase/session_activity_types.go).
 */

/** A run of words in a clause: plain text, an actor or a person (with its id), a tool, quoted content, a code value. */
export interface WireActPart {
  k: 'text' | 'actor' | 'person' | 'tool' | 'quote' | 'code';
  v: string;
  id?: string;
}

/** A clause: the act it tells (the console's icon), the node's verb, its parts; a bad or warn tone; bookkeeping (`mechanical`). */
export interface WireActClause {
  act: string;
  verb: string;
  parts: WireActPart[];
  tone?: 'bad' | 'warn';
  mechanical?: boolean;
}

export interface WireActivityCause {
  kind: 'person' | 'actor' | 'schedule' | 'service' | 'start' | 'timer';
  from?: string;
  schedule?: string;
  type?: string;
  preview?: string;
}

export interface WireStepSpan {
  from: number;
  to: number;
}

export interface WireActivityTurn {
  epoch: number;
  woke?: WireLedgerWoke;
  outcome: 'replied' | 'waiting' | 'handed' | 'failed' | 'running' | 'done';
  steps: number;
  first_step: number;
  last_step: number;
  started_at: string;
  ended_at?: string;
  cost_micros: number;
}

/** domain.CallAddressee: whom a held call is asked of; `anyone`, anyone who may post to the actor. */
export interface WireCallAddressee {
  role?: string;
  participant?: string;
  operators?: boolean;
  anyone?: boolean;
}

export interface WireActivityNeed {
  kind: 'approval' | 'answer' | 'connection';
  call_id: string;
  tool?: string;
  /** Always set (V18): the app's reason (`prompt_by: app`), else the node's words for the declared hold. */
  prompt: string;
  prompt_by: 'app' | 'node';
  /** Always set (V18): the addressee the hold recorded, else `{anyone: true}`. */
  to: WireCallAddressee;
  since?: string;
}

export interface WireActivityFailure {
  code: string;
  reason: string;
  retrying?: boolean;
  attempt?: number;
}

export interface WireAct {
  /** S22: the act's name in every later read, however its activity's acts move; unique in the session. Opaque: compare it, never parse it. */
  key: string;
  kind: 'heard' | 'said' | 'called' | 'asked' | 'asked_person' | 'started' | 'waited' | 'sent' | 'replied' | 'noted' | 'remembered' | 'bound'
    | 'changed' | 'crashed' | 'parked' | 'refused' | 'bounced' | 'withdrawn' | 'closed' | 'judged';
  at: string;
  turn: number;
  session_step?: number;
  /** Runs of consecutive session steps, all its own actor's (V11); on a judged act its window's steps of that actor (V16). Never empty. */
  steps: WireStepSpan[];
  lead: WireActClause;
  rest: WireActClause[];
  mechanical?: boolean;
  cause?: boolean;
  text?: string;
  text_cut?: boolean;
  model?: string;
  provider?: string;
  tokens_in?: number;
  tokens_cached?: number;
  tokens_out?: number;
  calls?: string[];
  cost_micros?: number;
  tool?: string;
  call_id?: string;
  args_preview?: string;
  result_preview?: string;
  error?: string;
  duration_ms?: number;
  to?: string;
  from?: string;
  type?: string;
  preview?: string;
  output?: string[];
  output_more?: number;
  waited_ms?: number;
  answered_by?: string;
  answer?: 'approved' | 'denied' | 'answered' | 'timed_out';
  children?: string[];
  ended?: 'reported' | 'timed_out';
  missing?: string[];
  activity?: string;
  workspace?: { repo: string; branch?: string; base?: string; head?: string };
  served?: { actor: string; name: string; steps: number; from_step?: number; to_step?: number; failed?: boolean };
  batch?: WireActivityCause[];
  batch_more?: number;
  pending?: number;
  timers?: string[];
  event?: string;
  spent_micros?: number;
  end_reason?: string;
  limit?: string;
  outcome?: { status: string; end_reason?: string; summary?: string };
  eval?: string;
  version?: number;
  score?: number;
  threshold?: number;
  passed?: boolean;
  /** judged (V16): the window it judged, the actor's turns and steps; `whole` a grade of the whole session. */
  window?: { actor?: string; turns?: number[]; from_step: number; to_step: number; whole?: boolean };
  /** judged (V14): the quality module's grade, by its key. */
  grade?: { id: string; source: { kind: string; run?: string; run_kind?: string; probe?: string; monitor?: string }; from_pos: number; to_pos: number; at?: string };
  /** A copy (V17): an agent's heard entry, its own outbox entry, a relay's re-emission. */
  copy?: { kind: 'heard' | 'outbox' | 'relay'; type: string; from?: string; from_kind: string };
  /** A heard inbox control: whom it now refuses (none: everyone accepted again). */
  inbox?: { refuse: string[]; reason?: string; message?: string };
  /** A refusal at the door: the refused sender's role, the door's reason. */
  role?: string;
  reason?: string;
  needs?: WireActivityNeed;
  failure?: WireActivityFailure;
  refs?: { exchange?: string; http?: string[]; call_id?: string; grade?: string };
}

export interface WireActivity {
  /** `<actor id>:<epoch of its first turn>`, stable. */
  id: string;
  actor: string;
  name: string;
  n: number;
  causes: WireActivityCause[];
  follows?: { activity: string; step: number };
  started_at: string;
  ended_at?: string;
  turns: WireActivityTurn[];
  steps: number;
  cost_micros: number;
  tokens_in: number;
  tokens_out: number;
  model_calls: number;
  tool_calls: number;
  duration_ms?: number;
  outcome: 'replied' | 'waiting' | 'waiting_on_person' | 'failed' | 'parked' | 'running' | 'done';
  expecting?: { actor: string; name: string }[];
  acts: WireAct[];
  /** Runs of turns that told nothing, each told in a clause (V12). */
  quiet: { kind: 'state_only' | 'settled'; count: number; steps: WireStepSpan; lead: WireActClause }[];
  mechanical?: boolean;
  needs?: WireActivityNeed;
  failure?: WireActivityFailure;
}

export interface WireActivityPerson {
  id: string;
  subject: string;
  name?: string;
  role: string;
  audience: string;
}

export interface WireActivityActor {
  id: string;
  name: string;
  kind: 'agent' | 'actor' | 'workspace' | 'relay' | (string & {});
  parent_id?: string;
  description?: string;
  /** A workspace's: told under the acts that asked it, with no activities of its own. */
  inline?: boolean;
}

export interface WireSessionActivity {
  as_of: string;
  /** Which path served the read (S25); absent from a node that does not say. */
  served?: { by: 'fold' | 'reference'; cause?: string };
  head: WireJournalHead;
  labels: { key: string; value: string }[];
  people: WireActivityPerson[];
  /** Tree order. */
  actors: WireActivityActor[];
  /** Newest last. */
  activities: WireActivity[];
  /** The older page's cursor; absent on the page that holds the first activity. */
  next?: { before_activity: string };
  /** Where to read on from (`?after=` with `&state=`, opaque): on the newest page and every forward read; `more` when a forward read was cut. */
  newer?: { after: number; state?: string; more?: boolean };
  /** The read's count in all (the actor filter's with `actor`), and how many of them are bookkeeping (V13). */
  total: { activities: number; mechanical: number };
}
