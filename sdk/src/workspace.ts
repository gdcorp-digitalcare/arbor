// The workspace (docs/2026-11-09-design-coding-tools.md): a behavior the SDK ships over the actor, beside the relay
// and the A2A task. A workspace is a clone of a repository on the node, worked on by this actor: its
// state is the repository's (the branch, the head, whether the tree is dirty, the content it showed),
// its ledger the record of what was done to the files, its outbox the operations' facts.
//
//   import { workspace } from '@arbor/sdk';
//   const fixer = agent('fixer', { instructions: '...' }).subagents(workspace);
//   export default bundle({ app, roots: [fixer], uses: { coding: {} } });
//
// An agent that lists the workspace among its subagents spawns one per repository it works on,
// `ctx.spawn(workspace, { repo: '<alias>' | local: true, ref?, branch? }, { name })` (the model through
// its spawn tool), and gets one typed tool per operation, `ws_read`, `ws_edit`, ... `ws_push`, each with
// a `workspace` argument. The model composes no message: a tool's call stages the operation's message
// to the workspace and holds itself; this receive performs the operation through the coding module's
// method of the same name (a recorded call), emits its fact, and answers the call through the module. A plain actor sends the operation itself, `ctx.send(ws, 'commit', { message })`, and
// the answer arrives as a `coding.result` message; a participant posts to an exposed workspace
// (`{ kind: 'status' }`, or a text such as `commit fix the sum`) and reads the answer on the outbox.

import { defineActor } from './agent';
import type { ActorCtx, ActorDef, ActorMessage } from './actor';
import { effectKey } from './emit';
import type { Json, JsonObject } from './types';

/** The definition's name: what an agent's `.subagents()` lists and what `spawn` names. */
export const WORKSPACE = 'workspace';
/** The key of the actor's projection (and of its state) that holds the workspace (WorkspaceRecord). */
export const WORKSPACE_STATE_KEY = 'arbor.coding.workspace';
/** The message an actor gets back for an operation it sent without a held call. */
export const WORKSPACE_RESULT = 'coding.result';
/** The notice the coding module's watcher posts when the workspace's processes moved. */
export const WORKSPACE_NOTICE = 'coding.process';
/** The notice the coding module posts when a remote workspace's host is open or lost. */
export const WORKSPACE_HOST_NOTICE = 'coding.host';
/**
 * The most operations a workspace on a host keeps while its host is being made. A call that finds the queue
 * full is answered at once with a retryable refusal, so the queue stays small enough to live in the actor's
 * state: one more than a model needs to look around while the first call waits.
 */
export const MAX_QUEUED_OPERATIONS = 8;
/** The most the queued operations may weigh together (their JSON, in UTF-8 bytes). */
export const MAX_QUEUED_BYTES = 256 * 1024;
/** The refusal of an operation past the queue's bounds: the host is not ready and the queue has no room. */
export const QUEUE_FULL_CODE = 'unavailable.workspace_provisioning';
/**
 * The module's answer to an operation whose host it has started again after a stop, or built anew after a loss:
 * the operation was not run, the host is on its way, and its notice (the same one a host being made sends) says
 * when. The actor keeps the operation as it keeps any that arrives while its host is made.
 */
export const HOST_STARTING_CODE = 'unavailable.workspace_host.starting';
/** The resource module the workspace calls. */
const MODULE = 'coding';

/** The operations a workspace takes, each a message kind and a tool `ws_<op>`. */
export const workspaceOperations = ['read', 'write', 'edit', 'patch', 'list', 'outline', 'glob', 'grep', 'shell', 'process', 'browser', 'status', 'diff', 'log', 'commit', 'checkout', 'push'] as const;
export type WorkspaceOperation = (typeof workspaceOperations)[number];

