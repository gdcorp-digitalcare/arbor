// The Activity page's drawing, pure so its tests and the page read the same:
// the icon a clause is drawn with (by its `act`), an act's action (ACTIONS, the
// table's closed vocabulary) and its summary (the node's sentence after its
// verb), how an act or an activity ended as a state word, the few words the
// page adds around the node's sentences (what woke an activity, its totals,
// who may answer a hold, the count), the mechanics filter and the nesting of a
// child's activity under the act that started it. The sentences themselves, a
// quiet run's among them, are the node's: the summary drops the verb the
// action already says and nothing else, and the opened row tells the sentence
// whole.
import type { IconGlyph } from '../../icons';
import {
  Alert, Bound, Called, Check, Clock, Closed, Consumed, Copy, Eval, Held, Info, KindAgent, LabelSet, Pause, Refused, Remembered, Replied, Send, Spawned, Stop,
} from '../../icons';
import type { StatusTone } from '../..';
import type { Act, ActClause, ActPart, Activity, ActivityCause, ActivityOutcome, ActivityPerson, CallAddressee, SessionActivityView, StepRun } from '../../data/activityViews';

/**
 * Each clause's icon, by what it tells (`clause.act`); an act the page does not
 * know is drawn as a plain message. Two keys are the act's, not a clause's: a
 * copy (`act.copy`, whichever side of it) and the door's count of a refusal
 * (`type: inbox_refused`), each drawn as what it is rather than as a message.
 */
export const ACT_ICON: Record<string, IconGlyph> = {
  heard: Consumed, said: KindAgent, called: Called, asked: Send, asked_person: Held, started: Spawned, waited: Clock, sent: Send, replied: Replied,
  noted: Info, remembered: Remembered, bound: Bound, changed: Remembered, crashed: Alert, parked: Pause, refused: Refused, bounced: Refused,
  withdrawn: Stop, withdrew: Stop, closed: Closed, judged: Eval, status: Info, label: LabelSet, timer: Clock, outcome: Check, posted: Send, told: Info,
  copy: Copy, inbox_refused: Refused,
};
export const iconOf = (act: string): IconGlyph => ACT_ICON[act] ?? Consumed;

/** The key an act's own icon is drawn by: a copy's, the door's count, else its lead's `act`. */
export const actIconKey = (x: Pick<Act, 'copy' | 'type' | 'lead'>): string => (x.copy ? 'copy' : x.type === 'inbox_refused' ? 'inbox_refused' : x.lead.act);

/** An activity's outcome as its state: plain words, the runtime's own in the title (rule 7). */
export const OUTCOME: Record<ActivityOutcome, { tone: StatusTone; word: string; term?: string }> = {
  replied: { tone: 'ok', word: 'Replied' },
  waiting: { tone: 'warn', word: 'Waiting' },
  waiting_on_person: { tone: 'warn', word: 'Waiting for a person', term: 'waiting_on_person' },
  failed: { tone: 'bad', word: 'Failed' },
  parked: { tone: 'warn', word: 'Stopped', term: 'parked' },
  running: { tone: 'live', word: 'Running' },
  done: { tone: 'neutral', word: 'Done' },
};

/** Who or what a cause is, in a word: a person by name, an actor by name, a schedule, the platform, the start, its own timer. */
export function causeWho(c: ActivityCause, view: Pick<SessionActivityView, 'people' | 'actors'>): string {
  switch (c.kind) {
    case 'person': {
      const p = view.people.find((x) => x.id === c.from);
      return p ? personName(p) : 'a person';
    }
    case 'actor': return view.actors.find((a) => a.id === c.from)?.name ?? 'an actor';
    case 'schedule': return c.schedule ? `the schedule ${c.schedule}` : 'a schedule';
    case 'service': return 'the platform';
    case 'timer': return 'its own timer';
    default: return 'its start';
  }
}

/** What woke an activity, for its header: `woken by Mara`, `woken by front and 2 more`; a start says `at its start`. */
export function wokeWords(a: Pick<Activity, 'causes'>, view: Pick<SessionActivityView, 'people' | 'actors'>): string {
  const first = a.causes[0];
  if (!first) return '';
  if (first.kind === 'start') return 'at its start';
  const names = [...new Set(a.causes.map((c) => causeWho(c, view)))];
  return `woken by ${names[0]}${names.length > 1 ? ` and ${names.length - 1} more` : ''}`;
}

export const personName = (p: Pick<ActivityPerson, 'name' | 'role'>) => p.name ?? `a ${p.role}`;

/** Runs of steps in short: `step 12`, `steps 6–7, 11`. */
export function stepsWords(runs: readonly StepRun[]): string {
  const parts = runs.map((r) => (r.from === r.to ? `${r.from}` : `${r.from}–${r.to}`));
  const one = runs.length === 1 && runs[0]!.from === runs[0]!.to;
  return `${one ? 'step' : 'steps'} ${parts.join(', ')}`;
}

