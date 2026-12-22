/*
 * The session page, Column: the session read top to bottom as one column at
 * the reading measure, with the session's Core as its spine.
 *
 * The case for it. Diagnosing a turn is reading: what came in, what the actor
 * did with it, what it said, where it stopped. Tabs make the reader hold the
 * conversation in their head while they look at the ledger, and a split makes
 * the eye cross the page for every line. One column in time order puts cause
 * and effect next to each other: Ana's line, front's turn 4 that consumed it,
 * front's reply, the child that was held, the child that failed, turn 5. Nothing
 * is one click away to read; the only thing to do is scroll, and the core is how
 * you jump (its marks, and the three jumps under it: the held call, the failure,
 * now).
 *
 * How the three share the centre:
 *   spine         under the heading, full width of the column: the session's
 *                 Core (md, its costs, its three marks, seeded by its id) with
 *                 its caption, and the jumps to the marked entries. Clicking a
 *                 band would scroll the flow to its step's entry; the current
 *                 band's entry (turn 5, step 36) is drawn selected.
 *   the actors    once, under the spine, because it is the summary: the By-actor
 *                 table, one actor a pair of rows under a two-tier head. The
 *                 first holds the name, Own, Inclusive, Calls and Tokens; the
 *                 second the state under the name and, under the numbers (the
 *                 head's "Steps"), the actor's Core at sm with its count. A Steps column at this width
 *                 would draw a core sixty units wide, which shows nothing; across
 *                 the measure the five cores stack, indented as the tree is, so
 *                 front's three children read as front's. No Ring sm beside the
 *                 name: the core under the row already draws the same ledger, and
 *                 a second drawing of it would be noise.
 *   the ledger    the flow, oldest first, the conversation folded in at its time:
 *                 a step is an entry with a dateline (Time precise, ActorName,
 *                 the step) and what happened, its payload folded under
 *                 "payload"; a message is an entry in the prose face at the base
 *                 size behind a hairline, its speaker on the dateline (Participant
 *                 for a player, ActorName for an actor); the held call carries the
 *                 HazardTag and its Approve and Refuse right there; the failure its
 *                 reason in the bad ink.
 *   the composer  at the column's foot, the page's one primary action (Send).
 *
 * The rail still switches the view: Activity (current) is the whole column;
 * Actors scrolls to the table; Conversation filters the flow to its messages
 * and the composer (the spine and the table stay, the step entries are hidden).
 *
 * The inspector (right, the Workbench's --width-form, so the column gets the
 * measure at 1160; a grip on its edge) holds the session's facts, the spend ring
 * and the held call as a HazardTag row. The held call is in both places on
 * purpose: in the flow where it is read, in the inspector where it is always in
 * view. Nothing else is left out of the centre.
 *
 * The cost: the table fights the measure (it is two rows an actor, and Calls and
 * Tokens are packed), and a long session is a long scroll; the core and its
 * jumps are the way through it, and a session of hundreds of steps would need
 * the flow windowed around the band clicked.
 *
 * The page's tiers (UI-Mental-Model §1.1):
 *   primary    the session's state (Running in the heading) and its spend (the ring)
 *   secondary  the actors (the table and their cores), then the flow and the held call
 *   tertiary   the facts, ids, times, steps and payloads
 *
 * Responsive (built at 1160; container queries where cheap):
 *   1024  the shell's body is 704: an inspector beside would leave the column
 *         under the measure, so the inspector folds above the column as a facts
 *         strip under the heading: spend, the held call and the facts side by
 *         side. The column takes the body, capped at the measure.
 *   768   the rail is the shell's drawer, the body is the page: the same strip at
 *         the top, the facts in two columns under the spend and the held call.
 *   390   the strip stacks (spend and the held call first, the facts under
 *         them); the table drops Calls and Tokens (in the cells' titles) and
 *         keeps name, state, Own, Inclusive and the core row; the composer sits
 *         at the foot of the scroll.
 */
import type { ReactNode } from 'react';
import {
  ActorName, Button, Core, HazardTag, Icon, IdTag, Label, Money, Num, Participant, Ref, Ring, Row, Status, Tag, Text, TextInput, Time, Title, Tokens,
  type CoreMark,
} from '../..';
import { GitFork, LayoutGrid, Stop, Send } from '../../icons';
import { cn } from '../../cn';
import { HybridShell } from '../shells/Hybrid';
import { ACTIVITY, ACTORS, CONVERSATION, SESSION, type Event, type Message } from './session-fixture';
import s from './SessionColumn.module.css';