/** A workspace's spawn input: a repository alias of the environment, or the dev node's local clone. */
export interface WorkspaceInput {
  repo?: string;
  local?: boolean;
  /** The ref to open at; default the alias's, else the remote's default branch. */
  ref?: string;
  /** The branch to work on; default `arbor/<session>/<name>`, the name the workspace was spawned with. */
  branch?: string;
}

/** What the workspace shows (the projection's `arbor.coding.workspace`). */
export interface WorkspaceRecord {
  repo?: string;
  local?: boolean;
  branch?: string;
  head?: string;
  dirty: boolean;
  /** The background processes: each one's id, command, state, ports, exit. */
  processes: Json[];
  /** Set when the workspace could not open: the reason. */
  error?: string;
  closed?: boolean;
  /** A workspace on a host only: provisioning, open or lost. */
  host?: HostPhase;
  /** How many operations wait for the host (shown only while some do). */
  waiting?: number;
}

/** Where a workspace's host is, as the actor knows it. */
export type HostPhase = 'provisioning' | 'open' | 'lost';

/** What the behavior keeps beside the shown record, in the actor's own state. */
interface WorkspaceBook extends WorkspaceRecord {
  /** The content hash this workspace showed, by path: the read-before-write rule. */
  shown: Record<string, string>;
  /** coding.checkpoint: 'turn' commits a dirty tree at the end of every turn. */
  checkpoint?: string;
  /** The generation of the host the last notice told of (a workspace on a host only). */
  host_generation?: number;
  /** Operations that arrived while the host was being made, in arrival order. */
  queued?: Asked[];
}

/** The asking call an operation message carries (the agent's tool call): no token, the module answers as its service. */
interface AskingCall {
  id: string;
  agent: string;
}

/** The coding module's reply to every method (module/coding Reply). */
interface Reply {
  result?: Json;
  error?: { code: string; reason: string };
  fact?: { kind: string; body: Json };
  /** More facts, after fact: an operation that changed several files (a patch) emits one per file. */
  facts?: { kind: string; body: Json }[];
  /** The asking call waits (a process wait): nothing is answered now. */
  held?: boolean;
  /** Held calls this reply answers (the watcher's notice). */
  answers?: { agent: string; call_id: string; result: Json }[];
  state: {
    repo?: string;
    local?: boolean;
    branch?: string;
    head?: string;
    dirty?: boolean;
    shown?: Record<string, string>;
    clear_shown?: boolean;
    checkpoint?: string;
    processes?: Json[];
  };
}

/** One operation as the receive found it in a message. */
interface Asked {
  op: WorkspaceOperation;
  args: JsonObject;
  call?: AskingCall;
  /** Who to answer when there is no call: an actor by a message, a participant on the outbox. */
  actor?: string;
  participant?: string;
  outside?: boolean;
}

function isObject(x: unknown): x is JsonObject {
  return typeof x === 'object' && x !== null && !Array.isArray(x);
}

function isOp(x: unknown): x is WorkspaceOperation {
  return typeof x === 'string' && (workspaceOperations as readonly string[]).includes(x);
}

/**
 * A participant's text as an operation: `status`, `log`, `diff [path]`, `commit <message>`, `checkout <ref>`, `push`,
 * `shell <command>` (or `$ <command>`; `$! <command>` confirms one the approval rules hold).
 */
export function parseWorkspaceText(text: string): { op: WorkspaceOperation; args: JsonObject } | undefined {
  const t = text.trim();
  if (t.startsWith('$!')) {
    const command = t.slice(2).trim();
    return command ? { op: 'shell', args: { command, confirm: true } } : undefined;
  }
  if (t.startsWith('$')) {
    const command = t.slice(1).trim();
    return command ? { op: 'shell', args: { command } } : undefined;
  }
  const [word, ...rest] = t.split(/\s+/);
  const op = (word ?? '').toLowerCase();
  const tail = t.slice((word ?? '').length).trim();
  switch (op) {
    case 'status':
    case 'push':
      return { op, args: {} };
    case 'log':
      return { op, args: rest[0] && /^\d+$/.test(rest[0]) ? { limit: Number(rest[0]) } : {} };
    case 'diff':
      return { op, args: tail ? { path: tail } : {} };
    case 'commit':
      return tail ? { op, args: { message: tail } } : undefined;
    case 'checkout':
      return tail ? { op, args: { ref: tail } } : undefined;
    case 'shell':
      return tail ? { op, args: { command: tail } } : undefined;
  }
  return undefined;
}

