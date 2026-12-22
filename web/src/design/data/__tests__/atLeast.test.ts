// The viewer's own write (data/atLeast.ts): a write on the node whose answer
// carries a position is kept per session, and the next reads of that session's
// Ledger and Activity ask for a view at least that new (`at_least`) until a
// read's head reaches it. The reads' side is in follow.test.tsx.
import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('../api/sessionWrites', () => ({
  post: async () => ({ messageId: 'm1', seq: 7, to: 'front-1' }),
  answer: async () => ({ messageId: 'm2', seq: 9 }),
  join: async () => undefined,
}));

import { atLeastOf, forgetWrites, noteWrite, reached } from '../atLeast';
import { sessionWrites } from '../sessionWrites';

beforeEach(() => forgetWrites());

describe('the owed position', () => {
  it('the newest per session, until a read\'s head reaches it', () => {
    noteWrite('a', 's1', 12);
    noteWrite('a', 's1', 10);
    noteWrite('a', 's2', 3);
    expect([atLeastOf('a', 's1'), atLeastOf('a', 's2'), atLeastOf('b', 's1')]).toEqual([12, 3, undefined]);
    reached('a', 's1', 11);
    expect(atLeastOf('a', 's1')).toBe(12);
    reached('a', 's1', undefined);
    expect(atLeastOf('a', 's1')).toBe(12);
    reached('a', 's1', 12);
    expect(atLeastOf('a', 's1')).toBeUndefined();
    expect(atLeastOf('a', 's2')).toBe(3);
  });

  it('what is not a position is not kept', () => {
    for (const bad of [undefined, null, -1, 1.5, '4', Number.NaN]) noteWrite('a', 's', bad);
    expect(atLeastOf('a', 's')).toBeUndefined();
  });
});

describe('the writes on the node remember their position; the mock\'s do not', () => {
  it('a post\'s `seq` and an answer\'s `seq`', async () => {
    await sessionWrites.api.post('a', 's1', 'front', 'hello');
    expect(atLeastOf('a', 's1')).toBe(7);
    await sessionWrites.api.answer('a', 's1', 'call-1', { approved: true });
    expect(atLeastOf('a', 's1')).toBe(9);
    await sessionWrites.mock.post('a', 's9', 'front', 'hello').catch(() => undefined);
    expect(atLeastOf('a', 's9')).toBeUndefined();
  });
});
