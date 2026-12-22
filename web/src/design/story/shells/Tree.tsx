/*
 * The Tree shell: the Workbench's Explorer promoted to the whole console's
 * navigation. One tree on the left (--width-rail) holds the hierarchy, environment →
 * app → session, with the current branch open and everything else closed; the
 * content area on the right is the level's body under a header.
 *
 *   tree      top: the ⌘K trigger. Then the tree: the environment (local) and its nav,
 *             the apps under Apps (closed but the current one), the current
 *             app's nav, Sessions holding the current session (open, its nav)
 *             and its recent siblings, ended by a "search sessions…" row that
 *             opens the palette scoped to the app: the honest answer to an
 *             unbounded set in a tree. Bottom: who I am.
 *   header    the path as text (local › support › support-main), so the way up is
 *             visible when the tree is scrolled; a segment with bounded siblings
 *             (an app) opens a list, as the breadcrumb rule asks. Under it the
 *             glance: the level's three vitals and one line of its parent's.
 *   body      <Body level>; the palette, open at the session level, floats over it.
 *
 * The current row carries the accent-soft fill and the 2px accent bar, as the
 * Workbench's Explorer does; nothing else in the chrome has colour (a session's
 * state dot is a state, and keeps its tone).
 *
 * At 768: the tree leaves the grid and becomes a drawer over the content,
 * opened from a button at the start of the path bar (the path stays, so the
 * way up survives the tree being shut); the glance wraps to two lines and the
 * palette takes the content's width less the gutter.
 */
import type { ReactNode } from 'react';
import { Icon, IconButton, Id, Label, Participant, Status, Text, type StatusTone } from '../..';
import { Check, ChevronDown, ChevronRight, Copy, Search } from '../../icons';
import { cn } from '../../cn';
import { Body } from './Body';
import { app, environment, palette, session, type Level, type Vital } from './fixture';
import s from './Tree.module.css';

export function TreeShell({ level }: { level: Level }) {
  return (
    <div className={s.shell}>
      <Navigator level={level} />
      <main className={s.content} aria-label={level === 'environment' ? environment.name : level === 'app' ? app.name : session.label}>
        <Header level={level} />
        <div className={s.body}><Body level={level} /></div>
      </main>
      {level === 'session' && <Palette />}
    </div>
  );
}

/* The tree. */

interface TreeRow {
  key: string;
  depth: 0 | 1 | 2 | 3 | 4 | 5;
  /** undefined: a leaf; true or false: a branch, open or closed. */
  open?: boolean;
  label: ReactNode;
  /** Quiet text at the row's end. */
  end?: ReactNode;
  current?: boolean;
  /** A row that is an action (search), not a place. */
  action?: boolean;
}

const DEPTH = ['d0', 'd1', 'd2', 'd3', 'd4', 'd5'] as const;

const stateTone = (state: string): StatusTone => (state === 'Running' ? 'live' : state === 'Done' ? 'ok' : 'neutral');

/** A session as the tree names it: its state as a dot, its label; the state's word is kept for assistive technology. */
function SessionName({ label, state }: { label: string; state: string }) {
  return (
    <span className={s.named} title={state}>
      <Status tone={stateTone(state)} size="sm">{label}</Status>
      <span className={s.hidden}>, {state}</span>
    </span>
  );
}