const MARKS: CoreMark[] = [
  { at: SESSION.held.step, tone: 'warn' },
  { at: SESSION.failed.step, tone: 'bad' },
  { at: SESSION.steps, tone: 'accent' },
];

/** One entry in the flow: a step of an actor, or a message. Ordered by time; a message after the step that sent it. */
type Entry = { kind: 'step'; at: Date; event: Event } | { kind: 'message'; at: Date; message: Message };

const FLOW: Entry[] = [
  ...ACTIVITY.map((event): Entry => ({ kind: 'step', at: event.time, event })),
  ...CONVERSATION.map((message): Entry => ({ kind: 'message', at: message.time, message })),
].sort((a, b) => a.at.getTime() - b.at.getTime() || (a.kind === 'step' ? -1 : 1));

/** The entry the core's current band points at: the latest step. */
const CURRENT = SESSION.steps;
/** The entry shown with its payload open. */
const OPEN = SESSION.steps;

export function SessionColumn() {
  return (
    <HybridShell level="session" palette={false} current="Activity">
      <div className={s.page} data-layout="workbench">
        <Heading />
        <div className={s.split}>
          <div className={s.column}>
            <Spine />
            <Actors />
            <Flow />
            <Composer />
          </div>
          <Inspector />
        </div>
      </div>
    </HybridShell>
  );
}

/* The heading: the session, its state and revision; its three actions on the right. */

function Heading() {
  return (
    <header className={s.heading}>
      <div className={s.named}>
        <Row gap="3" align="center" wrap>
          <Title level="page">{SESSION.label}</Title>
          <IdTag id={SESSION.id} size="md" />
        </Row>
        <Row gap="3" align="center">
          <Status tone="live">Running</Status>
          <Text tone="tertiary">on</Text>
          <Ref>{SESSION.revision}</Ref>
        </Row>
      </div>
      <Row gap="2" align="center" wrap>
        <Button size="sm" icon={GitFork}>Fork from step {SESSION.steps}</Button>
        <Button size="sm" icon={LayoutGrid}>Open tiles</Button>
        <Button size="sm" variant="tertiary" danger icon={Stop}>Terminate</Button>
      </Row>
    </header>
  );
}

/* The spine: the session's core, and the jumps to its marked entries. */

function Spine() {
  return (
    <section className={s.spine} aria-label="The session's ledger">
      <Core size="md" costs={SESSION.costs} marks={MARKS}>
        {SESSION.steps} steps · <Money micros={SESSION.spent} size="xs" tone="tertiary" /> · oldest at the left
      </Core>
      <nav className={s.jumps} aria-label="Jump to a marked step">
        <Text size="xs" tone="tertiary">Jump to</Text>
        <a className={s.jump} href="#col-step-20">held call · <span className={s.stepNo}>step {SESSION.held.step}</span></a>
        <a className={s.jump} href="#col-step-32">failure · <span className={s.stepNo}>step {SESSION.failed.step}</span></a>
        <a className={cn(s.jump, s.jumpNow)} href="#col-step-36">now · <span className={s.stepNo}>step {SESSION.steps}</span></a>
      </nav>
    </section>
  );
}

/* The actors: once, as the summary. A pair of rows an actor: its facts, then its core across the measure. */

