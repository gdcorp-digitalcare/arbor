import { useState, type ReactNode } from 'react';
import {
  ActorName, Button, Icon, IconButton, Id, Label, Money, Num, Panel, Participant, Ref, Ring, Row, Segmented, Stack, Status, Switch, Tag, Text, TextInput, Time, Tokens,
  type Lane, type StatusTone,
} from '../..';
import { ChevronDown, ChevronRight, Copy, Dots, GitFork, LayoutGrid, Plus, Refresh, Search, Send, X } from '../../icons';
import { cn } from '../../cn';
import { formatPercent } from '../../values/format';
import s from './Workbench.module.css';

/**
 * The Workbench layout's slice of the session page, for shipping revisions and
 * inspecting the tree: three panes, as in an editor. The navigator holds the
 * app as a tree (its sessions, the selected session's actors, its revisions,
 * ingresses and settings); the middle pane is the selected session, its tabs
 * and its Costs tab; the inspector holds the session's properties, its spend,
 * its actions and its conversation. Each pane has a header bar and a hairline
 * edge. The fixture is the Terminal's (Terminal.tsx), so the two layouts are
 * read on the same content: five actors, front with its three children and
 * archivist front's sibling under the session (front's inclusive $0.0023 is its
 * own and its three children's).
 *
 * The screen's tiers (UI-Mental-Model §1.1):
 *   primary    the selected session: its status in the middle header, its spend in the inspector
 *   secondary  the tree, the actors' costs and their activity, the conversation
 *   tertiary   ids, times, counts and the facts
 * The one primary action is Send, under the conversation.
 */
export function WorkbenchSpecimen() {
  return (
    <div className={s.specimen} data-layout="workbench">
      <div className={s.bench}>
        <Navigator />
        <Centre />
        <Inspector />
      </div>
    </div>
  );
}

/** A pane's header bar: its title in the label style, its actions as icon buttons. */
function PaneHead({ children, actions }: { children: ReactNode; actions?: ReactNode }) {
  return (
    <div className={s['pane-head']}>
      <div className={s['pane-title']}>{children}</div>
      {actions && <Row gap="05">{actions}</Row>}
    </div>
  );
}

/* The navigator. */

interface Node {
  key: string;
  depth: number;
  /** undefined: a leaf; true or false: a branch, open or closed. */
  open?: boolean;
  label: ReactNode;
  /** A quiet count at the row's end, with what it counts. */
  count?: [number, string];
  selected?: boolean;
}

/** An actor's name with its state as a dot; the state's word is kept for assistive technology and the hover title. */
function ActorNode({ tone, name, state }: { tone: StatusTone; name: string; state: string }) {
  return (
    <span className={s.named} title={state}>
      <Status tone={tone}>{name}</Status>
      <span className={s.hidden}>, {state}</span>
    </span>
  );
}

const TREE: Node[] = [
  { key: 'app', depth: 0, open: true, label: <span className={s.named}><Text weight="heavy">support</Text><Text size="xs" tone="tertiary">app</Text></span> },
  { key: 'sessions', depth: 1, open: true, label: <Text weight="medium">Sessions</Text>, count: [3, 'sessions'] },
  { key: 'support-main', depth: 2, open: true, selected: true, label: <ActorNode tone="live" name="support-main" state="Running" /> },
  { key: 'front', depth: 3, open: true, label: <ActorNode tone="live" name="front" state="Running" />, count: [24, 'calls'] },
  { key: 'moby', depth: 4, label: <ActorNode tone="ok" name="triage" state="Done" />, count: [9, 'calls'] },
  { key: 'war', depth: 4, label: <ActorNode tone="warn" name="lookup-order" state="Waiting on approval" />, count: [3, 'calls'] },
  { key: 'middlemarch', depth: 4, label: <ActorNode tone="bad" name="draft-reply" state="Failed" />, count: [1, 'call'] },
  { key: 'archivist', depth: 3, label: <ActorNode tone="neutral" name="archivist" state="Closed" />, count: [0, 'calls'] },
  { key: 'support-solo', depth: 2, open: false, label: <ActorNode tone="ok" name="support-solo" state="Done" />, count: [1, 'actor'] },
  { key: 'support-night', depth: 2, open: false, label: <ActorNode tone="neutral" name="support-nightly" state="Closed" />, count: [2, 'actors'] },
  { key: 'revisions', depth: 1, open: false, label: <Text weight="medium">Revisions</Text>, count: [2, 'revisions: r1, r2'] },
  { key: 'ingresses', depth: 1, open: false, label: <Text weight="medium">Ingresses</Text>, count: [1, 'ingress: latest'] },
  { key: 'settings', depth: 1, open: false, label: <Text weight="medium">Settings</Text> },
];

