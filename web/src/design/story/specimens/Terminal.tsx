import { useId, useState, type CSSProperties, type KeyboardEvent, type ReactNode } from 'react';
import {
  ActorName, Button, Duration, Id, Label, Money, Num, Participant, Ref, Segmented, Status, Switch, Text, TextInput, Time, Tokens,
  type Lane, type StatusTone,
} from '../..';
import { GitFork, LayoutGrid, Search, Send } from '../../icons';
import { cn } from '../../cn';
import { formatPercent } from '../../values/format';
import s from './Terminal.module.css';

/**
 * The session page in the Terminal layout: the screen for watching a session
 * live, read and driven from the keyboard. The same content as the Workbench
 * (Workbench.tsx), in its own structure: a one-line status bar in place of the
 * page header, a tab strip with key hints, the by-actor table as a full-bleed
 * grid with a cursor row, the activity as a log tail, the conversation as a
 * transcript, and a command line at the foot. The fixture is five actors: front
 * with its three children, and archivist, front's sibling under the session.
 *
 * The screen's tiers (UI-Mental-Model §1.1):
 *   primary    what the session is doing now: the status bar (its state and its spend)
 *   secondary  the actors (the cursor row first) and their activity
 *   tertiary   ids, times, the session's metadata line, key hints
 * Hierarchy is weight and position, never size: every line is sm, hints xs.
 * The one primary action is Send, on the command line.
 */
export function TerminalSpecimen() {
  const [tab, setTab] = useState('costs');
  const [basis, setBasis] = useState('own');
  const [tools, setTools] = useState(false);
  const [cursor, setCursor] = useState(0);
  const filterId = useId();

  /** The page's keys: 1–6 pick a tab, j/k move the cursor, / goes to the filter. Typing in a field is left alone. */
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const t = e.target as HTMLElement;
    if (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA') return;
    const n = Number(e.key);
    if (n >= 1 && n <= TABS.length) { setTab(TABS[n - 1]!.value); return; }
    if (e.key === 'j' || e.key === 'ArrowDown') { e.preventDefault(); setCursor((c) => Math.min(ACTORS.length - 1, c + 1)); }
    if (e.key === 'k' || e.key === 'ArrowUp') { e.preventDefault(); setCursor((c) => Math.max(0, c - 1)); }
    if (e.key === '/') { e.preventDefault(); document.getElementById(filterId)?.focus(); }
  };

  return (
    <div className={s.specimen} data-layout="terminal" onKeyDown={onKey}>
      <StatusBar />
      <MetaLine />
      <TabStrip value={tab} onChange={setTab} />

      <section className={s.section} aria-labelledby={`${filterId}-actors`}>
        <SectionHead id={`${filterId}-actors`} label="By actor" count={ACTORS.length}>
          <TextInput id={filterId} size="sm" icon={Search} placeholder="filter actors   /" aria-label="Filter actors" />
          <Segmented size="sm" label="Cost basis" options={BASIS} value={basis} onChange={setBasis} />
          <Switch label="Show tools" checked={tools} onChange={setTools} />
        </SectionHead>
        <ActorGrid cursor={cursor} onCursor={setCursor} basis={basis} />
      </section>

      <div className={s.split}>
        <section className={s.pane} aria-labelledby={`${filterId}-activity`}>
          <SectionHead id={`${filterId}-activity`} label="Activity" count={ACTIVITY.length}>
            <Text size="xs" tone="tertiary">following · newest last</Text>
          </SectionHead>
          <LogTail />
        </section>
        <section className={cn(s.pane, s['pane-end'])} aria-labelledby={`${filterId}-chat`}>
          <SectionHead id={`${filterId}-chat`} label="Conversation" count={2} />
          <Transcript />
        </section>
      </div>

      <CommandLine />
    </div>
  );
}

const TABS = [
  { value: 'actors', label: 'Actors' },
  { value: 'chat', label: 'Chat' },
  { value: 'activity', label: 'Activity' },
  { value: 'memory', label: 'Memory' },
  { value: 'costs', label: 'Costs' },
  { value: 'diagnostics', label: 'Diagnostics' },
];

