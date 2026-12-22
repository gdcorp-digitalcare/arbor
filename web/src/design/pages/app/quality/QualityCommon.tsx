/*
 * What the Quality section's pages share (docs/2026-11-07-design-console-pages.md §3.7.5): the
 * head on the app Overview's template (the eyebrow `App · Quality …`, the title
 * row, one fact line in the sentence's face, the action bar when the card gives
 * the page a verb), the plain paragraph, the CLI's recipes, a mean with its
 * count against an eval's line, and the grades as a list. The verbs' stand-in
 * logs what it would call.
 */
import type { ReactNode } from 'react';
import { EntityRef, ActionBar, Cyanotype, Icon, IconButton, Label, Money, Status, Text, Time, Title, type StatusTone } from '../../..';
import { Alert, Copy } from '../../../icons';
import { cn } from '../../../cn';
import { href, routes } from '../../../console/paths';
import type { Grade, MeanN, QualityHead as Head } from '../../../data/qualityViews';
import type { PageKey } from '../../../figure/plates';
import { cellTone, gradeText, type CellTone } from './words';
import s from './Quality.module.css';

/** A verb's stand-in until it is wired: logs what it would call. */
export function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

/** The drawer a page has open, by its `?peek=`. */
export const PEEK = 'peek';

const APP_STATE: Record<NonNullable<Head['state']>, { tone: StatusTone; word: string }> = {
  serving: { tone: 'live', word: 'Serving' },
  paused: { tone: 'warn', word: 'Paused' },
  unpublished: { tone: 'neutral', word: 'Unpublished' },
};

/** The app's state beside a section page's title (the app's name is the title). */
export function AppState({ head }: { head: Head }) {
  if (!head.state) return null;
  const st = APP_STATE[head.state];
  return <Status tone={st.tone}>{st.word}</Status>;
}

/**
 * The head: the eyebrow, the title row, the fact line, the action bar when the page has verbs; at its right the
 * page's cyanotype plate, as the kit's PageHead has its banner (as tall as the text, adding no height; gone at 768).
 */
export function QualityHead({ plate, eyebrow, title, marks, facts, actions, actionsLabel }: {
  /** The page whose plate is the head's accent (figure/plates.ts). */
  plate: PageKey;
  eyebrow: string;
  title: ReactNode;
  marks?: ReactNode;
  facts: ReactNode;
  actions?: ReactNode;
  actionsLabel?: string;
}) {
  return (
    <header className={s.headRow}>
      <div className={s.head}>
        <div className={s.titleBlock}>
          <Label>{eyebrow}</Label>
          <span className={s.title}>
            <Title level="page">{title}</Title>
            {marks}
          </span>
        </div>
        <Text as="p" tone="secondary"><Parts>{facts}</Parts></Text>
        {actions && <div className={s.actions}><ActionBar label={actionsLabel ?? 'Actions'}>{actions}</ActionBar></div>}
      </div>
      <div className={s.headPlate} aria-hidden="true"><Cyanotype page={plate} /></div>
    </header>
  );
}

/** The app's facts every Quality page's head starts with: `environment local · ingress latest → r2`. */
export function AppFacts({ head }: { head: Head }) {
  return (
    <>
      <span>environment <Fact>{head.environment}</Fact></span>
      {head.live && <span>ingress <EntityRef kind="ingress" app={head.name} id={head.live.ingress} weight="medium" /> → <EntityRef kind="revision" app={head.name} id={head.live.revision} weight="medium" /></span>}
    </>
  );
}

/** A value inside the fact line's sentence: its own face and ink at medium weight, never the mono. */
export function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/** A value's parts on one line with a middot between them; a part that starts a line has its middot clipped. */
export function Parts({ children }: { children: ReactNode }) {
  return <span className={s.parts}><span className={s.partsIn}>{children}</span></span>;
}

/** An in-page link to a console route. */
export function RouteLink({ to, children, label }: { to: string; children: ReactNode; label?: string }) {
  return <a className={s.inlineLink} href={href(to)} aria-label={label}>{children}</a>;
}

/** The plain paragraph (the section's second explanation): prose width, the secondary ink, inline, never behind an icon. */
export function Explain({ children, label }: { children: ReactNode; label?: string }) {
  return <div className={s.explain} role="note" aria-label={label ?? 'What this page shows'}>{children}</div>;
}

/** A term's one-line explanation where it first appears: the term in the text's weight, the line after it. */
export function Term({ term, children }: { term: string; children: ReactNode }) {
  return <Text as="p" size="sm" tone="secondary"><Text size="sm" weight="medium">{term}.</Text> {children}</Text>;
}

