// The mock source for a session's writes (data/sessionWrites.ts): there is no
// node to call, so each logs the route it stands for and answers as the node
// would; the mock's views do not change.
import type { Answer, Answered, Posted } from '@arbor/client';
import type { Joiner } from '../sessionWrites';

const log = (route: string, args: Record<string, unknown>) => console.info(`[console] mock → ${route}`, args);
let seq = 0;

export async function post(app: string, session: string, root: string, text: string): Promise<Posted> {
  log('roots.post', { app, session, root, text });
  seq += 1;
  return { messageId: `mock-msg-${seq}`, seq, to: root };
}

export async function answer(app: string, session: string, callId: string, a: Answer, from?: string): Promise<Answered> {
  log('call.answer', { app, session, call_id: callId, ...(from ? { agent: from } : {}), ...a });
  seq += 1;
  return { messageId: `mock-msg-${seq}`, seq };
}

export async function join(app: string, session: string, role: string, who: Joiner, entered: 'self' | 'invite'): Promise<void> {
  log('participants.join', { app, session, role, entered, subject: who.subject, audience: who.audience });
}
