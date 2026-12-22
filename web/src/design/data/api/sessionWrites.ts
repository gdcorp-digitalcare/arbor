// The API source for a session's writes (data/sessionWrites.ts): participant
// routes, so through @arbor/client (infra/client.ts), as whoever the console
// is (the client speaks with the acting token while one is held); an
// invitation to a role is the operator's own client's.
import type { Answer, Answered, Posted } from '@arbor/client';
import { operator, sessionAs } from '../../../infra/client';
import type { Joiner } from '../sessionWrites';

export const post = (app: string, session: string, root: string, text: string): Promise<Posted> => sessionAs(app, session).send(text, { root });

export const answer = (app: string, session: string, callId: string, a: Answer, from?: string): Promise<Answered> => sessionAs(app, session).answer(callId, a, from ? { from } : {});

export async function join(app: string, session: string, role: string, who: Joiner, entered: 'self' | 'invite'): Promise<void> {
  if (entered === 'invite') {
    await operator.sessions.get(app, session).participants.join({ role, subject: who.subject, audience: who.audience, ...(who.name ? { name: who.name } : {}) });
    return;
  }
  await sessionAs(app, session).participants.join({ role, ...(who.name ? { name: who.name } : {}) });
}
