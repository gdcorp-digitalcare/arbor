// The actor's page on its own view (view/topology/actors/{name}), one read,
// against bodies a real node sent (the design-kit node, 2026-11-09):
// seed-team's porto-climate (a researcher front spawned, reported and idle)
// and seed-held-calls' front (a refund held for the operators, a wake
// waiting), given the fields the node adds since the fix pass as it sends
// them for the same sessions now (2026-11-10: `names`, `correspondents`),
// the held one's tail brought to the fixed wire's held marks by hand.
import { describe, expect, it } from 'vitest';
import { crashWords, durationMs, sessionActorOf, stepCostsOf } from '../actor';
import type { WireSessionActorView } from '../journalWire';
import portoJson from '../__fixtures__/view-actor-porto.json';
import heldJson from '../__fixtures__/view-actor-held.json';

const PORTO = portoJson as unknown as WireSessionActorView;
const HELD = heldJson as unknown as WireSessionActorView;

describe('the actor\'s view on its page', () => {
  const v = sessionActorOf(PORTO);

  it('is the actor\'s row with its address, definition urn, the step that spawned it and its turns', () => {
    expect(v.actor).toMatchObject({ name: 'porto-climate', parent: 'front', state: 'Idle', inbox: 0, outbox: 1, steps: 2 });
    expect(v).toMatchObject({ id: PORTO.actor.id, definition: 'seed-team:researcher:0.1.0-dev.1', spawned: { step: 3, at: PORTO.spawned.at }, turns: { count: 1, failed: 0 } });
  });

  it('names what it is bound to by the view\'s own names: its parent and what the parent hears; the others unlaned (no tree order on the wire)', () => {
    expect(v.bindings).toEqual({ parent: { name: 'front', report: ['cap_reached', 'child_event', 'child_report'] }, children: [], edges: [] });
    expect(v.others).toEqual([{ name: 'front' }]);
  });

  it('who it sent to and heard from in the tail, by name, most messages first', () => {
    expect(v.correspondents).toEqual({ sentTo: [{ name: 'front', messages: 2 }], heardFrom: [{ name: 'front', messages: 1 }] });
    const { correspondents: _, ...participant } = PORTO;
    expect(sessionActorOf(participant).correspondents).toBeUndefined();
  });

  it('its money: its own spend after each step, no cap of its own, the session\'s money cap and mode', () => {
    expect(v.spend).toMatchObject({ series: [166, 166], caps: [], mode: 'normal', onExhausted: 'finish', session: { kind: 'money', limit: 100000, used: 566 } });
  });

  it('its claim, lifetime and state: the holder by node, a crash in words, the idle limit absent, the state at its last final step', () => {
    expect(v.claim).toEqual({ node: PORTO.claim!.holder, epoch: 1, open: true });
    expect(v.lifetime).toEqual({ retryWakes: 5, maxLifetimeAt: PORTO.lifetime.max_lifetime_at, crash: 'retried, up to 3 times' });
    expect(v.state).toEqual({ doc: PORTO.state!.document, step: 5, release: '0.1.0-dev.1' });
  });

  it('its outbox by kind, with no pending sends (the node lists none); its own ledger as the Ledger\'s rows and its costs', () => {
    expect(v.outbox).toEqual({ sent: 2, byKind: { child_report: 2 } });
    expect(v.ledger!.costs).toEqual([166, 0]);
    expect(v.ledger!.marks).toEqual([]);
    expect(v.ledger!.rows.map((r) => [r.step, r.kind])).toEqual([[4, 'consumed'], [5, 'replied']]);
    expect(v.ledger!.rows[0]!.consumed).toMatchObject([{ kind: 'boot', from: 'front', fromStep: 3 }]);
  });

  it('leaves out what the view does not carry: memory, a wake policy, the claim\'s since, an inbox due time', () => {
    expect(v.memory).toBeUndefined();
    expect(v.lifetime!.wake).toBeUndefined();
    expect(v.claim!.since).toBeUndefined();
    expect(v.inbox).toEqual({ waiting: [], refuses: [], refused: [] });
  });

  it('an id the names do not hold stands as itself', () => {
    expect(sessionActorOf({ ...PORTO, names: {} }).bindings.parent!.name).toBe(PORTO.bindings.parent!.id);
  });
});

describe('an actor waiting on a human', () => {
  const v = sessionActorOf(HELD);

  it('its held call is a needs-me item with the prompt, the arguments and who may answer', () => {
    expect(v.needs).toEqual([expect.objectContaining({ kind: 'held', actor: 'front', call: 'refund', args: { order: '8', amount: 250 }, prompt: 'a refund of $250 is over $100', to: 'the operators', mayAnswer: true })]);
    expect(v.actor).toMatchObject({ state: 'Waiting on a human', inbox: 1 });
  });

  it('its inbox\'s waiting message: the kind, the sender by name, the participant who spoke', () => {
    expect(v.inbox!.waiting).toEqual([{ seq: 1672, kind: 'wake', from: 'front', speaker: 'p1', at: HELD.inbox!.messages![0]!.at }]);
  });

  it('the hold is one warn mark on its core, at the step whose call is held, though the staging step carries the node\'s held mark too', () => {
    expect(HELD.ledger!.held).toBe(1);
    expect(HELD.ledger!.recent.filter((r) => r.marks.some((m) => m.kind === 'held')).map((r) => r.session_step)).toEqual([2, 3]);
    expect(v.ledger!.marks).toEqual([{ at: 2, tone: 'warn' }]);
    expect(v.ledger!.costs).toEqual([0, 106, 0]);
  });

  it('a non-ledger reader\'s view is refused for the spend and steps it lacks', () => {
    const { spend: _s, steps: _t, ...participant } = HELD;
    expect(() => sessionActorOf(participant as WireSessionActorView)).toThrow(/ledger reader/);
  });
});

describe('the words and numbers the mapper writes', () => {
  it('reads Go durations, and only them', () => {
    expect(durationMs('6h0m0s')).toBe(6 * 3_600_000);
    expect(durationMs('1m30s')).toBe(90_000);
    expect(durationMs('250ms')).toBe(250);
    expect(durationMs('soon')).toBeUndefined();
    expect(durationMs(undefined)).toBeUndefined();
  });

  it('says a crash policy, and a step\'s cost from the spend after it', () => {
    expect(crashWords({ ...PORTO.lifetime, on_crash: 'park' })).toBe('parked');
    expect(crashWords({ ...PORTO.lifetime, max_retries: 1 })).toBe('retried, up to 1 time');
    expect(stepCostsOf([10, 30, 30], 25)).toEqual([5, 20, 0]);
    expect(stepCostsOf([], 0)).toEqual([]);
  });
});
