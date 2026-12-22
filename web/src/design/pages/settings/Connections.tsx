/*
 * The signed-in person's connections of an app, on the app's Settings
 * (docs/console-handoff.md "Connections, N2"; docs/2026-11-10-design-connections.md §4):
 * a ruled list, a row a declared connection with its provider, whether it is
 * connected (or expired), the scopes it holds as a code list, when it was obtained
 * and when it expires. Never a token: the wire has none.
 *
 * Verbs on the row (the row-verb exception, docs/2026-11-07-design-console-pages.md §2):
 * Connect (a fresh authorize link, opened in a new tab with noopener; the
 * node's callback sends the browser back here) and Revoke, asked first. The
 * list is read again when the window regains focus, which is how the console
 * learns the callback stored the tokens.
 */
import { useEffect, useState } from 'react';
import { Button, CodeList, Status, Text, Time, type StatusTone } from '../..';
import { Connect, Revoke } from '../../icons';
import { useView } from '../../data/useView';
import { useSource } from '../../data/source';
import { connectionsLoaders, planeWrites } from '../../data/plane';
import { connectionState, type Connection, type ConnectionsView } from '../../data/planeViews';
// a section's own read: its pending state is a quiet line, not the page's loading status (the page has one)
import { ViewFailed } from '../../console/ViewState';
import { Confirmed, PlaneSection, refusalOf, useRefresh } from './common';
import s from './Plane.module.css';

const KEY = (app: string) => ['plane.connections', app] as const;

export function AppConnections({ app, asOf }: { app: string; asOf: string }) {
  const q = useView(KEY(app), connectionsLoaders(app));
  const { refetch } = q;
  // the callback 302s back to this page: the window regains focus, the status is read again
  useEffect(() => {
    const again = () => { void refetch(); };
    window.addEventListener('focus', again);
    return () => window.removeEventListener('focus', again);
  }, [refetch]);
  return (
    <PlaneSection id="settings-connections" title="Connections" count={q.data ? q.data.connections.length : undefined} note={<Text size="sm" tone="tertiary">yours: the providers {app} acts on your behalf with</Text>}>
      {q.isPending ? <Text size="sm" tone="tertiary">reading your connections…</Text> : q.isError ? <ViewFailed what="Your connections" error={q.error} source={q.source} /> : <ConnectionsList view={q.data} asOf={asOf} />}
    </PlaneSection>
  );
}

const STATE: Record<ReturnType<typeof connectionState>, { tone: StatusTone; word: string }> = {
  connected: { tone: 'ok', word: 'Connected' },
  expired: { tone: 'warn', word: 'Expired' },
  'not connected': { tone: 'neutral', word: 'Not connected' },
};

export function ConnectionsList({ view, asOf }: { view: ConnectionsView; asOf: string }) {
  if (view.connections.length === 0) {
    return <Text as="p" size="sm" tone="tertiary">{view.app} declares no connection you hold: nothing to connect.</Text>;
  }
  return (
    <ul className={s.list} aria-label="Connections">
      {view.connections.map((c) => <ConnectionRow key={c.name} app={view.app} c={c} asOf={asOf} />)}
    </ul>
  );
}

/** The console's page, absolute: where the callback sends the browser back. */
const here = () => (typeof window === 'undefined' ? '' : window.location.href);

function ConnectionRow({ app, c, asOf }: { app: string; c: Connection; asOf: string }) {
  const [source] = useSource();
  const refresh = useRefresh(KEY(app));
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const st = STATE[connectionState(c)];
  const connect = async () => {
    setError(undefined);
    setBusy(true);
    try {
      const { url } = await planeWrites[source].authorize(app, c.name, here());
      window.open(url, '_blank', 'noopener');
    } catch (e) {
      setError(refusalOf(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <li className={s.row} data-connection={c.name}>
      <span className={s.main}>
        <span className={s.nameLine}><Text weight="medium">{c.name}</Text><Status tone={st.tone} size="sm">{st.word}</Status></span>
        <Text size="xs" tone="tertiary">through {c.provider}</Text>
      </span>
      <span className={s.mid}>
        {c.scopes.length > 0 ? <CodeList items={c.scopes} label="Scopes" size="xs" /> : <Text size="xs" tone="tertiary">no scopes asked</Text>}
      </span>
      <span className={s.end}>
        {c.obtainedAt ? <Text size="xs" tone="tertiary">obtained <Time form="relative" at={c.obtainedAt} now={asOf} size="xs" /></Text> : <Text size="xs" tone="tertiary">never connected</Text>}
        {c.expiresAt && <Text size="xs" tone={c.expired ? 'warn' : 'tertiary'}>{c.expired ? 'expired' : 'expires'} <Time form="relative" at={c.expiresAt} now={asOf} size="xs" /></Text>}
      </span>
      <span className={s.verbs}>
        <Button size="sm" icon={Connect} disabled={busy} onClick={() => { void connect(); }}>{c.connected && !c.expired ? 'Reconnect' : 'Connect'}</Button>
        {c.connected && (
          <Confirmed
            label="Revoke"
            icon={Revoke}
            question={`Revoke ${c.name}? Its calls will wait for you to connect again.`}
            verb="Revoke"
            onError={setError}
            run={async () => { await planeWrites[source].revoke(app, c.name); await refresh(); }}
          />
        )}
      </span>
      {error && <span className={s.error} role="alert"><Text size="xs" tone="bad">{error}</Text></span>}
    </li>
  );
}
