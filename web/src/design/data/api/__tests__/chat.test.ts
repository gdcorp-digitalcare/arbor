// view/chat's mapper (the Chat's board) against bodies a real node sent (the
// design-kit node, 2026-11-09): seed-echo (four messages, four replies) and
// seed-held-calls (a refund the front holds for the operators, a wake
// waiting), the latter brought to the fixed wire by hand (2026-11-10: the
// held item is the call_waiting row, its tool from the payload; the page
// holding the first step has no `next`), its hold having since timed out;
// and a synthetic coding session's newest page on K1's wire (its cursor a
// step, `next.before_step`; invented content).
import { describe, expect, it } from 'vitest';
import { admitWords, answerWords, chatItemOf, detailWords, sessionChatOf } from '../chat';
import type { WireSessionChat } from '../journalWire';
import echoJson from '../__fixtures__/view-chat-echo.json';
import heldJson from '../__fixtures__/view-chat-held.json';
import codingJson from '../__fixtures__/view-chat-coding.json';
import { defaultTiles } from '../../../pages/session/ChatWords';

const ECHO = echoJson as unknown as WireSessionChat;
const HELD = heldJson as unknown as WireSessionChat;

describe('view/chat on the board', () => {
  const v = sessionChatOf(ECHO);

  it('keeps the head and the step count; dev mode without act-as identities (the node lists none)', () => {
    expect(v.head).toMatchObject({ id: ECHO.head.id, app: 'seed-echo', state: 'idle' });
    expect(v.steps).toEqual({ count: 2 });
    expect(v.dev).toEqual({ on: true });
    expect(v.you).toEqual({ identity: 'richard', audience: 'employee' });
  });

  it('the exposed root by name, its lane and the route a post calls; the default board is its tile', () => {
    expect(v.roots).toEqual([{ name: 'front', kind: 'actor', instanced: false, lane: 1, refuses: [], post: 'roots.post' }]);
    expect(defaultTiles(v)).toEqual([{ kind: 'root', name: 'front' }]);
    expect(v.actors).toEqual([{ name: 'front', kind: 'actor', instanced: false, lane: 1, root: true }]);
  });

  it('the conversation in order: what the participant said, then the replies, each to its step, the speaker named by their subject', () => {
    const items = v.conversations[0]!.items;
    expect(items.map((i) => [i.what, i.from, i.to, i.step])).toEqual([
      ['said', null, 'front', 2], ['said', null, 'front', 2], ['said', null, 'front', 2], ['said', null, 'front', 2],
      ['reply', 'front', null, 2], ['reply', 'front', null, 2], ['reply', 'front', null, 2], ['reply', 'front', null, 2],
    ]);
    expect(items[0]).toMatchObject({ id: 'p1688', kind: 'user_msg', speaker: { participant: 'customer-dk', role: 'user' }, text: 'Do you have any books about gardening?' });
  });

  it('the participants with presence judged from their last activity, and no root the row does not name', () => {
    expect(v.participants).toEqual([{ id: 'p1', identity: 'customer-dk', audience: 'customer', role: 'user', joinedAt: ECHO.participants[0]!.joined_at, lastActiveAt: ECHO.participants[0]!.last_active_at, active: true }]);
    expect(v.participants[0]!.root).toBeUndefined();
  });

  it('leaves out the live tail of a running session (no follow), and says an ended one', () => {
    expect(v.tail).toBeUndefined();
    expect(sessionChatOf({ ...ECHO, head: { ...ECHO.head, state: 'closed' } }).tail).toBe('ended');
  });
});

describe('the held session\'s board', () => {
  const v = sessionChatOf(HELD);

  it('the roles with their admits in words, the join and the seats', () => {
    expect(v.roles).toEqual([
      { name: 'customer', admits: ['anonymous', 'customer', 'service'], join: 'self', max: 1 },
      { name: 'friend', admits: ['anonymous', 'customer'], join: 'self', max: 1 },
      { name: 'staff', admits: ['employee'], join: 'invite', max: 2 },
    ]);
  });

  it('the actor\'s stream: its inbox (the customer\'s messages, the timeout\'s wake) and outbox (the refund call, the hold as its call_waiting row, named for its tool)', () => {
    expect(v.streams.map((s) => s.actor)).toEqual(['front']);
    const [stream] = v.streams;
    expect(stream!.inbox.map((i) => [i.what, i.kind, i.from])).toEqual([['said', 'user_msg', null], ['said', 'user_msg', null], ['message', 'wake', 'front']]);
    expect(stream!.outbox.map((i) => [i.what, i.kind, i.tool])).toEqual([['call', 'function_call', 'refund'], ['held', 'call_waiting', 'refund']]);
    expect(stream!.outbox[1]).toMatchObject({ from: 'front', step: 3 });
    expect(stream!.outbox[0]!.payload).toEqual({ order: '8', amount: 250 });
    expect(stream!.outbox[0]!.text).toBeUndefined();
  });
});

