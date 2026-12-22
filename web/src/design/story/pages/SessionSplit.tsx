/*
 * The session page, split: no tabs. Everything the arborist watches is on the
 * screen at once, in panes with grips between them, so nothing is a click
 * away. The case for it: a turn is diagnosed by reading the ledger and the
 * conversation together (a reply in the conversation is a step on the core and
 * a row in the tail), and a tab between them makes the operator hold one in
 * their head while looking at the other.
 *
 * The tiers (UI-Mental-Model §1.1):
 *   primary    the session's state (Running, beside its title) and its spend
 *              (the lg ring, top of the inspector, level with the core)
 *   secondary  the actors (the core's lanes, the tail's rows, the By-actor
 *              table), the held call (the one place a human is needed), the
 *              conversation and its composer
 *   tertiary   the facts, ids, times, step numbers, the payloads
 * One primary action: Send, at the conversation's foot. Approve and Refuse are
 * secondary and tertiary in the inspector; Terminate tertiary in the heading.
 *
 * The layout at 1160 (the frame; the body is the shell's width less its rail,
 * bled to the body's edges): the heading across the top, then three panes:
 *   ledger        the session's Core (md) as the scrubber, spanning the ledger
 *                 and the conversation, since a message is a step on it; under
 *                 it, in the left column, the tail of events, newest last, the
 *                 current band's row (step 36, now) selected and its payload
 *                 open
 *   conversation  a column --width-rail wide (its floor: --width-form at
 *                 1440), the messages top to bottom, the composer and Send
 *                 at its foot
 *   inspector     at the right, the facts, the spend ring and the held call,
 *                 and nothing else: at its floor here (four fifths of the rail)
 *   by actor      the table of actors, each with its own core, as a
 *                 collapsible block under all three, the whole body wide
 * The table reads after the tail, not before: the Split exists for diagnosing
 * a turn, which starts from what just happened (the tail beside the reply it
 * produced) and goes to the census of actors second, to see who spent and who
 * is stuck. The table also needs the whole width for its seven columns: beside
 * the conversation and the inspector its ledger column is under 300 wide.
 * The actors still reach the eye before the facts: they are the tail's lanes
 * and the core's marks, high and left, while the facts are muted and right.
 *
 * The rail still switches the centre's focus, but switches nothing out: Actors
 * scrolls to the table, Activity (current here) to the tail, Conversation to
 * the column, each landing on its pane's head. Memory, Costs, Diagnostics and
 * Participants are the pages Split does not hold, and replace the body.
 *
 * Decided: no Ring sm beside an actor's name in the table. Its Steps column
 * already draws that actor's ledger as a core, the same steps at the same
 * costs; a ring would say it twice and take the space the name needs in the
 * tightest column. The definition is in the name cell's title.
 *
 * The cost is width. At 1160 the tail is the narrowest pane, its rows on two
 * lines (when and who, then what); the conversation sits at its floor and the
 * inspector under its default.
 *   1024  the conversation folds first, under the ledger: the tail takes the
 *         centre's width and the conversation follows it, the composer still
 *         at its foot; the inspector stays at the right at its floor, so the
 *         spend and the held call stay on screen (built as a container query)
 *   768   the rail is the shell's drawer; the inspector folds to a band above
 *         the centre: spend and the held call left, the facts right
 *   390   one column: heading (Fork and Open tiles behind a Dots menu), spend
 *         and the held call, the core, the tail, the conversation, the actors
 *         as rows of name and state over money and core, the facts last
 *         (built as a container query, roughly)
 */
import type { ReactNode } from 'react';
import {
  ActorName, Button, Core, HazardTag, Icon, IconButton, IdTag, Label, Money, Num, Participant, Ref, Ring, Row, Status, Tag, Text, TextInput, Time, Title, Tokens, TreeBranch,
  type CoreMark,
} from '../..';
import { ChevronDown, Dots, GitFork, LayoutGrid, Refresh, Stop, Send } from '../../icons';
import { cn } from '../../cn';
import { HybridShell } from '../shells/Hybrid';
import { ACTIVITY, ACTORS, CONVERSATION, SESSION } from './session-fixture';
import s from './SessionSplit.module.css';

const MARKS: CoreMark[] = [
  { at: SESSION.held.step, tone: 'warn' },
  { at: SESSION.failed.step, tone: 'bad' },
  { at: SESSION.steps, tone: 'accent' },
];

/** The tree's glyphs for the table: front's children under it, the last one closing the branch. */
/** Which children are their siblings' last (the drawn TreeBranch stops its line there). */
const LAST_CHILD: Record<string, boolean> = { 'draft-reply': true };

export function SessionSplit() {
  return (
    <HybridShell level="session" palette={false} current="Activity">
      <div className={s.page}>
        <Heading />
        <div className={s.split}>
          <Scrubber />
          <Tail />
          <Conversation />
          <Inspector />
          <ByActor />
        </div>
      </div>
    </HybridShell>
  );
}

