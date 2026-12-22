/*
 * The contextual act-as controls of a development node (identity.ts): "Act
 * as" on a session's participant, "Join as" on a role. Each mints the
 * identity's token and switches the console to it at once, as the chip's
 * drawer does; the bar then says who the console acts as, with the way back.
 * `then` is what acting is for (joining the role); when it is refused the
 * console is the operator again, and the node's reason shows under the button.
 * Drawn only where the node is a development node: a caller checks
 * `useMe().dev`, since a list decides its columns by it.
 */
import { useState } from 'react';
import { Button, Text } from '..';
import { envelopeOf } from '../data/errors';
import { useActAs, type ActAs, type Acting } from './identity';
import s from './ActAs.module.css';

export function ActAsButton({ as, label, name, then, variant = 'tertiary' }: {
  as: ActAs;
  /** The button's words (`Act as`). */
  label: string;
  /** Its accessible name (`Act as Ana, customer`). */
  name: string;
  then?: (who: Acting) => Promise<unknown>;
  variant?: 'secondary' | 'tertiary';
}) {
  const act = useActAs();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const go = async () => {
    setBusy(true);
    setError(undefined);
    let switched = false;
    try {
      const who = await act.assume(as);
      switched = true;
      await then?.(who);
    } catch (e) {
      const env = envelopeOf(e);
      setError(env.reason || env.code);
      if (switched) await act.back();
    } finally {
      setBusy(false);
    }
  };
  return (
    <span className={s.act}>
      <Button size="sm" variant={variant} disabled={busy} aria-label={name} onClick={() => void go()}>{label}</Button>
      {error && <span className={s.error} role="alert"><Text size="xs" tone="bad">{error}</Text></span>}
    </span>
  );
}
