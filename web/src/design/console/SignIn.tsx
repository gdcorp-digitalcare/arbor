/*
 * Who you are, and on a development node who you act as (docs/2026-11-07-design-console-pages.md,
 * "Sign-in"): the bar's chip opens this drawer, at `?peek=sign-in` so a refused
 * page's Sign in button opens the same one and Back closes it. It is the
 * development node's: a deployment brings its own identity provider, so on a
 * node that says it is not one (`me.dev` absent) the drawer is never drawn and
 * the chip only says who the node takes you for. While the node refuses to say
 * (a token it no longer takes), the drawer stays, so the token can be replaced
 * or forgotten.
 *
 * On a development node it leads with Act as (primary: on a local node the
 * operator is signed in already, and comes here to be someone else): an
 * audience and a name or a subject, minted by the node (identity.ts), and Back
 * to operator while acting. Under it, who the node takes you for (the subject,
 * the audience, the scopes, the partition) and a token to paste or forget.
 *
 * No token is ever echoed: the pasted one is a password field the page does
 * not control (React would mirror a controlled value into the DOM's value
 * attribute), read once from the form on Save and cleared; a minted one never
 * reaches the page at all. Neither is logged or put in a URL. On the API
 * source a pasted token is first shown to the node (its me), and stored only
 * when the node takes it; on the mock source it is stored as it is (there is
 * no node to ask). Either way every read is then made again.
 */
import { useState, type FormEvent, type KeyboardEvent } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import type { Me } from '@arbor/client';
import {
  Button, CodeList, Command, Drawer, DrawerBody, DrawerFact, DrawerFacts, DrawerFoot, DrawerForm, DrawerHead, DrawerSection,
  Field, Row, Status, Stack, Text, TextInput,
} from '..';
import { clientAs } from '../../infra/client';
import { getToken, setToken } from '../../infra/token';
import { envelopeOf } from '../data/errors';
import { useQueryState } from './query';
import { forgetActing, nameOf, offersSignIn, useActAs, useMe, type Acting } from './identity';

/** The drawer's value of `?peek=`. */
export const SIGN_IN = 'sign-in';
const PEEK = 'peek';

/** The command that mints an operator's token (cli/commands.go, `arbor admin token`). */
export const MINT_COMMAND = 'arbor admin token --audience employee --scope admin:read --scope sessions:read_all';
/** The command that prints the token `arbor env login` stored for an environment (cli/env.go). */
export const PRINT_COMMAND = 'arbor env token --env <env>';

/** Whether the sign-in drawer is open, and the way to open and close it. */
export function useSignIn() {
  const q = useQueryState();
  return {
    open: q.get(PEEK) === SIGN_IN,
    show: () => q.set({ [PEEK]: SIGN_IN }),
    hide: () => q.close(PEEK),
  };
}

/** Reads the stored token without letting a storage that throws break the page. */
export function holdsToken(): boolean {
  try { return getToken() !== ''; } catch { return false; }
}

/** An acting identity in words: `customer dev-ana (Ana)`. */
export const actingWords = (a: Acting) => `${a.audience} ${a.subject}${a.name && a.name !== a.subject ? ` (${a.name})` : ''}`;

export function SignInDrawer() {
  const { open, hide } = useSignIn();
  const me = useMe();
  // a node that says it is not a development node signs people in its own way: no drawer, whatever the address says
  if (!offersSignIn(me.dev)) return null;
  return (
    <Drawer open={open} onClose={hide} label="Sign in">
      {open && <SignInBody onDone={hide} />}
    </Drawer>
  );
}

