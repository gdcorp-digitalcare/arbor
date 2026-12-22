// view/activity (docs/2026-11-08-design-console-views.md "Session Activity"; built on the node
// 2026-11-11, AV): the session told for people, as activities. An activity is
// one actor's busy period, idle to idle; its acts are sentences the node
// writes (`lead` and `rest`, clauses of parts), each naming the runs of steps
// that recorded it. The page draws the sentences as they come and adds only
// drawing: an icon per clause, the tone, the mechanics filter, the links.
//
// The conventions are views.ts's: cost in micro-dollars, instants as ISO
// strings, a list in its natural order (activities newest last, acts in the
// order they happened to the actor).
import type { Iso, ServedPath, SessionHeadFacts } from './views';

/** A run of words: plain text, an actor or a person (with its id), a tool, quoted content, a code value. */
export interface ActPart {
  k: 'text' | 'actor' | 'person' | 'tool' | 'quote' | 'code';
  v: string;
  /** An actor's or a person's id. */
  id?: string;
}

/** A clause: what it tells (`act`, the page's icon), the node's verb, its parts, its tone; `mechanical` is bookkeeping. */
export interface ActClause {
  act: string;
  verb: string;
  parts: ActPart[];
  tone?: 'bad' | 'warn';
  mechanical?: boolean;
}

/** What woke an activity: a person, an actor, a schedule's tick, the platform's service, the actor's start, its own timer. */
export interface ActivityCause {
  kind: 'person' | 'actor' | 'schedule' | 'service' | 'start' | 'timer';
  /** A person's participant id, or an actor's id. */
  from?: string;
  /** A tick's schedule, by name. */
  schedule?: string;
  /** The message's kind (`user_msg`, `child_report`, `terminate`). */
  type?: string;
  /** The message in short, in words. */
  preview?: string;
}

/** A run of session steps, both ends included. */
export interface StepRun {
  from: number;
  to: number;
}

/** A turn of the activity (one claim): what woke it, how it ended, its steps and span, its cost. */
export interface ActivityTurn {
  epoch: number;
  woke?: { kind: 'message' | 'answer' | 'timer' | 'boot' | 'stop'; callId?: string; tool?: string; from?: string };
  outcome: 'replied' | 'waiting' | 'handed' | 'failed' | 'running' | 'done';
  steps: number;
  firstStep: number;
  lastStep: number;
  startedAt: Iso;
  endedAt?: Iso;
  /** micro-dollars */
  cost: number;
}

/** Whom a held call is asked of: a participant (by id), a role, the operators, or anyone who may post to the actor. */
export interface CallAddressee {
  role?: string;
  participant?: string;
  operators?: boolean;
  anyone?: boolean;
}

/** A call the activity holds for someone: an approval, an answer (a client tool), a connection. */
export interface ActivityNeed {
  kind: 'approval' | 'answer' | 'connection';
  callId: string;
  tool?: string;
  /** Why: the app's reason (`promptBy: app`), else the node's words for the declared hold. */
  prompt: string;
  promptBy: 'app' | 'node';
  /** Who may answer it. */
  to: CallAddressee;
  since?: Iso;
}

export interface ActivityFailure {
  code: string;
  reason: string;
  retrying?: boolean;
  attempt?: number;
}

export type ActKind =
  | 'heard' | 'said' | 'called' | 'asked' | 'asked_person' | 'started' | 'waited' | 'sent' | 'replied' | 'noted' | 'remembered' | 'bound'
  | 'changed' | 'crashed' | 'parked' | 'refused' | 'bounced' | 'withdrawn' | 'closed' | 'judged';