/** The operation a message asks for; undefined for any other message. */
export function askedOf(m: ActorMessage): Asked | undefined {
  if (m.via !== undefined) return undefined;
  if (m.type === 'user_msg' && m.sender.principal !== 'actor') {
    const p = isObject(m.body) ? m.body : {};
    let parsed: { op: WorkspaceOperation; args: JsonObject } | undefined;
    if (isOp(p['kind'])) {
      const args = Object.fromEntries(Object.entries(p).filter(([k]) => !['kind', 'speaker', 'posted_by', 'call'].includes(k)));
      parsed = { op: p['kind'], args };
    } else if (typeof p['text'] === 'string') {
      parsed = parseWorkspaceText(p['text']);
    }
    if (!parsed) return undefined;
    // the asker is the workspace's to say: a participant is the one the approval rules ask
    delete parsed.args['asker'];
    if (m.sender.principal === 'participant') parsed.args['asker'] = 'participant';
    // a participant reads the answer alone; an operator's post (from outside) is answered for everyone
    return m.sender.principal === 'participant' ? { ...parsed, participant: m.sender.participant ?? '' } : { ...parsed, outside: true };
  }
  if (!isOp(m.type) || m.sender.principal !== 'actor') return undefined;
  const body = isObject(m.body) ? { ...m.body } : {};
  const c = body['call'];
  delete body['call'];
  const asked: Asked = { op: m.type, args: body };
  if (isObject(c) && typeof c['id'] === 'string' && typeof c['agent'] === 'string') {
    asked.call = { id: c['id'], agent: c['agent'] };
  } else {
    asked.actor = m.from;
  }
  return asked;
}

/** A path as the book keys it: relative, `./` and duplicate slashes dropped. */
export function bookPath(p: unknown): string {
  if (typeof p !== 'string') return '';
  return p.replace(/\\/g, '/').replace(/\/+/g, '/').replace(/^(\.\/)+/, '').replace(/\/$/, '');
}

function book(ctx: ActorCtx): WorkspaceBook {
  const b = ctx.state[WORKSPACE_STATE_KEY];
  if (isObject(b)) return b as unknown as WorkspaceBook;
  return { dirty: false, processes: [], shown: {} };
}

function shownOf(b: WorkspaceBook): WorkspaceRecord {
  const out: WorkspaceRecord = { dirty: b.dirty, processes: b.processes ?? [] };
  if (b.repo !== undefined) out.repo = b.repo;
  if (b.local) out.local = true;
  if (b.branch !== undefined) out.branch = b.branch;
  if (b.head !== undefined) out.head = b.head;
  if (b.error !== undefined) out.error = b.error;
  if (b.closed) out.closed = true;
  if (b.host !== undefined) out.host = b.host;
  if (b.queued !== undefined && b.queued.length > 0) out.waiting = b.queued.length;
  return out;
}

function save(ctx: ActorCtx, b: WorkspaceBook): void {
  (ctx.state as JsonObject)[WORKSPACE_STATE_KEY] = b as unknown as Json;
  const effect = (ctx as unknown as { [effectKey]?: (kind: string, payload: Json) => Json })[effectKey];
  if (typeof effect === 'function') effect('show', { key: WORKSPACE_STATE_KEY, value: shownOf(b) as unknown as Json });
}