const BASIS = [
  { value: 'own', label: 'Own' },
  { value: 'inclusive', label: 'Inclusive' },
];

/** A key a control answers to, shown as a hint beside it. */
function Key({ children }: { children: ReactNode }) {
  return <kbd className={s.key}>{children}</kbd>;
}

/** One fact on the status bar: its name as a label, its value beside it. */
function Cell({ name, children }: { name: string; children: ReactNode }) {
  return (
    <span className={s.cell}>
      <Label>{name}</Label>
      <span className={s['cell-value']}>{children}</span>
    </span>
  );
}

/** The status bar: what the session is doing now, on one line. It replaces the page header. */
function StatusBar() {
  return (
    <header className={s.statusbar}>
      <span className={s.ident}>
        <span className={s.name}>support-main</span>
        <Id id={SESSION.id} />
      </span>
      <Status tone="live">Running</Status>
      <Cell name="Rev"><Ref emphasis="medium">r2</Ref></Cell>
      <Cell name="Actors"><Num value={ACTORS.length} emphasis="medium" /></Cell>
      <Cell name="Spend">
        <Money micros={SESSION.spent} cap={SESSION.cap} emphasis="medium" />
        <Meter value={(SESSION.spent / SESSION.cap) * 100} label="Budget spent" />
        <Text tone="secondary" tnum>{formatPercent(SESSION.spent / SESSION.cap)}</Text>
      </Cell>
      <Cell name="Steps"><Num value={SESSION.steps} emphasis="medium" /><Text tone="tertiary">no cap</Text></Cell>
      <Cell name="Elapsed"><Duration ms={SESSION.elapsed} emphasis="medium" /></Cell>
      <span className={s.push}><Status tone="warn" size="sm">1 call unpriced</Status></span>
    </header>
  );
}

/** The session's metadata, tertiary, under the status bar. */
function MetaLine() {
  return (
    <div className={s.meta}>
      <Cell name="Code"><Ref tone="secondary">0.1.0-dev.1</Ref></Cell>
      <Cell name="Ingress"><Ref tone="secondary">latest</Ref></Cell>
      <Cell name="Gateway"><Text tone="secondary">front</Text></Cell>
      <Cell name="Created"><Time at={SESSION.created} tone="secondary" /></Cell>
      <Cell name="You"><Participant audience="employee" subject="local" tone="secondary" /></Cell>
    </div>
  );
}

