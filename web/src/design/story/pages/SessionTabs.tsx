/*
 * The session page, Tabs: the Workbench's centre as it stands, made properly.
 * One view at a time in the centre, the inspector beside it holding what a
 * human acts on (the spend, the held call, the facts) and the conversation.
 *
 * The tabs are the rail. The Workbench drew a tab row because it had no rail;
 * under the Hybrid shell the rail is already the session's nav (Actors ·
 * Conversation · Activity · Memory · Costs · Diagnostics · Participants) with
 * its current item marked. A tab row under the heading would repeat those
 * seven words and draw a second "you are here" for the same state, and the
 * two would drift (does Conversation in the rail open the inspector's thread
 * or a view?). So the rail alone switches the centre and its current item is
 * the view: the most conventional form there is (a settings page, a project
 * sidebar), learnt once for every level of the console, and the heading keeps
 * its place while the view changes under it. The tab row's height goes to the
 * table.
 *
 * The Actors view is the session's front page: the By-actor table, then the
 * head of the ledger as the Activity view draws it (the session's core, then
 * its rows), so one frame shows who and what happened. The full ledger, its
 * filters and its older rows are the Activity view, one click away in the
 * rail. The conversation lives in the inspector as the Workbench had it,
 * under the spend, the held call and the facts; reading a long thread there
 * is squeezed (--width-form), which is this variant's cost. Its Conversation
 * view gives the thread the centre when the reader settles in to read.
 *
 * Tiers (UI-Mental-Model §1.1):
 *   primary    the session's state (the heading's Status) and its spend (the
 *              inspector's ring, its first section, beside the title's row)
 *   secondary  the actors (the table and their cores), the held call (the one
 *              place a human is needed), the ledger's head, the conversation
 *   tertiary   ids, times, the facts, the payloads, counts and token figures
 * One primary action: Send, under the conversation. The accent is spent on the
 * selected ledger row, the core's "now" mark, the spend arc and Send.
 *
 * Decided here: the inspector reads Spend, Held call, Session facts, then the
 * conversation (the brief's facts-first order would put the primary under
 * seven tertiary rows). No Ring beside an actor's name: its Core in the Steps
 * column already draws the same costs as a strip that can be read left to
 * right (where in time the money went), and a ring of the same data beside it
 * is the same fact twice at a size (sm, 3 rings) that resolves almost nothing.
 * The centre is narrow at 1160 (the rail and the inspector take 740 of it), so
 * the table packs two facts a cell: the state under the name, the own spend
 * under the inclusive (the inclusive is the one compared down the column), the
 * tokens under the calls; four columns where the brief listed seven.
 *
 * Responsive: at 1160 the body is centre | grip | inspector. At 1024 the
 * centre would be too narrow for the table: the inspector becomes a drawer
 * from the right, opened by an Inspector button in the heading, and the
 * heading gains the spend (Ring sm with the Money) and the held call's tag so
 * the primary stays on screen; built here as the container query that drops
 * the inspector under the centre, the cheap half. At 768 the rail is the
 * shell's drawer, the centre takes the width, the inspector drawer covers
 * two-thirds of it. At 390 the heading's three actions fold into a Dots menu,
 * the table becomes one card a row (name and state, the inclusive spend, the
 * core full width), activity rows stack time and actor over what happened,
 * and the inspector is a bottom sheet whose first section is the held call.
 */
import type { ReactNode } from 'react';
import {
  ActorName, Button, Core, Icon, IconButton, IdTag, Label, Money, Num, Participant, Ref, Ring, Row, Stack, Status, Tag, Text, TextInput, Time, Tokens,
  HazardTag, type CoreMark,
} from '../..';
import { Copy, Dots, GitFork, LayoutGrid, Refresh, Stop, Search, Send } from '../../icons';
import { cn } from '../../cn';
import { formatPercent } from '../../values/format';
import { HybridShell } from '../shells/Hybrid';
import { ACTIVITY, ACTORS, CONVERSATION, SESSION, type Actor } from './session-fixture';
import s from './SessionTabs.module.css';

const MARKS: CoreMark[] = [
  { at: SESSION.held.step, tone: 'warn' },
  { at: SESSION.failed.step, tone: 'bad' },
  { at: SESSION.steps, tone: 'accent' },
];

export function SessionTabs() {
  return (
    <HybridShell level="session" palette={false} current="Actors">
      <div className={s.page}>
        <Heading />
        <div className={s.panes}>
          <main className={s.centre} aria-label="Actors">
            <ActorsBlock />
            <LedgerHead />
          </main>
          <Inspector />
        </div>
      </div>
    </HybridShell>
  );
}

/* The heading: the session, its state and revision; its three actions. */

