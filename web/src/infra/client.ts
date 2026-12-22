// The console's other door to the node: @arbor/client, for everything a
// participant does (docs/2026-10-10-design-application.md §9: the console moves onto
// the client, which is the proof that it is complete). Opening a session,
// reading it, its outbox and its follow, sending, answering a waiting call,
// the participants, a resource module's routes, who am I, redeeming an
// invite and what the node offers all go through it; the operator's routes
// (/v1/admin/…, the session listing, the journal: ledger, logs, costs,
// exchanges) stay on api.ts. ui/ui_test.go fails a participant route named
// anywhere in web/src, and this file is the only place that connects.
import { connect, type Arbor, type Session } from '@arbor/client';
import { API_BASE } from './api';
import { getToken, participantToken } from './token';

/**
 * A client of this node as `token` (none: anonymous; a function: read on
 * every request). `fetch` is for tests that answer as a node; the page's
 * own otherwise, looked up on each request so a test's stub is seen.
 */
export function clientAs(token?: string | (() => string), fetchFn?: typeof fetch): Arbor {
  return connect({ url: API_BASE, ...(token ? { token } : {}), ...(fetchFn ? { fetch: fetchFn } : {}) });
}

/**
 * The console's client: whoever this browser is to the node, read on every
 * request (infra/token.ts): on a development node the identity the operator
 * acts as, else the operator's own token (the browser's, in localStorage).
 */
export const arbor: Arbor = clientAs(participantToken);

/**
 * The operator's own client, whoever the console acts as: an invitation to a
 * role that only a grant holder may hand out is the operator's to make.
 */
export const operator: Arbor = clientAs(getToken);

/**
 * A client with no credential: redeeming an invite (POST /v1/auth/redeem,
 * the code is the only credential it wants), so the token this browser
 * already holds is never sent with someone else's code.
 */
export const anonymous = (): Arbor => clientAs();

/**
 * A handle on a session of `app` (its routes are under its app) as `token` (a
 * tile's seat: a participant's token or an anonymous creator's session token),
 * or as the operator when it is absent or empty. No request is made.
 */
/**
 * A handle on a session of `app` as the operator, whoever the console acts
 * as: the console's own pages (a session's views) are the operator's reads,
 * so acting as a participant changes who posts and answers, never what the
 * page may show.
 */
export const operatorSession = (app: string, id: string): Session => operator.sessions.get(app, id);

export const sessionAs = (app: string, id: string, token?: string): Session => (token ? arbor.sessions.get(app, id, { token }) : arbor.sessions.get(app, id));
