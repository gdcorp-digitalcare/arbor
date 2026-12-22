import { describe, expect, it } from 'vitest';

import { actor, agent, bundle, isWorkspaceDef, parseWorkspaceText, workspace, WORKSPACE_STATE_KEY } from '../src/index';
import { openArgsOf } from '../src/workspace';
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