/** One act: the sentence and the typed facts beside it (each only where its kind has it). */
export interface Act {
  /** The served key (S22): names the act in every later read, however its activity's acts move. Opaque: compare it, never parse it. */
  key: string;
  kind: ActKind;
  at: Iso;
  /** The turn (epoch) it happened in. */
  turn: number;
  /** The session step it happened at. */
  sessionStep?: number;
  /** Runs of consecutive session steps, all its own actor's, that recorded it (a step shared by several acts is in each); a judgement's are its window's. Never empty. */
  steps: StepRun[];
  lead: ActClause;
  rest: ActClause[];
  mechanical?: boolean;
  /** One of the activity's causes. */
  cause?: boolean;
  /** A reply's whole text (cut past 64 KiB: `textCut`); a model call's or a note's in short. */
  text?: string;
  textCut?: boolean;
  /* a model call (said) */
  model?: string;
  provider?: string;
  tokensIn?: number;
  tokensCached?: number;
  tokensOut?: number;
  /** The tools it chose. */
  calls?: string[];
  /** micro-dollars: the act's own; an activity's cost is its acts' sum. */
  cost?: number;
  /* a tool call */
  tool?: string;
  callId?: string;
  argsPreview?: string;
  resultPreview?: string;
  error?: string;
  /** ms: a call's, a model call's (from the step before). */
  durationMs?: number;
  /* a message */
  to?: string;
  from?: string;
  /** A message's kind; an asked act's operation (shell, read). */
  type?: string;
  preview?: string;
  /** An asked act of an inline actor: its output's first lines, how many more. */
  output?: string[];
  outputMore?: number;
  /* a held call or a join */
  waitedMs?: number;
  answeredBy?: string;
  answer?: 'approved' | 'denied' | 'answered' | 'timed_out';
  children?: string[];
  ended?: 'reported' | 'timed_out';
  missing?: string[];
  /** started: the child's first activity. */
  activity?: string;
  workspace?: { repo: string; branch?: string; base?: string; head?: string };
  /** An inline actor's steps folded here. */
  served?: { actor: string; name: string; steps: number; fromStep?: number; toStep?: number; failed?: boolean };
  /** crashed: the batch its turn was claimed with, how many more. */
  batch?: ActivityCause[];
  batchMore?: number;
  pending?: number;
  /** The timers of its own this act's step set, when each is due. */
  timers?: Iso[];
  event?: string;
  /** micro-dollars, a child's spend at its event. */
  spent?: number;
  endReason?: string;
  limit?: string;
  outcome?: { status: string; endReason?: string; summary?: string };
  /* judged */
  eval?: string;
  version?: number;
  score?: number;
  threshold?: number;
  passed?: boolean;
  /** The window it judged: the actor's turns and steps; `whole`, the whole session. */
  window?: { actor?: string; turns: number[]; fromStep: number; toStep: number; whole?: boolean };
  /** The grade it reads, by the quality module's key (the session's Quality page opens it by this id). */
  grade?: { id: string; source: { kind: string; run?: string; runKind?: string; probe?: string; monitor?: string }; fromPos: number; toPos: number; at?: Iso };
  /** A copy: of a heard entry, of its own outbox entry, a relay's re-emission; drawn quieter than the act it copies. */
  copy?: { kind: 'heard' | 'outbox' | 'relay'; type: string; from?: string; fromKind: string };
  /** A heard inbox control: whom the actor now refuses (none: everyone again). */
  inbox?: { refuse: string[]; reason?: string; message?: string };
  /** A refusal at the door: the sender's role and the door's reason. */
  role?: string;
  reason?: string;
  needs?: ActivityNeed;
  failure?: ActivityFailure;
  refs?: { exchange?: string; http?: string[]; callId?: string; grade?: string };
}

export type ActivityOutcome = 'replied' | 'waiting' | 'waiting_on_person' | 'failed' | 'parked' | 'running' | 'done';

export interface Activity {
  /** `<actor id>:<epoch of its first turn>`: never moves. */
  id: string;
  /** The actor's id, and its name. */
  actor: string;
  name: string;
  /** The actor's n-th activity. */
  n: number;
  causes: ActivityCause[];
  /** A timer of its own began it: the activity and the session step that set it. */
  follows?: { activity: string; step: number };
  startedAt: Iso;
  /** Absent while it is open. */
  endedAt?: Iso;
  turns: ActivityTurn[];
  steps: number;
  /** micro-dollars, its acts' sum */
  cost: number;
  tokensIn: number;
  tokensOut: number;
  modelCalls: number;
  toolCalls: number;
  durationMs?: number;
  outcome: ActivityOutcome;
  /** Replied and still open: the children owing a report, the actors serving its calls. */
  expecting?: { actor: string; name: string }[];
  acts: Act[];
  /** Runs of turns that told nothing, each in the node's words (`Took 3 turns that changed nothing`). */
  quiet: { kind: 'state_only' | 'settled'; count: number; steps: StepRun; lead: ActClause }[];
  /** Only bookkeeping: hidden behind Show mechanics. */
  mechanical?: boolean;
  needs?: ActivityNeed;
  failure?: ActivityFailure;
}

export interface ActivityPerson {
  id: string;
  subject: string;
  name?: string;
  role: string;
  audience: string;
}

export interface ActivityActor {
  id: string;
  name: string;
  kind: 'agent' | 'actor' | 'workspace' | 'relay' | (string & {});
  parentId?: string;
  description?: string;
  /** A workspace's: told under the acts that asked it, with no activities of its own. */
  inline?: boolean;
}

/** Where the next older page ends: the activity it ends before. */
export interface ActivityCursor {
  beforeActivity: string;
}

export interface SessionActivityView {
  asOf: Iso;
  /** Which path served the read, so what the next costs (data/follow.ts); a forward read's replaces the held one. */
  served?: ServedPath;
  /**
   * When the page read this view (ms since the epoch: the read's time, the
   * query's). The node may serve the view the book it has in hand, built at
   * `asOf`; set on the node's source only, since the mock's `asOf` is its own.
   */
  readAt?: number;
  head: SessionHeadFacts;
  labels: { key: string; value: string }[];
  people: ActivityPerson[];
  /** Tree order. */
  actors: ActivityActor[];
  /** Newest last. */
  activities: Activity[];
  /** Older activities are on the page before this one. */
  older?: ActivityCursor;
  /** Where the forward read starts (`?after=` with `&state=`, the node's `newer`): on the node's newest page and every forward read; `more` when a forward read was cut. */
  newer?: { after: number; state?: string; more: boolean };
  /** The session's activities in all (one actor's when filtered), and how many are bookkeeping. */
  total: { activities: number; mechanical: number };
}
