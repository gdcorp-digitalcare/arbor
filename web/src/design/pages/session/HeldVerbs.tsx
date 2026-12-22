/*
 * A held call's verbs, wherever one waits on the reader (a session's Overview,
 * the actor's bar, the app's Needs me): `call.answer` through @arbor/client's
 * session.answer (data/sessionWrites.ts), as whoever the console is.
 *
 * The verbs follow what the call waits for (domain.CheckCallAnswer): an
 * approval is answered {approved}, so Approve and Deny, and Answer… opens the
 * drawer for a note; a client call is answered {result} or {error}, so
 * Answer… (the drawer's result) and Decline, which fails it. An interrupted
 * call (in flight when its node restarted; the runtime asks) is an approval
 * with a third answer: Run again {approved: true}, Don't run {approved:
 * false}, and It already ran…, which opens the drawer at its result ({result},
 * no approved). A connection's hold is neither: its Connect is Connect.tsx's.
 * A refusal is the node's reason under the verbs.
 */
import { Button, Text } from '../..';
import { Check, X } from '../../icons';
import { alreadyWords, approval, useSessionWrites, useWrite } from '../../data/sessionWrites';
import { ANSWERED_WORDS, useAnswered } from '../../data/answered';
import type { NeedsMeItem } from '../../data/views';
import s from './HeldVerbs.module.css';

type Held = Extract<NeedsMeItem, { kind: 'held' }>;

/** An interrupted call's word, in place of `Held call`, wherever a need is named: the runtime asks after a restart, not the tool. */
export const INTERRUPTED_WORD = 'Interrupted by a restart';

/** What an interrupted call waits for, in place of `held for approval`. */
export const INTERRUPTED_WAITS = 'the runtime asks whether to run it again';

/** A held call's word where a need is named: `Interrupted by a restart` for an interrupted call, else the list's own. */
export const heldWord = (item: Pick<Held, 'interrupted'>, word: string): string => (item.interrupted ? INTERRUPTED_WORD : word);

/** What a held call waits for, in words: the runtime's question, an approval, or a client call's answer. */
/**
 * A held call's prompt in a list row, where space is tight: its first line.
 * A `ws_push` approval's prompt runs to a few dozen lines (the branch and
 * commit first, then what the push carries); the first line names what is
 * asked and the answer drawer holds the rest. A one-sentence prompt is its own
 * first line. The prompt is prose: nothing is read out of it.
 */
export const promptHead = (prompt: string): string => prompt.split('\n', 1)[0]!;

export const heldWaits = (item: Pick<Held, 'interrupted' | 'reason'>): string =>
  (item.interrupted ? INTERRUPTED_WAITS : item.reason === 'approval' ? 'held for approval' : 'waiting for its answer');

/** A client call declined from the console: the error the call fails with. */
export const DECLINED = 'declined in the console';

/** What a row says in place of its verbs once the call was answered and the node still lists it. */
export function AnsweredNote() {
  return <span className={s.error} role="status"><Text size="xs" tone="tertiary">{ANSWERED_WORDS}</Text></span>;
}

/** Whether a held call's verbs give way to the answered note: the node says it is answered, or the viewer's answer was taken. */
export function useAnsweredCall(app: string, session: string, item: Pick<Held, 'callId' | 'state'>): boolean {
  const mine = useAnswered(app, session, item.callId);
  return item.state === 'answered' || mine;
}

export function HeldVerbs({ app, session, item, primary, onAnswer, size = 'sm', answer = 'tertiary' }: {
  app: string;
  session: string;
  item: Pick<Held, 'callId' | 'reason' | 'call' | 'agent' | 'interrupted' | 'state'>;
  /** This call is the page's one primary (its first held call the reader may answer). */
  primary: boolean;
  /** Opens the answer drawer for the call; `result`: an interrupted call's, open at its result. */
  onAnswer: (mode?: 'result') => void;
  size?: 'sm' | 'md';
  /** Answer…'s weight beside Approve and Deny: tertiary in a list, secondary in a bar. */
  answer?: 'secondary' | 'tertiary';
}) {
  const writes = useSessionWrites();
  const w = useWrite();
  const answered = useAnsweredCall(app, session, item);
  const send = (a: Parameters<typeof writes.answer>[3]) => void w.run(() => writes.answer(app, session, item.callId, a, item.agent));
  const error = w.already
    ? <span className={s.error} role="status"><Text size="xs" tone="tertiary">{alreadyWords(w.said, item.call)}</Text></span>
    : w.error && <span className={s.error} role="alert"><Text size="xs" tone="bad">{`${item.call} was not answered: ${w.error}`}</Text></span>;
  if (answered) return <AnsweredNote />;
  if (item.interrupted) {
    // none of the three is the page's primary: whether the call took effect is unknown, so running it again is not the answer to nudge
    return (
      <>
        <Button size={size} icon={Check} disabled={w.busy} onClick={() => send(approval(true))}>Run again</Button>
        <Button size={size} icon={X} disabled={w.busy} onClick={() => send(approval(false))}>Don&apos;t run</Button>
        <Button size={size} variant={answer} disabled={w.busy} onClick={() => onAnswer('result')}>It already ran…</Button>
        {error}
      </>
    );
  }
  if (item.reason === 'approval') {
    return (
      <>
        {primary
          ? <Button size={size} variant="primary" icon={Check} disabled={w.busy} onClick={() => send(approval(true))}>Approve</Button>
          : <Button size={size} icon={Check} disabled={w.busy} onClick={() => send(approval(true))}>Approve</Button>}
        <Button size={size} icon={X} disabled={w.busy} onClick={() => send(approval(false))}>Deny</Button>
        <Button size={size} variant={answer} disabled={w.busy} onClick={() => onAnswer()}>Answer…</Button>
        {error}
      </>
    );
  }
  return (
    <>
      {primary
        ? <Button size={size} variant="primary" disabled={w.busy} onClick={() => onAnswer()}>Answer…</Button>
        : <Button size={size} variant={answer} disabled={w.busy} onClick={() => onAnswer()}>Answer…</Button>}
      <Button size={size} variant="tertiary" icon={X} disabled={w.busy} onClick={() => send({ error: DECLINED })}>Decline</Button>
      {error}
    </>
  );
}