function SignInBody({ onDone }: { onDone: () => void }) {
  const me = useMe();
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const [refused, setRefused] = useState<{ code: string; reason: string } | null>(null);
  const [confirmOut, setConfirmOut] = useState(false);
  const held = holdsToken();
  const dev = me.dev === 'on';

  const save = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = e.currentTarget;
    const token = String(new FormData(form).get('token') ?? '').trim();
    if (!token) return;
    setBusy(true);
    setRefused(null);
    try {
      // the node is asked who the token is before it is kept, so a mistyped one never replaces a working one
      if (me.source === 'api') await clientAs(token).me();
      setToken(token);
      // a new operator is nobody's stand-in yet
      forgetActing();
      form.reset();
      await qc.invalidateQueries();
      onDone();
    } catch (err) {
      setRefused(envelopeOf(err));
    } finally {
      setBusy(false);
    }
  };

  const signOut = async () => {
    setToken('');
    forgetActing();
    setConfirmOut(false);
    await qc.invalidateQueries();
  };

  const title = me.acting ? `Acting as ${me.acting.name ?? me.acting.subject}` : me.who ? nameOf(me.who) : me.isError ? 'Not signed in' : 'Reading who you are…';
  return (
    <>
      <DrawerHead kind={dev ? 'You, on a development node' : 'Sign in'} title={title} />
      <DrawerForm onSubmit={(e) => void save(e)} label="Sign in with a token">
        <DrawerBody>
          {dev && <ActAsSection onDone={onDone} />}
          <DrawerSection title="The node takes you for">
            <Who me={me.who} acting={me.acting} error={me.isError ? envelopeOf(me.error) : undefined} pending={me.isPending && !me.who} held={held} mock={me.source === 'mock'} />
          </DrawerSection>
          <DrawerSection title="Use a token">
            <Stack gap="3">
              <Text as="p" tone="secondary">
                A token tells the node who you are and is kept only in this browser; on a local node you are signed in without one.
                Mint one with the CLI, or print the one <Text as="span" mono size="sm">arbor env login</Text> stored for an environment:
              </Text>
              <Command text={MINT_COMMAND} wrap label="The command that mints a token" />
              <Command text={PRINT_COMMAND} wrap label="The command that prints a stored token" />
              <Field label="Token" {...(refused ? { error: `The node did not take this token: ${refused.reason || refused.code}` } : {})}>
                <TextInput name="token" type="password" autoComplete="off" spellCheck={false} mono disabled={busy} placeholder="Paste a token" />
              </Field>
            </Stack>
          </DrawerSection>
        </DrawerBody>
        <DrawerFoot
          label="Sign-in actions"
          note={confirmOut ? (
            <span role="group" aria-label="Sign out?">
              <Stack gap="2">
                <Text as="p" size="sm">Sign out of this browser? The token is removed from it.</Text>
                <Row gap="2">
                  <Button size="sm" variant="tertiary" danger onClick={() => void signOut()}>Sign out</Button>
                  <Button size="sm" variant="tertiary" onClick={() => setConfirmOut(false)}>Keep it</Button>
                </Row>
              </Stack>
            </span>
          ) : undefined}
        >
          {/* primary where no one acts as anyone (a refused page sends them here to sign in); on a development node Act as is */}
          {dev
            ? <Button type="submit" disabled={busy}>{busy ? 'Checking…' : 'Save'}</Button>
            : <Button variant="primary" type="submit" disabled={busy}>{busy ? 'Checking…' : 'Save'}</Button>}
          {held && !confirmOut && <Button variant="tertiary" onClick={() => setConfirmOut(true)}>Sign out</Button>}
        </DrawerFoot>
      </DrawerForm>
    </>
  );
}

/**
 * Act as: an audience, and a name or a subject (the node makes `dev-<name>` of
 * a name), minted and switched to at once; while acting, Back to operator.
 * Not a form of its own (it sits inside the token's): Enter in its fields acts.
 */