function Actors() {
  return (
    <section className={s.block} aria-labelledby="col-actors">
      <div className={s.blockHead}>
        <Label as="h2" id="col-actors">The actors</Label>
        <Text size="xs" tone="tertiary">{ACTORS.length} actors · front and archivist at the root</Text>
      </div>
      <div className={s.tableFrame} data-layout="terminal">
        <table className={s.table}>
          <thead>
            <tr>
              <th scope="col"><Label>Actor</Label></th>
              <th scope="col" className={s.num}><Label>Own</Label></th>
              <th scope="col" className={s.num}><Label>Inclusive</Label></th>
              <th scope="col" className={cn(s.num, s.packed)}><Label>Calls</Label></th>
              <th scope="col" className={cn(s.num, s.packed)}><Label>Tokens in / out</Label></th>
            </tr>
            <tr className={s.under}>
              <th scope="col"><Label>State</Label></th>
              <th scope="col" colSpan={4}><Label>Steps, oldest at the left</Label></th>
            </tr>
          </thead>
          {ACTORS.map((a) => (
            <tbody key={a.id} className={s.actor}>
              <tr className={s.facts}>
                <th scope="row" className={cn(a.child && s.child)}>
                  <span title={a.definition}><ActorName name={a.name} lane={a.lane} /></span>
                </th>
                <td className={s.num}><Money micros={a.own} tone="secondary" /></td>
                <td className={s.num}><Money micros={a.inclusive} emphasis={!a.child} /></td>
                <td className={cn(s.num, s.packed)}><Num value={a.calls} /></td>
                <td className={cn(s.num, s.packed)}><Tokens inOut={a.tokens} tone="secondary" /></td>
              </tr>
              <tr className={s.steps}>
                <td className={cn(a.child && s.child)}>
                  <span className={s.state}><Status tone={a.tone} size="sm">{a.state}</Status></span>
                </td>
                <td colSpan={4}>
                  <div className={s.stepsCell}>
                    <span className={s.stepsCore}><Core costs={a.costs} marks={marksOf(a.name)} /></span>
                    <span className={s.stepsCount}><Num value={a.costs.length} size="xs" tone="tertiary" /></span>
                  </div>
                </td>
              </tr>
            </tbody>
          ))}
        </table>
      </div>
    </section>
  );
}

/** An actor's own marks on its core: the held call at its last step, the failure at its one, front's current step. */
function marksOf(name: string): CoreMark[] {
  const a = ACTORS.find((x) => x.name === name)!;
  if (name === SESSION.held.actor) return [{ at: a.costs.length, tone: 'warn' }];
  if (name === SESSION.failed.actor) return [{ at: a.costs.length, tone: 'bad' }];
  if (name === 'front') return [{ at: a.costs.length, tone: 'accent' }];
  return [];
}

/* The flow: the ledger in order with the conversation folded in. */

function Flow() {
  const steps = FLOW.filter((e) => e.kind === 'step').length;
  const messages = FLOW.length - steps;
  return (
    <section className={s.block} aria-labelledby="col-flow">
      <div className={s.blockHead}>
        <Label as="h2" id="col-flow">The ledger</Label>
        <Text size="xs" tone="tertiary">{steps} steps and {messages} messages, oldest first</Text>
      </div>
      <ol className={s.flow}>
        {FLOW.map((e, i) =>
          e.kind === 'step'
            ? <StepEntry key={`s${e.event.step}-${e.at.getTime()}`} event={e.event} joined={repliedBy(e, FLOW[i + 1])} />
            : <MessageEntry key={`m${e.at.getTime()}`} message={e.message} />,
        )}
      </ol>
    </section>
  );
}

/** A step whose next entry is its own actor's message at the same instant (the turn's reply): the two read as one, with no rule between. */
function repliedBy(e: Entry, next: Entry | undefined): boolean {
  return e.kind === 'step' && next?.kind === 'message' && 'actor' in next.message.speaker
    && next.message.speaker.actor === e.event.actor && next.at.getTime() === e.at.getTime();
}

/** The line over an entry: when, who, and for a step, which. */
function Dateline({ at, children, step }: { at: Date; children: ReactNode; step?: number }) {
  return (
    <div className={s.dateline}>
      <Time form="precise" at={at} size="xs" />
      <span className={s.who}>{children}</span>
      {step !== undefined && <span className={s.stepNo}>step {step}</span>}
    </div>
  );
}