describe('the words the mapper writes', () => {
  it('an admit with attributes, a quiet line\'s detail', () => {
    expect(admitWords('employee')).toBe('employee');
    expect(admitWords({ audience: 'employee', attrs: { team: 'billing' } })).toBe('employee with team=billing');
    expect(detailWords({ code: 'turn_crashed' })).toBe('turn crashed');
    expect(detailWords({ code: 'turn_crashed', reason: 'model returned no tool call' })).toBe('model returned no tool call');
    const failed = chatItemOf({ id: 'p9', pos: 9, at: HELD.as_of, what: 'failed', kind: 'turn_crashed', from_agent: HELD.actors[0]!.id, detail: { code: 'turn_crashed' } }, new Map([[HELD.actors[0]!.id, 'front']]));
    expect(failed).toEqual({ id: 'p9', at: HELD.as_of, what: 'failed', kind: 'turn_crashed', from: 'front', to: null, detail: 'turn crashed' });
  });
});

describe('who a line is by, and a held call\'s answer (the design-kit node, 2026-11-11)', () => {
  const names = new Map([['ag_front', 'front']]);
  const people = new Map([['p1', 'customer-dk']]);

  it('a reply is the actor\'s: the speaker the node stamps on it is who its turn ran for', () => {
    const reply = chatItemOf({ id: 'p59', pos: 59, at: HELD.as_of, what: 'reply', kind: 'reply', session_step: 12, from_agent: 'ag_front', speaker: { participant: 'p1', role: 'user' }, text: 'Would you like me to proceed?' }, names, people);
    expect(reply.speaker).toBeUndefined();
    expect(reply.from).toBe('front');
    const said = chatItemOf({ id: 'p37', pos: 37, at: HELD.as_of, what: 'said', kind: 'user_msg', to_agent: 'ag_front', speaker: { participant: 'p1', role: 'user' }, text: 'hi' }, names, people);
    expect(said.speaker).toEqual({ participant: 'customer-dk', role: 'user' });
    // a participant the view does not list keeps the id it was served with
    expect(chatItemOf({ id: 'p38', pos: 38, at: HELD.as_of, what: 'said', kind: 'user_msg', speaker: { participant: 'p9', role: 'user' } }, names, people).speaker?.participant).toBe('p9');
  });

  it('an answer to a held call is a sentence: who, how, which call', () => {
    const tools = new Map([['call_1', 'refund']]);
    const item = chatItemOf({ id: 'p78', pos: 78, at: HELD.as_of, what: 'message', kind: 'client_event', session_step: 4, to_agent: 'ag_front', payload: { subtype: 'call_answer', call_id: 'call_1', kind: 'approve', by: 'richard' } }, names, people, tools);
    expect(item.text).toBe('richard approved refund');
    expect(answerWords({ subtype: 'call_answer', call_id: 'call_1', kind: 'deny', by: 'richard', note: 'over the limit' }, tools)).toBe('richard denied refund: over the limit');
    expect(answerWords({ subtype: 'call_answer', call_id: 'call_2', kind: 'result', by: 'dev-ana', posted_by: 'richard' }, tools)).toBe('dev-ana answered the call (posted by richard)');
    expect(answerWords({ subtype: 'call_answer', call_id: 'call_1', kind: 'fail', note: 'declined in the console' }, tools)).toBe('someone failed refund: declined in the console');
    expect(answerWords({ subtype: 'typing' })).toBeUndefined();
    expect(answerWords('text')).toBeUndefined();
  });

  it('the board names a call\'s tool from the view\'s own lines: the held row and the call row', () => {
    const v = sessionChatOf(HELD);
    const held = v.streams[0]!.outbox.find((i) => i.what === 'held')!;
    const callId = (HELD.streams[0]!.outbox.find((i) => i.what === 'held')!.payload as { call_id: string }).call_id;
    const answered = sessionChatOf({ ...HELD, streams: [{ ...HELD.streams[0]!, inbox: [...HELD.streams[0]!.inbox, { id: 'p999', pos: 999, at: HELD.as_of, what: 'message', kind: 'client_event', payload: { subtype: 'call_answer', call_id: callId, kind: 'approve', by: 'richard' } }] }] });
    expect(answered.streams[0]!.inbox.at(-1)!.text).toBe(`richard approved ${held.tool}`);
  });
});

describe('view/chat on K1\'s wire: a page of steps', () => {
  const CODING = codingJson as unknown as WireSessionChat;

  it('its cursor is the step the older page ends before; the board reads the page as before', () => {
    expect(CODING.next).toEqual({ before_step: 8 });
    const v = sessionChatOf(CODING);
    expect(v.conversations[0]!.items.map((i) => [i.what, i.step])).toEqual([['reply', 9], ['reply', 13], ['held', 14]]);
    expect(v.roots.map((r) => r.name)).toEqual(['extender']);
  });
});