/** The first step an act names (where its link lands in the Ledger). */
export const firstStepOf = (a: Pick<Act, 'steps'>): number | undefined => (a.steps.length > 0 ? Math.min(...a.steps.map((r) => r.from)) : undefined);

const plural = (x: number, one: string, many: string) => `${x.toLocaleString('en-US')} ${x === 1 ? one : many}`;

/**
 * An activity's totals that have no column of the table, in words: `9 turns ·
 * 10 model calls · 9 tool calls` (a count of none is left out; its steps, span,
 * cost and tokens are the header row's own cells).
 */
export function totalsWords(a: Pick<Activity, 'turns' | 'modelCalls' | 'toolCalls'>): string {
  return [
    plural(a.turns.length, 'turn', 'turns'),
    a.modelCalls > 0 ? plural(a.modelCalls, 'model call', 'model calls') : '',
    a.toolCalls > 0 ? plural(a.toolCalls, 'tool call', 'tool calls') : '',
  ].filter(Boolean).join(' · ');
}

/** The first and last session step of an activity's turns (its header row's range), none before its first turn. */
export function stepRangeOf(a: Pick<Activity, 'turns'>): StepRun | undefined {
  if (a.turns.length === 0) return undefined;
  return { from: Math.min(...a.turns.map((t) => t.firstStep)), to: Math.max(...a.turns.map((t) => t.lastStep)) };
}

/* The action: what kind of act a row is, in a closed vocabulary. */

/**
 * The table's action column: one short, fixed phrase per kind of act, the same
 * words for the same kind every time, never a name, a quote or a value (those
 * are the summary's). The kind is the act's `kind`, told apart where one kind
 * covers acts of different kinds by the act's typed facts (its message `type`,
 * its `copy`, its `tool` for the framework's own tools, whether it names whom
 * it asked or answered): `actionOf` decides, and this table is every phrase the
 * column can show.
 */
export const ACTIONS = {
  // heard: a message read
  read_message: 'Read message',
  read_report: 'Heard report',
  heard_event: 'Heard event',
  read_copy: 'Read copy',
  was_started: 'Was started',
  woke_timer: 'Woke on timer',
  retried: 'Retried turn',
  looked_in: 'Looked in',
  was_stopped: 'Was stopped',
  unparked: 'Was unparked',
  door_set: 'Door set',
  counted_refusal: 'Counted refusal',
  // said: a model call
  asked_model: 'Asked model',
  // called: a tool call, the framework's own tools by name
  ran_tool: 'Ran tool',
  set_status: 'Set status',
  recalled: 'Recalled',
  forgot: 'Forgot',
  ended_session: 'Ended session',
  // asked, asked_person: a call another actor, the outside or a person serves
  asked_actor: 'Asked actor',
  asked_outside: 'Asked outside',
  asked_person: 'Asked a person',
  // started, waited
  started_actor: 'Started actor',
  opened_workspace: 'Opened workspace',
  waited: 'Awaited reports',
  // sent, replied
  sent_message: 'Sent message',
  sent_copy: 'Sent copy',
  closed_actor: 'Closed actor',
  replied: 'Replied',
  reported_back: 'Reported back',
  // the rest, a phrase a kind
  noted: 'Noted',
  saw_turn: 'Saw a turn',
  remembered: 'Remembered',
  bound: 'Bound',
  updated_state: 'Updated state',
  crashed: 'Crashed',
  parked: 'Parked',
  refused: 'Refused',
  was_refused: 'Was refused',
  bounced: 'Bounced',
  withdrew: 'Withdrew',
  closed: 'Closed',
  judged: 'Judged',
  // a kind this console does not know yet
  other: 'Acted',
} as const;
export type ActionKey = keyof typeof ACTIONS;

/**
 * What each action counts as in the band's figures: a model call, a tool call
 * (a call of a tool, the framework's own and one held for a person among
 * them), an action (a thing the actor itself did that was recorded and is
 * neither: a spawn, a message or a copy sent, another actor asked, a reply or
 * a report back, a close, a binding, a memory or a state change, a withdrawal),
 * or not counted (what the actor received or what happened to it, its notes,
 * a wait, a judgement of it). The owner's words (2026-11-12): "action meant
 * recorded steps that aren't llm calls or tool calls. Thinking spawns,
 * messages sent to agents, etc."
 */
