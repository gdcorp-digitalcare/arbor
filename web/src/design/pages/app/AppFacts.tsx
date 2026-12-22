/*
 * What the app level's pages say of an app in a line: its state (a steady dot and word: serving is the healthy state,
 * and motion means exception) and the fact line of the Overview's introduction (`environment local · ingress latest →
 * r2 · published 3d ago by richard · 2 revisions · 3 releases · since Oct 26`), the values in the sentence's own face.
 * The line's parts wrap whole, a middot between them. Shared by the Overview and Operations.
 */
import type { ReactNode } from 'react';
import { EntityRef, Text, type StatusTone } from '../..';
import { formatRelative } from '../../values/format';
import type { AppOverviewView } from '../../data/appViews';
import s from './AppFacts.module.css';

export const STATE: Record<AppOverviewView['head']['state'], { tone: StatusTone; word: string }> = {
  serving: { tone: 'ok', word: 'Serving' },
  paused: { tone: 'warn', word: 'Paused' },
  unpublished: { tone: 'neutral', word: 'Unpublished' },
};

/** A day in the fact line: `Oct 26`. */
export const dayOf = (at: string) => new Date(at).toLocaleDateString('en-US', { month: 'short', day: 'numeric' });

/** The fact line: environment, ingress, published, revisions, releases. */
export function FactLine({ view }: { view: AppOverviewView }) {
  const h = view.head;
  return (
    <Text as="p" tone="secondary">
      <Parts>
        <span>environment <Fact>{h.environment}</Fact></span>
        {h.live
          ? <span>ingress <EntityRef kind="ingress" app={h.name} id={h.live.ingress} weight="medium" /> → <EntityRef kind="revision" app={h.name} id={h.live.revision} weight="medium" /></span>
          : <span>nothing published</span>}
        {h.live && <span>published <Fact>{formatRelative(new Date(h.live.publishedAt), new Date(view.asOf))}</Fact>{h.live.publishedBy && <> by <Fact>{h.live.publishedBy}</Fact></>}</span>}
        <span><Fact>{h.revisions}</Fact> {h.revisions === 1 ? 'revision' : 'revisions'}</span>
        <span><Fact>{h.releases}</Fact> {h.releases === 1 ? 'release' : 'releases'}</span>
        {h.since && <span>since <Fact>{dayOf(h.since)}</Fact></span>}
      </Parts>
    </Text>
  );
}

/** A value inside the fact line's sentence: its own face and ink at medium weight, never the mono. */
export function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/** A value's parts on one line with a middot between them; a part that starts a line has its middot clipped. */
function Parts({ children }: { children: ReactNode }) {
  return <span className={s.parts}><span className={s.partsIn}>{children}</span></span>;
}