function Heading() {
  return (
    <header className={s.heading}>
      <div className={s.titleRow}>
        <h1 className={s.title}>{SESSION.label}</h1>
        <IdTag id={SESSION.id} size="md" />
        <Status tone="live">Running</Status>
        <Ref kind="on">{SESSION.revision}</Ref>
      </div>
      <Row gap="2" align="center">
        <Button size="sm" icon={GitFork}>Fork from step 36</Button>
        <Button size="sm" icon={LayoutGrid}>Open tiles</Button>
        <Button size="sm" variant="tertiary" danger icon={Stop}>Terminate</Button>
      </Row>
    </header>
  );
}

/** A block of the centre: a head row (a label, a quiet note, its controls), then its content. */
function Block({ id, title, note, actions, children }: { id: string; title: string; note?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <section className={s.block} aria-labelledby={id}>
      <div className={s.blockHead}>
        <Row gap="2" align="baseline">
          <Label as="h2" id={id}>{title}</Label>
          {note !== undefined && <Text size="xs" tone="tertiary">{note}</Text>}
        </Row>
        {actions && <Row gap="05" align="center">{actions}</Row>}
      </div>
      {children}
    </section>
  );
}

/* The Actors view: the table, each actor's ledger as its own core. */

function ActorsBlock() {
  return (
    <Block
      id="tabs-actors"
      title="By actor"
      note={`${ACTORS.length} actors · front's three children under it`}
      actions={<IconButton size="sm" icon={Search} label="Filter actors" />}
    >
      <div className={s.tableFrame} data-layout="terminal">
        <table className={s.table}>
          <colgroup>
            <col className={s.colActor} />
            <col />
            <col />
            <col className={s.colSteps} />
          </colgroup>
          <thead>
            <tr>
              <th><Label>Actor</Label></th>
              <th className={s.num}><span className={s.pair}><Label>Incl.</Label><Label>own</Label></span></th>
              <th className={s.num}><span className={s.pair}><Label>Calls</Label><Label>tokens</Label></span></th>
              <th><Label>Steps</Label></th>
            </tr>
          </thead>
          <tbody>
            {ACTORS.map((a, i) => <ActorRow key={a.id} actor={a} last={!ACTORS[i + 1]?.child} />)}
          </tbody>
        </table>
      </div>
    </Block>
  );
}

/** An actor's row: its name (definition in the title) with its state under it, its money, calls, tokens, and its core. A child carries the tree's elbow. */
function ActorRow({ actor: a, last }: { actor: Actor; last: boolean }) {
  return (
    <tr>
      <td>
        <span className={cn(s.actor, a.child && s.child, a.child && last && s.lastChild)} title={a.definition}>
          <ActorName name={a.name} lane={a.lane} />
          <span className={s.state}><Status tone={a.tone} size="sm">{a.state}</Status></span>
        </span>
      </td>
      <td className={s.num}>
        <span className={s.pair}>
          <Money micros={a.inclusive} emphasis="medium" />
          <Money micros={a.own} size="xs" tone="tertiary" />
        </span>
      </td>
      <td className={s.num}>
        <span className={s.pair}>
          <Num value={a.calls} unit={a.calls === 1 ? 'call' : 'calls'} />
          <Tokens inOut={a.tokens} size="xs" tone="tertiary" />
        </span>
      </td>
      <td className={s.steps}>
        {a.costs.length > 0
          ? <Core size="sm" costs={a.costs} marks={coreMarksOf(a)} />
          : <Text size="xs" tone="tertiary">no steps</Text>}
      </td>
    </tr>
  );
}

/** An actor's own marks: its last step held or failed, in its state's tone. */
function coreMarksOf(a: Actor): CoreMark[] {
  if (a.tone === 'warn') return [{ at: a.costs.length, tone: 'warn' }];
  if (a.tone === 'bad') return [{ at: a.costs.length, tone: 'bad' }];
  if (a.tone === 'live') return [{ at: a.costs.length, tone: 'accent' }];
  return [];
}

/* The Activity view's head, under the actors: the session's core as the scrubber, then the ledger's rows. */

const SELECTED_STEP = SESSION.steps;

function LedgerHead() {
  return (
    <Block
      id="tabs-activity"
      title="Activity"
      note="newest last · the full ledger is Activity in the rail"
      actions={<IconButton size="sm" icon={Refresh} label="Refresh" />}
    >
      <div className={s.scrubber}>
        <Core size="md" costs={SESSION.costs} marks={MARKS}>
          {SESSION.steps} steps · step {SELECTED_STEP} selected
        </Core>
      </div>
      <ol className={s.ledger} aria-label="Activity">
        {ACTIVITY.map((e) => {
          const selected = e.step === SELECTED_STEP;
          return (
            <li key={e.time.getTime()} className={cn(s.event, selected && s.selected)} aria-current={selected ? 'step' : undefined}>
              <span className={s.when}><Time form="precise" at={e.time} size="xs" /></span>
              <span className={s.who}><ActorName name={e.actor} lane={e.lane} /></span>
              <span className={s.what}>
                <span className={s.line}>
                  <Text tone={e.bad ? 'bad' : 'primary'} weight="medium">{e.head}</Text>{' '}
                  <Text tone={e.bad ? 'bad' : 'secondary'}>{e.detail}</Text>
                </span>
                {e.held && <span className={s.hazard} title="Held for approval"><Icon icon={HazardTag} size="md" /><Text size="xs" tone="secondary">held</Text></span>}
              </span>
              {e.payload && (
                <details className={s.payload} open={selected}>
                  <summary><Text size="xs" tone="tertiary">payload</Text></summary>
                  <pre className={s.code}>{e.payload}</pre>
                </details>
              )}
            </li>
          );
        })}
      </ol>
    </Block>
  );
}