export const ACTION_COUNT: Record<ActionKey, 'model' | 'tool' | 'action' | null> = {
  read_message: null, read_report: null, heard_event: null, read_copy: null, was_started: null, woke_timer: null, retried: null,
  looked_in: null, was_stopped: null, unparked: null, door_set: null, counted_refusal: null,
  asked_model: 'model',
  ran_tool: 'tool', set_status: 'tool', recalled: 'tool', forgot: 'tool', ended_session: 'tool', asked_outside: 'tool', asked_person: 'tool',
  asked_actor: 'action', started_actor: 'action', opened_workspace: 'action', sent_message: 'action', sent_copy: 'action', closed_actor: 'action',
  replied: 'action', reported_back: 'action', remembered: 'action', bound: 'action', updated_state: 'action', withdrew: 'action',
  waited: null, noted: null, saw_turn: null, crashed: null, parked: null, refused: null, was_refused: null, bounced: null, closed: null, judged: null,
  other: null,
};

/** The framework's tools a called act tells by name (the node's frameworkWords), each its own action. */
const TOOL_ACTION: Record<string, ActionKey> = {
  set_status: 'set_status', remember: 'remembered', recall: 'recalled', forget: 'forgot', send: 'sent_message', close: 'closed_actor', end_session: 'ended_session',
};

/** A heard act's action, by the message kind it read. */
const HEARD_ACTION: Record<string, ActionKey> = {
  boot: 'was_started', child_report: 'read_report', child_event: 'heard_event', terminate: 'was_stopped', unpark: 'unparked', inbox: 'door_set', inbox_refused: 'counted_refusal',
};

/** An act's action (its key in ACTIONS), from its kind and its typed facts. */
export function actionOf(x: Pick<Act, 'kind' | 'type' | 'copy' | 'tool' | 'to' | 'from' | 'event' | 'workspace' | 'lead'>): ActionKey {
  switch (x.kind) {
    case 'heard': {
      if (x.copy) return 'read_copy';
      if (x.event === 'retry') return 'retried';
      if (x.type === 'wake') return x.event === 'checkup' ? 'looked_in' : 'woke_timer';
      if (x.type?.startsWith('participant_')) return 'heard_event';
      const k = x.type ? HEARD_ACTION[x.type] : undefined;
      if (k) return k;
      // a start read from its first message (the node says `Started by` for a boot alone; the mock's children carry their message's kind)
      return x.lead.verb === 'Started by' ? 'was_started' : 'read_message';
    }
    case 'said': return 'asked_model';
    case 'called': return (x.tool ? TOOL_ACTION[x.tool] : undefined) ?? 'ran_tool';
    case 'asked': return x.to ? 'asked_actor' : 'asked_outside';
    case 'asked_person': return 'asked_person';
    case 'started': return x.workspace ? 'opened_workspace' : 'started_actor';
    case 'waited': return 'waited';
    case 'sent': return x.copy ? 'sent_copy' : x.type === 'terminate' ? 'closed_actor' : 'sent_message';
    case 'replied': return x.to ? 'reported_back' : 'replied';
    case 'noted': return x.from ? 'saw_turn' : 'noted';
    case 'remembered': return 'remembered';
    case 'bound': return 'bound';
    case 'changed': return 'updated_state';
    case 'crashed': return 'crashed';
    case 'parked': return 'parked';
    case 'refused': return x.type === 'inbox' ? 'refused' : 'was_refused';
    case 'bounced': return 'bounced';
    case 'withdrawn': return 'withdrew';
    case 'closed': return 'closed';
    case 'judged': return 'judged';
    default: return 'other';
  }
}

/* The summary: the node's sentence after its verb. */

/** A verb's last word that the summary keeps, since what follows reads wrong without it (`by front with the task …`, `to front: …`, `for dates to report back`). */
const KEPT_PREPOSITION = /\s(by|for|to)$/;

/**
 * What the action was about: the lead's parts as served, its verb left out
 * (the action says it) but for a closing preposition the parts lean on, the
 * punctuation that joined them to the verb (a colon, the model call's arrow) trimmed; then the rest clauses the
 * mechanics show, whole.
 */
export function summaryOf(x: Pick<Act, 'lead' | 'rest'>, mechanics = false): { lead: ActPart[]; rest: ActClause[] } {
  const parts = x.lead.parts.map((p) => ({ ...p }));
  const first = parts[0];
  if (first && first.k === 'text') {
    first.v = first.v.replace(/^[\s:,→]+/, '');
    if (first.v === '') parts.shift();
  }
  const kept = KEPT_PREPOSITION.exec(x.lead.verb)?.[1];
  return { lead: kept ? [{ k: 'text', v: `${kept} ` }, ...parts] : parts, rest: x.rest.filter((c) => mechanics || !c.mechanical) };
}

