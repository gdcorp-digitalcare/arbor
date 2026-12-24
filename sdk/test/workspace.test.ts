import { describe, expect, it } from 'vitest';

import { actor, agent, bundle, isWorkspaceDef, parseWorkspaceText, workspace, WORKSPACE_STATE_KEY } from '../src/index';
import { openArgsOf, workspaceSummary } from '../src/workspace';
import type { EffectKind, Host, HostOp } from '../src/runtime';
import type { Json } from '../src/types';

interface ModuleCall {
  module: string;
  method: string;
  args: Json;
}

interface FakeOptions {
  state?: Json;
  /** The coding module's answer per method. */
  replies?: Record<string, (args: Json) => Json>;
  recorded?: { name: string; result: Json }[];
}

const at = '2026-11-09T09:00:00Z';

function fakeHost(o: FakeOptions = {}) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const module: ModuleCall[] = [];
  const records: Json[] = [];
  const recorded = [...(o.recorded ?? [])];
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'w1', urn: 'fixer:workspace:1', name: 'repo', parentId: 'a1', status: 'running', phase: '', state: o.state ?? {} }),
    participants: JSON.stringify([{ id: 'p1', role: 'user', present: true }]),
    effect(kind, payload) {
      const p = JSON.parse(payload) as Json;
      effects.push({ kind, payload: p });
      if (kind === 'replay') {
        const next = recorded.shift();
        return next ? JSON.stringify({ found: true, result: next.result }) : '{"found":false,"key":"k"}';
      }
      return '{}';
    },
    async call(op: HostOp, args: string) {
      const parsed = JSON.parse(args) as { module: string; method: string; args: Json };
      if (op === 'record') {
        records.push(parsed as unknown as Json);
        return '{}';
      }
      if (op === 'module.call') {
        module.push({ module: parsed.module, method: parsed.method, args: parsed.args });
        const fn = o.replies?.[parsed.method];
        return JSON.stringify(fn ? fn(parsed.args) : { state: {} });
      }
      return '{}';
    },
    log() {},
    journal() {},
  };
  return { host, effects, module, records };
}

const fixer = agent('fixer', { instructions: 'Fix the failing test.' }).subagents(workspace);
const app = () => bundle({ app: 'fixer', roots: [fixer], uses: { coding: {} } });
const msg = (seq: number, kind: string, payload: Json, from = 'a1', extra: Record<string, Json> = {}) => ({
  seq, id: `m${seq}`, kind, from, payload, deliverAt: at, createdAt: at, traceContext: '', ...extra,
});
const opened = { result: { text: 'open' }, fact: { kind: 'coding.open', body: { branch: 'arbor/s1/repo' } }, state: { repo: 'app', branch: 'arbor/s1/repo', head: 'h0', dirty: false } };

async function receive(o: FakeOptions, batch: unknown[]) {
  const h = fakeHost(o);
  const out = JSON.parse(await app().activate<'actor'>('workspace', h.host).receive(JSON.stringify(batch))) as { state: Record<string, Json> };
  return { ...h, out, book: out.state[WORKSPACE_STATE_KEY] as Record<string, Json> };
}

const shows = (effects: { kind: EffectKind; payload: Json }[]) => effects.filter((e) => e.kind === 'show').map((e) => e.payload);
const emits = (effects: { kind: EffectKind; payload: Json }[]) => effects.filter((e) => e.kind === 'emit').map((e) => e.payload);