/** The rows at a level: the current branch open, every other branch closed. */
function rows(level: Level): TreeRow[] {
  const out: TreeRow[] = [
    {
      key: 'environment',
      depth: 0,
      open: true,
      current: level === 'environment',
      label: <span className={s.named}><Text weight="heavy">{environment.name}</Text><Text size="xs" tone="tertiary">node</Text></span>,
    },
    { key: 'apps', depth: 1, open: true, label: <Text weight="medium">Apps</Text>, end: environment.apps.length },
  ];
  for (const a of environment.apps) {
    const here = level !== 'environment' && a.name === app.name;
    out.push({ key: `app-${a.name}`, depth: 2, open: here, label: <Text weight={here ? 'heavy' : 'normal'}>{a.name}</Text>, end: a.live ? `${a.live} live` : undefined });
    if (!here) continue;
    for (const item of app.nav) {
      if (item !== 'Sessions') {
        out.push({ key: `app-${item}`, depth: 3, label: <Text>{item}</Text> });
        continue;
      }
      // Sessions: the current item at the app level; at the session level it holds the session.
      const inSession = level === 'session';
      out.push({ key: 'sessions', depth: 3, open: inSession, current: level === 'app', label: <Text weight={inSession ? 'medium' : 'normal'}>Sessions</Text>, end: inSession ? `${app.sessions.length} recent` : undefined });
      if (!inSession) continue;
      for (const x of app.sessions) {
        const open = x.id === session.id;
        out.push({ key: `s-${x.id}`, depth: 4, open, label: <SessionName label={x.label} state={x.state} />, end: open ? undefined : <Id id={x.id} size="xs" /> });
        if (!open) continue;
        session.nav.forEach((n, i) => out.push({ key: `sn-${n}`, depth: 5, current: i === 0, label: <Text>{n}</Text> }));
      }
      out.push({
        key: 'search-sessions',
        depth: 4,
        action: true,
        label: <span className={s.named}><Icon icon={Search} size="xs" /><Text tone="secondary">Search sessions in {app.name}…</Text></span>,
        end: <kbd className={s.kbd}>⌘K</kbd>,
      });
    }
  }
  for (const item of environment.nav.slice(1)) out.push({ key: `environment-${item}`, depth: 1, label: <Text weight="medium">{item}</Text> });
  return out;
}

function Navigator({ level }: { level: Level }) {
  return (
    <nav className={s.nav} aria-label="Console">
      <div className={s['nav-head']}>
        <button type="button" className={s.trigger} aria-haspopup="dialog" aria-expanded={level === 'session'}>
          <Icon icon={Search} size="sm" />
          <span className={s['trigger-text']}>Jump to or run…</span>
          <kbd className={s.kbd}>⌘K</kbd>
        </button>
      </div>
      <ul role="tree" aria-label="Console" className={s.tree}>
        {rows(level).map((r) => (
          <li
            key={r.key}
            role="treeitem"
            aria-level={r.depth + 1}
            aria-expanded={r.open}
            aria-selected={r.current ?? false}
            aria-current={r.current ? 'page' : undefined}
            className={cn(s.row, s[DEPTH[r.depth]], r.current && s.current, r.action && s.action)}
          >
            <span className={s.disclosure} aria-hidden="true">
              {r.open !== undefined && <Icon icon={r.open ? ChevronDown : ChevronRight} size="xs" />}
            </span>
            <span className={s['row-label']}>{r.label}</span>
            {r.end !== undefined && <span className={s['row-end']}>{r.end}</span>}
          </li>
        ))}
      </ul>
      <div className={s['nav-foot']}>
        <Participant audience={environment.you.audience} subject={environment.you.subject} />
        <Text size="xs" tone="tertiary" mono>{environment.version}</Text>
      </div>
    </nav>
  );
}

/* The content's header: the path, then the glance. */