/** The book with a reply's state applied. */
function apply(b: WorkspaceBook, r: Reply): WorkspaceBook {
  const s = r.state ?? {};
  const next: WorkspaceBook = { ...b, shown: s.clear_shown ? {} : { ...(b.shown ?? {}) } };
  if (s.repo !== undefined && s.repo !== '') next.repo = s.repo;
  if (s.local) next.local = true;
  if (s.branch) next.branch = s.branch;
  if (s.head) next.head = s.head;
  if (s.dirty !== undefined) next.dirty = s.dirty;
  if (s.checkpoint !== undefined && s.checkpoint !== '') next.checkpoint = s.checkpoint;
  if (s.processes !== undefined) next.processes = s.processes;
  for (const [p, h] of Object.entries(s.shown ?? {})) next.shown[bookPath(p)] = h;
  return next;
}

/** A fact's body as an object (none: empty). */
function bodyOf(f: { body: Json } | undefined): JsonObject {
  return f && isObject(f.body) ? f.body : {};
}

function str(x: Json | undefined): string {
  return typeof x === 'string' ? x : '';
}

const DIFF_UNAVAILABLE = 'diff unavailable (resumed after a crash)';
const DIFF_NOT_GIVEN = 'the host cannot give the diff';

/** Whether a fact says the host could not give its diff (a workspace on a host), not that the change was resumed. */
function fromHost(b: JsonObject): boolean {
  return b['diff_why'] === 'remote';
}

/** Whether a fact carries counts that were measured (a change resumed after a crash may carry none). */
function measured(b: JsonObject): boolean {
  return b['diff_unavailable'] !== true && typeof b['added'] === 'number' && typeof b['removed'] === 'number';
}

/** A change's lines added and removed, or that the diff is unavailable: never counts nobody measured. */
function lines(b: JsonObject): string {
  if (measured(b)) return `(+${String(b['added'])} −${String(b['removed'])})`;
  if (!fromHost(b)) return `(${DIFF_UNAVAILABLE})`;
  // the host gave no diff: say so, with the counts the fact carries (the lines of a file it made whole)
  return typeof b['added'] === 'number' && typeof b['removed'] === 'number'
    ? `(+${String(b['added'])} −${String(b['removed'])}; ${DIFF_NOT_GIVEN})`
    : `(${DIFF_NOT_GIVEN})`;
}

/** What a close on a host says when the module's fact carries no words of its own: the module owns the sentence. */
const UNSAVED = 'the host was destroyed with the work on it';

/**
 * What an operation did, in one line, for the step's summary (`ctx.summary`): read off the reply's
 * facts (the command and its exit, a path and its lines added and removed, a branch), never a
 * file's content or a command's output.
 */
export function workspaceSummary(op: string, r: Pick<Reply, 'error' | 'fact' | 'facts'>): string {
  if (r.error) return `${op} refused: ${r.error.code}`;
  const facts = [...(r.fact ? [r.fact] : []), ...(r.facts ?? [])];
  const f = facts[0];
  const b = bodyOf(f);
  switch (f?.kind) {
    case 'coding.exec':
      return `ran ${str(b['command'])}: exit ${String(b['exit'] ?? '?')}${b['timed_out'] ? ' (timed out)' : ''}`;
    case 'coding.edit':
      if (facts.length > 1) {
        let added = 0;
        let removed = 0;
        let unmeasured = 0;
        let hostless = 0;
        for (const x of facts) {
          const xb = bodyOf(x);
          if (!measured(xb)) {
            unmeasured++;
            if (fromHost(xb)) hostless++;
            continue;
          }
          added += xb['added'] as number;
          removed += xb['removed'] as number;
        }
        const why = hostless === unmeasured ? DIFF_NOT_GIVEN : DIFF_UNAVAILABLE;
        if (unmeasured === facts.length) return `patched ${facts.length} files (${why})`;
        return `patched ${facts.length} files (+${added} −${removed}${unmeasured > 0 ? `; ${hostless === unmeasured ? `${DIFF_NOT_GIVEN} for` : 'diff unavailable for'} ${unmeasured}` : ''})`;
      }
      return `${op === 'patch' ? 'patched' : 'edited'} ${str(b['path'])} ${lines(b)}`;
    case 'coding.write':
      return `wrote ${str(b['path'])} ${lines(b)}`;
    case 'coding.read':
      return `read ${str(b['path'])}`;
    case 'coding.commit':
      return `committed ${str(b['hash']).slice(0, 7)}: ${str(b['message'])}`;
    case 'coding.checkout':
      return `checked out ${str(b['ref'])}`;
    case 'coding.push':
      return `pushed ${str(b['branch'])} to ${str(b['repo'])}`;
    case 'coding.open':
      return `opened ${b['local'] ? 'the local clone' : str(b['repo'])} on ${str(b['branch'])}`;
    case 'coding.checkpoint':
      return `checkpointed at ${str(b['head']).slice(0, 7)}`;
    case 'coding.close':
      return b['unsaved'] === true ? `closed the workspace: ${str(b['text']) || UNSAVED}` : 'closed the workspace';
  }
  return op;
}

