// An interrupted call as the views carry it, mapped (docs/console-handoff.md
// "A call in flight at a crash"): an approval the runtime asks after a
// restart, marked `interrupted`. No served body carries one (no seeded app
// has a tool whose interrupted setting is ask, and testdata/views/ holds none),
// so each test takes a body a real node sent with a held approval and marks it
// as the handoff says: the needs-me item, and the Chat's held line by its
// call_waiting payload (domain.HeldCall.Interrupted).
import { describe, expect, it } from 'vitest';
import overview from '../__fixtures__/session-overview-held.json';
import chat from '../__fixtures__/view-chat-held.json';
import { needOf } from '../words';
import { chatItemOf } from '../chat';
import type { WireNeed } from '../wire';
import type { WireChatItem } from '../journalWire';
import { quietWords } from '../../../pages/session/ChatWords';

const held = (overview.needs_me as unknown as WireNeed[]).find((n) => n.kind === 'held' && n.reason === 'approval')!;

/** The served chat's held line (call_waiting), wherever the view nests it. */
function heldLine(): WireChatItem {
  const seen: unknown[] = [chat];
  while (seen.length > 0) {
    const x = seen.pop();
    if (x && typeof x === 'object') {
      if ((x as { kind?: unknown }).kind === 'call_waiting') return x as WireChatItem;
      seen.push(...Object.values(x));
    }
  }
  throw new Error('no held line in the fixture');
}

describe('an interrupted call on needs me', () => {
  it('carries interrupted with the runtime\'s prompt as its reason', () => {
    const prompt = 'refund was in flight when the node restarted, and whether it took effect is unknown. Run it again? Answer approved to run it again, denied to leave it, or give its result if it already completed.';
    const n = needOf({ ...held, interrupted: true, prompt });
    expect(n).toMatchObject({ kind: 'held', reason: 'approval', interrupted: true, prompt, callId: held.call_id, mayAnswer: true });
  });

  it('an ordinary approval is not interrupted: the key is absent, never false', () => {
    const n = needOf(held);
    expect(n.kind).toBe('held');
    expect('interrupted' in n).toBe(false);
    expect('interrupted' in needOf({ ...held, interrupted: false })).toBe(false);
  });

  it('only an approval is interrupted (the runtime asks it as one)', () => {
    expect('interrupted' in needOf({ ...held, reason: 'client', interrupted: true })).toBe(false);
  });
});

describe('an interrupted call on the Chat', () => {
  const line = heldLine();

  it('its held line is marked by its call_waiting payload\'s interrupted, and says the runtime asks', () => {
    const it2 = chatItemOf({ ...line, payload: { ...(line.payload as object), interrupted: true } }, new Map([[line.from_agent!, 'cashier']]));
    expect(it2).toMatchObject({ what: 'held', interrupted: true });
    expect(quietWords(it2)).toBe("interrupted by a restart: cashier's call to refund waits on a person to say whether to run it again");
  });

  it('an ordinary held line is not', () => {
    const it2 = chatItemOf(line, new Map([[line.from_agent!, 'cashier']]));
    expect('interrupted' in it2).toBe(false);
    expect(quietWords(it2)).toBe('waiting on approval: cashier asked to call refund');
  });
});