function Header({ level }: { level: Level }) {
  const segments: { name: string; kind: string; switcher?: boolean }[] = [{ name: environment.name, kind: 'environment' }];
  if (level !== 'environment') segments.push({ name: app.name, kind: 'app', switcher: true });
  if (level === 'session') segments.push({ name: session.label, kind: 'session' });
  const vitals = level === 'environment' ? environment.vitals : level === 'app' ? app.vitals : session.vitals;
  const parent = level === 'app' ? { kind: 'environment', name: environment.name, vitals: environment.vitals } : level === 'session' ? { kind: 'app', name: app.name, vitals: app.vitals } : undefined;
  return (
    <header className={s.head}>
      <ol className={s.path} aria-label="Path">
        {segments.map((seg, i) => {
          const last = i === segments.length - 1;
          return (
            <li key={seg.kind} className={s.segment}>
              {i > 0 && <span className={s.sep} aria-hidden="true"><Icon icon={ChevronRight} size="xs" /></span>}
              <span className={s.anchor}>
                <button type="button" className={cn(s.crumb, last && s['crumb-last'])} aria-current={last ? 'page' : undefined} aria-haspopup={seg.switcher ? 'listbox' : undefined} aria-expanded={seg.switcher ? level === 'app' : undefined}>
                  {seg.name}
                  {seg.switcher && <Icon icon={ChevronDown} size="xs" />}
                </button>
                {seg.switcher && level === 'app' && <AppSwitcher />}
              </span>
            </li>
          );
        })}
        {level === 'session' && <li className={s.segment}><Id id={session.id} size="xs" /></li>}
      </ol>
      <div className={s.glance}>
        <dl className={s.vitals}>
          {vitals.map((v) => <VitalCell key={v.name} vital={v} />)}
        </dl>
        {parent && (
          <p className={s.parent}>
            <Text size="xs" tone="tertiary">{parent.kind} </Text>
            <Text size="xs" tone="secondary" weight="medium">{parent.name}</Text>
            {parent.vitals.map((v) => (
              <Text key={v.name} size="xs" tone="tertiary"> · {v.name.toLowerCase()} <Text size="xs" tone="secondary">{v.value}</Text></Text>
            ))}
          </p>
        )}
      </div>
    </header>
  );
}

function VitalCell({ vital }: { vital: Vital }) {
  return (
    <div className={s.vital}>
      <dt><Label>{vital.name}</Label></dt>
      <dd>{vital.tone ? <Status tone={vital.tone} size="sm">{vital.value}</Status> : <Text weight="medium" tnum>{vital.value}</Text>}</dd>
    </div>
  );
}

/** The apps segment's list: the environment's apps, a bounded set, the current one checked. */
function AppSwitcher() {
  return (
    <ul className={s.popover} role="listbox" aria-label="Apps">
      {environment.apps.map((a) => {
        const here = a.name === app.name;
        return (
          <li key={a.name} role="option" aria-selected={here} className={cn(s.option, here && s['option-current'])}>
            <span className={s.check} aria-hidden="true">{here && <Icon icon={Check} size="xs" />}</span>
            <Text weight={here ? 'medium' : 'normal'}>{a.name}</Text>
            <span className={s['option-end']}><Text size="xs" tone="tertiary">{a.live} live · {a.month}</Text></span>
          </li>
        );
      })}
    </ul>
  );
}

/* The palette: open at the session level, over the body. */

function Palette() {
  return (
    <div className={s.palette} role="dialog" aria-label="Command palette">
      <div className={s['palette-field']}>
        <Icon icon={Search} size="sm" />
        <span className={s['palette-input']}><Text tone="tertiary">Jump to or run…</Text></span>
        <span className={s.scope}><Text size="xs" tone="secondary">in {session.label}</Text></span>
        <kbd className={s.kbd}>esc</kbd>
      </div>
      <div className={s['palette-group']}>
        <Label>Jump to</Label>
        <ul className={s['palette-list']}>
          {palette.jumps.map((j, i) => (
            <li key={j.kind + j.name} className={cn(s.item, i === 0 && s['item-current'])} aria-selected={i === 0}>
              <span className={s['item-kind']}><Text size="xs" tone="tertiary">{j.kind}</Text></span>
              <Text weight="medium">{j.name}</Text>
              <span className={s['item-end']}><Text size="xs" tone="tertiary">{j.hint}</Text></span>
            </li>
          ))}
        </ul>
      </div>
      <div className={s['palette-group']}>
        <Label>{session.label}</Label>
        <ul className={s['palette-list']}>
          {palette.commands.map((c) => (
            <li key={c.name} className={s.item}>
              <span className={s['item-main']}>
                <span className={s['item-name']}><Text weight="medium">{c.name}</Text></span>
                <span className={s['item-hint']}><Text size="xs" tone="tertiary" truncate>{c.hint}</Text></span>
              </span>
              {c.cli && (
                <span className={s.cli}>
                  <Text size="xs" tone="secondary" mono truncate title={c.cli}>{c.cli}</Text>
                  <IconButton size="sm" icon={Copy} label={`Copy as CLI: ${c.cli}`} />
                </span>
              )}
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}