/** One method of the coding module as a recorded call of the step: a resumed turn reads it back. */
async function method(ctx: ActorCtx, name: string, args: JsonObject): Promise<Reply> {
  return (await ctx.call(`${MODULE}.${name}`, () => ctx.use(MODULE).call(name, args))) as unknown as Reply;
}

function errorText(e: { code: string; reason: string }): string {
  return `${e.reason} (${e.code})`;
}

/**
 * The spawn input as the open's args. A spawn from code gives `{ repo | local, ref?, branch? }`; the model's
 * spawn tool gives its task, read as `<alias>`, `<alias>@<ref>` or `local`.
 */
export function openArgsOf(input: Json): JsonObject {
  const i = isObject(input) ? input : {};
  const out: JsonObject = {};
  for (const k of ['repo', 'local', 'ref', 'branch']) if (i[k] !== undefined) out[k] = i[k] as Json;
  if (out['repo'] === undefined && out['local'] === undefined && typeof i['task'] === 'string') {
    const task = i['task'].trim();
    if (task.toLowerCase() === 'local') out['local'] = true;
    else {
      const [repo, ref] = task.split('@', 2);
      if (repo) out['repo'] = repo.trim();
      if (ref) out['ref'] = ref.trim();
    }
  }
  return out;
}

async function open(ctx: ActorCtx, input: Json): Promise<void> {
  const b = book(ctx);
  // the module names the workspace by its actor's name among its siblings (its spawn's)
  const args: JsonObject = openArgsOf(input);
  const r = await method(ctx, 'open', args);
  ctx.summary(workspaceSummary('open', r));
  if (r.error) {
    save(ctx, { ...b, error: errorText(r.error) });
    ctx.log('warn', 'the workspace did not open', { code: r.error.code, reason: r.error.reason });
    return;
  }
  const next = apply({ ...b, error: undefined } as WorkspaceBook, r);
  delete next.error;
  // a workspace on a host opens before its host does: its operations wait for the notice
  if (isObject(r.result) && r.result['host'] === 'provisioning') next.host = 'provisioning';
  save(ctx, next);
  if (r.fact) ctx.emit(r.fact.kind, r.fact.body);
}

/** A string's length in UTF-8 bytes (the runtime may have no TextEncoder). */
function utf8Length(s: string): number {
  let n = 0;
  for (const ch of s) {
    const c = ch.codePointAt(0)!;
    n += c < 0x80 ? 1 : c < 0x800 ? 2 : c < 0x10000 ? 3 : 4;
  }
  return n;
}

