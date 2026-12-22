import { describe, expect, it } from 'vitest';

import { a2a, actor, agent, bundle, nextState, TASK_STATE_KEY, taskTransitions } from '../src/index';
import type { AgentDef, TaskState } from '../src/index';
import type { EffectKind, Host, HostOp } from '../src/runtime';
import type { Json, JsonObject } from '../src/index';

interface FakeOptions {
  id?: string;
  name?: string;
  state?: JsonObject;
  /** What the loop answers: its reply, and the state it leaves (merged over the agent's). */
  loop?: { reply: string | null; state?: JsonObject };
  /** What the artifacts module's write answers. */
  write?: Json;
}

function fakeHost(o: FakeOptions = {}) {
  const effects: { kind: EffectKind; payload: Json }[] = [];
  const calls: { op: HostOp; args: Json }[] = [];
  let state: JsonObject = o.state ?? {};
  const host: Host = {
    session: JSON.stringify({ id: 's1', params: {}, vars: {}, inputs: {}, labels: {} }),
    agent: JSON.stringify({ id: o.id ?? 'w.t1', urn: 'app:booking:1', name: o.name ?? 'booking', parentId: '', status: 'running', phase: '', state }),
    participants: JSON.stringify([{ id: 'p1', role: 'customer', present: true }]),
    effect(kind, payload) {
      const p = JSON.parse(payload) as Json;
      effects.push({ kind, payload: p });
      if (kind === 'setState') state = (p as { state: JsonObject }).state;
      if (kind === 'spawn') return JSON.stringify({ id: 'c1', name: 'c1' });
      return '{}';
    },
    async call(op, args) {
      calls.push({ op, args: JSON.parse(args) as Json });
      if (op === 'loop') {
        const l = o.loop ?? { reply: null };
        return JSON.stringify({ reply: l.reply, streamed: false, ran: true, state: { ...state, ...(l.state ?? {}) } });
      }
      if (op === 'loop.passes') return JSON.stringify({ passes: false });
      if (op === 'module.call') return JSON.stringify(o.write ?? { ref: 'report/r1@1', kind: 'report', name: 'r1', version: 1, mime: 'text/markdown' });
      return '{}';
    },
    log() {},
    journal() {},
  };
  return { host, effects, calls, state: () => state };
}

const at = '2026-11-07T12:00:00Z';
const msg = (seq: number, kind: string, payload: Json, speaker?: { participant: string; role: string }) => ({
  seq, id: `m${seq}`, kind, from: '', payload, deliverAt: at, createdAt: at, traceContext: '', ...(speaker ? { speaker } : {}),
});
const boot = () => msg(1, 'boot', {});
const post = (seq: number, text: string, messageId?: string) => msg(seq, 'user_msg', { text, ...(messageId ? { 'a2a.messageId': messageId } : {}) }, { participant: 'p1', role: 'customer' });
const cancel = (seq: number) => msg(seq, 'client_event', { subtype: 'cancel', task: 'w.t1' }, { participant: 'p1', role: 'customer' });
const terminate = (seq: number) => msg(seq, 'terminate', { reason: 'session_end' });

const statuses = (effects: { kind: EffectKind; payload: Json }[]) =>
  effects.filter((e) => e.kind === 'emit' && (e.payload as { kind: string }).kind === 'a2a.status').map((e) => ((e.payload as { payload: { state: string } }).payload.state));
const shown = (effects: { kind: EffectKind; payload: Json }[]) => {
  const all = effects.filter((e) => e.kind === 'show');
  return all.length ? (all[all.length - 1]!.payload as { key: string; value: { state: string; artifacts: unknown[]; message?: { parts: { text?: string }[] } } }) : undefined;
};
const reports = (effects: { kind: EffectKind; payload: Json }[]) =>
  effects.filter((e) => e.kind === 'send').map((e) => e.payload as { to: string; kind: string; payload: { task: string; state: string } });

const roles = { customer: { max: 1, principal: true } };
const concierge = actor('concierge', { state: { tasks: 0 } }).participants(['customer']).describe({ summary: 'Books travel' }).receive((ctx, batch) => {
  for (const m of batch) if (m.type === 'task_event') (ctx.state as { tasks: number }).tasks += 1;
});

describe('the task transitions', () => {
  it('moves only along the table, and throws a2a/illegal-transition otherwise', () => {
    expect(nextState(undefined, 'submitted')).toBe('submitted');
    const legal: [TaskState, TaskState][] = [['submitted', 'working'], ['working', 'input-required'], ['input-required', 'working'], ['working', 'completed'], ['input-required', 'completed'], ['submitted', 'failed'], ['input-required', 'failed'], ['submitted', 'rejected'], ['working', 'rejected'], ['input-required', 'canceled']];
    for (const [from, to] of legal) expect(nextState(from, to)).toBe(to);
    const illegal: [TaskState | undefined, TaskState][] = [[undefined, 'working'], ['submitted', 'completed'], ['submitted', 'input-required'], ['input-required', 'rejected'], ['completed', 'working'], ['canceled', 'failed'], ['failed', 'completed']];
    for (const [from, to] of illegal) expect(() => nextState(from, to)).toThrow(/a2a\/illegal-transition/);
    expect(taskTransitions.submitted).toEqual([]);
  });
});