/** The heading: the session's name, its tag, its state, its revision; the three actions at the right. */
function Heading() {
  return (
    <header className={s.heading}>
      <Row gap="3" align="center" wrap>
        <Title level="page">{SESSION.label}</Title>
        <IdTag id={SESSION.id} size="md" />
        <Status tone="live">Running</Status>
        <Ref>{SESSION.revision}</Ref>
      </Row>
      <Row gap="2" wrap>
        <Button size="sm" icon={GitFork}>Fork from step {SESSION.steps}</Button>
        <Button size="sm" icon={LayoutGrid}>Open tiles</Button>
        <Button size="sm" variant="tertiary" danger icon={Stop}>Terminate</Button>
      </Row>
    </header>
  );
}

/** A pane's head: its title as a label, a quiet line beside it, its actions at the right. */
function PaneHead({ id, title, meta, actions }: { id: string; title: string; meta?: ReactNode; actions?: ReactNode }) {
  return (
    <div className={s.paneHead}>
      <span className={s.paneTitle}>
        <Label as="h2" id={id}>{title}</Label>
        {meta !== undefined && <Text size="xs" tone="tertiary">{meta}</Text>}
      </span>
      {actions}
    </div>
  );
}

/* The ledger: the core over both columns, the tail under it. */

function Scrubber() {
  return (
    <section className={s.scrubber} aria-label="Ledger">
      <Core size="md" costs={SESSION.costs} marks={MARKS}>
        {SESSION.steps} steps · held at {SESSION.held.step} · failed at {SESSION.failed.step} · now {SESSION.steps}
      </Core>
    </section>
  );
}

/** The current band: the core's now mark. Its row is the selected one and its payload is open. */
const CURRENT = SESSION.steps;

function Tail() {
  return (
    <section className={cn(s.pane, s.tail)} aria-labelledby="split-activity">
      <PaneHead id="split-activity" title="Activity" meta={`${ACTIVITY.length} events, newest last`} actions={<IconButton size="sm" icon={Refresh} label="Refresh" />} />
      <ol className={s.events}>
        {ACTIVITY.map((e) => {
          const current = e.step === CURRENT;
          return (
            <li key={e.time.getTime()} className={cn(s.event, current && s.selected)} aria-current={current ? 'step' : undefined}>
              <span className={s.when}>
                <Time form="precise" at={e.time} size="xs" />
                <span className={s.who}><ActorName name={e.actor} lane={e.lane} /></span>
                <span className={s.step} title={`step ${e.step}`}><Text size="xs" tone="tertiary" mono tnum>{e.step}</Text></span>
              </span>
              <span className={s.what}>
                {e.held && <span className={s.hazard}><Icon icon={HazardTag} size="sm" /></span>}
                <Text tone={e.bad ? 'bad' : 'primary'}>{e.head}</Text> <Text tone={e.bad ? 'bad' : 'secondary'}>{e.detail}</Text>
                {e.held && <Tag tone="warn">held</Tag>}
              </span>
              {e.payload && (
                <details className={s.payload} open={current}>
                  <summary><Text size="xs" tone="tertiary">payload</Text></summary>
                  <pre className={s.code}>{e.payload}</pre>
                </details>
              )}
            </li>
          );
        })}
      </ol>
    </section>
  );
}

/* The conversation: beside the tail, the composer at its foot. */

function Conversation() {
  return (
    <section className={cn(s.pane, s.conversation)} aria-labelledby="split-conversation">
      <PaneHead id="split-conversation" title="Conversation" meta={`${CONVERSATION.length} messages`} />
      <ol className={s.messages}>
        {CONVERSATION.map((m) => (
          <li key={m.time.getTime()} className={s.message}>
            <Row gap="2" align="baseline" justify="between">
              {'actor' in m.speaker ? <ActorName name={m.speaker.actor} lane={m.speaker.lane} /> : <Participant audience={m.speaker.audience} subject={m.speaker.subject} />}
              <Time at={m.time} size="xs" />
            </Row>
            <p className={cn(s.prose, 'actor' in m.speaker && s.reply)}>{m.text}</p>
          </li>
        ))}
      </ol>
      <div className={s.composer}>
        <span className={s.grow}><TextInput placeholder="Message the table" aria-label="Message the table" /></span>
        <Button variant="primary" icon={Send}>Send</Button>
      </div>
    </section>
  );
}

/* The inspector: the facts, the spend, the held call; nothing else. */