/** An operation while the host is being made: kept in the actor's state, answered at the host's notice. */
async function queue(ctx: ActorCtx, b: WorkspaceBook, a: Asked): Promise<void> {
  const q = b.queued ?? [];
  const own = utf8Length(JSON.stringify(a));
  if (own > MAX_QUEUED_BYTES) {
    const error = {
      code: 'conflict.workspace_operation_too_large',
      reason: 'this operation is too large to wait for the workspace\'s host, which is still being made: send it after the workspace is open',
    };
    ctx.summary(`${a.op} refused: ${error.code}`);
    await answer(ctx, a, { error, state: {} });
    return;
  }
  const weight = q.reduce((n, x) => n + utf8Length(JSON.stringify(x)), own);
  if (q.length >= MAX_QUEUED_OPERATIONS || weight > MAX_QUEUED_BYTES) {
    const error = {
      code: QUEUE_FULL_CODE,
      reason: `the workspace's host is still being made and ${q.length} operations already wait for it: send this one again when the host is ready`,
    };
    ctx.summary(`${a.op} refused: ${error.code}`);
    await answer(ctx, a, { error, state: {} });
    return;
  }
  ctx.summary(`${a.op} waits for the workspace's host`);
  save(ctx, { ...b, queued: [...q, a] });
}

async function perform(ctx: ActorCtx, a: Asked): Promise<void> {
  const b = book(ctx);
  // a closed workspace is the module's to refuse, as it always was: nothing waits for a host that ended
  if (b.host === 'provisioning' && !b.closed) {
    await queue(ctx, b, a);
    return;
  }
  await run(ctx, a);
}

/** One operation through the module, answered. */
async function run(ctx: ActorCtx, a: Asked): Promise<void> {
  const b = book(ctx);
  const args: JsonObject = { ...a.args };
  if (b.head) args['at'] = b.head;
  if (a.op === 'write' || a.op === 'edit') {
    const p = bookPath(args['path']);
    const h = b.shown?.[p];
    if (h !== undefined) args['shown'] = h;
  }
  // a wait keeps the asking call in the module's row until its condition holds
  if (a.op === 'process' && a.call) args['call'] = a.call as unknown as Json;
  let r: Reply;
  if (b.error && !b.branch) {
    r = { error: { code: 'conflict.workspace_unopened', reason: `the workspace did not open: ${b.error}` }, state: {} };
  } else {
    r = await method(ctx, a.op, args);
  }
  if (r.error?.code === HOST_STARTING_CODE) {
    // the module began starting or building the host for this operation: it waits with the others for the notice
    await queue(ctx, { ...book(ctx), host: 'provisioning' }, a);
    return;
  }
  ctx.summary(workspaceSummary(a.op, r));
  if (!r.error) {
    save(ctx, apply(b, r));
    emitFacts(ctx, r);
  }
  if (!r.held) await answer(ctx, a, r);
  await answerHeld(ctx, r);
}

/** A reply's facts on the outbox: its fact, then each of its facts. */
function emitFacts(ctx: ActorCtx, r: Reply): void {
  if (r.fact) ctx.emit(r.fact.kind, r.fact.body);
  for (const f of r.facts ?? []) ctx.emit(f.kind, f.body);
}

/** The held calls a reply answers (a notice's), each through the module. */
async function answerHeld(ctx: ActorCtx, r: Reply): Promise<void> {
  for (const x of r.answers ?? []) {
    await method(ctx, 'answer', { agent: x.agent, call_id: x.call_id, result: x.result });
  }
}

/** The coding module's own notice (the coding service posts it): its processes moved. */
function isNotice(m: ActorMessage): boolean {
  return m.type === 'user_msg' && m.sender.principal === 'outside' && isObject(m.body) && m.body['kind'] === WORKSPACE_NOTICE;
}

/** The module's notice of a host: open or lost. */
function isHostNotice(m: ActorMessage): boolean {
  return m.type === 'user_msg' && m.sender.principal === 'outside' && isObject(m.body) && m.body['kind'] === WORKSPACE_HOST_NOTICE;
}