describe('workspace', () => {
  it('is an actor the manifest flags, and needs the coding module', () => {
    expect(isWorkspaceDef(workspace)).toBe(true);
    expect(isWorkspaceDef(actor('workspace', { receive() {} }))).toBe(false);
    const m = app().manifest();
    expect(m.agents['workspace']).toMatchObject({ kind: 'actor', workspace: true });
    expect(m.agents['fixer']?.modules['subagents']).toEqual({ templates: [{ template: 'workspace' }] });
    expect(() => bundle({ app: 'fixer', roots: [fixer] })).toThrow(/uses: \{ coding: \{\} \}/);
  });

  it('opens at its boot through the module, keeps the state and shows it', async () => {
    const r = await receive({ replies: { open: () => opened } }, [msg(1, 'boot', { repo: 'app' })]);
    expect(r.module).toEqual([{ module: 'coding', method: 'open', args: { repo: 'app' } }]);
    expect(r.book).toMatchObject({ repo: 'app', branch: 'arbor/s1/repo', head: 'h0', dirty: false, shown: {} });
    expect(shows(r.effects).slice(-1)[0]).toEqual({ key: WORKSPACE_STATE_KEY, value: { repo: 'app', branch: 'arbor/s1/repo', head: 'h0', dirty: false, processes: [] } });
    expect(emits(r.effects)).toEqual([{ kind: 'coding.open', payload: { branch: 'arbor/s1/repo' } }]);
    expect(r.records).toHaveLength(1);
  });

  it('a refused open is shown, and every operation after it answers the reason', async () => {
    const replies = { open: () => ({ error: { code: 'not_found.coding_repo', reason: 'no alias nope' }, state: {} }) };
    const r = await receive({ replies }, [
      msg(1, 'boot', { repo: 'nope' }),
      msg(2, 'status', { call: { id: 'c1', agent: 'a1' } }),
    ]);
    expect(r.book['error']).toContain('no alias nope');
    const answer = r.module.find((c) => c.method === 'answer');
    expect(answer?.args).toMatchObject({ agent: 'a1', call_id: 'c1' });
    expect(answer?.args).not.toHaveProperty('token');
    expect((answer?.args as { error: string }).error).toContain('did not open');
    expect(r.module.map((c) => c.method)).toEqual(['open', 'answer']);
  });

  it('performs an asked operation and answers the held call through the module, with no token', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: { 'calc.go': 'sha256:old' } } };
    const replies = {
      edit: () => ({ result: { text: 'edited' }, fact: { kind: 'coding.edit', body: { path: 'calc.go', before: 'sha256:old', after: 'sha256:new' } }, state: { dirty: true, shown: { 'calc.go': 'sha256:new' } } }),
      answer: () => ({ result: { answered: true }, state: {} }),
    };
    const r = await receive({ state, replies }, [
      msg(1, 'edit', { path: './calc.go', old_string: 'a - b', new_string: 'a + b', call: { id: 'c1', agent: 'a1' } }),
    ]);
    expect(r.module[0]).toEqual({ module: 'coding', method: 'edit', args: { path: './calc.go', old_string: 'a - b', new_string: 'a + b', at: 'h0', shown: 'sha256:old' } });
    expect(r.module[1]).toEqual({ module: 'coding', method: 'answer', args: { agent: 'a1', call_id: 'c1', result: { text: 'edited' } } });
    expect(r.book).toMatchObject({ dirty: true, shown: { 'calc.go': 'sha256:new' } });
    expect(emits(r.effects)).toEqual([{ kind: 'coding.edit', payload: { path: 'calc.go', before: 'sha256:old', after: 'sha256:new' } }]);
  });

  it('a patch emits a fact per file it changed and keeps every file it wrote shown', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: {} } };
    const replies = {
      patch: () => ({
        result: { text: 'Success. Updated the following files:\nM a.go\nA b.go\n' },
        facts: [{ kind: 'coding.edit', body: { path: 'a.go', via: 'patch' } }, { kind: 'coding.edit', body: { path: 'b.go', via: 'patch' } }],
        state: { dirty: true, shown: { 'a.go': 'sha256:a', 'b.go': 'sha256:b' } },
      }),
      answer: () => ({ result: { answered: true }, state: {} }),
    };
    const r = await receive({ state, replies }, [msg(1, 'patch', { patch: '*** Begin Patch\n*** End Patch', call: { id: 'c1', agent: 'a1' } })]);
    expect(r.module[0]).toEqual({ module: 'coding', method: 'patch', args: { patch: '*** Begin Patch\n*** End Patch', at: 'h0' } });
    expect(r.book).toMatchObject({ dirty: true, shown: { 'a.go': 'sha256:a', 'b.go': 'sha256:b' } });
    expect(emits(r.effects)).toEqual([
      { kind: 'coding.edit', payload: { path: 'a.go', via: 'patch' } },
      { kind: 'coding.edit', payload: { path: 'b.go', via: 'patch' } },
    ]);
  });

  it('a refused operation answers the error and changes nothing', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: {} } };
    const replies = { write: () => ({ error: { code: 'conflict.unread_overwrite', reason: 'read it first' }, state: { dirty: true } }) };
    const r = await receive({ state, replies }, [msg(1, 'write', { path: 'a', content: 'x', call: { id: 'c1', agent: 'a1' } })]);
    expect(r.module[1]?.args).toMatchObject({ call_id: 'c1', error: 'read it first (conflict.unread_overwrite)' });
    expect(r.book['dirty']).toBe(false);
    expect(emits(r.effects)).toEqual([]);
  });

  it('answers a plain actor by a message, a participant on the outbox', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: true, processes: [], shown: {} } };
    const replies = { commit: () => ({ result: { text: 'committed', hash: 'h1' }, fact: { kind: 'coding.commit', body: { hash: 'h1' } }, state: { head: 'h1', dirty: false } }) };
    const r = await receive({ state, replies }, [msg(1, 'commit', { message: 'fix' }, 'a1')]);
    expect(r.effects.filter((e) => e.kind === 'send').map((e) => e.payload)).toEqual([{ to: 'a1', kind: 'coding.result', payload: { op: 'commit', ok: true, result: { text: 'committed', hash: 'h1' } } }]);
    expect(r.book).toMatchObject({ head: 'h1', dirty: false });

    const p = await receive({ state, replies }, [msg(1, 'user_msg', { text: 'commit fix the sum' }, '', { speaker: { participant: 'p1', role: 'user' } })]);
    expect(p.module[0]).toMatchObject({ method: 'commit', args: { message: 'fix the sum' } });
    expect(emits(p.effects).find((e) => (e as { kind: string }).kind === 'coding.result')).toEqual({ kind: 'coding.result', payload: { op: 'commit', ok: true, result: { text: 'committed', hash: 'h1' } }, for: 'p1' });
    const q = await receive({ state, replies: { status: () => ({ result: { text: 'clean' }, state: {} }) } }, [msg(1, 'user_msg', { kind: 'status' }, '', { speaker: { participant: 'p1', role: 'user' } })]);
    expect(q.module[0]?.method).toBe('status');
    // an operator's post from outside is answered for everyone
    const o = await receive({ state, replies: { log: () => ({ result: { text: 'h1 fix' }, state: {} }) } }, [msg(1, 'user_msg', { text: 'log' }, '')]);
    expect(emits(o.effects)).toEqual([{ kind: 'coding.result', payload: { op: 'log', ok: true, result: { text: 'h1 fix' } } }]);
  });

  it('a process wait the module holds answers nothing now; the module gets the asking call', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: {} } };
    const replies = { process: () => ({ held: true, result: { held: true, text: 'waiting' }, state: {} }) };
    const r = await receive({ state, replies }, [msg(1, 'process', { action: 'wait', id: 'p1', until: 'listening', call: { id: 'c1', agent: 'a1' } })]);
    expect(r.module).toEqual([{ module: 'coding', method: 'process', args: { action: 'wait', id: 'p1', until: 'listening', at: 'h0', call: { id: 'c1', agent: 'a1' } } }]);
  });

  it('the watcher\'s notice: the module\'s answers are answered, the processes shown, the fact emitted', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: {} } };
    const procs = [{ id: 'p1', command: 'npm run dev', state: 'running', ports: [5173] }];
    const replies = {
      process: () => ({
        answers: [{ agent: 'a1', call_id: 'c1', result: { port: 5173 } }],
        fact: { kind: 'coding.process', body: { processes: procs } },
        state: { processes: procs },
      }),
      answer: () => ({ result: { answered: true }, state: {} }),
    };
    const r = await receive({ state, replies }, [msg(1, 'user_msg', { kind: 'coding.process' }, '')]);
    expect(r.module.map((c) => [c.method, c.args])).toEqual([
      ['process', { action: 'notice', at: 'h0' }],
      ['answer', { agent: 'a1', call_id: 'c1', result: { port: 5173 } }],
    ]);
    expect(r.book['processes']).toEqual(procs);
    expect(shows(r.effects).slice(-1)[0]).toMatchObject({ value: { processes: procs } });
    expect(emits(r.effects)).toEqual([{ kind: 'coding.process', payload: { processes: procs } }]);

    // a participant cannot post a notice: it is no operation of theirs
    const p = await receive({ state, replies }, [msg(1, 'user_msg', { kind: 'coding.process' }, '', { speaker: { participant: 'p1', role: 'user' } })]);
    expect(p.module).toEqual([]);
  });

  it('a participant\'s command says so to the module, whatever the post claimed', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: {} } };
    const replies = { shell: () => ({ result: { text: 'ok' }, state: {} }) };
    const p = await receive({ state, replies }, [msg(1, 'user_msg', { text: '$ ls' }, '', { speaker: { participant: 'p1', role: 'user' } })]);
    expect(p.module[0]?.args).toMatchObject({ command: 'ls', asker: 'participant' });
    const o = await receive({ state, replies }, [msg(1, 'user_msg', { kind: 'shell', command: 'ls', asker: 'participant' }, '')]);
    expect(o.module[0]?.args).not.toHaveProperty('asker');
  });

  it('ignores what is no operation', async () => {
    const r = await receive({}, [msg(1, 'user_msg', { text: 'hello there' }, '', { speaker: { participant: 'p1', role: 'user' } }), msg(2, 'nonsense', {})]);
    expect(r.module).toEqual([]);
  });

  it('checkpoints a dirty tree at the end of a turn under coding.checkpoint: turn', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: { a: 'x' }, checkpoint: 'turn' } };
    const replies = {
      write: () => ({ result: { text: 'wrote' }, state: { dirty: true, shown: { a: 'y' } } }),
      answer: () => ({ result: {}, state: {} }),
      checkpoint: () => ({ result: { hash: 'h2' }, fact: { kind: 'coding.checkpoint', body: { hash: 'h2' } }, state: { head: 'h2', dirty: false } }),
    };
    const r = await receive({ state, replies }, [msg(1, 'write', { path: 'a', content: 'y', call: { id: 'c', agent: 'a1' } })]);
    expect(r.module.map((c) => c.method)).toEqual(['write', 'answer', 'checkpoint']);
    expect(r.book).toMatchObject({ head: 'h2', dirty: false });
  });

  it('closes at a terminate: the final checkpoint is the module\'s', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: true, processes: [], shown: {} } };
    const replies = { close: () => ({ result: { checkpoint: 'h3' }, fact: { kind: 'coding.close', body: { checkpoint: 'h3' } }, state: { head: 'h3', dirty: false } }) };
    const r = await receive({ state, replies }, [msg(1, 'terminate', {}, '')]);
    expect(r.module).toEqual([{ module: 'coding', method: 'close', args: { reason: 'the workspace ended', at: 'h0' } }]);
    expect(r.book).toMatchObject({ head: 'h3', dirty: false, closed: true });
  });

  it('a resumed turn reads its recorded calls back and calls nothing again', async () => {
    const r = await receive({ recorded: [{ name: 'coding.open', result: opened as unknown as Json }] }, [msg(1, 'boot', { repo: 'app' })]);
    expect(r.module).toEqual([]);
    expect(r.book).toMatchObject({ branch: 'arbor/s1/repo', head: 'h0' });
  });

  it('reads the model spawn tool\'s task as the repository', () => {
    expect(openArgsOf({ task: 'app' })).toEqual({ repo: 'app' });
    expect(openArgsOf({ task: ' app@v1.2 ', from: 'a1' })).toEqual({ repo: 'app', ref: 'v1.2' });
    expect(openArgsOf({ task: 'local' })).toEqual({ local: true });
    expect(openArgsOf({ repo: 'web', task: 'ignored' })).toEqual({ repo: 'web' });
    expect(openArgsOf(null)).toEqual({});
  });

  it('reads a participant\'s text as an operation', () => {
    expect(parseWorkspaceText('status')).toEqual({ op: 'status', args: {} });
    expect(parseWorkspaceText('  log 5')).toEqual({ op: 'log', args: { limit: 5 } });
    expect(parseWorkspaceText('diff src/a.go')).toEqual({ op: 'diff', args: { path: 'src/a.go' } });
    expect(parseWorkspaceText('commit fix the sum')).toEqual({ op: 'commit', args: { message: 'fix the sum' } });
    expect(parseWorkspaceText('checkout abc123')).toEqual({ op: 'checkout', args: { ref: 'abc123' } });
    expect(parseWorkspaceText('Push')).toEqual({ op: 'push', args: {} });
    expect(parseWorkspaceText('commit')).toBeUndefined();
    expect(parseWorkspaceText('run the tests')).toBeUndefined();
    expect(parseWorkspaceText('shell go test ./...')).toEqual({ op: 'shell', args: { command: 'go test ./...' } });
    expect(parseWorkspaceText('$ npm test -- --watch=false')).toEqual({ op: 'shell', args: { command: 'npm test -- --watch=false' } });
    expect(parseWorkspaceText('$')).toBeUndefined();
    expect(parseWorkspaceText('$! git push')).toEqual({ op: 'shell', args: { command: 'git push', confirm: true } });
    expect(parseWorkspaceText('shell')).toBeUndefined();
  });
});