/* The inspector: what a human acts on first, then the facts, then the conversation. */

function Inspector() {
  return (
    <aside className={s.inspector} aria-label="Inspector">
      <Section title="Spend">
        <div className={s.spend}>
          <Ring fraction={SESSION.spent / SESSION.cap} size="lg">
            <Money micros={SESSION.spent} size="base" emphasis="medium" />
            <Money micros={SESSION.cap} size="xs" tone="tertiary" />
          </Ring>
          <Stack gap="1">
            <Text weight="medium">{formatPercent(SESSION.spent / SESSION.cap)} of the cap</Text>
            <Text size="xs" tone="tertiary">
              <Num value={SESSION.steps} unit="steps" size="xs" tone="tertiary" /> · no step cap · 1 call unpriced
            </Text>
          </Stack>
        </div>
      </Section>
      <Section title="Held call">
        <div className={s.held}>
          <span className={s.heldGlyph}><Icon icon={HazardTag} size="lg" /></span>
          <Stack gap="05">
            <Row gap="2" align="baseline" wrap>
              <ActorName name={SESSION.held.actor} lane={3} />
              <Text mono size="sm">{SESSION.held.call}</Text>
            </Row>
            <Text size="xs" tone="tertiary">
              step {SESSION.held.step} · waiting since <Time at={SESSION.held.since} size="xs" /> · title “War and Peace”
            </Text>
          </Stack>
        </div>
        <Row gap="2">
          <Button size="sm">Approve</Button>
          <Button size="sm" variant="tertiary">Refuse</Button>
        </Row>
      </Section>
      <Section title="Session">
        <dl className={s.facts}>
          <Fact name="Revision"><Ref>{SESSION.revision}</Ref> <Ref kind="code" tone="secondary">{SESSION.code}</Ref></Fact>
          <Fact name="Ingress"><Tag>{SESSION.ingress}</Tag></Fact>
          <Fact name="Gateway"><Tag>{SESSION.gateway}</Tag></Fact>
          <Fact name="Placed"><Text size="sm" tone="secondary">{SESSION.placed}</Text></Fact>
          <Fact name="Actors"><Num value={ACTORS.length} /></Fact>
          <Fact name="Created"><Time at={SESSION.created} tone="secondary" /></Fact>
          <Fact name="You"><Participant audience={SESSION.you.audience} subject={SESSION.you.subject} /></Fact>
        </dl>
      </Section>
      <Section title="Conversation" last actions={<IconButton size="sm" icon={Copy} label="Copy transcript" />}>
        <ol className={s.thread}>
          {CONVERSATION.map((m) => (
            <li key={m.time.getTime()} className={s.message}>
              <Row gap="2" align="baseline">
                {'actor' in m.speaker
                  ? <ActorName name={m.speaker.actor} lane={m.speaker.lane} />
                  : <Participant audience={m.speaker.audience} subject={m.speaker.subject} />}
                <Time at={m.time} size="xs" />
              </Row>
              <p className={s.prose}>{m.text}</p>
            </li>
          ))}
        </ol>
        <div className={s.composer}>
          <span className={s.grow}><TextInput placeholder="Message the table" aria-label="Message the table" /></span>
          <Button variant="primary" icon={Send}>Send</Button>
        </div>
      </Section>
    </aside>
  );
}

/** A section of the inspector: a small label heading (and its quiet actions), its content, a hairline below. */
function Section({ title, last, actions, children }: { title: string; last?: boolean; actions?: ReactNode; children: ReactNode }) {
  return (
    <section className={cn(s.section, last && s.sectionLast)}>
      <div className={s.sectionHead}>
        <Label as="h3">{title}</Label>
        {actions ?? (title === 'Session' ? <IconButton size="sm" icon={Dots} label="More facts" /> : null)}
      </div>
      {children}
    </section>
  );
}

/** A fact: its name left in the muted ink, its value right, a hairline between rows. */
function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className={s.fact}>
      <dt><Text tone="tertiary">{name}</Text></dt>
      <dd>{children}</dd>
    </div>
  );
}
