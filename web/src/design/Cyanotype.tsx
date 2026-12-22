/*
 * The page's accent in its head (docs/2026-11-07-design-console-pages.md §2, owner review
 * 2026-11-10 and 2026-11-11): the page's own cyanotype plate (figure/plates.ts),
 * given to the head's banner slot. The print's blue ground is transparent: the
 * file keeps only the specimen, as alpha, and the page paints it in its own
 * ink through a mask (--plate-ink, --plate-opacity), by day and at night.
 *
 * It is the page's ground, not a box: it places itself against the top right
 * corner of the shell's content with no margin, behind the page, and fades to
 * nothing toward the left and the bottom, faint enough to lie under text. It
 * takes no room, so the head is as tall as its text with or without it.
 * Decorative: hidden from the accessibility tree, never a link. No motion.
 */
import type { CSSProperties } from 'react';
import { plateOf, type PageKey } from './figure/plates';
import s from './Cyanotype.module.css';

export interface CyanotypeProps {
  /** The page whose plate it is. */
  page: PageKey;
}

export function Cyanotype({ page }: CyanotypeProps) {
  const plate = plateOf(page);
  return (
    <span className={s.plate} aria-hidden="true" data-plate={plate.name}>
      <span className={s.image} style={({ '--plate-src': `url("${plate.src}")` }) as CSSProperties} />
    </span>
  );
}