describe('a2a()', () => {
  it('wires the context and the task: a singleton and a root by key, annotated, the same roles, a peer edge, the behavior in the manifest', () => {
    const booking = actor('booking', { state: {} }).a2aTask().receive(() => {});
    const desk = a2a({ context: concierge, task: booking, annotations: { 'a2a.provider': { organization: 'Example' } } });
    const m = bundle({ app: 'travel', roots: [...desk.roots], session: { roles, exposed: [...desk.exposed] } }).manifest();
    expect(m.agents['booking']!.instance).toBe('key');
    expect(m.agents['booking']!.participants).toEqual(['customer']);
    expect(m.agents['concierge']!.instance).toBeUndefined();
    expect(m.session!.exposed).toEqual([
      { root: 'concierge', annotations: { 'a2a.provider': { organization: 'Example' }, 'a2a.role': 'context', 'a2a.task': 'booking' } },
      { root: 'booking', annotations: { 'a2a.role': 'task' } },
    ]);
    expect(m.peers).toEqual([{ from: 'booking', to: 'concierge' }]);

    const smart = agent('smart', { instructions: 'Book it.' }).a2aTask({ onReply: 'tool' });
    const m2 = bundle({ app: 'travel', roots: [...a2a({ context: concierge, task: smart }).roots], session: { roles, exposed: [...a2a({ context: concierge, task: smart }).exposed] } }).manifest();
    expect(m2.agents['smart']!.modules['a2a-task']).toEqual({ on_reply: 'tool', context: 'concierge' });
    expect(m2.agents['smart']!.tool_params).toMatchObject({ complete_task: ['result'], request_input: ['question'] });
  });

  it('refuses what is not the composition', () => {
    const booking = actor('booking', { state: {} }).a2aTask().receive(() => {});
    expect(() => a2a({ context: concierge, task: actor('plain', {}).receive(() => {}) })).toThrow(/declares no task behavior/);
    expect(() => a2a({ context: actor('c', {}).instance('participant').receive(() => {}), task: booking })).toThrow(/singleton/);
    expect(() => a2a({ context: concierge, task: actor('b', {}).instance('role').a2aTask().receive(() => {}) })).toThrow(/instanced by a key/);
    expect(() => a2a({ context: concierge, task: actor('b', {}).participants(['other']).a2aTask().receive(() => {}) })).toThrow(/same roles/);
    expect(() => a2a({ context: concierge, task: booking, annotations: { 'a2a.role': 'x' } })).toThrow(/annotations/);
    expect(() => agent('x', {}).a2aTask({ onReply: 'maybe' as never })).toThrow(/onReply/);
    expect(() => agent('x', {}).a2aTask().a2aTask()).toThrow(/twice/);
  });
});

/** An actor task: asks once, then completes with what it was told. */
const askOnce = actor('booking', { state: { asked: false } }).a2aTask({
  onCancel: (ctx) => (ctx.state as { keep?: boolean }).keep !== true,
}).receive(async (ctx, batch) => {
  for (const m of batch) {
    if (m.type !== 'user_msg') continue;
    const text = (m.body as { text: string }).text;
    if (text.includes('forbidden')) return ctx.task.reject('not a task I take');
    if (!(ctx.state as { asked: boolean }).asked) {
      (ctx.state as { asked: boolean }).asked = true;
      ctx.task.needInput('Which date?');
    } else {
      await ctx.task.complete([{ kind: 'report', content: `Booked for ${text}` }]);
    }
  }
});
const travel = () => {
  const desk = a2a({ context: concierge, task: askOnce });
  return bundle({ app: 'travel', roots: [...desk.roots], session: { roles, exposed: [...desk.exposed] }, uses: { artifacts: { kinds: { report: {} } } } });
};

