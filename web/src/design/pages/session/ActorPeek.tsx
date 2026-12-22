/*
 * The actor's parts, shared by the Topology's tree and drawer and the actor's
 * page (Actor.tsx): its state (a retry in its place), the needs-me mark, the
 * last step, what the agent says of itself, and the drawer's body.
 *
 * The drawer (docs/2026-11-07-design-console-pages.md §2, peek and drill) is the page's
 * above-the-fold read-only, in the kit's drawer layout: the head (the kind as
 * the eyebrow, the name, the state, Open page), what it is doing and a retry's
 * cause, the Says section, its activity as facts (spend, steps, calls, tokens,
 * inbox and outbox) and its last five steps. The page
 * grows each into its own block: the title row, the cards, the State block's
 * Says, the recent steps.
 */
import {
  DrawerBody, DrawerFact, DrawerFacts, DrawerHead, DrawerSection, Icon, KindMark, Label, Money, Retry, Status, Text, Time, Tooltip, kindWords, type IconGlyph,
} from '../..';
import type { ActorPrincipal, ActorSays } from '../../data/views';
import type { TopologyActor } from '../../data/topologyViews';
import { ActsFor, Alert, Held, Pause } from '../../icons';
import { href, routes } from '../../console/paths';
import s from './ActorPeek.module.css';

/** What waits on a human, one symbol each, the same as the Overview's needs me. */
export const NEEDS: Record<NonNullable<TopologyActor['needs']>, { icon: IconGlyph; word: string }> = {
  held: { icon: Held, word: 'holds a call; needs you' },
  failed: { icon: Alert, word: 'failed; needs you' },
  park: { icon: Pause, word: 'parked; needs you' },
};

/** The state cell's second line: what the agent says it is doing, else what the kernel says (its turn, what it waits on). */
export const lineOf = (a: TopologyActor) => a.says?.status ?? a.doing;

/** An actor's state: its retry where one is pending or spent, else its Status. */
export function ActorState({ actor: a, now, size = 'md' }: { actor: TopologyActor; now: string; size?: 'sm' | 'md' }) {
  return a.retry ? <Retry retry={a.retry} now={now} size={size} /> : <Status tone={a.tone} size={size} pulse={a.tone === 'live'}>{a.state}</Status>;
}

export function NeedsMark({ needs }: { needs: NonNullable<TopologyActor['needs']> }) {
  const n = NEEDS[needs];
  return (
    <Tooltip label={n.word}>
      <span className={s.needs} data-needs={needs} role="img" aria-label={n.word} tabIndex={0}><Icon icon={n.icon} size="sm" /></span>
    </Tooltip>
  );
}

/** A principal's person in words: the participant's name, else their id in the session (never a subject). */
export const principalName = (p: Extract<ActorPrincipal, { kind: 'participant' }>) => p.name ?? p.participant;

/**
 * A bound actor's mark: the person it acts for (docs/2026-11-10-design-connections.md
 * §1). An actor of the app's has none: that is every actor's default.
 */
export function PrincipalMark({ principal }: { principal?: ActorPrincipal }) {
  if (!principal || principal.kind !== 'participant') return null;
  const who = principalName(principal);
  const words = `acts for ${who}: its calls use ${who}'s connections, its replies are for ${who}`;
  return (
    <Tooltip label={words}>
      <span className={s.principal} data-principal={principal.participant} role="img" aria-label={`acts for ${who}`} tabIndex={0}>
        <Icon icon={ActsFor} size="xs" />
        <Text size="xs" tone="secondary">{who}</Text>
      </span>
    </Tooltip>
  );
}

/**
 * Its newest step and when. The node names it only within the tail it reads (the newest steps of the session), so
 * an actor whose steps are all older (market-day's desk, its 159 steps before the clock's ticks) says when its last
 * turn ran, from the whole ledger: never "no steps" for an actor that has them.
 */
export function LastStep({ actor, now }: { actor: TopologyActor; now: string }) {
  if (actor.lastStep === undefined) {
    if (actor.steps === 0) return <Text size="xs" tone="tertiary">no steps</Text>;
    const before = 'its steps are older than the newest steps this view reads';
    return actor.lastTurnAt
      ? <span title={before}><Text size="xs" tone="tertiary">last turn <Time at={actor.lastTurnAt} now={now} size="xs" /></Text></span>
      : <span title={before}><Text size="xs" tone="tertiary">before the newest steps</Text></span>;
  }
  return <Text size="xs" tone="tertiary" tnum>step {actor.lastStep}{actor.lastAt && <> · <Time at={actor.lastAt} now={now} size="xs" /></>}</Text>;
}

/**
 * The actor's drawer, whole: the head (its kind, its name with its lane, its
 * state and needs-me mark, Open page to its page), what it is doing and a
 * retry's cause, what it says of itself, its activity as facts, its last steps.
 * Read-only: an actor's verbs are on its page.
 */