/** A notice of a kind this workspace does not know: the coding module's namespace, nothing it posts today. */
function isUnknownNotice(m: ActorMessage): boolean {
  if (m.type !== 'user_msg' || m.sender.principal !== 'outside' || !isObject(m.body)) return false;
  const k = m.body['kind'];
  return typeof k === 'string' && k.startsWith('coding.') && k !== WORKSPACE_NOTICE && k !== WORKSPACE_HOST_NOTICE && !isOp(k);
}

const hostRank: Record<string, number> = { provisioning: 0, open: 1, lost: 2 };

/**
 * The module's notice that the host is open or lost. A notice the book has already seen (the same state of
 * the same generation, or an older generation) changes nothing; the module's answer is the rest of the
 * judgement (it reads its row, so a notice the row has left is answered stale).
 */
async function hostNotice(ctx: ActorCtx, m: ActorMessage): Promise<void> {
  const body = isObject(m.body) ? m.body : {};
  const host = body['host'];
  const generation = typeof body['generation'] === 'number' ? body['generation'] : 0;
  const b = book(ctx);
  if (host !== 'open' && host !== 'lost') {
    ctx.log('warn', 'a host notice of a state this workspace does not know was ignored', { host: String(host) });
    return;
  }
  if (b.closed || !b.branch) return;
  if (generation < (b.host_generation ?? 0)) return;
  if (b.host !== undefined && generation === (b.host_generation ?? 0) && b.host_generation !== undefined && hostRank[host]! <= hostRank[b.host]!) return;
  const r = await method(ctx, 'host', { host, generation, notice: String(body['notice'] ?? '') });
  if (r.error) {
    // the module could not say what its host is: the calls that wait are told why, and the book stops waiting for the host
    ctx.log('warn', 'the host notice was refused', { code: r.error.code, reason: r.error.reason });
    const waiting = b.queued ?? [];
    // the module posts a notice once: the actor stops waiting for one, and its operations go to the module,
    // which judges them from its own row (refuses them as not ready, or runs them if the host is open)
    const rest = { ...b };
    delete rest.queued;
    delete rest.host;
    save(ctx, rest);
    for (const a of waiting) await answer(ctx, a, { error: r.error, state: {} });
    return;
  }
  const res = isObject(r.result) ? r.result : {};
  if (res['stale'] === true) return;
  const queued = b.queued ?? [];
  const next: WorkspaceBook = { ...apply(b, r), host, host_generation: generation };
  delete next.queued;
  save(ctx, next);
  if (host === 'open') {
    ctx.summary('the workspace\'s host is open');
    emitFacts(ctx, r);
    for (const a of queued) {
      if (a.call) {
        const k = await method(ctx, 'asked', { agent: a.call.agent, call_id: a.call.id });
        if (isObject(k.result) && k.result['asked'] === false) {
          ctx.log('info', 'a queued operation was dropped: its call is no longer waiting', { op: a.op, call: a.call.id });
          continue;
        }
      }
      await run(ctx, a);
    }
    return;
  }
  const refusal = isObject(res['refusal']) ? res['refusal'] : {};
  const error = {
    code: typeof refusal['code'] === 'string' ? refusal['code'] : 'unavailable.workspace_host',
    reason: typeof refusal['reason'] === 'string' ? refusal['reason'] : str(res['text']) || "the workspace's host was lost",
  };
  ctx.summary(`the workspace's host was lost; ${queued.length} queued operations refused`);
  for (const a of queued) await answer(ctx, a, { error, state: {} });
}

/** The watcher's notice: the module says what moved and which waits it answers (it reads its own rows, so a notice is only a nudge). */
async function notice(ctx: ActorCtx): Promise<void> {
  const b = book(ctx);
  if (!b.branch) return;
  const r = await method(ctx, 'process', b.head ? { action: 'notice', at: b.head } : { action: 'notice' });
  if (r.error) return;
  save(ctx, apply(b, r));
  if (r.fact) ctx.emit(r.fact.kind, r.fact.body);
  await answerHeld(ctx, r);
}