function StepEntry({ event: e, joined }: { event: Event; joined: boolean }) {
  const current = e.step === CURRENT;
  return (
    <li id={`col-step-${e.step}`} className={cn(s.entry, current && s.selected, e.held && s.held, joined && s.joined)} aria-current={current ? 'step' : undefined}>
      <Dateline at={e.time} step={e.step}><ActorName name={e.actor} lane={e.lane} emphasis={current} /></Dateline>
      <p className={s.what}>
        {e.held && <span className={s.hazard}><Icon icon={HazardTag} size="md" /></span>}
        <Text tone={e.bad ? 'bad' : 'primary'} weight="medium">{e.head}</Text>{' '}
        <Text tone={e.bad ? 'bad' : 'secondary'} mono={e.held}>{e.detail}</Text>
        {e.held && <> <Tag tone="warn">held for approval</Tag></>}
      </p>
      {e.held && (
        <Row gap="2" align="center" wrap>
          <Button size="sm">Approve</Button>
          <Button size="sm" variant="tertiary">Refuse</Button>
          <Text size="xs" tone="tertiary">waiting <Time form="relative" at={SESSION.held.since} now={SESSION.now} size="xs" /></Text>
        </Row>
      )}
      {e.bad && <Text as="p" size="xs" tone="tertiary">The turn ended without a reply; draft-reply is parked until it is retried or terminated.</Text>}
      {e.payload && (
        <details className={s.payload} open={e.step === OPEN}>
          <summary><Text size="xs" tone="tertiary">payload</Text></summary>
          <pre className={s.code}>{e.payload}</pre>
        </details>
      )}
    </li>
  );
}

function MessageEntry({ message: m }: { message: Message }) {
  return (
    <li className={cn(s.entry, s.message)}>
      <Dateline at={m.time}>
        {'actor' in m.speaker ? <ActorName name={m.speaker.actor} lane={m.speaker.lane} /> : <Participant audience={m.speaker.audience} subject={m.speaker.subject} />}
      </Dateline>
      <p className={s.prose}>{m.text}</p>
    </li>
  );
}

/* The composer: the column's foot, the page's one primary action. */

function Composer() {
  return (
    <form className={s.composer} aria-label="Message the table" onSubmit={(e) => e.preventDefault()}>
      <span className={s.grow}><TextInput placeholder="Message the table as employee local" aria-label="Message the table" /></span>
      <Button variant="primary" icon={Send} type="submit">Send</Button>
    </form>
  );
}

/* The inspector: the facts, the spend, the held call. */

function Inspector() {
  return (
    <aside className={s.inspector} aria-label="Inspector">
      <section className={cn(s.section, s.spend)} aria-labelledby="col-spend">
        <Label as="h3" id="col-spend">Spend</Label>
        <Row gap="4" align="center">
          <Ring fraction={SESSION.spent / SESSION.cap} size="lg">
            <Money micros={SESSION.spent} size="base" emphasis="medium" />
            <Money micros={SESSION.cap} size="xs" tone="tertiary" />
          </Ring>
          <Text size="xs" tone="tertiary"><Num value={SESSION.steps} unit="steps" size="xs" tone="tertiary" /> · no step cap · 1 call unpriced</Text>
        </Row>
      </section>
      <section className={cn(s.section, s.needs)} aria-labelledby="col-needs">
        <Label as="h3" id="col-needs">Needs you</Label>
        <div className={s.heldRow}>
          <span className={s.hazard}><Icon icon={HazardTag} size="lg" /></span>
          <span className={s.heldWhat}>
            <ActorName name={SESSION.held.actor} lane={3} />
            <Text size="xs" tone="secondary">called <Text size="xs" mono>{SESSION.held.call}</Text>, held <Time form="relative" at={SESSION.held.since} now={SESSION.now} size="xs" /></Text>
          </span>
        </div>
        <Row gap="2">
          <Button size="sm">Approve</Button>
          <Button size="sm" variant="tertiary">Refuse</Button>
        </Row>
      </section>
      <section className={cn(s.section, s.sectionLast, s.facts2)} aria-labelledby="col-facts">
        <Label as="h3" id="col-facts">Session</Label>
        <dl className={s.factList}>
          <Fact name="Revision"><Ref>{SESSION.revision}</Ref> <Ref kind="code" tone="secondary">{SESSION.code}</Ref></Fact>
          <Fact name="Ingress"><Tag>{SESSION.ingress}</Tag></Fact>
          <Fact name="Gateway"><Tag>{SESSION.gateway}</Tag></Fact>
          <Fact name="Placed"><Text>{SESSION.placed}</Text></Fact>
          <Fact name="Actors"><Num value={ACTORS.length} /></Fact>
          <Fact name="Created"><Time at={SESSION.created} tone="primary" /></Fact>
          <Fact name="You"><Participant audience={SESSION.you.audience} subject={SESSION.you.subject} /></Fact>
        </dl>
      </section>
    </aside>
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