const DEPTH = ['d0', 'd1', 'd2', 'd3', 'd4'] as const;

function Navigator() {
  return (
    <aside className={cn(s.pane, s.nav)} aria-label="Navigator">
      <PaneHead actions={<><IconButton size="sm" icon={Search} label="Find in tree" /><IconButton size="sm" icon={Plus} label="New session" /></>}>
        <Label as="h2">Explorer</Label>
      </PaneHead>
      <ul role="tree" aria-label="support" className={s.tree}>
        {TREE.map((n) => (
          <li
            key={n.key}
            role="treeitem"
            aria-level={n.depth + 1}
            aria-expanded={n.open}
            aria-selected={n.selected ?? false}
            className={cn(s.node, s[DEPTH[n.depth]!], n.selected && s.selected)}
          >
            <span className={s.disclosure} aria-hidden="true">
              {n.open !== undefined && <Icon icon={n.open ? ChevronDown : ChevronRight} size="xs" />}
            </span>
            <span className={s['node-label']}>{n.label}</span>
            {n.count && <span className={s['node-count']} title={`${n.count[0]} ${n.count[1]}`}>{n.count[0]}</span>}
          </li>
        ))}
      </ul>
    </aside>
  );
}

/* The middle pane: the selected session. */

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

function Centre() {
  const [tab, setTab] = useState('costs');
  const [basis, setBasis] = useState('own');
  const [tools, setTools] = useState(false);
  return (
    <main className={cn(s.pane, s.centre)} aria-label="Session support-main">
      <PaneHead actions={<><IconButton size="sm" icon={Copy} label="Copy session id" /><IconButton size="sm" icon={Dots} label="More" /></>}>
        <Label>Session</Label>
        <h1 className={s.name}>support-main</h1>
        <Id id={SESSION.id} size="xs" />
        <Status tone="live" size="sm">Running</Status>
      </PaneHead>
      <div role="tablist" aria-label="Session" className={s.tabs}>
        {TABS.map((t) => (
          <button key={t.value} type="button" role="tab" aria-selected={t.value === tab} className={cn(s.tab, t.value === tab && s.current)} onClick={() => setTab(t.value)}>
            {t.label}
          </button>
        ))}
      </div>
      <div className={s.body}>
        <section className={s.block} aria-labelledby="wb-by-actor">
          <div className={s['block-head']}>
            <Label as="h2" id="wb-by-actor">By actor</Label>
            <Row gap="3" wrap>
              <TextInput size="sm" icon={Search} placeholder="Filter actors" aria-label="Filter actors" />
              <Segmented size="sm" label="Cost basis" options={BASIS} value={basis} onChange={setBasis} />
              <Switch label="Show tools" checked={tools} onChange={setTools} />
            </Row>
          </div>
          <ActorTable />
        </section>
        <section className={s.block} aria-labelledby="wb-activity">
          <div className={s['block-head']}>
            <Row gap="2" align="baseline">
              <Label as="h2" id="wb-activity">Activity</Label>
              <Text size="xs" tone="tertiary">6 events, newest last</Text>
            </Row>
            <IconButton size="sm" icon={Refresh} label="Refresh" />
          </div>
          <ActivityList />
        </section>
      </div>
    </main>
  );
}

/** The session the specimen shows: its id, when it was created, what it has spent against its cap (micro-dollars), its steps. */
const SESSION = { id: '0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00', created: new Date(2026, 10, 7, 16, 3, 20), spent: 2300, cap: 100_000, steps: 36 };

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