describe('workspace on a host', () => {
  const provisioning = { result: { host: 'provisioning', text: 'being made' }, fact: { kind: 'coding.open', body: { host: 'provisioning' } }, state: { repo: 'app', branch: 'b' } };
  const base = { repo: 'app', branch: 'b', dirty: false, processes: [], shown: {}, host: 'provisioning' };
  const readyReply = { result: { text: 'open' }, fact: { kind: 'coding.open', body: { branch: 'b' } }, state: { head: 'h1', dirty: false } };
  const hostMsg = (seq: number, host: string, generation: number, notice = `n${seq}`) => msg(seq, 'user_msg', { kind: 'coding.host', host, generation, notice }, '');
  const read = (seq: number, id: string) => msg(seq, 'read', { path: 'a', call: { id, agent: 'a1' } });
  const replies = (extra: Record<string, (a: Json) => Json> = {}) => ({
    host: () => readyReply,
    asked: () => ({ result: { asked: true }, state: {} }),
    read: () => ({ result: { text: 'x' }, state: {} }),
    answer: () => ({ result: { answered: true }, state: {} }),
    ...extra,
  });
  const names = (r: { module: ModuleCall[] }) => r.module.map((c) => c.method);

  it('shows an open that is provisioning, and queues operations in its own state', async () => {
    const o = await receive({ replies: { open: () => provisioning as unknown as Json } }, [msg(1, 'boot', { repo: 'app' })]);
    expect(o.book).toMatchObject({ host: 'provisioning' });
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: base }, replies: replies() }, [read(1, 'c1'), read(2, 'c2')]);
    expect(names(r)).toEqual([]);
    expect((r.book['queued'] as unknown[]).length).toBe(2);
  });

  it('answers the queue in arrival order at the ready notice, each to its own call', async () => {
    const queued: Json[] = [{ op: 'read', args: { path: 'a' }, call: { id: 'c1', agent: 'a1' } }, { op: 'read', args: { path: 'b' }, call: { id: 'c2', agent: 'a2' } }];
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, queued } }, replies: replies() }, [hostMsg(1, 'open', 1)]);
    expect(names(r)).toEqual(['host', 'asked', 'read', 'answer', 'asked', 'read', 'answer']);
    const answers = r.module.filter((c) => c.method === 'answer').map((c) => c.args);
    expect(answers).toMatchObject([{ agent: 'a1', call_id: 'c1' }, { agent: 'a2', call_id: 'c2' }]);
    expect(r.module.filter((c) => c.method === 'read')[0]?.args).toMatchObject({ path: 'a', at: 'h1' });
    expect(r.book).toMatchObject({ host: 'open', host_generation: 1, head: 'h1' });
    expect(r.book).not.toHaveProperty('queued');
  });

  it('refuses the queue with the module\'s refusal when the host is lost', async () => {
    const queued: Json[] = [{ op: 'read', args: { x: 1 }, call: { id: 'c1', agent: 'a1' } }];
    const lost = () => ({ result: { host: 'lost', text: 'lost', refusal: { code: 'unavailable.workspace_host', reason: 'the workspace\'s host was lost: gone', retryable: false } }, state: {} });
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, queued } }, replies: replies({ host: lost }) }, [hostMsg(1, 'lost', 1)]);
    expect(names(r)).toEqual(['host', 'answer']);
    expect(r.module[1]?.args).toMatchObject({ call_id: 'c1', error: "the workspace's host was lost: gone (unavailable.workspace_host)" });
    expect(r.book).toMatchObject({ host: 'lost' });
    expect(r.book).not.toHaveProperty('queued');
  });

  it('changes nothing for a duplicate notice or one of an older generation', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { ...base, host: 'open', host_generation: 2 } };
    for (const m of [hostMsg(1, 'open', 2), hostMsg(2, 'open', 1), hostMsg(3, 'lost', 1)]) {
      const r = await receive({ state, replies: replies() }, [m]);
      expect(r.module).toEqual([]);
    }
  });

  it('takes the module\'s word that a notice is stale', async () => {
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: base }, replies: replies({ host: () => ({ result: { stale: true }, state: {} }) }) }, [hostMsg(1, 'open', 1)]);
    expect(r.book).toMatchObject({ host: 'provisioning' });
  });

  it('drops a queued operation whose call is no longer waiting', async () => {
    const queued: Json[] = [{ op: 'write', args: { path: 'a' }, call: { id: 'c1', agent: 'a1' } }, { op: 'read', args: { x: 1 }, call: { id: 'c2', agent: 'a1' } }];
    const asked = (a: Json) => ({ result: { asked: (a as { call_id: string }).call_id !== 'c1' }, state: {} });
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, queued } }, replies: replies({ asked }) }, [hostMsg(1, 'open', 1)]);
    expect(names(r)).toEqual(['host', 'asked', 'asked', 'read', 'answer']);
  });

  it('refuses the newest past the cap, readably and retryably', async () => {
    const queued: Json[] = Array.from({ length: 8 }, (_, i) => ({ op: 'read', args: { x: 1 }, call: { id: `c${i}`, agent: 'a1' } }));
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, queued } }, replies: replies() }, [read(1, 'late')]);
    expect(names(r)).toEqual(['answer']);
    expect(r.module[0]?.args).toMatchObject({ call_id: 'late' });
    expect(String((r.module[0]?.args as { error: string }).error)).toContain('unavailable.workspace_provisioning');
    expect((r.book['queued'] as unknown[]).length).toBe(8);
  });

  it('keeps an operation the module answers with "the host is starting", and runs it at the notice of the host started again', async () => {
    const starting = () => ({ error: { code: 'unavailable.workspace_host.starting', reason: 'the workspace\'s host is being started again: the operation waits for it' }, state: {} });
    const open = { [WORKSPACE_STATE_KEY]: { ...base, host: 'open', host_generation: 1 } };
    const r = await receive({ state: open, replies: replies({ read: starting }) }, [read(1, 'c1')]);
    expect(names(r)).toEqual(['read']);
    expect(r.book).toMatchObject({ host: 'provisioning', host_generation: 1 });
    expect((r.book['queued'] as unknown[]).length).toBe(1);
    // the same notice of the same generation, now that it is open again: accepted, and the operation runs
    const n = await receive({ state: { [WORKSPACE_STATE_KEY]: r.book as unknown as Json }, replies: replies() }, [hostMsg(2, 'open', 1)]);
    expect(names(n)).toEqual(['host', 'asked', 'read', 'answer']);
    expect(n.book).toMatchObject({ host: 'open', host_generation: 1 });
    expect(n.book).not.toHaveProperty('queued');
  });

  it('keeps an operation on a host that was lost until the notice of the host built again, of the next generation', async () => {
    const starting = () => ({ error: { code: 'unavailable.workspace_host.starting', reason: 'being built again' }, state: {} });
    const lost = { [WORKSPACE_STATE_KEY]: { ...base, host: 'lost', host_generation: 1 } };
    const r = await receive({ state: lost, replies: replies({ read: starting }) }, [read(1, 'c1')]);
    expect(r.book).toMatchObject({ host: 'provisioning', host_generation: 1 });
    const n = await receive({ state: { [WORKSPACE_STATE_KEY]: r.book as unknown as Json }, replies: replies() }, [hostMsg(2, 'open', 2)]);
    expect(names(n)).toEqual(['host', 'asked', 'read', 'answer']);
    expect(n.book).toMatchObject({ host: 'open', host_generation: 2 });
  });

  it('a queued operation that finds the host starting again is kept again, and the queue stays in order', async () => {
    const starting = () => ({ error: { code: 'unavailable.workspace_host.starting', reason: 'being started again' }, state: {} });
    const queued: Json[] = [{ op: 'read', args: { path: 'a' }, call: { id: 'c1', agent: 'a1' } }, { op: 'read', args: { path: 'b' }, call: { id: 'c2', agent: 'a1' } }];
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, queued } }, replies: replies({ read: starting }) }, [hostMsg(1, 'open', 1)]);
    expect(r.book).toMatchObject({ host: 'provisioning' });
    expect((r.book['queued'] as Array<{ call: { id: string } }>).map((q) => q.call.id)).toEqual(['c1', 'c2']);
    expect(names(r).filter((n) => n === 'answer')).toEqual([]);
  });

  it('a local workspace queues nothing and keeps no host fields', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: {} } };
    const r = await receive({ state, replies: replies() }, [read(1, 'c1')]);
    expect(names(r)).toEqual(['read', 'answer']);
    expect(r.book).not.toHaveProperty('host');
    expect(r.book).not.toHaveProperty('queued');
  });

  it('ignores a notice of an unknown kind, with a note', async () => {
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: base }, replies: replies() }, [msg(1, 'user_msg', { kind: 'coding.unheard' }, '')]);
    expect(r.module).toEqual([]);
  });

  it('answers a queue a close finds', async () => {
    const queued: Json[] = [{ op: 'read', args: { x: 1 }, call: { id: 'c1', agent: 'a1' } }];
    const close = () => ({ result: { unsaved: true }, fact: { kind: 'coding.close', body: { unsaved: true } }, state: {} });
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, queued } }, replies: replies({ close }) }, [msg(1, 'terminate', {}, '')]);
    expect(names(r)).toEqual(['answer', 'close']);
  });

  it('says a close on a host was unsaved, and a host that gave no diff, in words', async () => {
    expect(workspaceSummary('close', { fact: { kind: 'coding.close', body: { unsaved: true, text: 'the host was destroyed; what was not pushed is lost' } } })).toContain('what was not pushed is lost');
    const w = (body: Json) => workspaceSummary('write', { fact: { kind: 'coding.write', body } });
    expect(w({ path: 'a', diff_unavailable: true, diff_why: 'remote' })).toBe('wrote a (the host cannot give the diff)');
    expect(w({ path: 'a', added: 3, removed: 0, diff_unavailable: true, diff_why: 'remote' })).toBe('wrote a (+3 −0; the host cannot give the diff)');
    expect(w({ path: 'a', diff_unavailable: true })).toContain('resumed after a crash');
    const patch = workspaceSummary('patch', { facts: [{ kind: 'coding.edit', body: { diff_unavailable: true, diff_why: 'remote' } }, { kind: 'coding.edit', body: { diff_unavailable: true, diff_why: 'remote' } }] });
    expect(patch).toBe('patched 2 files (the host cannot give the diff)');
  });

  it('an operation sent to a closed workspace is not queued, and a close clears the host state', async () => {
    const queued: Json[] = [{ op: 'read', args: { x: 1 }, call: { id: 'c1', agent: 'a1' } }];
    const closeR = () => ({ result: {}, fact: { kind: 'coding.close', body: {} }, state: {} });
    const c = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, queued } }, replies: replies({ close: closeR }) }, [msg(1, 'terminate', {}, '')]);
    expect(c.book).toMatchObject({ closed: true });
    expect(c.book).not.toHaveProperty('host');
    expect(c.book).not.toHaveProperty('queued');
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, closed: true } }, replies: replies() }, [read(1, 'late')]);
    expect(names(r)).toEqual(['read', 'answer']);
  });

  it('counts the queue in UTF-8 bytes and refuses an operation too large ever to wait, not retryably', async () => {
    const big = 'é'.repeat(140 * 1024); // 280 KiB in UTF-8, 140 K units
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: base }, replies: replies() }, [msg(1, 'write', { path: 'a', content: big, call: { id: 'c', agent: 'a1' } })]);
    expect(names(r)).toEqual(['answer']);
    const err = String((r.module[0]?.args as { error: string }).error);
    expect(err).toContain('too large');
    expect(err).not.toContain('send this one again');
    expect(r.book).not.toHaveProperty('queued');
  });

  it('refuses the queue readably when the module refuses the notice, and drops its host state so later operations go to the module', async () => {
    const queued: Json[] = [{ op: 'read', args: { x: 1 }, call: { id: 'c1', agent: 'a1' } }];
    const bad = () => ({ error: { code: 'internal.store', reason: 'the row could not be read' }, state: {} });
    const r = await receive({ state: { [WORKSPACE_STATE_KEY]: { ...base, queued } }, replies: replies({ host: bad }) }, [hostMsg(1, 'open', 1)]);
    expect(names(r)).toEqual(['host', 'answer']);
    expect(String((r.module[1]?.args as { error: string }).error)).toContain('the row could not be read');
    expect(r.book).not.toHaveProperty('host');
    expect(r.book).not.toHaveProperty('queued');
    // the module posts the notice once: a later operation is the module's to judge from its own row
    const later = await receive({ state: { [WORKSPACE_STATE_KEY]: r.book as unknown as Json }, replies: replies() }, [read(2, 'c3')]);
    expect(names(later)).toEqual(['read', 'answer']);
  });

  it('takes the host from a notice when the open did not say provisioning', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', dirty: false, processes: [], shown: {} } };
    const r = await receive({ state, replies: replies() }, [hostMsg(1, 'open', 2)]);
    expect(r.book).toMatchObject({ host: 'open', host_generation: 2 });
  });

  it('an unknown coding kind on a local workspace falls through as before', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', dirty: false, processes: [], shown: {} } };
    const r = await receive({ state, replies: replies() }, [msg(1, 'user_msg', { kind: 'coding.unheard', text: 'status' }, '')]);
    expect(names(r)).toEqual(['status']);
  });
});