async function answer(ctx: ActorCtx, a: Asked, r: Reply): Promise<void> {
  const result = r.result ?? {};
  if (a.call) {
    const args: JsonObject = { agent: a.call.agent, call_id: a.call.id };
    if (r.error) args['error'] = errorText(r.error);
    else args['result'] = result;
    await method(ctx, 'answer', args);
    return;
  }
  const body: JsonObject = r.error ? { op: a.op, ok: false, error: r.error as unknown as Json } : { op: a.op, ok: true, result };
  if (a.actor) ctx.send(a.actor, WORKSPACE_RESULT, body);
  else if (a.participant) ctx.emit(WORKSPACE_RESULT, body, { for: { participant: a.participant } });
  else if (a.outside) ctx.emit(WORKSPACE_RESULT, body);
}

async function close(ctx: ActorCtx): Promise<void> {
  const b = book(ctx);
  if (b.closed) return;
  // an operation still waiting for a host that will not come is answered, not left to time out
  for (const a of b.queued ?? []) {
    await answer(ctx, a, { error: { code: 'conflict.workspace_closed', reason: 'the workspace was closed before its host was ready' }, state: {} });
  }
  const r = await method(ctx, 'close', b.head ? { reason: 'the workspace ended', at: b.head } : { reason: 'the workspace ended' });
  ctx.summary(workspaceSummary('close', r));
  const next = apply(b, r);
  next.closed = true;
  delete next.queued;
  delete next.host;
  save(ctx, next);
  if (isObject(r.result) && r.result['unsaved'] === true) ctx.log('warn', 'the workspace closed with its work unsaved', { text: str((r.fact?.body as JsonObject | undefined)?.['text']) || str(r.result['text']) || UNSAVED });
  if (r.fact) ctx.emit(r.fact.kind, r.fact.body);
}

/** The workspace's receive: the boot opens it, each operation is performed and answered, a terminate closes it. */
export async function workspaceReceive(ctx: ActorCtx, batch: ActorMessage[]): Promise<void> {
  let closing = false;
  for (const m of batch) {
    if (m.type === 'boot') {
      await open(ctx, m.body);
      continue;
    }
    if (m.type === 'terminate') {
      closing = true;
      continue;
    }
    if (isNotice(m)) {
      await notice(ctx);
      continue;
    }
    if (isHostNotice(m)) {
      await hostNotice(ctx, m);
      continue;
    }
    if (isUnknownNotice(m) && book(ctx).host !== undefined) {
      const body = isObject(m.body) ? m.body : {};
      ctx.log('warn', 'a notice of an unknown kind was ignored', { kind: str(body['kind']) });
      continue;
    }
    const a = askedOf(m);
    if (a) await perform(ctx, a);
  }
  if (closing) {
    await close(ctx);
    return;
  }
  // coding.checkpoint: turn (docs/2026-11-09-design-coding-tools.md §4): a turn that left the tree dirty ends committed
  const b = book(ctx);
  if (b.checkpoint === 'turn' && b.dirty && b.branch && !b.closed) {
    const r = await method(ctx, 'checkpoint', { reason: 'the end of a turn', ...(b.head ? { at: b.head } : {}) });
    ctx.summary(workspaceSummary('checkpoint', r));
    if (!r.error) {
      save(ctx, apply(b, r));
      if (r.fact) ctx.emit(r.fact.kind, r.fact.body);
    }
  }
}

/** The workspace definition: list it in an agent's `.subagents(workspace)`; declare `uses: { coding: {} }`. */
export const workspace: ActorDef<JsonObject, {}> = defineActor(WORKSPACE, {}, workspaceReceive) as ActorDef<JsonObject, {}>;

/** Whether a definition is the SDK's workspace. */
export function isWorkspaceDef(x: unknown): boolean {
  return typeof x === 'object' && x !== null && (x as { kind?: unknown }).kind === 'actor' && (x as { handler?: unknown }).handler === workspaceReceive;
}