describe('the task behavior over an actor', () => {
  it('starts at the boot, works on a post, asks, completes with a stored artifact, and ends', async () => {
    const b = travel();
    let f = fakeHost();
    let act = b.activate<'actor'>('booking', f.host);
    let out = JSON.parse(await act.receive(JSON.stringify([boot(), post(2, 'Book me a flight', 'mid-1')]))) as { state: JsonObject };
    expect(statuses(f.effects)).toEqual(['submitted', 'working', 'input-required']);
    expect(shown(f.effects)).toMatchObject({ key: TASK_STATE_KEY, value: { state: 'input-required', message: { parts: [{ text: 'Which date?' }] } } });
    expect(reports(f.effects).map((r) => [r.to, r.kind, r.payload.state])).toEqual([['concierge', 'task_event', 'submitted'], ['concierge', 'task_event', 'working'], ['concierge', 'task_event', 'input-required']]);
    expect(f.effects.some((e) => e.kind === 'terminate')).toBe(false);

    // the retried send lands once; the answer completes
    f = fakeHost({ state: out.state });
    act = b.activate<'actor'>('booking', f.host);
    out = JSON.parse(await act.receive(JSON.stringify([post(3, 'Book me a flight', 'mid-1'), post(4, 'Friday', 'mid-2')]))) as { state: JsonObject };
    expect(statuses(f.effects)).toEqual(['working', 'completed']);
    // each move is the step's summary (the last wins: S8)
    expect(f.effects.filter((e) => e.kind === 'summary').map((e) => (e.payload as { text: string }).text)).toEqual(['task input-required → working', 'task working → completed']);
    const write = f.calls.find((c) => c.op === 'module.call');
    expect(write?.args).toMatchObject({ module: 'artifacts', method: 'write', args: { kind: 'report', content: 'Booked for Friday' } });
    expect(shown(f.effects)!.value).toMatchObject({ state: 'completed', artifacts: [{ kind: 'report', ref: 'report/r1@1', parts: [{ text: 'Booked for Friday', mediaType: 'text/markdown' }] }] });
    expect(f.effects.filter((e) => e.kind === 'emit' && (e.payload as { kind: string }).kind === 'a2a.artifact')).toHaveLength(1);
    expect(f.effects.filter((e) => e.kind === 'terminate')).toEqual([{ kind: 'terminate', payload: {} }]);
  });

  it('rejects in its first step, cancels on a cancel unless onCancel refuses, and fails when it ends first', async () => {
    const b = travel();
    let f = fakeHost();
    await b.activate<'actor'>('booking', f.host).receive(JSON.stringify([boot(), post(2, 'something forbidden')]));
    expect(statuses(f.effects)).toEqual(['submitted', 'working', 'rejected']);

    f = fakeHost();
    let out = JSON.parse(await b.activate<'actor'>('booking', f.host).receive(JSON.stringify([boot()]))) as { state: JsonObject };
    expect(statuses(f.effects)).toEqual(['submitted']);
    f = fakeHost({ state: out.state });
    await b.activate<'actor'>('booking', f.host).receive(JSON.stringify([cancel(2)]));
    expect(statuses(f.effects)).toEqual(['canceled']);

    f = fakeHost({ state: { ...out.state, keep: true } });
    out = JSON.parse(await b.activate<'actor'>('booking', f.host).receive(JSON.stringify([cancel(2)]))) as { state: JsonObject };
    expect(statuses(f.effects)).toEqual([]);
    expect(f.effects.some((e) => e.kind === 'emit' && (e.payload as { kind: string }).kind === 'a2a.cancel_refused')).toBe(true);

    f = fakeHost({ state: out.state });
    await b.activate<'actor'>('booking', f.host).receive(JSON.stringify([terminate(3)]));
    expect(statuses(f.effects)).toEqual(['failed']);
    expect(f.effects.some((e) => e.kind === 'terminate')).toBe(false);
  });
});

const agentApp = (task: AgentDef<any>) => {
  const desk = a2a({ context: concierge, task });
  return bundle({ app: 'travel', roots: [...desk.roots], session: { roles, exposed: [...desk.exposed] } });
};

