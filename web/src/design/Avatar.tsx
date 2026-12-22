import s from './Avatar.module.css';

export interface AvatarProps {
  /** Who it is (`Ana`, `local`): the mark shows its first letter. None: an empty ring. */
  subject?: string;
  /**
   * Whether they are here: `active` draws the ring in the live ink with the
   * same slow pulse as Status's live dot (still under reduced motion); `idle`
   * keeps the neutral ring. None: no presence is claimed (a stacked mark).
   */
  presence?: 'active' | 'idle';
}

/**
 * An atom: a participant's mark, a small circle with the subject's initial.
 * One neutral look for everyone: the audience is not a colour, it is the word
 * beside the mark. Presence lives in the ring, so a row needs no separate dot.
 * Hidden from assistive technology, since the name beside it says who it is
 * (and the row says whether they are active).
 */
export function Avatar({ subject, presence }: AvatarProps) {
  const initial = subject?.trim().charAt(0).toUpperCase() ?? '';
  return <span className={s.avatar} data-presence={presence} aria-hidden="true">{initial}</span>;
}