export function ActorPeek({ app, session, actor: a, now }: { app: string; session: string; actor: TopologyActor; now: string }) {
  return (
    <>
      <DrawerHead
        kind={kindWords(a.kind, a.instanced)}
        mark={<KindMark kind={a.kind} instanced={a.instanced} />}
        title={a.name}
        state={<span className={s.stateLine}><ActorState actor={a} now={now} />{a.needs && <NeedsMark needs={a.needs} />}<PrincipalMark principal={a.principal} /></span>}
        page={{ href: href(routes.actor(app, session, a.name)), label: 'Open page' }}
      />
      <DrawerBody>
        {(a.doing || a.retry) && (
          <DrawerSection>
            {a.doing && <Text as="p" tone="secondary">{a.doing}</Text>}
            {a.retry && <Text as="p" size="xs" tone="tertiary">{a.retry.reason}</Text>}
          </DrawerSection>
        )}
        {a.says && (
          <DrawerSection title="Says">
            {a.says.status && <Text as="p" size="base">{a.says.status}</Text>}
            <DrawerFacts><SaysFacts says={a.says} /></DrawerFacts>
          </DrawerSection>
        )}
        <DrawerSection title="Activity">
          <DrawerFacts>
            <Fact name="Spend"><Money micros={a.own} /> <Text tone="tertiary">own ·</Text> <Money micros={a.inclusive} /> <Text tone="tertiary">inclusive</Text></Fact>
            <Fact name="Steps"><Text tnum>{a.steps}</Text>{a.lastStep !== undefined ? <Text tone="tertiary"> · last <LastStep actor={a} now={now} /></Text> : a.steps > 0 && <Text tone="tertiary"> · <LastStep actor={a} now={now} /></Text>}</Fact>
            <Fact name="Calls"><Text tnum>{a.calls}</Text></Fact>
            <Fact name="Tokens"><Text tnum>{a.tokens.input.toLocaleString('en')} in · {a.tokens.output.toLocaleString('en')} out</Text></Fact>
            {a.inbox !== undefined && <Fact name="Inbox"><Text tnum>{a.inbox} waiting</Text></Fact>}
            {a.outbox !== undefined && <Fact name="Outbox"><Text tnum>{a.outbox} sent</Text></Fact>}
          </DrawerFacts>
        </DrawerSection>
        <DrawerSection title="Last steps">
          {a.recent.length === 0 ? <Text tone="tertiary">no steps yet</Text> : (
            <ol className={s.steps}>
              {a.recent.map((st) => (
                <li key={st.step} className={s.step}>
                  <a className={s.stepLink} href={href(routes.step(app, session, st.step))} data-step={st.step}>step {st.step}</a>
                  <span className={s.stepWhat}>
                    {st.held && <span className={s.heldMark}><Icon icon={Held} size="sm" /></span>}
                    <Text tone={st.bad ? 'bad' : 'primary'}>{st.head}</Text> <Text tone={st.bad ? 'bad' : 'secondary'}>{st.detail}</Text>
                  </span>
                  <span className={s.stepEnd}>
                    <Money micros={st.cost} size="xs" />
                    <Time at={st.at} now={now} size="xs" />
                  </span>
                </li>
              ))}
            </ol>
          )}
        </DrawerSection>
      </DrawerBody>
    </>
  );
}

/** What the agent says of itself, as facts: what it was made for, its phase, what it waits on, what its inbox turned away; a row only where it says one. */
export function SaysFacts({ says }: { says: ActorSays }) {
  const r = says.refused;
  return (
    <>
      {says.summary && <Fact name="Task"><Text>{says.summary}</Text></Fact>}
      {says.phase && <Fact name="Phase"><Text mono>{says.phase}</Text></Fact>}
      {says.waitingOn && says.waitingOn.length > 0 && <Fact name="Waiting on"><Text>{says.waitingOn.join(', ')}</Text></Fact>}
      {r && r.count > 0 && <Fact name="Refused"><Text tnum>{r.count} {r.count === 1 ? 'message' : 'messages'}</Text><Text tone="tertiary">, the last from {r.last}</Text></Fact>}
    </>
  );
}

/**
 * What the agent says of itself: its status line first (the answer to "what
 * is it doing"), then what it was made for, its phase, the children it waits
 * on and what its inbox turned away; a row only where it says one. The
 * drawer's Says block, and the first block of the page's State.
 */
export function Says({ says, id = 'peek-says', status = true }: { says: ActorSays; id?: string; status?: boolean }) {
  return (
    <section className={s.says} aria-labelledby={id}>
      <Label as="h3" id={id}>Says</Label>
      {status && says.status && <Text as="p" size="base">{says.status}</Text>}
      <dl className={s.facts}><SaysFacts says={says} /></dl>
    </section>
  );
}

/** A fact of a definition list: its name as a label, its value beside it (the kit's DrawerFact, the page's facts too). */
export const Fact = DrawerFact;
