/*
 * The page's head, the template's first block (docs/2026-11-07-design-console-pages.md §2), and
 * the page's intro inside it.
 *
 *   eyebrow   the level, in the label's face (`Environment`)
 *   title     the page's name, with its state beside it (a steady dot and a
 *             word) and the page's one verb, if any, at the row's right end
 *   facts     one fact line in the sentence's face
 *   intro     a PageIntro: what this page is, a quiet note always shown whole
 *   banner    optional: the page's ground, the page's cyanotype plate
 *             (Cyanotype), one per page (figure/plates.ts). It takes no room
 *             in the head: it lies behind the page against the content's top
 *             right corner, faint, fading to nothing leftward and downward;
 *             rendered only when given
 *
 * The first band of content sits right under it: the head holds no figure of
 * its own, so it is as tall as its text.
 *
 * 1440 and 1024: the text has the head's width, the banner (if any) behind
 * it. At or under 768 (the shell's container) the banner goes and the verb wraps
 * under the title when it has not the room. 390: as 768.
 */
import type { ReactNode } from 'react';
import { Icon, Info } from './icons';
import { Label, Text, Title } from './Text';
import s from './PageHead.module.css';

export interface PageHeadProps {
  eyebrow: ReactNode;
  title: ReactNode;
  /** Beside the title: the state (a Status), a tag. */
  state?: ReactNode;
  /** The page's verb (a Button), at the title row's right. */
  actions?: ReactNode;
  /** The fact line, under the title. */
  facts?: ReactNode;
  /** The page's intro (a PageIntro), under the facts. */
  intro?: ReactNode;
  /** The page's ground (its plate), behind the page at the content's top right; hidden at or under 768. */
  banner?: ReactNode;
}

export function PageHead({ eyebrow, title, state, actions, facts, intro, banner }: PageHeadProps) {
  return (
    <header className={s.head}>
      <div className={s.text}>
        <div className={s.titleRow}>
          <div className={s.titleBlock}>
            <Label>{eyebrow}</Label>
            <span className={s.title}>
              <Title level="page">{title}</Title>
              {state}
            </span>
          </div>
          {actions && <span className={s.actions}>{actions}</span>}
        </div>
        {facts && <div className={s.facts}>{facts}</div>}
        {intro}
      </div>
      {banner !== undefined && <div className={s.banner} aria-hidden="true">{banner}</div>}
    </header>
  );
}

export interface PageIntroProps {
  /** One or two brief, plain sentences that stand alone: what this is, and the one thing to look for when it fits. */
  children: ReactNode;
}

/**
 * A page's intro, and a tab's (docs/2026-11-07-design-console-pages.md §2, owner review
 * 2026-11-10): one or two plain sentences on what the page is, as a quiet
 * note. A sibling of Needs me's container (a rule at its start, a tinted
 * surface) in the neutral ink, so it draws the eye a little without looking
 * like it needs you; the text in the normal ink at a readable size, at about
 * 80 characters a line. Always shown, whole: nothing in it folds or hides.
 */
export function PageIntro({ children }: PageIntroProps) {
  return (
    <div className={s.intro} role="note">
      <span className={s.introMark} aria-hidden="true"><Icon icon={Info} size="sm" /></span>
      <Text as="p" size="sm">{children}</Text>
    </div>
  );
}
