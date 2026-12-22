/*
 * The Drill-down shell, GitHub-style: the page gets simpler as the operator
 * descends, not deeper. Four bands, top to bottom:
 *
 *   bar     the same at every level: the brand, the breadcrumb spine, the ⌘K
 *           trigger, who I am. The breadcrumb is the only way up; a segment
 *           with bounded siblings (the app) opens a list, the session segment
 *           (unbounded siblings) carries a search glyph and opens the palette
 *           scoped to the app's sessions.
 *   tabs    the current level's nav only (environment.nav, app.nav, session.nav); the
 *           current tab's underline is the only accent in the chrome.
 *   glance  the parent's one line, then the level's three vitals.
 *   body    <Body level={level} />.
 *
 * Shown open: the app crumb's switcher at the app level (environment.apps with their
 * live count and month spend), the palette at the session level (dropped from
 * the bar as a floating panel over a paper scrim: jumps, then the session's
 * commands with their CLI form and a copy button).
 *
 * At 768: the bar keeps the brand mark (the word drops), the spine and who I
 * am; the ⌘K trigger shrinks to its glyph and key; the crumbs before the
 * current one collapse to "…" (a list of the hidden ancestors) once the spine
 * would wrap. The tab row scrolls sideways under a fade rather than wrapping.
 * The glance strip wraps its vitals under the parent's line. The palette
 * becomes the bar's full width.
 */
import type { ReactNode } from 'react';
import { Icon, IconButton, Id, Label, Participant, Ring, Row, Text } from '../..';
import { Check, ChevronDown, ChevronRight, Copy, Search } from '../../icons';
import { cn } from '../../cn';
import { Body } from './Body';
import { app, environment, palette, session, type Level, type Vital } from './fixture';
import s from './DrillDown.module.css';

export function DrillDownShell({ level }: { level: Level }) {
  const nav = level === 'environment' ? environment.nav : level === 'app' ? app.nav : session.nav;
  const vitals = level === 'environment' ? environment.vitals : level === 'app' ? app.vitals : session.vitals;
  return (
    <div className={cn(s.shell, level === 'session' && s.tall)}>
      <Bar level={level} />
      <nav aria-label={`${level} navigation`} className={s.tabs}>
        {nav.map((item, i) => (
          <a key={item} href="#shell" aria-current={i === 0 ? 'page' : undefined} className={cn(s.tab, i === 0 && s.current)}>{item}</a>
        ))}
      </nav>
      <Glance parent={<ParentLine level={level} />} vitals={vitals} />
      <main className={s.body}><Body level={level} /></main>
      {level === 'session' && <Palette />}
    </div>
  );
}

/* The bar: the same at every level. */

function Bar({ level }: { level: Level }) {
  return (
    <header className={s.bar}>
      <span className={s.brand}><Ring steps={9} /><span className={s.word}>arbor</span></span>
      <ol className={s.crumbs} aria-label="Where you are">
        <Crumb current={level === 'environment'}>{environment.name}</Crumb>
        {level !== 'environment' && <Crumb current={level === 'app'} opens="list" open={level === 'app'} menu={<Switcher />}>{app.name}</Crumb>}
        {level === 'session' && (
          <Crumb current opens="palette" open>
            <span className={s.named}>{session.label}<Id id={session.id} /></span>
          </Crumb>
        )}
      </ol>
      <button type="button" className={cn(s.trigger, level === 'session' && s.triggerOpen)} aria-label="Open the palette">
        <Icon icon={Search} size="sm" />
        <span className={s.triggerText}>Jump to, or do…</span>
        <kbd className={s.key}>⌘K</kbd>
      </button>
      <span className={s.you}><Participant audience={environment.you.audience} subject={environment.you.subject} /></span>
    </header>
  );
}

/** A breadcrumb segment. `opens`: list for bounded siblings (a chevron), palette for unbounded ones (a search glyph). */
function Crumb({ current, opens, open, menu, children }: { current?: boolean; opens?: 'list' | 'palette'; open?: boolean; menu?: ReactNode; children: ReactNode }) {
  return (
    <li className={s.crumb}>
      <span className={s.sep} aria-hidden><Icon icon={ChevronRight} size="xs" /></span>
      <button
        type="button"
        aria-current={current ? 'location' : undefined}
        aria-expanded={opens ? Boolean(open) : undefined}
        aria-haspopup={opens === 'list' ? 'listbox' : opens === 'palette' ? 'dialog' : undefined}
        className={cn(s.segment, current && s.here, open && s.segmentOpen)}
      >
        {children}
        {opens === 'list' && <span className={s.glyph}><Icon icon={ChevronDown} size="xs" /></span>}
        {opens === 'palette' && <span className={s.glyph}><Icon icon={Search} size="xs" /></span>}
      </button>
      {open && menu}
    </li>
  );
}

