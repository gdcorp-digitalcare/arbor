/*
 * The Bar and rail shell, the one chosen: now a thin composition of the kit's
 * shell (src/design/shell: Shell, Bar, Breadcrumb, Rail, useShellState) over
 * the fixture. The Drill-down's bar is how the operator moves between
 * contexts, the Rail's one wide rail is how they move within one.
 *
 *   bar     the same at every level: the ring mark and "arbor", the breadcrumb
 *           spine (environment › app › session), the ⌘K trigger, who I am. The app
 *           segment (bounded siblings) opens a list; the session segment
 *           (unbounded siblings) carries the search glyph and opens the palette
 *           scoped to the app's sessions. While the rail is collapsed, the
 *           level's vitals sit in the bar.
 *   rail    the current level's only: its head the parent's one line ("in support
 *           · 3 live sessions"; on the environment, its version) with the collapse
 *           control, its nav as text (the current item on the accent-soft row
 *           with the 2px bar), its three vitals after the nav; the grip on its
 *           edge resizes it. Width and collapse are remembered per frame
 *           (arbor.shell.kit.<level>, or the stateKey given).
 *   body    <Body level={level} />, the rest of the width.
 *
 * Shown open, for the story: the app segment's switcher at the app level
 * (Breadcrumb's forceOpen, which a page never sets), the palette at the
 * session level, dropped from the ⌘K trigger and anchored to its right edge.
 * The palette is the story's own until the real one is built.
 *
 * At 768 and 390: the Shell's (the rail a drawer from the bar's toggle; the
 * breadcrumb its last segment with an up control); see shell/Shell.tsx.
 */
import type { ReactNode } from 'react';
import { Bar, Icon, IconButton, Id, Label, PaletteTrigger, Rail, Row, Shell, Text, useShellState, type Crumb } from '../..';
import { Copy, Search } from '../../icons';
import { cn } from '../../cn';
import { Body } from './Body';
import { app, environment, palette, session, type Level } from './fixture';
import s from './Hybrid.module.css';

export interface HybridShellProps {
  level: Level;
  /** The rail's current item; the level's first by default (Apps, Sessions, Actors). */
  current?: string;
  /** Show the palette open (the shell story does at the session level; a page story does not). */
  palette?: boolean;
  /** Show the app segment's switcher open (the shell story does at the app level). */
  switcher?: boolean;
  /** The rail collapsed until the frame remembers otherwise. */
  collapsed?: boolean;
  /** Where the frame's width and collapse are remembered (arbor.shell.<stateKey>); kit.<level> by default. */
  stateKey?: string;
  /** The page inside the shell; the story's plain Body by default. */
  children?: ReactNode;
}

const DEFAULT_CURRENT: Record<Level, string> = { environment: 'Overview', app: 'Overview', session: 'Overview' };
const NAV: Record<Level, string[]> = { environment: environment.nav, app: app.nav, session: session.nav };
const VITALS = { environment: environment.vitals, app: app.vitals, session: session.vitals };

export function HybridShell({ level, current, palette: open = level === 'session', switcher = level === 'app', collapsed, stateKey, children }: HybridShellProps) {
  const state = useShellState(stateKey ?? `kit.${level}`, { initial: { collapsed } });
  const here = current ?? DEFAULT_CURRENT[level];
  const vitals = VITALS[level];
  const head = level === 'environment'
    ? <Text size="xs" tone="tertiary" mono>arbor {environment.version}</Text>
    : level === 'app'
      ? <Text size="xs" tone="tertiary">in {environment.name} · {environment.vitals[1]!.value} live sessions</Text>
      : <Text size="xs" tone="tertiary">in {app.name} · {app.vitals[0]!.value} live sessions</Text>;
  const crumbs = crumbsAt(level);

  return (
    <div className={cn(s.story, open && s.tall)}>
      <Shell
        contained
        railWidth={state.width}
        collapsed={state.collapsed}
        current={here}
        bar={
          <Bar
            crumbs={crumbs}
            forceOpen={switcher && level === 'app' ? 1 : undefined}
            you={environment.you}
            vitals={vitals}
            trigger={<span className={s.anchor}><PaletteTrigger open={open} />{open && <Palette />}</span>}
          />
        }
        rail={
          <Rail
            label={level}
            head={head}
            items={NAV[level].map((n) => ({ label: n, href: '#shell', current: n === here }))}
            collapsed={state.collapsed}
            onToggle={state.onToggle}
            width={state.width}
            onResize={state.onResize}
          />
        }
      >
        {children ?? <Body level={level} />}
      </Shell>
    </div>
  );
}

/** The spine at a level: the environment, then the app (a list of its siblings), then the session (the palette, scoped to the app's sessions). */
function crumbsAt(level: Level): Crumb[] {
  const node: Crumb = { label: environment.name, href: level === 'environment' ? undefined : '#shell' };
  if (level === 'environment') return [node];
  const apps: Crumb = {
    label: app.name,
    href: level === 'session' ? '#shell' : undefined,
    switcher: {
      kind: 'list',
      title: `Apps on ${environment.name}`,
      items: environment.apps.map((a) => ({
        label: a.name,
        current: a.name === app.name,
        href: '#shell',
        hint: <><Text size="xs" tone="secondary" tnum>{a.live} live</Text><Text size="xs" tone="tertiary" tnum>{a.month}</Text></>,
      })),
    },
  };
  if (level === 'app') return [node, apps];
  return [node, apps, {
    label: <span className={s.named}>{session.label}<Id id={session.id} /></span>,
    name: session.label,
    switcher: { kind: 'search', placeholder: `Find a session in ${app.name}`, onOpen: () => {} },
  }];
}

/* The palette, open: dropped from the trigger, jumps first, then the session's verbs, then the reference to hand over. */

function Palette() {
  return (
    <div className={s.palette} role="dialog" aria-label="Palette">
      <label className={s.query}>
        <Icon icon={Search} size="md" />
        <input className={s.input} placeholder="Jump to, or do…" aria-label="Jump to, or do" readOnly />
        <span className={s.scope}><Text size="xs" tone="tertiary">in {app.name}</Text></span>
      </label>
      <div className={s.group}>
        <div className={s.groupHead}><Label>Jump to</Label></div>
        {palette.jumps.map((j, i) => (
          <div key={j.kind + j.name} className={cn(s.prow, i === 0 && s.active)}>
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
          <div key={c.name} className={s.prow}>
            <Text size="sm" weight="medium">{c.name}</Text>
            <span className={s.grow} />
            {c.ref ? (
              <Row gap="1" align="center">
                <code className={s.ref}>{c.ref}</code>
                <IconButton icon={Copy} label="Copy reference" size="sm" />
              </Row>
            ) : (
              <Text size="xs" tone="tertiary" truncate>{c.hint}</Text>
            )}
          </div>
        ))}
      </div>
      <div className={s.foot}>
        <Row gap="4">
          {[['↑↓', 'move'], ['↵', 'open'], ['esc', 'close']].map(([k, what]) => (
            <Text key={k} size="xs" tone="tertiary"><kbd className={s.key}>{k}</kbd>{what}</Text>
          ))}
        </Row>
      </div>
    </div>
  );
}