function ActAsSection({ onDone }: { onDone: () => void }) {
  const act = useActAs();
  const [audience, setAudience] = useState('');
  const [name, setName] = useState('');
  const [subject, setSubject] = useState('');
  const [busy, setBusy] = useState(false);
  const [refused, setRefused] = useState<string>();
  const ready = audience.trim() !== '' && (name.trim() !== '' || subject.trim() !== '');

  const go = async () => {
    if (!ready || busy) return;
    setBusy(true);
    setRefused(undefined);
    try {
      await act.assume({ audience, name, subject });
      onDone();
    } catch (err) {
      const e = envelopeOf(err);
      setRefused(e.reason || e.code);
    } finally {
      setBusy(false);
    }
  };
  const onEnter = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== 'Enter') return;
    e.preventDefault();
    void go();
  };

  return (
    <DrawerSection title="Act as">
      <Stack gap="3">
        {act.acting && (
          <Stack gap="2">
            <Text as="p">You are acting as <Text as="span" weight="medium">{actingWords(act.acting)}</Text>: what a participant does and reads, the console does as them.</Text>
            <span><Button onClick={() => { void act.back().then(onDone); }}>Back to operator</Button></span>
          </Stack>
        )}
        <Text as="p" tone="secondary">
          This is a development node: it mints a participant&apos;s token for whoever you name, so you can post and answer as them. The token stays in this page&apos;s memory; the operator&apos;s pages stay yours.
        </Text>
        <Field label="Audience" hint="The participant's audience: customer, player, employee…">
          <TextInput name="act-audience" autoComplete="off" spellCheck={false} mono value={audience} onChange={(e) => setAudience(e.target.value)} onKeyDown={onEnter} disabled={busy} placeholder="customer" />
        </Field>
        <Field label="Name" hint="Their display name; the node makes the subject of it (dev-<name>) when you give none.">
          <TextInput name="act-name" autoComplete="off" value={name} onChange={(e) => setName(e.target.value)} onKeyDown={onEnter} disabled={busy} placeholder="Ana" />
        </Field>
        <Field label="Subject" {...(refused ? { error: `The node did not mint it: ${refused}` } : { hint: 'Optional: an existing participant\'s subject, to act as them.' })}>
          <TextInput name="act-subject" autoComplete="off" spellCheck={false} mono value={subject} onChange={(e) => setSubject(e.target.value)} onKeyDown={onEnter} disabled={busy} />
        </Field>
        {/* the drawer's primary on a development node: the operator came to be someone else */}
        <span><Button variant="primary" disabled={!ready || busy} onClick={() => void go()}>{busy ? 'Minting…' : 'Act as'}</Button></span>
      </Stack>
    </DrawerSection>
  );
}

function Who({ me, acting, error, pending, held, mock }: { me?: Me; acting?: Acting; error?: { code: string; reason: string }; pending: boolean; held: boolean; mock: boolean }) {
  if (pending) return <Text tone="tertiary">Asking the node…</Text>;
  if (!me) {
    return (
      <Stack gap="2">
        <Status tone="warn">Not signed in</Status>
        <Text as="p" size="sm">{acting ? 'The node refused the token it minted for who you act as.' : held ? 'The node refused the token this browser holds.' : 'This browser holds no token.'} {error?.reason}</Text>
        {error && <Text size="xs" tone="tertiary" mono>{error.code}</Text>}
      </Stack>
    );
  }
  return (
    <Stack gap="2">
      <DrawerFacts>
        <DrawerFact name="Subject"><Text mono size="sm">{me.subject}</Text></DrawerFact>
        {me.identity?.name && <DrawerFact name="Name"><Text size="sm">{me.identity.name}</Text></DrawerFact>}
        <DrawerFact name="Audience"><Text mono size="sm">{me.audience}</Text></DrawerFact>
        <DrawerFact name="Scopes">{me.scopes.length ? <CodeList items={me.scopes} label="Scopes" /> : <Text size="sm" tone="tertiary">none</Text>}</DrawerFact>
        {me.partition && <DrawerFact name="Partition"><Text mono size="sm">{me.partition}</Text></DrawerFact>}
        <DrawerFact name="Token"><Text size="sm">{acting ? 'minted by the node, held in this page\'s memory' : held ? 'held by this browser' : mock ? 'none' : 'none: the node signed you in'}</Text></DrawerFact>
      </DrawerFacts>
      {mock && <Text as="p" size="sm" tone="tertiary">The source is the mock: this is the kit&apos;s example caller, not a node&apos;s answer.</Text>}
    </Stack>
  );
}