describe('the task behavior over an agent', () => {
  it("onReply 'complete': the reply is the task's artifact, and the task completes", async () => {
    const b = agentApp(agent('booking', { instructions: 'Book.' }).a2aTask());
    const f = fakeHost({ loop: { reply: 'Booked.' } });
    const act = b.activate('booking', f.host);
    await act.receive(JSON.stringify([boot()]));
    await act.receive(JSON.stringify([post(2, 'Book it')]));
    expect(statuses(f.effects)).toEqual(['submitted', 'working', 'completed']);
    expect(shown(f.effects)!.value).toMatchObject({ state: 'completed', artifacts: [{ parts: [{ text: 'Booked.' }] }] });
    expect(f.effects.some((e) => e.kind === 'terminate')).toBe(true);
  });

  it("onReply 'input': the reply is a question; a held call aimed at the caller is one too", async () => {
    let b = agentApp(agent('booking', { instructions: 'Book.' }).a2aTask({ onReply: 'input' }));
    let f = fakeHost({ loop: { reply: 'Which day?' } });
    let act = b.activate('booking', f.host);
    await act.receive(JSON.stringify([boot(), post(2, 'Book it')]));
    expect(statuses(f.effects)).toEqual(['submitted', 'working', 'input-required']);
    expect(shown(f.effects)!.value.message).toEqual({ parts: [{ text: 'Which day?' }] });

    b = agentApp(agent('booking', { instructions: 'Book.' }).a2aTask());
    const held = { arbor: { held: { calls: [{ call_id: 'c1', tool: 'ask_date', reason: 'client', arguments: { why: 'the date' }, requested_at: at, expires_at: at }] } } };
    f = fakeHost({ loop: { reply: null, state: held } });
    act = b.activate('booking', f.host);
    await act.receive(JSON.stringify([boot(), post(2, 'Book it')]));
    expect(statuses(f.effects)).toEqual(['submitted', 'working', 'input-required']);
    expect(shown(f.effects)!.value.message).toMatchObject({ call: { callId: 'c1', tool: 'ask_date', reason: 'client' } });
  });

  it('a held call waiting on a connection the caller authorizes is auth-required, with its URL; the answer resumes it', async () => {
    const b = agentApp(agent('booking', { instructions: 'Book.' }).a2aTask());
    const held = { arbor: { held: { calls: [{ call_id: 'c1', tool: 'jira.search', reason: 'client', prompt: 'connect jira', to: { participant: 'p1' },
      connection: 'jira', url: 'https://auth.example/authorize?state=S1', requested_at: at, expires_at: at }] } } };
    const f = fakeHost({ loop: { reply: null, state: held } });
    const act = b.activate('booking', f.host);
    await act.receive(JSON.stringify([boot(), post(2, 'Find my issues')]));
    expect(statuses(f.effects)).toEqual(['submitted', 'working', 'auth-required']);
    expect(shown(f.effects)!.value.message).toEqual({
      parts: [{ text: 'connect jira' }, { url: 'https://auth.example/authorize?state=S1' }],
      call: { callId: 'c1', tool: 'jira.search', reason: 'client', connection: 'jira', url: 'https://auth.example/authorize?state=S1' },
    });
    // the callback answers the call: the task is working again
    await act.receive(JSON.stringify([msg(3, 'client_event', { subtype: 'call_answer', call_id: 'c1', kind: 'result', result: { connected: 'jira' }, by: 'service:connections' })]));
    expect(statuses(f.effects).slice(2, 4)).toEqual(['auth-required', 'working']);
    expect(nextState('auth-required', 'working')).toBe('working');
    expect(() => nextState('auth-required', 'input-required')).toThrow();

    // a connection the operators authorize (the app's) is not the caller's to answer
    const appHeld = { arbor: { held: { calls: [{ ...held.arbor.held.calls[0]!, to: { operators: true } }] } } };
    const g = fakeHost({ loop: { reply: null, state: appHeld } });
    const other = agentApp(agent('booking', { instructions: 'Book.' }).a2aTask()).activate('booking', g.host);
    await other.receive(JSON.stringify([boot(), post(2, 'Find my issues')]));
    // the task works on while the operators' call waits: a waiting turn never completes it
    expect(statuses(g.effects)).toEqual(['submitted', 'working']);
  });

  it("onReply 'tool': the model's tool decides; a reply with neither is asked again", async () => {
    const b = agentApp(agent('booking', { instructions: 'Book.' }).a2aTask({ onReply: 'tool' }));
    const f = fakeHost({ loop: { reply: 'Hmm.' } });
    const act = b.activate('booking', f.host);
    expect(JSON.parse(act.tools()).map((t: { name: string }) => t.name)).toEqual(['complete_task', 'request_input']);
    await act.receive(JSON.stringify([boot(), post(2, 'Book it')]));
    expect(statuses(f.effects)).toEqual(['submitted', 'working']);
    expect(f.effects.find((e) => e.kind === 'wake')?.payload).toMatchObject({ kind: 'a2a.nudge' });
  });

  it('a cancel alone runs no model, and the task is canceled', async () => {
    const b = agentApp(agent('booking', { instructions: 'Book.' }).a2aTask({ onReply: 'input' }));
    const f = fakeHost({ loop: { reply: 'Which day?' } });
    const act = b.activate('booking', f.host);
    await act.receive(JSON.stringify([boot(), post(2, 'Book it')]));
    const loops = f.calls.filter((c) => c.op === 'loop').length;
    const replies = () => f.effects.filter((e) => e.kind === 'emit' && (e.payload as { kind: string }).kind === 'reply').length;
    const before = replies();
    await act.receive(JSON.stringify([cancel(3)]));
    expect(f.calls.filter((c) => c.op === 'loop').length).toBe(loops);
    expect(statuses(f.effects).slice(-1)).toEqual(['canceled']);
    expect(replies()).toBe(before); // no reply for a turn the behavior answered
  });
});