/** The cost table by actor (local; a kit DataTable comes later). The actor's id sits under its name, so six columns fit the middle pane. */
function ActorTable() {
  return (
    <div className={s['table-frame']}>
      <table className={s.table}>
        <thead>
          <tr>
            <th><Label>Actor</Label></th>
            <th><Label>State</Label></th>
            <th className={s.num}><Label>Own</Label></th>
            <th className={s.num}><Label>Inclusive</Label></th>
            <th className={s.num}><Label>Calls</Label></th>
            <th className={s.num}><Label>Tokens in / out</Label></th>
          </tr>
        </thead>
        <tbody>
          {ACTORS.map((a) => (
            <tr key={a.id}>
              <td>
                <span className={cn(s.actor, a.child && s.child)}>
                  <ActorName name={a.name} lane={a.lane} />
                  <span className={s['actor-id']}><Id id={a.id} size="xs" /></span>
                </span>
              </td>
              <td><Status tone={a.tone}>{a.state}</Status></td>
              <td className={s.num}><Money micros={a.own} /></td>
              <td className={s.num}><Money micros={a.inclusive} emphasis /></td>
              <td className={s.num}><Num value={a.calls} /></td>
              <td className={s.num}><Tokens inOut={a.tokens} tone="secondary" /></td>
            </tr>
          ))}
        </tbody>
      </table>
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

/** The session's activity, newest last (local; a kit Timeline comes later). */
function ActivityList() {
  return (
    <ol className={s.activity}>
      {ACTIVITY.map((r) => (
        <li key={r.time.getTime()} className={s.event}>
          <Time form="precise" at={r.time} size="xs" />
          <span className={s['event-actor']}><ActorName name={r.actor} lane={r.lane} /></span>
          <span className={s['event-what']}>
            <span className={s.line}>
              <Text tone={r.bad ? 'bad' : 'primary'}>{r.head}</Text> <Text tone={r.bad ? 'bad' : 'secondary'}>{r.detail}</Text>
            </span>
            {r.held && <Tag tone="warn">held for approval</Tag>}
          </span>
        </li>
      ))}
    </ol>
  );
}

/* The inspector: the selected session's properties. */

function Inspector() {
  return (
    <aside className={cn(s.pane, s.inspector)} aria-label="Inspector">
      <PaneHead actions={<IconButton size="sm" icon={X} label="Close inspector" />}>
        <Label as="h2">Inspector</Label>
      </PaneHead>
      <InspectorSection title="Session">
        <dl className={s.facts}>
          <Fact name="Revision"><Ref>r2</Ref> <Ref kind="code" tone="secondary">0.1.0-dev.1</Ref></Fact>
          <Fact name="Ingress"><Tag>latest</Tag></Fact>
          <Fact name="Gateway"><Tag>front</Tag></Fact>
          <Fact name="Actors"><Num value={ACTORS.length} /></Fact>
          <Fact name="Created"><Time at={SESSION.created} tone="primary" /></Fact>
          <Fact name="You"><Participant audience="employee" subject="local" /></Fact>
        </dl>
      </InspectorSection>
      <InspectorSection title="Spend">
        <Stack gap="3">
          <Ring fraction={SESSION.spent / SESSION.cap} size="md">
            <Money micros={SESSION.spent} cap={SESSION.cap} emphasis size="xl" />
            <Text tone="tertiary" tnum>· {formatPercent(SESSION.spent / SESSION.cap)}</Text>
          </Ring>
          <Row justify="between" gap="3" wrap>
            <Text size="xs" tone="tertiary"><Num value={SESSION.steps} unit="steps" size="xs" tone="tertiary" /> · no step cap</Text>
            <Status tone="warn" size="sm">1 call unpriced</Status>
          </Row>
        </Stack>
      </InspectorSection>
      <InspectorSection title="Actions">
        <Row gap="2" wrap>
          <Button size="sm" icon={LayoutGrid}>Open tiles</Button>
          <Button size="sm" icon={GitFork}>Fork</Button>
          <Button size="sm" variant="tertiary" danger>Terminate</Button>
        </Row>
      </InspectorSection>
      <InspectorSection title="Conversation" last>
        <Stack gap="4">
          <div className={s.message}>
            <Label>customer Ana</Label>
            <Text as="p" size="base">Hi, my order from Tuesday still has not arrived. Can you tell me where it is?</Text>
          </div>
          <div className={s.message}>
            <Label>front</Label>
            <Panel surface="well" padding="sm">
              <Text as="p" size="base">
                I am sorry about the wait, Ana. I am checking with the carrier now and will have an answer in a moment.
              </Text>
            </Panel>
          </div>
          <Row gap="2">
            <span className={s.grow}><TextInput placeholder="Message front" aria-label="Message front" /></span>
            <Button variant="primary" icon={Send}>Send</Button>
          </Row>
        </Stack>
      </InspectorSection>
    </aside>
  );
}

/** A section of the inspector: a small label heading, its content, a hairline below. */
function InspectorSection({ title, last, children }: { title: string; last?: boolean; children: ReactNode }) {
  return (
    <section className={cn(s.section, last && s['section-last'])}>
      <Label as="h3">{title}</Label>
      {children}
    </section>
  );
}

/** A property: its name left, its value right, a hairline between rows. */
function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className={s.fact}>
      <dt><Text tone="tertiary">{name}</Text></dt>
      <dd>{children}</dd>
    </div>
  );
}
