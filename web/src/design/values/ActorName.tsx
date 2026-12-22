import type { CSSProperties } from 'react';
import { Text } from '../Text';
import type { ValueSize } from './common';
import s from './ActorName.module.css';

/** One of the theme's eight actor lanes (--lane-1 … --lane-8). */
export type Lane = 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8;

export interface ActorNameProps {
  /** The actor's name. */
  name: string;
  /** Its lane: the leading dot is drawn in that lane's colour. Without one there is no dot. */
  lane?: Lane;
  /** The actor's definition urn, after the name, muted and mono, cut with an ellipsis (whole in the title). */
  definition?: string;
  /** The actor under the cursor or selected: the name at the heavy weight. */
  emphasis?: boolean;
  /** xs and sm in a row or a line; base where the name is a block's title (the actor's page's title row). */
  size?: Extract<ValueSize, 'xs' | 'sm' | 'base'>;
}

/**
 * A value: an actor's name, in the sans at medium weight, with its lane's
 * colour on a leading dot only; the name is never coloured, and a state's
 * shape is Status's job, not this. The lane is data, so it travels as --lane.
 */
export function ActorName({ name, lane, definition, emphasis, size = 'sm' }: ActorNameProps) {
  return (
    <span className={s.actor} style={lane === undefined ? undefined : ({ '--lane': `var(--lane-${lane})` }) as CSSProperties}>
      {lane !== undefined && <span className={s.dot} aria-hidden="true" />}
      <span className={s.name}><Text size={size} weight={emphasis ? 'heavy' : 'medium'} truncate title={name}>{name}</Text></span>
      {definition !== undefined && (
        <span className={s.definition}><Text mono size="xs" tone="tertiary" truncate title={definition}>{definition}</Text></span>
      )}
    </span>
  );
}
