import { Text } from '../Text';
import type { InkTone, ValueSize } from './common';

export interface ParticipantProps {
  /** The audience it came in as (`player`, `employee`), in the muted ink. */
  audience: string;
  /** Who it is (`Ana`, `local`), in the sans. */
  subject?: string;
  /** The reader is this participant: "you" in place of the subject. */
  you?: boolean;
  tone?: InkTone;
  size?: Extract<ValueSize, 'xs' | 'sm' | 'base'>;
}

/** A value: a participant as its audience and its subject, `player Ana`, `employee local`, `player you`; the audience first, muted. */
export function Participant({ audience, subject, you, tone = 'primary', size = 'sm' }: ParticipantProps) {
  const who = you ? 'you' : subject;
  return (
    <Text size={size} tone={tone} title={you && subject ? `${audience} ${subject} (you)` : undefined}>
      <Text size={size} tone="tertiary">{audience}</Text>
      {who !== undefined && ` ${who}`}
    </Text>
  );
}