/** The CLI's recipes: what the page does not do as a form, one line each with a copy button. */
export function Recipes({ id, title, note, lines }: { id: string; title: string; note?: ReactNode; lines: { what: string; line: string }[] }) {
  const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
  return (
    <section className={s.recipes} aria-labelledby={id}>
      <div className={s.recipesHead}>
        <Title level="section" id={id}>{title}</Title>
        {note && <Text as="p" size="sm" tone="tertiary">{note}</Text>}
      </div>
      <ul className={s.recipeList}>
        {lines.map((l) => (
          <li key={l.what} className={s.recipe}>
            <Text size="xs" tone="tertiary">{l.what}</Text>
            <span className={s.recipeLine}>
              <span className={s.recipeText}><Text size="xs" tone="secondary" mono>{l.line}</Text></span>
              {clipboard && <IconButton size="sm" icon={Copy} label={`Copy the command: ${l.what}`} onClick={() => { void clipboard.writeText(l.line).catch(() => {}); }} />}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

const TONE_WORD: Record<CellTone, string> = {
  pass: 'passing', near: 'passing, close to the line', fail: 'under the line', unread: 'too few grades to read', none: 'no grades',
};

/** The words a mean's tone says, for its accessible name and its tooltip. */
export const toneWords = (t: CellTone) => TONE_WORD[t];

/**
 * A mean with its count against an eval's line: the mean (two decimals) and
 * `n=44`, in the tone's ink on its soft surface; under the line it carries the
 * hazard's mark too (never colour alone); too few to read is grey with its
 * count, never coloured; no grade is a dash.
 */
export function MeanMark({ cell, threshold, readableN, size = 'sm', whole }: {
  cell: MeanN | null;
  threshold: number;
  readableN: number;
  size?: 'sm' | 'md';
  /**
   * The count is a whole set, not a sample (a run's replays of every case of a
   * benchmark): there are no more grades to wait for, so the mean is read
   * against the line whatever its count.
   */
  whole?: boolean;
}) {
  const tone = cellTone(cell, threshold, whole ? 1 : readableN);
  if (!cell || tone === 'none') return <span className={cn(s.mean, s[`mean_${size}`])} data-tone="none"><Text size="xs" tone="tertiary">—</Text></span>;
  const bare = tone === 'unread';
  return (
    <span className={cn(s.mean, s[`mean_${size}`])} data-tone={tone}>
      {tone === 'fail' && <Icon icon={Alert} size="xs" />}
      <span className={s.meanValue}>{bare ? `n=${cell.n}` : gradeText(cell.mean)}</span>
      {!bare && <span className={s.meanN}>n={cell.n}</span>}
    </span>
  );
}

/** One grade's scalar, coloured against its eval's line as a single grade (no count: one grade is read as itself). */
export function GradeValue({ value, threshold }: { value: number; threshold?: number }) {
  const tone = threshold === undefined ? 'none' : value < threshold ? 'fail' : 'pass';
  return <span className={s.gradeValue} data-tone={tone}>{gradeText(value)}</span>;
}

/**
 * Grades as a list: when, the session (its label, a link to its Ledger at the
 * slice's first step), the slice, and as asked the eval, the revision, the
 * monitor; the grade (against the line when one is given), the measures, the
 * cost. A partial grade (taken before its window could close) says so.
 */
export function GradesTable({ app, grades, asOf, label, thresholdOf, show = {} }: {
  /** The app the eval links point into. */
  app: string;
  grades: readonly Grade[];
  asOf: string;
  label: string;
  thresholdOf?: (g: Grade) => number | undefined;
  show?: { eval?: boolean; revision?: boolean; monitor?: boolean; measures?: boolean };
}) {
  if (grades.length === 0) return <Text as="p" tone="tertiary">No grades yet.</Text>;
  return (
    <div className={s.tableHost}>
      <table className={s.table} aria-label={label}>
        <thead>
          <tr>
            <th scope="col" className={s.cWhen}><Label>When</Label></th>
            {show.eval && <th scope="col"><Label>Eval</Label></th>}
            <th scope="col" className={s.cSession}><Label>Session · steps</Label></th>
            {show.revision && <th scope="col" className={s.cRev}><Label>Revision</Label></th>}
            {show.monitor && <th scope="col" className={s.cMonitor}><Label>Monitor</Label></th>}
            <th scope="col" className={s.num}><Label>Grade</Label></th>
            {show.measures && <th scope="col" className={s.cMeasures}><Label>Measures</Label></th>}
            <th scope="col" className={cn(s.num, s.cCost)}><Label>Cost</Label></th>
          </tr>
        </thead>
        <tbody>
          {grades.map((g) => (
            <tr key={g.id}>
              <td className={s.cWhen}><Time form="relative" at={g.at} now={asOf} size="xs" /></td>
              {show.eval && <td><RouteLink to={routes.quality(app, `evals/${g.eval}`)}>{g.eval}</RouteLink></td>}
              <td className={s.cSession}>
                <span className={s.sessionIn}>
                  <a className={s.inlineLink} href={href(routes.step(app, g.session.id, g.slice.from))} aria-label={`${g.session.label}, steps ${g.slice.from} to ${g.slice.to}, in its Ledger`}>{g.session.label}</a>
                  <Text size="xs" tone="tertiary" tnum>{g.slice.from}–{g.slice.to}</Text>
                  {g.partial && <Text size="xs" tone="tertiary">so far</Text>}
                </span>
              </td>
              {show.revision && <td className={s.cRev}><Text size="sm" tone="secondary"><EntityRef kind="revision" app={app} id={g.revision} /></Text></td>}
              {show.monitor && <td className={s.cMonitor}><Text size="sm" tone="secondary">{g.monitor ?? 'not a monitor'}</Text></td>}
              <td className={s.num}>
                <span className={s.gradeCell}>
                  {g.checks && g.checks.failed.length > 0 && <span className={s.failedCheck} title={`failed: ${g.checks.failed.join('; ')}`}><Icon icon={Alert} size="xs" /><span className={s.hidden}>a check failed: {g.checks.failed.join('; ')}</span></span>}
                  {g.scalar === null ? <Text size="xs" tone="tertiary">not taken</Text> : <GradeValue value={g.scalar} threshold={thresholdOf?.(g)} />}
                </span>
              </td>
              {show.measures && <td className={s.cMeasures}><Text size="xs" tone="tertiary" tnum>{g.measures.map((m) => `${m.name} ${gradeText(m.value)}`).join(' · ') || '—'}</Text></td>}
              <td className={cn(s.num, s.cCost)}>{g.cost > 0 ? <Money micros={g.cost} /> : <Text size="xs" tone="tertiary">free</Text>}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

