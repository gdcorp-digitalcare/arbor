// A page's view before it has one: loading, or the failure in the API's words
// (its code and reason), with the way on when the source is the cause or the
// node refused who this browser is. What a refusal offers follows the node's
// mode (identity.ts): on a development node (or while the node will not say
// what it is) a Sign in button opens the sign-in drawer (SignIn.tsx), and
// while the console acts as someone, Back to operator; on any other node the
// sign-in is the deployment's: the page links to its sign-in page where the
// node names one (capabilities' `auth.sign_in`), and else says so plainly,
// offering none. The link is the address as the node gives it: the console
// adds no way back, since what an issuer expects of one is not agreed.
import { Panel } from '../Panel';
import { Status } from '../Status';
import { Stack } from '../Layout';
import { Text } from '../Text';
import { envelopeOf } from '../data/errors';
import type { Source } from '../data/source';
import { Button } from '../Button';
import { actingWords, holdsToken, useSignIn } from './SignIn';
import { offersSignIn, useActAs, useMe } from './identity';
import s from './ViewState.module.css';

export function ViewLoading({ what }: { what: string }) {
  return (
    <div className={s.state} role="status" aria-live="polite">
      <Text tone="tertiary">Reading {what}…</Text>
    </div>
  );
}

/** Whether a failure is the node refusing the caller: no token, a bad one, or one without the scope. */
export const needsSignIn = (code: string) => code === 'auth.unauthenticated' || code === 'auth.forbidden';

export function ViewFailed({ what, error, source }: { what: string; error: unknown; source: Source }) {
  const { code, reason } = envelopeOf(error);
  const notBuilt = code === 'unavailable.view_not_built';
  const signIn = needsSignIn(code);
  return (
    <div className={s.state} role="alert">
      <Panel title={notBuilt ? `${what}: not on the node yet` : signIn ? `${what}: sign in to read it` : `${what} could not be read`}>
        <Stack gap="3">
          <Status tone={notBuilt || signIn ? 'warn' : 'bad'}>{notBuilt ? 'View not built' : signIn ? 'Sign in' : 'Failed'}</Status>
          <Text as="p" size="base">{reason}</Text>
          <Text size="xs" tone="tertiary" mono>{code} · source {source}</Text>
          {notBuilt && source === 'api' && (
            <Text as="p" tone="secondary">Switch the source to Mock in the bar to see the page on the kit's fixture.</Text>
          )}
          {signIn && <SignInWay />}
        </Stack>
      </Panel>
    </div>
  );
}

/**
 * The way on from a refusal of who you are: back to the operator while acting
 * as someone; the token drawer on a development node or while the node will
 * not say what it is; else the deployment's sign-in page where it has one,
 * or plain words, since signing in is the deployment's.
 */
function SignInWay() {
  const me = useMe();
  const act = useActAs();
  const drawer = useSignIn();
  if (act.acting) {
    return (
      <>
        <Text as="p" tone="secondary">You are acting as {actingWords(act.acting)}, and the node does not let them read this.</Text>
        {/* primary: the one way on is to be the operator again */}
        <span><Button variant="primary" onClick={() => void act.back()}>Back to operator</Button></span>
      </>
    );
  }
  // the node has not said what it is yet: the way on follows in a moment
  if (me.dev === 'pending') return null;
  if (!offersSignIn(me.dev)) {
    if (me.signInUrl) {
      return (
        <Text as="p" tone="secondary">
          Signing in is this deployment&apos;s, not the console&apos;s: <a className={s.link} href={me.signInUrl}>sign in at its sign-in page</a>, then read this page again.
        </Text>
      );
    }
    return (
      <Text as="p" tone="secondary">
        Signing in is this deployment&apos;s, not the console&apos;s: sign in the way your deployment signs you in, then read this page again.
      </Text>
    );
  }
  return (
    <>
      <Text as="p" tone="secondary">
        {holdsToken() ? 'The node refused the token this browser holds.' : 'This browser holds no token.'} Sign in with a token to read it.
      </Text>
      <span><Button variant="primary" aria-haspopup="dialog" onClick={drawer.show}>Sign in</Button></span>
    </>
  );
}
