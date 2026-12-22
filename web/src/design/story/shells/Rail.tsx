import type { ReactNode } from 'react';
import { Icon, IconButton, Id, Label, Participant, Row, Status, Text, TextInput } from '../..';
import { Check, ChevronDown, ChevronRight, Copy, Search } from '../../icons';
import { cn } from '../../cn';
import { Body } from './Body';
import { app, environment, palette, session, type Level, type Vital } from './fixture';
import s from './Rail.module.css';

/**
 * The Collapsing rail shell: one vertical rail per level descended through.
 * The parent levels collapse to narrow rails (--control-lg wide: the level's
 * mark at the head, a two-letter mark per nav item with its name as the
 * tooltip, the level's kind set vertically) and the current level is the one
 * wide rail, its nav as text and its three vitals at its foot. Node: one wide
 * rail. App: environment narrow, support wide. Session: environment and support narrow, support-main
 * wide. Who I am sits at the foot of the environment rail at every level, an initial
 * when the rail is narrow.
 *
 * Above the rails, the ⌘K trigger (as wide as the rails are together); above
 * the body, the breadcrumb spelled out as the way up, though the rails imply
 * it. The accent is spent on the current nav item in the wide rail and on the
 * palette's selected row; a parent rail's item on the path down is filled with
 * paper, never the accent.
 *
 * Width at 1160: 2 × --control-lg + the wide rail (224) = 304 at the session
 * level, leaving the body about 856, which reads. At 768 the parent rails fold
 * into one narrow "up" rail (the nearest parent's mark, with the rest of the
 * way up in the breadcrumb's first segment as a list), so the shell never
 * spends more than --control-lg on what is above; below that the wide rail
 * itself collapses to marks and opens over the body.
 */
export function RailShell({ level }: { level: Level }) {
  const depth = level === 'environment' ? 0 : level === 'app' ? 1 : 2;
  return (
    <div className={cn(s.shell, depth === 2 && s.tall)}>
      <div className={s.trigger}>
        <button type="button" className={cn(s.search, depth === 2 && s.pressed)} aria-label="Search and commands (⌘K)" aria-expanded={depth === 2}>
          <Icon icon={Search} size="sm" />
          <span className={s['search-text']}>Jump to, or run…</span>
          <kbd className={s.kbd}>⌘K</kbd>
        </button>
      </div>
      <Crumbs level={level} />

      <div className={s.rails}>
        {depth === 0 ? (
          <WideRail kind="environment" title={environment.name} sub={<Text size="xs" tone="tertiary" mono>{environment.version}</Text>} nav={environment.nav} current="Apps" vitals={environment.vitals} you />
        ) : (
          <NarrowRail kind="environment" name={environment.name} nav={environment.nav} path="Overview" you />
        )}
        {depth === 1 && (
          <WideRail
            kind="app"
            title={app.name}
            sub={<Text size="xs" tone="tertiary">in {environment.name} · {environment.vitals[1]!.value} live sessions</Text>}
            nav={app.nav}
            current="Overview"
            vitals={app.vitals}
          />
        )}
        {depth === 2 && (
          <>
            <NarrowRail kind="app" name={app.name} nav={app.nav} path="Overview" />
            <WideRail
              kind="session"
              title={session.label}
              sub={<Text size="xs" tone="tertiary">in {app.name} · {app.vitals[0]!.value} live sessions</Text>}
              id={session.id}
              nav={session.nav}
              current="Overview"
              vitals={session.vitals}
            />
          </>
        )}
      </div>

      <main className={s.body} aria-label={level}>
        <Body level={level} />
      </main>

      {depth === 2 && <Palette />}
    </div>
  );
}

/** Two letters per nav item, chosen so siblings never collide (Sessions Se, Settings St, Spend Sp). */
const MARK: Record<string, string> = {
  Overview: 'Ov', Apps: 'Ap', Spend: 'Sp', Nodes: 'No', Settings: 'St',
  Sessions: 'Se', Deployments: 'De', Revisions: 'Re', Quality: 'Qu',
  Topology: 'To', Ledger: 'Le', Chat: 'Ch', Diagnostics: 'Di',
};

/** A parent level, collapsed: its mark (the way up to it), its nav as marks, its kind turned vertical, who I am at the node's foot. */
function NarrowRail({ kind, name, nav, path, you }: { kind: string; name: string; nav: string[]; path: string; you?: boolean }) {
  return (
    <nav className={cn(s.rail, s.narrow)} aria-label={`${kind} ${name}`}>
      <a className={s.mark} href="#" title={`${kind} ${name}: go up`}>{name.slice(0, 2)}</a>
      <ul className={s['mark-list']}>
        {nav.map((n) => (
          <li key={n}>
            <a href="#" className={cn(s['nav-mark'], n === path && s.path)} title={n} aria-label={n} aria-current={n === path ? 'true' : undefined}>
              {MARK[n] ?? n.slice(0, 2)}
            </a>
          </li>
        ))}
      </ul>
      <span className={s.vertical} aria-hidden="true">{kind} · {name}</span>
      {you && (
        <span className={s.initial} title={`${environment.you.audience} ${environment.you.subject}`}>
          {environment.you.subject.slice(0, 1)}
        </span>
      )}
    </nav>
  );
}

