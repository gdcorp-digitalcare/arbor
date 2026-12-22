import { describe, expect, it } from 'vitest';

import { bundle, relay, workspace, WORKSPACE_STATE_KEY, agent } from '../src/index';
import { workspaceSummary } from '../src/workspace';
import type { EffectKind, Host } from '../src/runtime';
import type { Json } from '../src/types';

// S8: the shipped behaviors label their own steps (ctx.summary, the step's arbor.summary note):
// from the facts they already record, never a file's content.

const at = '2026-11-10T09:00:00Z';
const summaries = (effects: { kind: EffectKind; payload: Json }[]) => effects.filter((e) => e.kind === 'summary').map((e) => (e.payload as { text: string }).text);

function host(state: Json, reply: (method: string) => Json) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const h: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: 'w1', urn: 'fixer:workspace:1', name: 'repo', parentId: 'a1', status: 'running', phase: '', state }),
    participants: '[]',
    effect(kind, payload) {
      effects.push({ kind, payload: JSON.parse(payload) as Json });
      return kind === 'replay' ? '{"found":false,"key":"k"}' : '{}';
    },
    async call(op, args) {
      if (op !== 'module.call') return '{}';
      return JSON.stringify(reply((JSON.parse(args) as { method: string }).method));
    },
    log() {},
    journal() {},
  };
  return { h, effects };
}

describe('the workspace summary', () => {
  it('says what an operation did from its fact', () => {
    expect(workspaceSummary('shell', { fact: { kind: 'coding.exec', body: { command: 'go test ./...', exit: 1, tail: 'FAIL' } } })).toBe('ran go test ./...: exit 1');
    expect(workspaceSummary('edit', { fact: { kind: 'coding.edit', body: { path: 'slug/slug.go', added: 3, removed: 1, diff: '+secret' } } })).toBe('edited slug/slug.go (+3 −1)');
    expect(workspaceSummary('write', { fact: { kind: 'coding.write', body: { path: 'a.go', added: 4, removed: 0, created: true } } })).toBe('wrote a.go (+4 −0)');
    expect(workspaceSummary('patch', { facts: [{ kind: 'coding.edit', body: { path: 'a.go', added: 1, removed: 2 } }, { kind: 'coding.edit', body: { path: 'b.go', added: 3, removed: 0 } }] })).toBe('patched 2 files (+4 −2)');
    expect(workspaceSummary('push', { fact: { kind: 'coding.push', body: { branch: 'arbor/s1/repo', repo: 'app', head: 'abcdef0123' } } })).toBe('pushed arbor/s1/repo to app');
    expect(workspaceSummary('commit', { fact: { kind: 'coding.commit', body: { hash: 'abcdef0123', message: 'fix the slug' } } })).toBe('committed abcdef0: fix the slug');
    expect(workspaceSummary('status', {})).toBe('status');
    expect(workspaceSummary('write', { error: { code: 'conflict.unread_overwrite', reason: 'read it first' } })).toBe('write refused: conflict.unread_overwrite');
  });

  it('says the diff is unavailable for a change resumed after a crash, never counts it did not measure', () => {
    const unavailable = 'diff unavailable (resumed after a crash)';
    expect(workspaceSummary('edit', { fact: { kind: 'coding.edit', body: { path: 'a.go', diff_unavailable: true } } })).toBe(`edited a.go (${unavailable})`);
    expect(workspaceSummary('write', { fact: { kind: 'coding.write', body: { path: 'a.go', diff_unavailable: true } } })).toBe(`wrote a.go (${unavailable})`);
    expect(workspaceSummary('edit', { fact: { kind: 'coding.edit', body: { path: 'a.go' } } })).toBe(`edited a.go (${unavailable})`);
    expect(workspaceSummary('patch', { facts: [{ kind: 'coding.edit', body: { path: 'a.go', diff_unavailable: true } }, { kind: 'coding.edit', body: { path: 'b.go', diff_unavailable: true } }] })).toBe(`patched 2 files (${unavailable})`);
    expect(workspaceSummary('patch', { facts: [{ kind: 'coding.edit', body: { path: 'a.go', added: 1, removed: 2 } }, { kind: 'coding.edit', body: { path: 'b.go', diff_unavailable: true } }] })).toBe('patched 2 files (+1 −2; diff unavailable for 1)');
    expect(workspaceSummary('edit', { fact: { kind: 'coding.edit', body: { path: 'a.go', added: 0, removed: 0 } } })).toBe('edited a.go (+0 −0)');
  });

  it('is the step\'s summary when the workspace performs an operation', async () => {
    const state = { [WORKSPACE_STATE_KEY]: { repo: 'app', branch: 'b', head: 'h0', dirty: false, processes: [], shown: {} } };
    const { h, effects } = host(state, (method) => (method === 'shell'
      ? { result: { text: 'FAIL' }, fact: { kind: 'coding.exec', body: { command: 'go test ./...', exit: 1 } }, state: {} }
      : { result: {}, state: {} }) as Json);
    const app = bundle({ app: 'fixer', roots: [agent('fixer', { instructions: 'x' }).subagents(workspace)], uses: { coding: {} } });
    await app.activate<'actor'>('workspace', h).receive(JSON.stringify([
      { seq: 1, id: 'm1', kind: 'shell', from: 'a1', payload: { command: 'go test ./...', call: { id: 'c1', agent: 'a1' } }, deliverAt: at, createdAt: at, traceContext: '' },
    ]));
    expect(summaries(effects)).toEqual(['ran go test ./...: exit 1']);
  });
});

describe('the relay summary', () => {
  it('says who it relayed each message to, the last winning', async () => {
    const lobby = relay('lobby', { roles: ['customer', 'employee'], messages: { text: {}, note: { for: { role: 'employee' } } } });
    const app = bundle({ app: 'relay', roots: [lobby], session: { roles: { customer: { max: 2, principal: true }, employee: { max: 3 } }, exposed: [lobby] } });
    const { h, effects } = host({}, () => ({}));
    const post = (seq: number, payload: Json) => ({ seq, id: `m${seq}`, kind: 'user_msg', from: '', payload, speaker: { participant: 'p1', role: 'customer' }, deliverAt: at, createdAt: at, traceContext: '' });
    await app.activate<'actor'>('lobby', h).receive(JSON.stringify([post(1, { kind: 'text', text: 'hi' }), post(2, { kind: 'note', text: 'vip' })]));
    expect(summaries(effects)).toEqual(['relayed text to everyone', 'relayed note to role employee']);
  });
});

describe('the bundle summary', () => {
  it('rides the manifest, one short line', () => {
    const desk = agent('desk', { instructions: 'x' });
    expect(bundle({ app: 'desk', summary: 'Books travel for the team.', roots: [desk], session: { exposed: [desk] } }).manifest().summary).toBe('Books travel for the team.');
    expect(bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } }).manifest().summary).toBeUndefined();
    expect(() => bundle({ app: 'desk', summary: 'two\nlines', roots: [desk], session: { exposed: [desk] } })).toThrow(/one line/);
    expect(() => bundle({ app: 'desk', summary: 'x'.repeat(161), roots: [desk], session: { exposed: [desk] } })).toThrow(/160/);
  });
});