function Inspector() {
  const fraction = SESSION.spent / SESSION.cap;
  return (
    <aside className={cn(s.pane, s.inspector)} aria-label="Inspector">
      <section className={s.section} aria-labelledby="split-spend">
        <Label as="h3" id="split-spend">Spend</Label>
        <Ring fraction={fraction} size="lg">
          <Money micros={SESSION.spent} size="base" emphasis="medium" />
          <Money micros={SESSION.cap} size="xs" tone="tertiary" />
        </Ring>
        <Text size="xs" tone="tertiary">
          <Num value={SESSION.steps} unit="steps" size="xs" tone="tertiary" /> · no step cap · <Text size="xs" tone="warn">1 call unpriced</Text>
        </Text>
      </section>
      <section className={cn(s.section, s.held)} aria-labelledby="split-held">
        <Label as="h3" id="split-held">Held call</Label>
        <div className={s.heldRow}>
          <span className={s.hazard}><Icon icon={HazardTag} size="md" /></span>
          <span className={s.heldWhat}>
            <Text mono weight="medium">{SESSION.held.call}</Text>
            <span className={s.heldWho}>
              <ActorName name={SESSION.held.actor} lane={3} size="xs" />
              <Time form="relative" at={SESSION.held.since} now={SESSION.now} size="xs" />
            </span>
          </span>
        </div>
        <Row gap="2">
          <Button size="sm">Approve</Button>
          <Button size="sm" variant="tertiary">Refuse</Button>
        </Row>
      </section>
      <section className={cn(s.section, s.last)} aria-labelledby="split-facts">
        <Label as="h3" id="split-facts">Session</Label>
        <dl className={s.facts}>
          <Fact name="Revision"><Ref>{SESSION.revision}</Ref> <Ref kind="code" tone="secondary">{SESSION.code}</Ref></Fact>
          <Fact name="Ingress"><Tag>{SESSION.ingress}</Tag></Fact>
          <Fact name="Gateway"><Tag>{SESSION.gateway}</Tag></Fact>
          <Fact name="Placed"><Text>{SESSION.placed}</Text></Fact>
          <Fact name="Actors"><Num value={ACTORS.length} /></Fact>
          <Fact name="Created"><Time at={SESSION.created} tone="primary" now={SESSION.now} /></Fact>
          <Fact name="You"><Participant audience={SESSION.you.audience} subject={SESSION.you.subject} /></Fact>
        </dl>
      </section>
    </aside>
  );
}

/** A fact: its name left and muted, its value right. */
function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className={s.fact}>
      <dt><Text tone="tertiary">{name}</Text></dt>
      <dd>{children}</dd>
    </div>
  );
}

/* By actor: the census, under all three panes, folded by its head. */

function ByActor() {
  return (
    <details className={s.actors} open>
      <summary className={s.actorsHead}>
        <span className={s.paneTitle}>
          <span className={s.chevron}><Icon icon={ChevronDown} size="xs" /></span>
          <Label as="h2" id="split-actors">By actor</Label>
          <Text size="xs" tone="tertiary">{ACTORS.length} actors · front's tree and archivist</Text>
        </span>
        <IconButton size="sm" icon={Dots} label="Table options" />
      </summary>
      <div className={s.tableFrame}>
        <table className={s.table} aria-labelledby="split-actors">
          <thead>
            <tr>
              <th><Label>Actor</Label></th>
              <th><Label>State</Label></th>
              <th className={s.num}><Label>Own</Label></th>
              <th className={s.num}><Label>Inclusive</Label></th>
              <th className={s.num}><Label>Calls</Label></th>
              <th className={s.num}><Label>Tokens in / out</Label></th>
              <th className={s.steps}><Label>Steps</Label></th>
            </tr>
          </thead>
          <tbody>
            {ACTORS.map((a) => (
              <tr key={a.id}>
                <td title={a.definition}>
                  <span className={s.actor}>
                    {a.child && <TreeBranch last={LAST_CHILD[a.name] ?? false} />}
                    <ActorName name={a.name} lane={a.lane} />
                  </span>
                </td>
                <td><Status tone={a.tone} size="sm">{a.state}</Status></td>
                <td className={s.num}><Money micros={a.own} /></td>
                <td className={s.num}><Money micros={a.inclusive} emphasis /></td>
                <td className={s.num}><Num value={a.calls} /></td>
                <td className={s.num}><Tokens inOut={a.tokens} tone="secondary" /></td>
                <td className={s.steps}><Core size="sm" costs={a.costs} marks={coreMarks(a.name, a.costs.length)} /></td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </details>
  );
}

/** An actor's own marks: the held actor's last step warns, the failed one's is bad, the running one's is now. */
function coreMarks(name: string, steps: number): CoreMark[] {
  if (steps === 0) return [];
  if (name === SESSION.held.actor) return [{ at: steps, tone: 'warn' }];
  if (name === SESSION.failed.actor) return [{ at: steps, tone: 'bad' }];
  if (name === 'front') return [{ at: steps, tone: 'accent' }];
  return [];
}
