// A connection's hold as the views carry it, mapped (docs/console-handoff.md
// "Connections, N3"). The fixture, need-connection-hold.json, is hand-made in
// the handoff's shape: no app on the node declares a connection, so no node
// has sent one. It holds a needs-me item as its answerer reads it (with the
// link), the same as a reader who may not answer reads it (no link), and the
// Chat's held line with its call_waiting payload.
import { describe, expect, it } from 'vitest';
import fixture from '../__fixtures__/need-connection-hold.json';
import { holderOf, needOf } from '../words';
import { chatItemOf, holdOfPayload } from '../chat';
import type { WireNeed } from '../wire';
import type { WireChatItem } from '../journalWire';
import { holdOf, linkLapsed, connectionTimedOut, LINK_TTL_MS } from '../../../pages/session/Connect';

const answerer = fixture.answerer as unknown as WireNeed;
const reader = fixture.reader as unknown as WireNeed;
const chat = fixture.chat as unknown as WireChatItem;

describe('a connection hold on needs me', () => {
  it('carries the connection, its link and whose it is to the one who may answer', () => {
    const n = needOf(answerer);
    expect(n).toMatchObject({ kind: 'held', reason: 'client', prompt: 'connect atlassian', connection: 'atlassian', holder: 'participant', url: 'https://auth.atlassian.com/authorize?client_id=c1&state=s1', since: '2026-11-10T16:00:00Z' });
    expect(holdOf(n)).toEqual({ connection: 'atlassian', url: answerer.url, since: answerer.requested_at, holder: 'participant', callId: 'call_c0nn3c', actor: 'triage', routes: { answer: 'call.answer' } });
  });

  it('a reader who may not answer has no link: the hold, no Connect', () => {
    const n = needOf(reader);
    expect(n).toMatchObject({ connection: 'atlassian', holder: 'partition', mayAnswer: false });
    expect('url' in n).toBe(false);
    expect(holdOf(n)!.url).toBeUndefined();
  });

  it('an ordinary held call is no connection hold', () => {
    const { connection: _c, url: _u, ...plain } = answerer;
    const n = needOf({ ...plain, reason: 'approval' });
    expect(holdOf(n)).toBeUndefined();
    expect('connection' in n || 'holder' in n || 'url' in n).toBe(false);
  });

  it('whose connection, by the addressee: a participant\'s own, a role\'s partition, the operators\' app', () => {
    expect(holderOf({ participant: 'p1' })).toBe('participant');
    expect(holderOf({ role: 'agent' })).toBe('partition');
    expect(holderOf({ operators: true })).toBe('app');
    expect(holderOf(undefined)).toBe('participant');
  });

  it('the link lapses ten minutes after the hold', () => {
    const at = Date.parse('2026-11-10T16:00:00Z');
    expect(linkLapsed({ since: '2026-11-10T16:00:00Z' }, at + LINK_TTL_MS - 1)).toBe(false);
    expect(linkLapsed({ since: '2026-11-10T16:00:00Z' }, at + LINK_TTL_MS)).toBe(true);
    expect(linkLapsed({}, at + 10 * LINK_TTL_MS)).toBe(false);
  });

  it('a timed-out hold reads the node\'s words', () => {
    expect(connectionTimedOut('atlassian')).toBe('timed out: the person did not connect atlassian in time');
  });
});

describe('a connection hold on the Chat', () => {
  it('the held line carries its payload\'s connection, link, call and holder', () => {
    const it2 = chatItemOf(chat, new Map([['ag_triage', 'triage']]));
    expect(it2.hold).toEqual({ connection: 'atlassian', url: 'https://auth.atlassian.com/authorize?client_id=c1&state=s2', callId: 'call_c0nn3c', since: '2026-11-10T16:00:00Z', holder: 'app' });
    expect(it2.from).toBe('triage');
  });

  it('a payload with no connection is no hold', () => {
    expect(holdOfPayload({ call_id: 'c', tool: 't' })).toEqual({});
    expect(holdOfPayload(undefined)).toEqual({});
  });
});
