import { describe, expect, it } from 'vitest';
import { agent, bundle } from '../src/index';
import { presentToAgent } from '../src/present';

// docs/2026-10-04-design-agent.md 3d: the kernel hands an agent the entry itself; its hooks read a delivery as
// they did before bindings (loop/present.go is the Go side of the same rule).
describe('presentToAgent', () => {
  const at = '2026-10-04T12:00:00Z';
  it('a listener delivery is a wiretap tap; a heard entry is what the source heard', () => {
    const tap = presentToAgent({ seq: 4, id: 'm', kind: 'reply', from: 'r', payload: { text: 'hi' }, deliverAt: at, via: { made: 'definition', entry: 'outbox', pos: 7, depth: 1, sourceUrn: 'app:table:1' } });
    expect(tap).toEqual({ seq: 4, id: 'm', kind: 'wiretap', from: 'r', deliverAt: at,
      payload: { source: 'r', source_urn: 'app:table:1', depth: 1, direction: 'out', kind: 'reply', pos: 7, payload: { text: 'hi' } } });
    const heard = presentToAgent({ seq: 5, id: 'm', kind: 'heard', from: 'r', payload: { type: 'user_msg', body: { text: 'I open the door' } }, deliverAt: at, via: { made: 'definition', entry: 'event', pos: 9 } });
    expect(heard.payload).toEqual({ source: 'r', source_urn: '', depth: 0, direction: 'in', kind: 'user_msg', pos: 9, payload: { text: 'I open the door' } });
  });
  it('a session fact is a client_event; a report and a plain message are as they are', () => {
    expect(presentToAgent({ seq: 1, id: 'm', kind: 'participant_joined', from: '', payload: { participant: 'p2' }, deliverAt: at, via: { made: 'definition', entry: 'event' } }))
      .toMatchObject({ kind: 'client_event', payload: { type: 'participant_joined', participant: 'p2' } });
    expect(presentToAgent({ seq: 1, id: 'm', kind: 'child_report', from: 'c', payload: { text: 'dug' }, deliverAt: at, via: { made: 'spawn', entry: 'outbox' } }))
      .toEqual({ seq: 1, id: 'm', kind: 'child_report', from: 'c', payload: { text: 'dug' }, deliverAt: at });
    expect(presentToAgent({ seq: 1, id: 'm', kind: 'user_msg', from: '', payload: { text: 'hi' }, deliverAt: at }).kind).toBe('user_msg');
  });
});

describe('heard', () => {
  it('declares the inbound kinds an agent emits as heard entries', () => {
    const table = agent('table', { instructions: 'narrate' }).heard(['user_msg']);
    const m = bundle({ app: 'tavern', roots: [table] , session: { exposed: [table] } }).manifest();
    expect(m.agents['table']!.modules?.['heard']).toEqual({ kinds: ['user_msg'] });
    expect(() => agent('x', { instructions: 'y' }).heard([])).toThrow(/at least one/);
  });
});