/** The current level: its head (name, one line of the parent's), its nav as text, its three vitals, who I am on the environment. */
function WideRail({ kind, title, sub, id, nav, current, vitals, you }: {
  kind: string; title: string; sub: ReactNode; id?: string; nav: string[]; current: string; vitals: Vital[]; you?: boolean;
}) {
  return (
    <nav className={cn(s.rail, s.wide)} aria-label={`${kind} ${title}`}>
      <div className={s.head}>
        <Row gap="2" align="baseline">
          <Label>{kind}</Label>
          {id && <Id id={id} size="xs" />}
        </Row>
        <span className={s.title}>{title}</span>
        {sub}
      </div>
      <ul className={s['nav-list']}>
        {nav.map((n) => (
          <li key={n}>
            <a href="#" className={cn(s.item, n === current && s.current)} aria-current={n === current ? 'page' : undefined}>{n}</a>
          </li>
        ))}
      </ul>
      <dl className={s.vitals}>
        {vitals.map((v) => (
          <div key={v.name} className={s.vital}>
            <dt><Text size="xs" tone="tertiary">{v.name}</Text></dt>
            <dd>{v.tone ? <Status tone={v.tone} size="sm">{v.value}</Status> : <Text weight="medium" tnum>{v.value}</Text>}</dd>
          </div>
        ))}
      </dl>
      {you && (
        <div className={s.you}>
          <Participant audience={environment.you.audience} subject={environment.you.subject} you />
          <Text size="xs" tone="tertiary" mono>{environment.you.scopes.join(' ')}</Text>
        </div>
      )}
    </nav>
  );
}

/** The way up, spelled out; at the app level the apps segment's list is open. */
function Crumbs({ level }: { level: Level }) {
  return (
    <nav className={s.crumbs} aria-label="Breadcrumb">
      <ol className={s['crumb-list']}>
        <li className={s.crumb}>
          {level === 'environment' ? <Text weight="medium">{environment.name}</Text> : <a href="#" className={s['crumb-link']}>{environment.name}</a>}
        </li>
        {level !== 'environment' && (
          <li className={cn(s.crumb, s.switch)}>
            <Sep />
            <button type="button" className={cn(s['crumb-button'], level === 'app' && s.open)} aria-expanded={level === 'app'} aria-haspopup="listbox">
              {level === 'app' ? <Text weight="medium">{app.name}</Text> : <span className={s['crumb-link']}>{app.name}</span>}
              <Icon icon={ChevronDown} size="xs" />
            </button>
            {level === 'app' && <AppsList />}
          </li>
        )}
        {level === 'session' && (
          <li className={s.crumb}>
            <Sep />
            <button type="button" className={s['crumb-button']} aria-haspopup="dialog" title="Sessions: opens the palette scoped to support">
              <Text weight="medium">{session.label}</Text>
              <Icon icon={Search} size="xs" />
            </button>
          </li>
        )}
      </ol>
    </nav>
  );
}

function Sep() {
  return <span className={s.sep} aria-hidden="true"><Icon icon={ChevronRight} size="xs" /></span>;
}

/** The apps segment's switcher: a bounded set, so a list. */
function AppsList() {
  return (
    <ul className={s.menu} role="listbox" aria-label="Apps">
      {environment.apps.map((a) => (
        <li key={a.name} role="option" aria-selected={a.name === app.name} className={cn(s.option, a.name === app.name && s.chosen)}>
          <span className={s.tick}>{a.name === app.name && <Icon icon={Check} size="xs" />}</span>
          <Text weight="medium">{a.name}</Text>
          <span className={s['option-hint']}><Text size="xs" tone="tertiary">{a.live} live · {a.ingress}</Text></span>
        </li>
      ))}
    </ul>
  );
}

/** The palette, open on the session: it floats from the wide rail's left edge, jumps first, then the session's commands with their CLI. */
function Palette() {
  return (
    <div className={s.palette} role="dialog" aria-label="Palette">
      <div className={s['palette-input']}>
        <TextInput icon={Search} placeholder="Jump to, or run a command on support-main" aria-label="Search" />
      </div>
      <div className={s.group}>
        <Label>Jump to</Label>
        <ul className={s.rows}>
          {palette.jumps.map((j, i) => (
            <li key={j.kind + j.name} className={cn(s.prow, i === 0 && s.selection)}>
              <span className={s.kind}><Text size="xs" tone="tertiary">{j.kind}</Text></span>
              <Text weight="medium">{j.name}</Text>
              <span className={s.phint}><Text size="xs" tone="tertiary">{j.hint}</Text></span>
            </li>
          ))}
        </ul>
      </div>
      <div className={s.group}>
        <Label>support-main</Label>
        <ul className={s.rows}>
          {palette.commands.map((c) => (
            <li key={c.name} className={s.prow}>
              <span className={s.command}>
                <Text weight="medium">{c.name}</Text>
                <Text size="xs" tone="tertiary">{c.hint}</Text>
              </span>
              {c.cli && (
                <span className={s.cli}>
                  <Text size="xs" tone="secondary" mono truncate title={c.cli}>{c.cli}</Text>
                  <IconButton size="sm" icon={Copy} label="Copy as CLI" />
                </span>
              )}
            </li>
          ))}
        </ul>
      </div>
      <div className={s['palette-foot']}>
        <Text size="xs" tone="tertiary">↑↓ to move · ↵ to open · esc to close</Text>
      </div>
    </div>
  );
}