/** The tabs as a strip with their keys; the current one in ink, marked in the accent. Actions sit at its end. */
function TabStrip({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  return (
    <div className={s.strip}>
      <div role="tablist" aria-label="Session" className={s.tabs}>
        {TABS.map((t, i) => (
          <button
            key={t.value}
            type="button"
            role="tab"
            aria-selected={t.value === value}
            aria-keyshortcuts={String(i + 1)}
            className={cn(s.tab, t.value === value && s.current)}
            onClick={() => onChange(t.value)}
          >
            <span className={s['tab-key']}>{i + 1}</span>
            {t.label}
          </button>
        ))}
      </div>
      <div className={s.actions}>
        <Button size="sm" icon={LayoutGrid} aria-keyshortcuts="t">Open tiles <Key>t</Key></Button>
        <Button size="sm" icon={GitFork} aria-keyshortcuts="f">Fork <Key>f</Key></Button>
        <Button size="sm" danger aria-keyshortcuts="Shift+X">Terminate <Key>X</Key></Button>
      </div>
    </div>
  );
}

/** A section's head: its label, a rule to the edge, and its tools at the end. */
function SectionHead({ id, label, count, children }: { id: string; label: string; count?: number; children?: ReactNode }) {
  return (
    <div className={s.head}>
      <Label as="h2" id={id}>{label}</Label>
      {count !== undefined && <Num value={count} size="xs" tone="tertiary" />}
      <span className={s.rule} aria-hidden="true" />
      {children !== undefined && <div className={s.tools}>{children}</div>}
    </div>
  );
}

/** A thin bar for the share of the budget spent. The share is data, so it travels as --value. */
function Meter({ value, label }: { value: number; label: string }) {
  return (
    <span className={s.meter} role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={value}>
      <span className={s.fill} style={{ '--value': `${value}%` } as CSSProperties} />
    </span>
  );
}

/** The session: its id, when it was created, how long it has run, what it has spent against its cap (micro-dollars), its steps. */
const SESSION = { id: '0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00', created: new Date(2026, 10, 7, 16, 3, 20), elapsed: 85_000, spent: 2300, cap: 100_000, steps: 36 };

interface ActorRow {
  name: string;
  id: string;
  tone: StatusTone;
  state: string;
  /** Micro-dollars: its own spend, and its own and its descendants'. */
  own: number;
  inclusive: number;
  calls: number;
  tokens: readonly [number, number];
  lane: Lane;
  child: boolean;
}

const ACTORS: ActorRow[] = [
  { name: 'front', id: 'b7c45e4d-0a1e-4b8c-9d21-6f3e8a7c1b05', tone: 'live', state: 'Running', own: 1200, inclusive: 2300, calls: 24, tokens: [12_000, 1800], lane: 1, child: false },
  { name: 'triage', id: '578e5605-3c2d-4f1a-8e6b-0d9c7a5b3e12', tone: 'ok', state: 'Done', own: 700, inclusive: 700, calls: 9, tokens: [5000, 1400], lane: 2, child: true },
  { name: 'lookup-order', id: 'd862e5db-7e4f-4a3b-b1c0-2f8d6e4a9c33', tone: 'warn', state: 'Waiting on approval', own: 300, inclusive: 300, calls: 3, tokens: [2000, 473], lane: 3, child: true },
  { name: 'draft-reply', id: 'be62f103-9a8b-4c7d-a6e5-4b3c2d1e0f44', tone: 'bad', state: 'Failed', own: 100, inclusive: 100, calls: 1, tokens: [993, 164], lane: 4, child: true },
  { name: 'archivist', id: '91c0aa17-5d6e-4f70-8a9b-c0d1e2f3a455', tone: 'neutral', state: 'Closed', own: 0, inclusive: 0, calls: 0, tokens: [0, 0], lane: 5, child: false },
];

/**
 * The cost table by actor as a fixed-column grid, full-bleed to the frame's
 * edge. One row is the cursor (the keyboard's selection, marked by a bar and a
 * ▸ in the accent); j/k or the arrows move it, a click puts it on a row. The
 * column the cost basis names is set heavy.
 */
function ActorGrid({ cursor, onCursor, basis }: { cursor: number; onCursor: (i: number) => void; basis: string }) {
  /** A child is its parent's last when the next row is not a child (archivist, front's sibling, follows front's three). */
  const lastChild = (i: number) => !ACTORS[i + 1]?.child;
  return (
    <div className={s.bleed}>
      <div
        role="grid"
        aria-label="Cost by actor"
        aria-activedescendant={`actor-${ACTORS[cursor]!.id}`}
        tabIndex={0}
        className={s.grid}
      >
        <div role="row" className={cn(s.gridrow, s.gridhead)}>
          <span role="columnheader" className={s.mark} />
          <span role="columnheader"><Label>Actor</Label></span>
          <span role="columnheader"><Label>Id</Label></span>
          <span role="columnheader"><Label>State</Label></span>
          <span role="columnheader" className={s.num}><Label>Own</Label></span>
          <span role="columnheader" className={s.num}><Label>Inclusive</Label></span>
          <span role="columnheader" className={s.num}><Label>Calls</Label></span>
          <span role="columnheader" className={s.num}><Label>Tokens in / out</Label></span>
        </div>
        {ACTORS.map((a, i) => (
          <div
            key={a.id}
            id={`actor-${a.id}`}
            role="row"
            aria-selected={i === cursor}
            className={cn(s.gridrow, i === cursor && s.cursor)}
            onClick={() => onCursor(i)}
          >
            <span role="gridcell" className={s.mark} aria-hidden="true">{i === cursor ? '▸' : ''}</span>
            <span role="gridcell" className={s.actor}>
              {a.child && <span className={s.branch} aria-hidden="true">{lastChild(i) ? '└─' : '├─'}</span>}
              <ActorName name={a.name} lane={a.lane} emphasis={i === cursor} />
            </span>
            <span role="gridcell"><Id id={a.id} /></span>
            <span role="gridcell"><Status tone={a.tone}>{a.state}</Status></span>
            <span role="gridcell" className={s.num}><Money micros={a.own} emphasis={basis === 'own'} /></span>
            <span role="gridcell" className={s.num}><Money micros={a.inclusive} emphasis={basis === 'inclusive'} /></span>
            <span role="gridcell" className={s.num}><Num value={a.calls} /></span>
            <span role="gridcell" className={s.num}><Tokens inOut={a.tokens} tone="secondary" /></span>
          </div>
        ))}
      </div>
    </div>
  );
}

interface ActivityRow {
  time: Date;
  actor: string;
  lane: Lane;
  head: string;
  detail: string;
  held?: boolean;
  bad?: boolean;
}

/** 16:04:ss.mmm on the session's day. */
const t = (sec: number, ms: number) => new Date(2026, 10, 7, 16, 4, sec, ms);

const ACTIVITY: ActivityRow[] = [
  { time: t(17, 389), actor: 'front', lane: 1, head: 'turn 4', detail: 'consumed user_msg, replied' },
  { time: t(17, 480), actor: 'triage', lane: 2, head: 'turn 1', detail: 'consumed boot' },
  { time: t(20, 28), actor: 'lookup-order', lane: 3, head: 'called', detail: 'lookup_order', held: true },
  { time: t(29, 534), actor: 'triage', lane: 2, head: 'remembered', detail: 'order_note' },
  { time: t(32, 414), actor: 'draft-reply', lane: 4, head: 'failed:', detail: 'model returned no tool call', bad: true },
  { time: t(45, 871), actor: 'front', lane: 1, head: 'turn 5', detail: 'consumed child_report, replied' },
];

/** The activity as a log tail, newest at the bottom: time, the actor with its lane dot, what it did. */
function LogTail() {
  return (
    <ol className={s.log}>
      {ACTIVITY.map((r) => (
        <li key={r.time.getTime()} className={s.logrow}>
          <Time form="precise" at={r.time} />
          <span className={s['log-actor']}><ActorName name={r.actor} lane={r.lane} /></span>
          <span className={s['log-what']}>
            <Text tone={r.bad ? 'bad' : 'primary'} weight={r.bad ? 'medium' : 'normal'}>{r.head}</Text>
            <Text tone={r.bad ? 'bad' : 'secondary'}>{r.detail}</Text>
            {r.held && <span className={s.held}>held for approval</span>}
          </span>
        </li>
      ))}
    </ol>
  );
}

/** The conversation as a transcript: the speaker as a label, the words in the prose face. */
function Transcript() {
  return (
    <div className={s.transcript}>
      <div className={s.turn}>
        <Label>customer Ana</Label>
        <p className={s.prose}>Hi, my order from Tuesday still has not arrived. Can you tell me where it is?</p>
      </div>
      <div className={s.turn}>
        <Label>front</Label>
        <p className={s.prose}>
          I am sorry about the wait, Ana. I am checking with the carrier now and will have an answer in a moment.
        </p>
      </div>
    </div>
  );
}

/** The command line: a prompt, the message, Send (the page's one primary action), and the page's keys. */
function CommandLine() {
  const id = useId();
  return (
    <form className={s.command} onSubmit={(e) => e.preventDefault()}>
      <div className={s.prompt}>
        <label htmlFor={id} className={s.caret}>
          <span aria-hidden="true">&gt;</span>
          <span className={s.visuallyHidden}>Message the table</span>
        </label>
        <input id={id} className={s.input} placeholder="message the table" autoComplete="off" />
        <Button type="submit" variant="primary" icon={Send}>Send</Button>
      </div>
      <p className={s.hints}>
        <span><Key>j</Key>/<Key>k</Key> move</span>
        <span><Key>/</Key> filter</span>
        <span><Key>enter</Key> open</span>
        <span><Key>1</Key>–<Key>6</Key> tabs</span>
        <span><Key>?</Key> help</span>
      </p>
    </form>
  );
}