/** The summary in plain words (a title, the tests). */
export function summaryWords(x: Pick<Act, 'lead' | 'rest'>, mechanics = false): string {
  const s = summaryOf(x, mechanics);
  return [s.lead.map((p) => (p.k === 'quote' ? `“${p.v}”` : p.v)).join(''), ...s.rest.map(clauseWords)].filter(Boolean).join(' · ');
}

/* The outcome: how an act ended, where that is worth a mark. */

/**
 * An act's outcome, only where it is worth a mark: still held for a person,
 * still running or waiting on the one it asked, denied or timed out, failed,
 * refused, stopped, a judgement's verdict. An ordinary act has none (its
 * success is the row itself).
 */
export function actOutcomeOf(x: Pick<Act, 'kind' | 'needs' | 'answer' | 'error' | 'failure' | 'resultPreview' | 'durationMs' | 'passed'>): { tone: StatusTone; word: string } | undefined {
  if (x.needs) return { tone: 'warn', word: 'Waiting' };
  if (x.answer === 'denied') return { tone: 'bad', word: 'Denied' };
  if (x.answer === 'timed_out') return { tone: 'bad', word: 'Timed out' };
  switch (x.kind) {
    case 'crashed': return { tone: 'bad', word: 'Failed' };
    case 'parked': return { tone: 'warn', word: 'Stopped' };
    case 'refused': case 'bounced': return { tone: 'warn', word: 'Refused' };
    case 'judged': return x.passed === undefined ? undefined : x.passed ? { tone: 'ok', word: 'Passed' } : { tone: 'bad', word: 'Failed' };
    case 'called': case 'asked': case 'asked_person':
      if (x.error || x.failure) return { tone: 'bad', word: 'Failed' };
      if (x.resultPreview === undefined && x.answer === undefined && x.durationMs === undefined) return { tone: 'live', word: 'Running' };
      return undefined;
    default: return undefined;
  }
}

/** A clause in plain words, for a title and the tests: the verb, then its parts as they read. */
export function clauseWords(c: ActClause): string {
  const parts = c.parts.map((p) => (p.k === 'quote' ? `“${p.v}”` : p.v)).join('');
  if (!c.verb) return parts;
  return parts === '' ? c.verb : /^[(:,’']|^ /.test(parts) ? `${c.verb}${parts}` : `${c.verb} ${parts}`;
}

/** An act in plain words: its lead, then each rest clause the filter shows. */
export function actWords(a: Act, mechanics = false): string {
  return [a.lead, ...a.rest.filter((c) => mechanics || !c.mechanical)].map(clauseWords).join('; ');
}

/** An act is shown: not bookkeeping, or the mechanics are shown. */
export const shownAct = (a: Pick<Act, 'mechanical' | 'lead'>, mechanics: boolean) => mechanics || !(a.mechanical || a.lead.mechanical);

/**
 * The tree the page draws: the activities no loaded `started` act names, in
 * order, each child under the act that names it. `byId` holds every loaded
 * activity; `nested` the ids a started act names (drawn under it, not at the
 * top).
 */
export function treeOf(view: Pick<SessionActivityView, 'activities'>): { top: Activity[]; byId: Map<string, Activity>; nested: Set<string> } {
  const byId = new Map(view.activities.map((a) => [a.id, a]));
  const nested = new Set<string>();
  for (const a of view.activities) for (const x of a.acts) if (x.kind === 'started' && x.activity && byId.has(x.activity) && x.activity !== a.id) nested.add(x.activity);
  return { top: view.activities.filter((a) => !nested.has(a.id)), byId, nested };
}

/**
 * The session's count, from the view's `total` (the node's, the actor filter's
 * when filtered): `12 activities, 4 bookkeeping hidden` with the mechanics off,
 * `12 activities, 4 of them bookkeeping` with them on; `, 6 loaded` while
 * older pages remain unread.
 */
export function totalWords(total: SessionActivityView['total'], mechanics: boolean, loaded?: number): string {
  const n = (x: number) => x.toLocaleString('en-US');
  const all = `${n(total.activities)} ${total.activities === 1 ? 'activity' : 'activities'}`;
  const book = total.mechanical === 0 ? '' : mechanics ? `, ${n(total.mechanical)} of them bookkeeping` : `, ${n(total.mechanical)} bookkeeping hidden`;
  return `${all}${book}${loaded !== undefined ? `, ${n(loaded)} loaded` : ''}`;
}

/** Who may answer a hold (`needs.to`), in words: a participant by name, a role, the operators, anyone who may post to the actor. */
export function addresseeWords(to: CallAddressee, people: readonly ActivityPerson[]): string {
  if (to.participant) {
    const p = people.find((x) => x.id === to.participant);
    return p ? personName(p) : `participant ${to.participant}`;
  }
  if (to.role) return `role ${to.role}`;
  if (to.operators) return 'the operators';
  return 'anyone who may post to it';
}