/* The glance strip: the parent's one line, then three vitals. */

function ParentLine({ level }: { level: Level }) {
  if (level === 'environment') return <Text size="xs" tone="tertiary" mono>arbor {environment.version}</Text>;
  if (level === 'app') return <Text size="xs" tone="tertiary">node {environment.name} · {environment.vitals[0]!.value} this month · {environment.vitals[1]!.value} live</Text>;
  return <Text size="xs" tone="tertiary">app {app.name} · {app.vitals[0]!.value} live · {app.vitals[2]!.value}</Text>;
}

function Glance({ parent, vitals }: { parent: ReactNode; vitals: Vital[] }) {
  return (
    <div className={s.glance}>
      <span className={s.parent}>{parent}</span>
      <dl className={s.vitals}>
        {vitals.map((v) => (
          <div key={v.name} className={s.vital}>
            <dt><Text size="xs" tone="tertiary">{v.name}</Text></dt>
            <dd><Text size="sm" weight="medium" tone={v.tone ?? 'primary'} tnum>{v.value}</Text></dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

/* The app crumb's switcher, open: the apps, bounded, with their live count and month spend. */

function Switcher() {
  return (
    <div className={s.switcher} role="listbox" aria-label="Switch app">
      <div className={s.popHead}><Label>Apps on {environment.name}</Label></div>
      {environment.apps.map((a) => (
        <div key={a.name} role="option" aria-selected={a.name === app.name} className={s.option}>
          <span className={s.check}>{a.name === app.name && <Icon icon={Check} size="sm" />}</span>
          <Text size="sm" weight={a.name === app.name ? 'medium' : 'normal'}>{a.name}</Text>
          <span className={s.grow} />
          <Text size="xs" tone="secondary" tnum>{a.live} live</Text>
          <Text size="xs" tone="tertiary" tnum>{a.month}</Text>
        </div>
      ))}
    </div>
  );
}

/* The palette, open: jumps first, then the session's commands with their CLI. */

function Palette() {
  return (
    <>
      <div className={s.scrim} aria-hidden />
      <div className={s.palette} role="dialog" aria-label="Palette">
        <label className={s.query}>
          <Icon icon={Search} size="md" />
          <input className={s.input} placeholder="Jump to, or do…" aria-label="Jump to, or do" readOnly />
          <span className={s.scope}><Text size="xs" tone="tertiary">in {app.name}</Text></span>
        </label>
        <div className={s.group}>
          <div className={s.groupHead}><Label>Jump to</Label></div>
          {palette.jumps.map((j, i) => (
            <div key={j.kind + j.name} className={cn(s.item, i === 0 && s.active)}>
              <span className={s.kind}><Text size="xs" tone="tertiary">{j.kind}</Text></span>
              <Text size="sm" weight="medium">{j.name}</Text>
              <span className={s.grow} />
              <Text size="xs" tone="tertiary">{j.hint}</Text>
            </div>
          ))}
        </div>
        <div className={s.group}>
          <div className={s.groupHead}><Label>{session.label}</Label></div>
          {palette.commands.map((c) => (
            <div key={c.name} className={s.item}>
              <span className={s.command}>
                <Text size="sm" weight="medium">{c.name}</Text>
                <Text size="xs" tone="tertiary" truncate>{c.hint}</Text>
              </span>
              <span className={s.grow} />
              {c.cli ? (
                <Row gap="1" align="center">
                  <code className={s.cli}>{c.cli}</code>
                  <IconButton icon={Copy} label="Copy as CLI" size="sm" />
                </Row>
              ) : (
                <Text size="xs" tone="tertiary">console only</Text>
              )}
            </div>
          ))}
        </div>
        <div className={s.foot}>
          <Row gap="4">
            {[['↑↓', 'move'], ['↵', 'open'], ['⌘C', 'copy as CLI'], ['esc', 'close']].map(([k, what]) => (
              <Text key={k} size="xs" tone="tertiary"><kbd className={s.key}>{k}</kbd>{what}</Text>
            ))}
          </Row>
        </div>
      </div>
    </>
  );
}
