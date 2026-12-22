/*
 * Where an invite lands (directory.InviteURL mints /ui/join?code=…; the CLI
 * prints it): the one page that makes a browser with no token one that has
 * one. The code is read once and taken out of the address at once
 * (history.replaceState), so it is not left in the history or a copied link;
 * it is redeemed (POST /v1/auth/redeem through the client, as an anonymous
 * caller: the code is the only credential that route wants, and the token
 * this browser holds is never sent with it), the token it answers is stored
 * where the console keeps its own (infra/token.ts), every read is made again,
 * and the invited person lands on the Overview signed in. A code the node
 * refuses shows its reason in plain words, with the way to sign in with a
 * token instead. Outside the shell, like the not-found page: there is no one
 * to read the shell's views for yet.
 *
 * A development node's only (identity.ts: a deployment brings its own sign-in):
 * the node is asked what it is first (its me, as whoever this browser is), and
 * on a node that does not say it is a development node, or will not say, the
 * address is the not-found page and nothing is redeemed. The code leaves the
 * address either way.
 *
 * The node offers no way to look at an invite before redeeming it, so there
 * is nothing to show first; a name the inviter gave travels in the invite.
 */
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useLocation, useSearch } from 'wouter';
import { Panel, Stack, Text } from '..';
import { anonymous } from '../../infra/client';
import { setToken } from '../../infra/token';
import { envelopeOf } from '../data/errors';
import { HOME, href } from './paths';
import { forgetActing, useMe } from './identity';
import { NotFound } from './Console';
import { SIGN_IN } from './SignIn';
import s from './Console.module.css';

/** A refused redeem in plain words; a code it does not know, the node's own reason. */
export function joinRefusal(err: { code: string; reason: string }): string {
  if (err.code === 'not_found.invite') return 'No invite has this code. It may have been revoked, or replaced by a newer one.';
  if (err.code === 'conflict.invite_redeemed') return 'This invite has already been used.';
  if (err.code === 'auth.invite_expired') return 'This invite has expired. Ask whoever sent it for a new one.';
  return err.reason || err.code;
}

/** The address without its code (the other keys kept: ?source= travels). */
function stripCode(): void {
  if (typeof window === 'undefined') return;
  const u = new URL(window.location.href);
  if (!u.searchParams.has('code')) return;
  u.searchParams.delete('code');
  window.history.replaceState(window.history.state, '', `${u.pathname}${u.search}${u.hash}`);
}

type State = { kind: 'redeeming' } | { kind: 'refused'; code: string; reason: string } | { kind: 'missing' };

export function Join(): ReactNode {
  const search = useSearch();
  // read once: the address loses it on the first effect, whatever the node turns out to be
  const [code] = useState(() => new URLSearchParams(search).get('code') ?? '');
  useEffect(() => { stripCode(); }, []);
  const me = useMe();
  if (me.dev !== 'pending' && me.dev !== 'on') return <NotFound />;
  return (
    <div className={s.notFound} role="region" aria-label="Join with an invite">
      {me.dev === 'pending'
        ? <div role="status" aria-live="polite"><Text as="p" tone="tertiary">Asking the node…</Text></div>
        : <Redeem code={code} />}
    </div>
  );
}

function Redeem({ code }: { code: string }): ReactNode {
  const search = useSearch();
  const [state, setState] = useState<State>(code ? { kind: 'redeeming' } : { kind: 'missing' });
  const [, navigate] = useLocation();
  const qc = useQueryClient();
  const started = useRef(false);
  const source = new URLSearchParams(search).get('source');

  useEffect(() => {
    // once: an invite redeems once, and a second try (StrictMode's second effect) would be refused as used
    if (!code || started.current) return;
    started.current = true;
    anonymous().redeem(code).then(
      async (r) => {
        setToken(r.token);
        forgetActing();
        await qc.invalidateQueries();
        navigate(source ? `${HOME}?source=${encodeURIComponent(source)}` : HOME, { replace: true });
      },
      (err: unknown) => setState({ kind: 'refused', ...envelopeOf(err) }),
    );
  }, [code, navigate, qc, source]);

  const signIn = <a className={s.link} href={href(`${HOME}?peek=${SIGN_IN}`)}>sign in with a token</a>;
  return (
    <>
      {state.kind === 'redeeming' && (
        <Panel title="Joining">
          <div role="status" aria-live="polite"><Text as="p">Redeeming the invite…</Text></div>
        </Panel>
      )}
      {state.kind === 'missing' && (
        <Panel title="This link has no invite code">
          <Stack gap="3">
            <Text as="p">Ask whoever sent it for the whole link, or {signIn}.</Text>
          </Stack>
        </Panel>
      )}
      {state.kind === 'refused' && (
        <Panel title="The invite did not sign you in">
          <Stack gap="3">
            <Text as="p" size="base">{joinRefusal(state)}</Text>
            <Text size="xs" tone="tertiary" mono>{state.code}</Text>
            <Text as="p">You can {signIn} instead.</Text>
          </Stack>
        </Panel>
      )}
    </>
  );
}
