// Who this browser is to the node (GET /v1/me, through @arbor/client's me():
// a participant route, so never a literal here). On the API source it is the
// node's answer for the token the client speaks with (infra/token.ts), or for
// no token at all, which a local node signs in from loopback and any other
// node answers as the anonymous audience; on the mock source it is the kit's
// fixture. The bar's chip, the sign-in drawer and the refused pages read it.
//
// The mode (docs/2026-11-07-design-console-pages.md "Sign-in"): a deployment brings its own
// identity provider and its own sign-in, so the console's (the token drawer,
// /ui/join) is a development node's auxiliary. `me.dev` says which node this
// is; where the node refuses that read (a held token it no longer takes, or a
// deployment whose anonymous callers may not read /v1/me) the public
// GET /v1/capabilities says it (`capabilities.dev.enabled`, present on a
// development node alone). `dev` below is that answer, `unknown` only while
// neither read answers, when the drawer stays reachable from a refused page.
// The same public read names the deployment's sign-in page where its issuer
// has one (`auth.sign_in.url`): `signInUrl` below, which a refused page on a
// node that is not a development node links to.
//
// Acting as someone (a development node only): the operator picks an
// audience and a name or subject, the node mints that participant's token
// (POST /v1/dev/tokens, the operator's door: operators with admin:write, the
// operator's own token always), and the client speaks with it until "Back to
// operator". The minted token is held in memory by infra/token.ts alone; this
// module keeps who it is for, which the bar shows while it is held. The
// operator's door (the journal, the admin routes) stays the operator's: what
// changes is everything a participant does and reads.
import { useSyncExternalStore } from 'react';
import { useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import type { Me } from '@arbor/client';
import { arbor } from '../../infra/client';
import { api } from '../../infra/api';
import { setActingToken } from '../../infra/token';
import { ViewError } from '../data/errors';
import { useSource, type Source } from '../data/source';
import { environment } from '../story/shells/fixture';

/** The query key's head: invalidating everything re-reads it with the views. */
export const ME_KEY = 'console.me';
export const meKey = (source: Source) => [ME_KEY, source] as const;

/** The fixture's caller, as the node would say it: the mock is a development node's story, so its act-as controls are drawn. */
export const MOCK_ME: Me = { subject: environment.you.subject, audience: environment.you.audience, scopes: [...environment.you.scopes], dev: true, attributes: {} };

/** The scopes a development token carries (domain.DevTokenScopes): a participant's. */
export const DEV_TOKEN_SCOPES = ['sessions:create', 'sessions:read', 'sessions:write'] as const;

/** Who the console acts as, when it is not the operator. */
export interface Acting {
  subject: string;
  audience: string;
  /** The display name it was minted with, when one was given. */
  name?: string;
}

/** What acting as someone asks the node for (POST /v1/dev/tokens): an audience, and a subject or a name to make one of. */
export interface ActAs {
  audience: string;
  subject?: string;
  name?: string;
}

let acting: Acting | undefined;
const listeners = new Set<() => void>();
const subscribe = (l: () => void) => { listeners.add(l); return () => { listeners.delete(l); }; };
const getActing = () => acting;

/** Holds (or, with none, forgets) who the console acts as and the token it speaks with. */
function hold(who: Acting | undefined, token: string): void {
  acting = who;
  setActingToken(who ? token : '');
  for (const l of listeners) l();
}

/** Forgets the acting identity and its token at once (a sign-out, a new operator token, a test). */
export const forgetActing = () => hold(undefined, '');

/** Who the console acts as now; none: the operator. */
export const useActing = (): Acting | undefined => useSyncExternalStore(subscribe, getActing, getActing);

/** The subject the node makes of a name when none is given (domain.DevSubjectOf: `dev-` and the name's slug). */
export function devSubjectOf(name: string): string {
  const slug = name.trim().toLowerCase().replace(/[^a-z0-9._@-]+/g, '-').replace(/^-+|-+$/g, '');
  return slug ? `dev-${slug}` : '';
}

/** The body the node takes: the audience, and the subject or name only when given. */
export function mintBody(req: ActAs): Record<string, string> {
  const subject = req.subject?.trim();
  const name = req.name?.trim();
  return { audience: req.audience.trim(), ...(subject ? { subject } : {}), ...(name ? { name } : {}) };
}

/**
 * A participant's token for `req` (the operator's door, with the operator's
 * own token, whoever the console acts as now). On the mock source there is no
 * node to mint one: the identity is taken as asked and no token is held.
 */
export async function mint(source: Source, req: ActAs): Promise<{ who: Acting; token: string }> {
  const body = mintBody(req);
  const name = body['name'];
  if (source === 'mock') {
    const subject = body['subject'] ?? devSubjectOf(name ?? '');
    if (!body['audience'] || !subject) throw new ViewError({ code: 'req.invalid', reason: 'not a development token: an audience, and a subject or a name to make one of' });
    return { who: { subject, audience: body['audience'], ...(name ? { name } : {}) }, token: '' };
  }
  const r = await api<{ token: string; subject: string; audience: string }>('/v1/dev/tokens', { method: 'POST', body: JSON.stringify(body) });
  return { who: { subject: r.subject, audience: r.audience, ...(name ? { name } : {}) }, token: r.token };
}

/** Every read again, as whoever the console is now: the identity and the views. */
const readAgain = (qc: QueryClient) => qc.invalidateQueries();

/** Acting as someone and coming back, on the current source. */
export function useActAs() {
  const [source] = useSource();
  const qc = useQueryClient();
  const who = useActing();
  return {
    acting: who,
    /** Mints `req`'s token and acts as it; a refusal is thrown as the node's envelope (nothing changes). */
    assume: async (req: ActAs): Promise<Acting> => {
      const m = await mint(source, req);
      hold(m.who, m.token);
      await readAgain(qc);
      return m.who;
    },
    /** The operator again: the acting token is forgotten. */
    back: async (): Promise<void> => {
      hold(undefined, '');
      await readAgain(qc);
    },
  };
}

/** The mock's answer for an acting identity, as a development node would give it. */
const mockMeOf = (a: Acting): Me => ({ subject: a.subject, audience: a.audience, scopes: [...DEV_TOKEN_SCOPES], attributes: {}, dev: true, ...(a.name ? { name: a.name } : {}) });

/**
 * The node's mode as the console knows it: `on` (a development node, or the
 * console acts as someone, which only one allows), `off` (the node said it is
 * not), `unknown` (the node refused to say), `pending` (not read yet).
 */
export type DevMode = 'on' | 'off' | 'unknown' | 'pending';

export function devModeOf(q: { who?: Me; isError: boolean }, actingNow?: Acting, capsDev?: boolean): DevMode {
  if (actingNow) return 'on';
  if (q.who) return q.who.dev ? 'on' : 'off';
  if (!q.isError) return 'pending';
  // `me` refused: the public capabilities say which node this is, once read
  return capsDev === undefined ? 'unknown' : capsDev ? 'on' : 'off';
}

/** Whether the console's own sign-in (the token drawer) is offered: on a development node, or while the node will not say what it is. */
export const offersSignIn = (dev: DevMode) => dev === 'on' || dev === 'unknown';

/** The caller on the current source; never retried, nor asked again by a new reader (a refusal is an answer: not signed in). */
export function useMe() {
  const [source] = useSource();
  const who = useActing();
  const q = useQuery({
    queryKey: meKey(source),
    // no abort signal: a reader unmounted mid-read (StrictMode's second mount, a page left) must not cancel the one read every reader shares
    queryFn: source === 'mock' ? async () => (acting ? mockMeOf(acting) : MOCK_ME) : () => arbor.me(),
    retry: false,
    // a refusal is an answer: a page that mounts another reader of it (the drawer, a refused page) takes it as it is rather
    // than asking again, which would read as "not known yet" and unmount that reader (invalidating re-reads it)
    retryOnMount: false,
    staleTime: 15_000,
  });
  // a refusal after an answer (signed out, a token revoked) is the answer now: the query keeps its old data, the console does not
  const me = q.isError ? undefined : q.data;
  // read where `me` refused (the mode) and on a node that is not a development node (its sign-in page): the public route
  // answers whatever token is held
  const caps = useQuery({
    queryKey: [ME_KEY, source, 'capabilities'],
    queryFn: async () => {
      const c = await arbor.capabilities();
      return { dev: c.capabilities['dev']?.enabled === true, signInUrl: signInUrlOf(c.auth.sign_in?.url) };
    },
    enabled: source !== 'mock' && (q.isError || (me !== undefined && !me.dev)),
    retry: false,
    staleTime: 15_000,
  });
  return Object.assign(q, { source, who: me, acting: who, dev: devModeOf({ who: me, isError: q.isError }, who, caps.data?.dev), signInUrl: caps.data?.signInUrl });
}

/** The deployment's sign-in page as a link the console will draw: an http(s) address, or none. */
export function signInUrlOf(url: string | undefined): string | undefined {
  if (!url) return undefined;
  try {
    const u = new URL(url);
    return u.protocol === 'https:' || u.protocol === 'http:' ? u.href : undefined;
  } catch {
    return undefined;
  }
}

/** The name the bar shows: the caller's display name where the node has one (`me.name`), else the subject. */
export const nameOf = (me: Me): string => me.name || me.subject;

/** The bar's "you": the caller, or what stands in for one while it is read or when there is none. */
export function youOf(q: { who?: Me; isError: boolean }): { audience: string; subject?: string } {
  if (q.who) return { audience: q.who.audience, subject: nameOf(q.who) };
  if (q.isError) return { audience: 'not signed in' };
  return { audience: '…' };
}
