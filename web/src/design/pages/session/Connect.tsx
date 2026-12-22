/*
 * A connection's hold, wherever a session page shows a waiting call (the
 * Overview's needs me, the held call's drawer, the actor's needs me, the
 * Chat's held line): docs/console-handoff.md "Connections, N3".
 *
 * A tool call that needs a person's authorization at a provider waits as a
 * client hold (prompt `connect <name>`) carrying the connection and its
 * authorize link. The console never answers it: Connect opens the link in a
 * new tab (noopener), the provider sends the browser to the node's callback,
 * which stores the tokens and answers every call waiting on that holder's
 * connection itself. The link is valid ten minutes from the hold; past that,
 * Connect first asks the node for a fresh one (the connections module's
 * authorize, through @arbor/client, with the console's page as return_to).
 * No link on the hold (this reader may not answer it): no Connect. Decline
 * fails the call through the answer route with the reason, as Deny does.
 */
import { useState } from 'react';
import { Button, Text } from '../..';
import { Connect as ConnectIcon, X } from '../../icons';
import { useSource } from '../../data/source';
import { planeWrites } from '../../data/plane';
import { useAnswered } from '../../data/answered';
import { AnsweredNote } from './HeldVerbs';
import { alreadyWords, useSessionWrites, useWrite } from '../../data/sessionWrites';
import type { NeedsMeItem, VerbRoute } from '../../data/views';
import s from './Connect.module.css';

/** How long an authorize link is good for (the node's: ten minutes). */
export const LINK_TTL_MS = 10 * 60_000;

/** What a connection's hold carries, from a needs-me item or a Chat line. */
export interface ConnectionHold {
  /** The declared connection's name. */
  connection: string;
  /** The authorize link; none: this reader may not answer. */
  url?: string;
  /** When the call was held: the link's clock. */
  since?: string;
  /** Whose connection: the holder kind the authorize names. */
  holder?: 'participant' | 'partition' | 'app';
  callId?: string;
  /** The node says it is answered already (the need's `state`). */
  answered?: boolean;
  actor?: string;
  routes?: { answer: VerbRoute };
}

/** A needs-me item's hold, when it is a connection's. */
export function holdOf(item: NeedsMeItem): ConnectionHold | undefined {
  if (item.kind !== 'held' || !item.connection) return undefined;
  return { connection: item.connection, ...(item.url ? { url: item.url } : {}), since: item.since, ...(item.holder ? { holder: item.holder } : {}), callId: item.callId, ...(item.state === 'answered' ? { answered: true } : {}), actor: item.actor, routes: item.routes };
}

/** Whether the hold's link has lapsed at `now` (ten minutes after the hold); a hold with no time is taken as fresh. */
export function linkLapsed(hold: Pick<ConnectionHold, 'since'>, now: number): boolean {
  if (!hold.since) return false;
  const at = Date.parse(hold.since);
  return Number.isFinite(at) && now - at >= LINK_TTL_MS;
}

/** The words a timed-out connection hold reads (the node's own: domain.ConnectionTimedOut). */
export const connectionTimedOut = (name: string) => `timed out: the person did not connect ${name} in time`;

/** The hold in words, for the line beside the call: what it waits on. */
export const holdWords = (h: Pick<ConnectionHold, 'connection'>) => `waiting for a person to connect ${h.connection}`;

/** The console's page, absolute: where the node's callback sends the browser back. */
const here = () => (typeof window === 'undefined' ? '' : window.location.href);

/**
 * Connect ‹name›, and Decline beside it. Opens the hold's link in a new tab; a
 * link older than ten minutes is replaced by a fresh one first. The verbs show
 * only where the hold carries its link (the reader may answer it).
 */
export function ConnectVerbs({ app, session, hold, now, primary = false, size = 'sm' }: {
  app: string; session: string; hold: ConnectionHold; now: string; primary?: boolean; size?: 'sm' | 'md';
}) {
  const [source] = useSource();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const writes = useSessionWrites();
  const declining = useWrite();
  const answered = useAnswered(app, session, hold.callId ?? '') || hold.answered === true;
  if (!hold.url) return null;
  if (answered) return <AnsweredNote />;
  const connect = async () => {
    setError(undefined);
    let url = hold.url!;
    if (linkLapsed(hold, Date.parse(now))) {
      setBusy(true);
      try {
        const opts = { ...(hold.holder && hold.holder !== 'participant' ? { holder: hold.holder } : {}), session };
        url = (await planeWrites[source].authorize(app, hold.connection, here(), opts)).url;
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
        return;
      } finally {
        setBusy(false);
      }
    }
    window.open(url, '_blank', 'noopener');
  };
  // fails the call through call.answer ({error}), as whoever the console is
  const decline = () => {
    if (hold.callId) void declining.run(() => writes.answer(app, session, hold.callId!, { error: `declined: ${hold.connection} was not connected` }));
  };
  const label = `Connect ${hold.connection}`;
  return (
    <span className={s.verbs}>
      {primary
        ? <Button size={size} variant="primary" icon={ConnectIcon} disabled={busy} onClick={() => { void connect(); }}>{label}</Button>
        : <Button size={size} icon={ConnectIcon} disabled={busy} onClick={() => { void connect(); }}>{label}</Button>}
      <Button size={size} variant="tertiary" icon={X} disabled={declining.busy} onClick={decline}>Decline</Button>
      {declining.already && !error && <span className={s.error} role="status"><Text size="xs" tone="tertiary">{alreadyWords(declining.said, hold.connection)}</Text></span>}
      {(error ?? declining.error) && <span className={s.error} role="alert"><Text size="xs" tone="bad">{error ?? `Not declined: ${declining.error}`}</Text></span>}
    </span>
  );
}
