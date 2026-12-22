/*
 * An actor's page (docs/2026-11-07-design-console-pages.md §3.8.4, the actor child of Topology):
 * where the actor's full state lives. It reads one view,
 * view/topology/actors/{name} (docs/2026-11-08-design-console-views.md §5; its type
 * SessionActorRead in data/topologyViews.ts), from the current source.
 *
 * On the Overview's template (Overview.tsx), as a child page of the session:
 *
 *   head            tier 1. The session's (SessionHead.tsx), the eyebrow
 *                   `Session · Actor` (the kind of page, as `Session ·
 *                   Topology` names its page; the actor's name is the title
 *                   row's, so the eyebrow does not say it twice). Its action
 *                   bar is the actor's one-choice verbs: Approve (primary),
 *                   Deny and Answer… on a call it holds; Unpark and Raise cap
 *                   when it is parked; none otherwise (no bar). Nothing
 *                   destructive: Terminate is the session's, on its Overview.
 *                   At the right the page's cyanotype plate (a single blade
 *                   of Punctaria, one actor; decorative).
 *   title row       the actor's own: its kind mark, its name with its lane's
 *                   dot (the block's title), its kind in words, its state (a
 *                   retry in its place) and the needs-me mark; under it what it
 *                   says it is doing (else the kernel's turn or wait), a
 *                   retry's cause, and its address line (the id tag, the
 *                   definition urn, the parent).
 *   cards           a CardGrid of its figures, at most six columns: Spent of
 *                   cap 2 × 2 (the counter its nearest cap holds, own or
 *                   inclusive, against that cap, else the session's money
 *                   cap; the other spend and its series under it; the budget's
 *                   mode when not normal), Steps 2 × 1 (its own count, its last
 *                   step, its turns, and its ledger as a core with the held and
 *                   failed marked), Inbox 2 × 1 (waiting, by kind; the roles
 *                   its door refuses), Outbox 2 × 1 (sent, by kind; pending),
 *                   Tokens and Calls 1 × 1.
 *   the action      Needs me for this actor, when anything waits: the
 *                   Overview's lifted block, one row an item (the held call
 *                   with its prompt, its step, since, who is asked and its
 *                   deadline; a failure with its step; a park with its reason
 *                   and since). The verbs are the bar's, not the rows'.
 *   State           its state in blocks of facts, two columns: what it says
 *                   (the Says block less the status line the title row has),
 *                   its history (spawned, turns), its budget (the
 *                   mode, its own caps and the session's with their soft and
 *                   wrap-up lines), its lifetime (the wake policy, retry
 *                   wakes, idle limit, the hard end), its claim (node, turn,
 *                   since, held now or released), its bindings (the parent
 *                   and what it hears, the children, the peer bindings and
 *                   subscriptions as the Topology's Edges say them), its inbox
 *                   when anything waits or its door refuses (each message
 *                   waiting, a scheduled one with its due time; the
 *                   refusals), its outbox (sent by kind, pending sends), its
 *                   memory.
 *   recent steps    its last twenty steps, newest first, each a row in the
 *                   Ledger's words (LedgerWords: the kind's icon and word, the
 *                   line of what it did, the marks, the cost), the step number
 *                   a link to the step's page; Ledger, filtered to it, at the
 *                   head's end.
 *   state document  its last committed state, behind a disclosure (private by
 *                   design: 2026-11-09-proposal-console-model.md §2.3), read-only in a JsonInput,
 *                   mounted when opened.
 *   peek            ?peek=call:<id>: the Overview's answer drawer (AnswerForm)
 *                   for the call it holds.
 *
 * The drawer the Topology opens on it (ActorPeek.tsx) is this page's
 * above-the-fold read-only: the same parts (its state, the needs-me mark, the
 * Says block), its figures as a list, its last five steps.
 *
 * Responsive (a container query on the page's root):
 *   1440  the cards in six columns; the State blocks two abreast
 *   1024  the cards in as many columns as fit; the State blocks two abreast
 *   768   as 1024; the rail a drawer and the plate gone (the head's)
 *   390   the cards two columns (Spent and the 2 × 1 cards across both); the
 *         State blocks one under another; the needs-me rows on three lines;
 *         a step row keeps its number, its kind's icon and its line, its
 *         time and cost under the line
 */
import { useState, type ReactNode } from 'react';
import {
  ActionBar, ActorName, Button, Card, CardGrid, Core, Deadline, EntityRef, Figure, Icon, IdTag, JsonInput, KindMark, kindWords, Label, Money, Panel, Text, Time, Title, Tooltip, type IconGlyph,
} from '../..';
import { Alert, ArrowRight, Coin, Held, Pause, Play } from '../../icons';
import { cn } from '../../cn';
import { formatDuration, formatMoney, formatNum } from '../../values/format';
import { useQueryState } from '../../console/query';
import { actorLoaders } from '../../data/topology';
import { useView } from '../../data/useView';
import { waitingOn, type NeedsMeItem, type SpendCap } from '../../data/views';
import type { SessionActorRead, TopologyEdge } from '../../data/topologyViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { SessionHead } from './SessionHead';
import { AnswerDrawer, answerPeek, answeringOf, modeWords } from './Overview';
import { HeldVerbs, heldWaits, heldWord } from './HeldVerbs';
import { ConnectVerbs, holdOf, holdWords } from './Connect';
import { ActorState, Fact, NeedsMark, PrincipalMark, Says, lineOf } from './ActorPeek';
import { KIND, MARK, summaryOf } from './LedgerWords';
import s from './Actor.module.css';

export function Actor({ app, id, name }: { app: string; id: string; name: string }) {
  const q = useView(['session.actor', app, id, name], actorLoaders(app, id, name));
  if (q.isPending) return <ViewLoading what="the actor" />;
  if (q.isError) return <ViewFailed what="The actor's page" error={q.error} source={q.source} />;
  return <ActorBody view={q.data} />;
}

/** A verb's stand-in until it is wired: logs what it would call. */
function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

const PEEK = 'peek';

type HeldItem = Extract<NeedsMeItem, { kind: 'held' }>;

export function ActorBody({ view }: { view: SessionActorRead }) {
  const q = useQueryState();
  const peek = q.get(PEEK);
  const held = (view.needs ?? []).filter((n): n is HeldItem => n.kind === 'held');
  const answering = answeringOf(held, peek);
  const onAnswer = (callId: string, mode?: 'result') => q.set({ [PEEK]: answerPeek(callId, mode) });
  const verbs = <Verbs view={view} onAnswer={onAnswer} />;
  return (
    <div className={s.page}>
      <SessionHead
        head={view.head}
        labels={view.labels}
        page="Actor"
        actions={hasVerbs(view) ? verbs : undefined}
        plate="session.actor"
      />
      <TitleRow view={view} />
      <Cards view={view} />
      {view.needs && view.needs.length > 0 && <Needs view={view} needs={view.needs} />}
      <State view={view} />
      <RecentSteps view={view} />
      {view.state && <StateDocument view={view} state={view.state} />}
      <AnswerDrawer app={view.head.app} session={view.head.id} call={answering?.call} mode={answering?.mode} now={view.asOf} onClose={() => q.close(PEEK)} />
    </div>
  );
}

/* The action bar: the actor's one-choice verbs, on what it holds or why it stopped. */

// a connection's hold is no Approve or Deny: its Connect is on its row in Needs me
const hasVerbs = (v: SessionActorRead) => (v.needs ?? []).some((n) => (n.kind === 'held' && n.mayAnswer && !n.connection) || n.kind === 'park');

function Verbs({ view, onAnswer }: { view: SessionActorRead; onAnswer: (callId: string, mode?: 'result') => void }) {
  const { app, id: session } = view.head;
  const actor = view.actor.name;
  const held = (view.needs ?? []).find((n): n is HeldItem => n.kind === 'held' && n.mayAnswer && !n.connection);
  const park = (view.needs ?? []).find((n): n is Extract<NeedsMeItem, { kind: 'park' }> => n.kind === 'park');
  return (
    <ActionBar label="Actor actions">
      {/* call.answer through @arbor/client (HeldVerbs.tsx), as whoever the console is; the bar's one primary */}
      {held && <HeldVerbs app={app} session={session} item={held} primary size="md" answer="secondary" onAnswer={(mode) => onAnswer(held.callId, mode)} />}
      {/* TODO: agent.unpark (POST /v1/apps/{app}/sessions/{id}/agents/{agent}/unpark); caps.set (PUT /v1/apps/{app}/sessions/{id}/caps) */}
      {park && <Button icon={Play} onClick={() => would(park.routes.unpark, 'unpark', { session, actor })}>Unpark</Button>}
      {park && <Button icon={Coin} onClick={() => would(park.routes.caps, 'raise cap', { session, actor })}>Raise cap</Button>}
    </ActionBar>
  );
}

/* The title row: the actor's own, under the session's head. */

function TitleRow({ view }: { view: SessionActorRead }) {
  const a = view.actor;
  const line = lineOf(a);
  return (
    <section className={s.title} aria-label="The actor">
      <div className={s.titleLine}>
        <KindMark kind={a.kind} instanced={a.instanced} />
        <Title level="section"><ActorName name={a.name} lane={a.lane} size="base" emphasis /></Title>
        <Text size="xs" tone="tertiary">{kindWords(a.kind, a.instanced)}</Text>
        <PrincipalMark principal={a.principal} />
        <span className={s.state}>
          <ActorState actor={a} now={view.asOf} />
          {a.needs && <NeedsMark needs={a.needs} />}
        </span>
      </div>
      {/* what it says it is doing, else the kernel's turn or wait */}
      {line && <Text as="p" size="base" tone="secondary">{line}</Text>}
      {a.retry && <Text as="p" size="xs" tone="tertiary">{a.retry.reason}</Text>}
      <p className={s.address}>
        <IdTag id={view.id} copy />
        <Text size="xs" tone="tertiary" mono truncate title={view.definition}>{view.definition}</Text>
        {a.parent
          ? <Text size="xs" tone="tertiary">child of <a className={s.link} href={href(routes.actor(view.head.app, view.head.id, a.parent))}>{a.parent}</a></Text>
          : <Text size="xs" tone="tertiary">a root</Text>}
      </p>
    </section>
  );
}

/* The cards: its figures, the money first. */

/** The cap the spend card reads against: its own nearest by share used, else the session's money cap. */
function capOf(view: SessionActorRead): { cap?: SpendCap; own: boolean } {
  const share = (c: SpendCap) => (c.limit > 0 ? c.used / c.limit : 0);
  const near = view.spend.caps.reduce<SpendCap | undefined>((b, c) => (b === undefined || share(c) > share(b) ? c : b), undefined);
  return near ? { cap: near, own: true } : { cap: view.spend.session, own: false };
}

function Cards({ view }: { view: SessionActorRead }) {
  const a = view.actor;
  const { cap, own } = capOf(view);
  // the figure is the counter the cap holds: a subtree cap its inclusive spend, else its own
  const inclusiveFirst = cap?.kind === 'subtree';
  const figure = inclusiveFirst ? a.inclusive : a.own;
  const sub = !cap ? 'no cap' : !own ? `of the session's ${formatMoney(cap.limit)}` : cap.kind === 'subtree' ? `of its subtree's ${formatMoney(cap.limit)}` : `of its ${formatMoney(cap.limit)}`;
  const mode = modeWords(view.spend.mode, view.spend.onExhausted, view.spend.session);
  const inbox = view.inbox;
  const outbox = view.outbox;
  const waitingKinds = inbox ? byKind(inbox.waiting.map((m) => m.kind)) : '';
  const scheduled = inbox ? inbox.waiting.filter((m) => m.dueAt !== undefined).length : 0;
  const nextPending = outbox?.pending ? [...outbox.pending].sort((x, y) => x.dueAt.localeCompare(y.dueAt))[0] : undefined;
  return (
    <CardGrid label="Figures" columns={6}>
      <Card cols={2} rows={2}>
        <Panel surface="panel" padding="md" label="Spent of cap">
          <div className={cn(s.stat, s.cost)}>
            <Figure size="xl" label="Spent of cap" value={formatMoney(figure)} sub={sub} />
            {/* the other sum, where it has children to make them differ */}
            {view.bindings.children.length > 0 && (
              <Text size="xs" tone="tertiary" tnum>
                {inclusiveFirst ? `${formatMoney(a.own)} its own` : `${formatMoney(a.inclusive)} with its children`}
              </Text>
            )}
            {view.spend.series && <Spark series={view.spend.series} label={`its spend over its ${view.spend.series.length} steps`} />}
            {mode && <Text size="xs" weight="medium" tone={view.spend.mode === 'exhausted' ? 'bad' : 'warn'}>{mode}</Text>}
          </div>
        </Panel>
      </Card>
      <Card cols={2}>
        <Panel surface="panel" padding="md" label="Steps">
          <div className={s.stat}>
            <Figure size="sm" label="Steps" value={String(a.steps)} sub={`${view.turns.count} ${view.turns.count === 1 ? 'turn' : 'turns'}${view.turns.failed ? `, ${view.turns.failed} failed` : ''}`} />
            {view.ledger && view.ledger.costs.length > 0 && <Core costs={view.ledger.costs} marks={view.ledger.marks} />}
            <Text size="xs" tone="tertiary">
              {a.lastStep !== undefined
                ? <>last step {a.lastStep}{a.lastAt && <> · <Time form="relative" at={a.lastAt} now={view.asOf} size="xs" /></>}</>
                // the node names a step within its tail alone: one whose steps are all older says when its last turn ran
                : a.steps > 0 && a.lastTurnAt ? <>last turn <Time form="relative" at={a.lastTurnAt} now={view.asOf} size="xs" /></>
                  : a.steps > 0 ? 'its steps are older than the newest the view reads' : 'no steps yet'}
            </Text>
          </div>
        </Panel>
      </Card>
      {/* the inbox's waiting messages are an actor view's; the node's topology does not read them */}
      {inbox && (
        <Card cols={2}>
          <Panel surface="panel" padding="md" label="Inbox">
            <div className={s.stat}>
              <Figure size="sm" label="Inbox" value={String(inbox.waiting.length)} sub={scheduled > 0 ? `waiting, ${scheduled} scheduled` : 'waiting'} />
              {/* what waits, by kind, and the roles its door turns away; nothing more to say of an empty inbox */}
              {(waitingKinds || inbox.refuses.length > 0) && (
                <Text size="xs" tone="tertiary">
                  {[waitingKinds, inbox.refuses.length > 0 ? `refuses ${inbox.refuses.join(', ')}` : ''].filter(Boolean).join(' · ')}
                </Text>
              )}
            </div>
          </Panel>
        </Card>
      )}
      {(outbox || a.outbox !== undefined) && (
        <Card cols={2}>
          <Panel surface="panel" padding="md" label="Outbox">
            <div className={s.stat}>
              <Figure size="sm" label="Outbox" value={String(outbox ? outbox.sent : a.outbox)} sub={outbox ? 'sent' : 'sent in the tail'} />
              {outbox?.pending && (
                <Text size="xs" tone="tertiary">
                  {outbox.pending.length === 0
                    ? 'none pending'
                    : <>{outbox.pending.length} pending · the next <Time form="relative" at={nextPending!.dueAt} now={view.asOf} size="xs" /></>}
                </Text>
              )}
            </div>
          </Panel>
        </Card>
      )}
      <Card>
        <Panel surface="panel" padding="md" label="Tokens">
          <div className={s.stat}>
            <Figure size="sm" label="Tokens" value={formatNum(a.tokens.input)} sub="in" />
            <Text size="xs" tone="tertiary" tnum>{formatNum(a.tokens.output)} out</Text>
          </div>
        </Panel>
      </Card>
      <Card>
        <Panel surface="panel" padding="md" label="Calls">
          <div className={s.stat}>
            <Figure size="sm" label="Calls" value={String(a.calls)} sub="tool calls" />
          </div>
        </Panel>
      </Card>
    </CardGrid>
  );
}

/** Kinds counted in words: `user_msg 2 · wake 1`. */
function byKind(kinds: readonly string[]): string {
  const n = new Map<string, number>();
  for (const k of kinds) n.set(k, (n.get(k) ?? 0) + 1);
  return [...n].map(([k, c]) => `${k} ${c}`).join(' · ');
}

/** Its spend so far as a small line, against its own peak (the Overview's spend line). */
function Spark({ series, label }: { series: readonly number[]; label: string }) {
  if (series.length < 2) return null;
  const peak = Math.max(...series, 1);
  const pts = series.map((v, i) => `${((i / (series.length - 1)) * 100).toFixed(2)},${(23 - (v / peak) * 22).toFixed(2)}`).join(' ');
  return (
    <svg className={s.spark} viewBox="0 0 100 24" preserveAspectRatio="none" role="img" aria-label={label}>
      <polyline points={pts} fill="none" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

/* Needs me for this actor: the Overview's block, its verbs the bar's. */

const NEED: Record<NeedsMeItem['kind'], { icon: IconGlyph; word: string }> = {
  held: { icon: Held, word: 'Held call' },
  failed: { icon: Alert, word: 'Failed' },
  park: { icon: Pause, word: 'Parked' },
};

function Needs({ view, needs }: { view: SessionActorRead; needs: NeedsMeItem[] }) {
  const n = waitingOn(needs).length;
  return (
    <section className={s.needs} aria-labelledby="actor-needs" data-waiting>
      <div className={s.blockHeadStart}>
        <Title level="section" id="actor-needs">Needs me</Title>
        <Text size="sm" weight="medium" tone="warn" tnum>{n} waiting</Text>
      </div>
      <ul className={s.needsList}>
        {needs.map((item) => (
          <li key={item.kind === 'held' ? item.callId : `${item.kind}:${'step' in item ? item.step : item.since}`} className={cn(s.need, item.kind === 'failed' && s.failed)} data-kind={item.kind}>
            <span className={s.needIcon}><Icon icon={NEED[item.kind].icon} size="md" /></span>
            <Text weight="medium">{item.kind === 'held' ? heldWord(item, NEED.held.word) : NEED[item.kind].word}</Text>
            <NeedText app={view.head.app} session={view.head.id} item={item} now={view.asOf} />
          </li>
        ))}
      </ul>
    </section>
  );
}

function NeedText({ app, session, item, now }: { app: string; session: string; item: NeedsMeItem; now: string }) {
  const hold = holdOf(item);
  if (item.kind === 'held') {
    return (
      <span className={s.needText}>
        <span className={s.needLine}>
          <Text mono weight="medium">{item.call}</Text>
          <Text tone="secondary">{hold ? holdWords(hold) : heldWaits(item)}</Text>
        </span>
        {/* this row has no drawer of its own: the whole prompt, its line breaks kept */}
        {item.prompt && <span className={cn(s.needLine, s.prompt)}><Text tone="secondary">{item.prompt}</Text></span>}
        <span className={s.needLine}>
          <Text size="xs" tone="tertiary">
            {item.step !== undefined && <><a className={s.link} href={href(routes.step(app, session, item.step))}>step {item.step}</a> · </>}<Time form="relative" at={item.since} now={now} size="xs" />{item.to && ` · asked of ${item.to}`}
          </Text>
          <Text size="xs" tone="tertiary" mono truncate>{argsLine(item.args)}</Text>
          {item.expiresAt && <span className={s.deadline}><Deadline at={item.expiresAt} now={now} /></span>}
        </span>
        {hold?.url && <ConnectVerbs app={app} session={session} hold={hold} now={now} />}
        {hold && !hold.url && <Text size="xs" tone="tertiary">{item.to ? `waiting on ${item.to} to connect` : 'you may not connect it'}</Text>}
        {!hold && !item.mayAnswer && <Text size="xs" tone="tertiary">you may not answer it</Text>}
      </span>
    );
  }
  if (item.kind === 'failed') {
    return (
      <span className={s.needText}>
        <span className={s.needLine}><Text tone="bad">{item.reason}</Text></span>
        <span className={s.needLine}>
          <Text size="xs" tone="tertiary">at <a className={s.link} href={href(routes.step(app, session, item.step))}>step {item.step}</a> · <Time form="relative" at={item.at} now={now} size="xs" /></Text>
        </span>
      </span>
    );
  }
  return (
    <span className={s.needText}>
      <span className={s.needLine}><Text tone="secondary">{item.reason}</Text></span>
      <span className={s.needLine}><Text size="xs" tone="tertiary">parked <Time form="relative" at={item.since} now={now} size="xs" /></Text></span>
    </span>
  );
}

/** A call's arguments on one line: `order: A-20481`. */
function argsLine(args: Record<string, unknown>): string {
  return Object.entries(args).map(([k, v]) => `${k}: ${typeof v === 'string' ? v : JSON.stringify(v)}`).join(', ');
}

/* State: its full state in blocks of facts. */

function State({ view }: { view: SessionActorRead }) {
  return (
    <section className={s.stateBlock} aria-labelledby="actor-state">
      <Title level="section" id="actor-state">State</Title>
      <div className={s.blocks}>
        {view.actor.says
          ? <Says says={view.actor.says} id="actor-says" status={false} />
          : <Block title="Says" id="actor-says"><Text tone="tertiary">it says nothing of itself (a plain {view.actor.kind})</Text></Block>}
        <History view={view} />
        <Budget view={view} />
        {view.lifetime && <Lifetime view={view} lifetime={view.lifetime} />}
        {view.claim && <Claim view={view} claim={view.claim} />}
        <Bindings view={view} />
        {view.inbox && (view.inbox.waiting.length > 0 || view.inbox.refuses.length > 0 || view.inbox.refused.length > 0) && <Inbox view={view} inbox={view.inbox} />}
        {view.outbox && <Outbox view={view} outbox={view.outbox} />}
        {view.memory && <Memory view={view} memory={view.memory} />}
      </div>
    </section>
  );
}

function Block({ title, id, children }: { title: string; id: string; children: ReactNode }) {
  return (
    <section className={s.block} aria-labelledby={id}>
      <Label as="h3" id={id}>{title}</Label>
      {children}
    </section>
  );
}

/** Its history: when it was spawned and its turns (its definition urn is the title row's address line). */
function History({ view }: { view: SessionActorRead }) {
  const t = view.turns;
  return (
    <Block title="History" id="actor-history">
      <dl className={s.facts}>
        <Fact name="Spawned">
          {view.spawned.step !== undefined && <Text>{view.spawned.step === 0 ? 'at the session\'s boot' : <>at <a className={s.link} href={href(routes.step(view.head.app, view.head.id, view.spawned.step))}>step {view.spawned.step}</a></>}</Text>}
          <Text tone="tertiary">{view.spawned.step !== undefined && ' · '}<Time at={view.spawned.at} now={view.asOf} /></Text>
        </Fact>
        <Fact name="Turns"><Text tnum>{t.count}</Text>{t.failed !== undefined && <Text tone={t.failed > 0 ? 'bad' : 'tertiary'}>{t.failed > 0 ? `, ${t.failed} failed` : ', none failed'}</Text>}</Fact>
      </dl>
    </Block>
  );
}

/** A cap in words: `$0.0003 of $0.0200 · conserve at $0.0140 · wrap up at $0.0180`. */
function capLine(c: SpendCap): string {
  const v = (n: number) => (c.kind === 'steps' ? `${formatNum(n)} steps` : formatMoney(n));
  return [`${v(c.used)} of ${v(c.limit)}`, ...(c.soft !== undefined ? [`conserve at ${v(c.soft)}`] : []), ...(c.wrapUp !== undefined ? [`wrap up at ${v(c.wrapUp)}`] : [])].join(' · ');
}

const CAP_NAME: Record<SpendCap['kind'], string> = { money: 'Money', steps: 'Steps', counter: 'A counter', actor: 'Its own', subtree: 'Its subtree' };

function Budget({ view }: { view: SessionActorRead }) {
  const sp = view.spend;
  return (
    <Block title="Budget" id="actor-budget">
      <dl className={s.facts}>
        <Fact name="Mode">
          <Text tone={sp.mode === 'normal' ? 'primary' : sp.mode === 'exhausted' ? 'bad' : 'warn'}>{sp.mode === 'normal' ? 'normal' : modeWords(sp.mode, sp.onExhausted, sp.session) ?? sp.mode}</Text>
        </Fact>
        {sp.caps.map((c) => <Fact key={`${c.kind}:${c.scope ?? ''}`} name={CAP_NAME[c.kind]}><Text tnum>{capLine(c)}</Text></Fact>)}
        {sp.caps.length === 0 && <Fact name="Its own"><Text tone="tertiary">no cap of its own</Text></Fact>}
        {sp.session && <Fact name="Session"><Text tnum>{capLine(sp.session)}</Text></Fact>}
        <Fact name="Exhausted"><Text tone="secondary">{sp.onExhausted === 'refuse' ? 'new messages are refused' : 'a new message gets one last reply'}</Text></Fact>
      </dl>
    </Block>
  );
}

function Lifetime({ view, lifetime: l }: { view: SessionActorRead; lifetime: NonNullable<SessionActorRead['lifetime']> }) {
  return (
    <Block title="Lifetime" id="actor-lifetime">
      <dl className={s.facts}>
        {l.wake && <Fact name="Wakes on"><Text>{l.wake}</Text></Fact>}
        {l.crash && <Fact name="On a crash"><Text>{l.crash}</Text></Fact>}
        <Fact name="Retry wakes"><Text tnum>{l.retryWakes === 0 ? 'none' : `${l.retryWakes} on a provider outage`}</Text></Fact>
        <Fact name="Idle"><Text>{l.idleMs !== undefined ? `ends after ${formatDuration(l.idleMs) ?? '—'} without a turn` : 'no idle limit'}</Text></Fact>
        <Fact name="Ends">{l.maxLifetimeAt ? <><Text>whatever happens, </Text><Time form="relative" at={l.maxLifetimeAt} now={view.asOf} tone="primary" /></> : <Text tone="tertiary">no hard end</Text>}</Fact>
      </dl>
    </Block>
  );
}

function Claim({ view, claim: c }: { view: SessionActorRead; claim: NonNullable<SessionActorRead['claim']> }) {
  return (
    <Block title="Claim" id="actor-claim">
      <dl className={s.facts}>
        <Fact name="Node"><Text mono><EntityRef kind="node" id={c.node} /></Text><Text tone="tertiary">{c.open ? ' · holds it now' : ' · released; its last turn\'s'}</Text></Fact>
        <Fact name="Turn"><Text tnum>{c.epoch === 0 ? 'none yet' : `turn ${c.epoch}`}</Text></Fact>
        {c.since && <Fact name="Since"><Time at={c.since} now={view.asOf} tone="primary" /><Text tone="tertiary"> · </Text><Time form="relative" at={c.since} now={view.asOf} /></Fact>}
      </dl>
    </Block>
  );
}

const EDGE_WORD: Record<TopologyEdge['kind'], string> = { peer: 'peer binding', subscription: 'subscribes to' };

function Bindings({ view }: { view: SessionActorRead }) {
  const b = view.bindings;
  const other = (name: string) => view.others.find((o) => o.name === name);
  const named = (name: string) => {
    const o = other(name);
    return name === view.actor.name
      ? <ActorName name={name} lane={view.actor.lane} />
      : <a className={s.nameLink} href={href(routes.actor(view.head.app, view.head.id, name))}><ActorName name={name} lane={o?.lane} /></a>;
  };
  return (
    <Block title="Bindings" id="actor-bindings">
      <dl className={s.facts}>
        <Fact name="Parent">
          {b.parent
            ? <span className={s.inline}>{named(b.parent.name)}{b.parent.report && b.parent.report.length > 0 && <Text tone="tertiary">hears <Text mono tone="secondary">{b.parent.report.join(', ')}</Text></Text>}</span>
            : <Text tone="tertiary">none; a root</Text>}
        </Fact>
        <Fact name="Children">
          {b.children.length > 0 ? <span className={s.inline}>{b.children.map((c) => <span key={c}>{named(c)}</span>)}</span> : <Text tone="tertiary">none</Text>}
        </Fact>
      </dl>
      {b.edges.length > 0 && (
        <ul className={s.edgeList} aria-label="Edges">
          {b.edges.map((e) => (
            <li key={`${e.kind}:${e.from}:${e.to}`} className={s.edge}>
              {named(e.from)}
              <Text tone="tertiary">→</Text>
              {named(e.to)}
              <Text size="xs" tone="secondary">{EDGE_WORD[e.kind]}</Text>
              <Text size="xs" tone="tertiary" mono>{e.via}</Text>
            </li>
          ))}
        </ul>
      )}
      {/* the node's (a ledger reader's): who it sent to and heard from in the tail, most messages first */}
      {view.correspondents && (view.correspondents.sentTo.length > 0 || view.correspondents.heardFrom.length > 0) && (
        <div className={s.inline} aria-label="Correspondents">
          {(['sentTo', 'heardFrom'] as const).filter((k) => view.correspondents![k].length > 0).map((k, i) => (
            <span key={k} className={s.inline}>
              {i > 0 && <Text tone="tertiary">·</Text>}
              <Text tone="tertiary">{k === 'sentTo' ? 'sent to' : 'heard from'}</Text>
              {view.correspondents![k].map((c) => <span key={c.name} className={s.inline}>{named(c.name)}<Text size="xs" tone="tertiary" tnum>{c.messages}</Text></span>)}
            </span>
          ))}
        </div>
      )}
    </Block>
  );
}

function Inbox({ view, inbox: i }: { view: SessionActorRead; inbox: NonNullable<SessionActorRead['inbox']> }) {
  return (
    <Block title="Inbox" id="actor-inbox">
      {i.waiting.length === 0 ? <Text tone="tertiary">nothing waiting</Text> : (
        <ul className={s.lines} aria-label="Waiting">
          {i.waiting.map((m) => (
            <li key={m.seq} className={s.lineRow} data-scheduled={m.dueAt !== undefined || undefined}>
              <Text mono weight="medium">{m.kind}</Text>
              <Text tone="secondary">from {m.from ?? m.speaker ?? 'the session'}</Text>
              <span className={s.lineEnd}>
                {m.dueAt
                  ? <Text size="xs" tone="secondary">scheduled, due <Time form="relative" at={m.dueAt} now={view.asOf} size="xs" /></Text>
                  : <Text size="xs" tone="tertiary">due, written <Time form="relative" at={m.at} now={view.asOf} size="xs" /></Text>}
              </span>
            </li>
          ))}
        </ul>
      )}
      {(i.refuses.length > 0 || i.refused.length > 0) && (
        <dl className={s.facts}>
          {i.refuses.length > 0 && <Fact name="Refuses"><Text>{i.refuses.join(', ')}</Text><Text tone="tertiary"> at the door</Text></Fact>}
          {i.refused.map((r) => (
            <Fact key={r.role} name="Refused">
              <Text tnum>{r.last ? `${r.count}, the last from ${r.role}` : `${r.count} from ${r.role}`}</Text><Text tone="tertiary">, the last <Time form="relative" at={r.lastAt} now={view.asOf} /></Text>
            </Fact>
          ))}
        </dl>
      )}
    </Block>
  );
}

function Outbox({ view, outbox: o }: { view: SessionActorRead; outbox: NonNullable<SessionActorRead['outbox']> }) {
  return (
    <Block title="Outbox" id="actor-outbox">
      <Text tone="secondary" tnum>{o.sent === 0 ? 'nothing sent' : byKind(Object.entries(o.byKind).flatMap(([k, n]) => Array<string>(n).fill(k)))}</Text>
      {o.pending && o.pending.length > 0 && (
        <ul className={s.lines} aria-label="Pending">
          {o.pending.map((p) => (
            <li key={`${p.kind}:${p.step}:${p.dueAt}`} className={s.lineRow}>
              <Text mono weight="medium">{p.kind}</Text>
              <Text tone="secondary">to {p.to === view.actor.name ? 'itself' : p.to ?? 'the outside'}</Text>
              <span className={s.lineEnd}><Text size="xs" tone="secondary">pending, wakes <Time form="relative" at={p.dueAt} now={view.asOf} size="xs" /></Text></span>
            </li>
          ))}
        </ul>
      )}
    </Block>
  );
}

function Memory({ view, memory }: { view: SessionActorRead; memory: NonNullable<SessionActorRead['memory']> }) {
  return (
    <Block title="Memory" id="actor-memory">
      {memory.length === 0 ? <Text tone="tertiary">no notes</Text> : (
        <dl className={s.facts}>
          {memory.map((m) => (
            <Fact key={`${m.key}:${m.step}`} name={m.key}>
              <Text>{m.text}</Text>
              <Text tone="tertiary"> · <a className={s.link} href={href(routes.step(view.head.app, view.head.id, m.step))}>step {m.step}</a></Text>
            </Fact>
          ))}
        </dl>
      )}
    </Block>
  );
}

/* Recent steps: its last twenty in the Ledger's words, newest first. */

function RecentSteps({ view }: { view: SessionActorRead }) {
  if (!view.ledger) return <TailSteps view={view} />;
  const rows = [...view.ledger.rows].reverse();
  const { app, id } = view.head;
  return (
    <section className={s.recent} aria-labelledby="actor-recent">
      <div className={s.blockHead}>
        <Title level="section" id="actor-recent">Recent steps</Title>
        <a className={s.link} href={href(`${routes.sessionPage(app, id, 'ledger')}?actor=${encodeURIComponent(view.actor.name)}`)}>
          {view.actor.steps > rows.length ? `the last ${rows.length} of ${view.actor.steps}; all in the Ledger` : 'Ledger'}
        </a>
      </div>
      {rows.length === 0 ? <Text tone="tertiary">no steps yet</Text> : (
        <ol className={s.steps}>
          {rows.map((r) => {
            const kind = KIND[r.kind];
            const bad = r.marks.some((m) => m.kind === 'failed');
            const marks = r.marks.filter((m) => !(m.kind === 'spawn' && r.kind === 'spawned'));
            return (
              <li key={r.step} className={s.stepRow} data-step={r.step} data-kind={r.kind}>
                <a className={s.stepNo} href={href(routes.step(app, id, r.step))}>step {r.step}</a>
                <span className={s.stepTime}><Time form="precise" at={r.at} now={view.asOf} size="xs" /></span>
                <span className={s.stepKind} data-kind={r.kind}>
                  <span className={s.kindIcon}><Icon icon={kind.icon} size="sm" /></span>
                  <Text size="xs" tone="secondary">{kind.word}</Text>
                </span>
                <span className={s.stepWhat}><Text truncate tone={bad ? 'bad' : 'primary'} title={summaryOf(r)}>{summaryOf(r)}</Text></span>
                <span className={s.stepMarks}>
                  {marks.map((m) => (
                    <Tooltip key={m.kind + m.detail} label={m.detail}>
                      <span className={s.mark} data-mark={m.kind} data-open={m.open || undefined} role="img" aria-label={`${MARK[m.kind].word}: ${m.detail}`} tabIndex={0}>
                        <Icon icon={MARK[m.kind].icon} size="sm" />
                      </span>
                    </Tooltip>
                  ))}
                </span>
                <span className={s.stepCost}>{r.cost > 0 ? <Money micros={r.cost} size="xs" /> : <Text size="xs" tone="tertiary">—</Text>}</span>
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
}

/**
 * Its newest steps in the session's tail, where the view carries no ledger
 * rows of its own (the node's topology: the row's `recent`, newest first), in
 * the tail's words.
 */
function TailSteps({ view }: { view: SessionActorRead }) {
  const rows = view.actor.recent;
  const { app, id } = view.head;
  return (
    <section className={s.recent} aria-labelledby="actor-recent">
      <div className={s.blockHead}>
        <Title level="section" id="actor-recent">Recent steps</Title>
        <a className={s.link} href={href(`${routes.sessionPage(app, id, 'ledger')}?actor=${encodeURIComponent(view.actor.name)}`)}>
          {view.actor.steps > rows.length ? `the last ${rows.length} of ${view.actor.steps}; all in the Ledger` : 'Ledger'}
        </a>
      </div>
      {rows.length === 0 ? <Text tone="tertiary">no steps in the tail</Text> : (
        <ol className={s.steps}>
          {rows.map((r) => (
            <li key={r.step} className={s.stepRow} data-step={r.step}>
              <a className={s.stepNo} href={href(routes.step(app, id, r.step))}>step {r.step}</a>
              <span className={s.stepTime}><Time form="precise" at={r.at} now={view.asOf} size="xs" /></span>
              <span className={s.stepWhat}><Text truncate tone={r.bad ? 'bad' : 'primary'}>{r.head}</Text> <Text size="xs" tone="tertiary">{r.detail}</Text></span>
              <span className={s.stepCost}>{r.cost > 0 ? <Money micros={r.cost} size="xs" /> : <Text size="xs" tone="tertiary">—</Text>}</span>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

/* The state document: its last committed state, behind a disclosure, mounted when opened. */

function StateDocument({ view, state }: { view: SessionActorRead; state: NonNullable<SessionActorRead['state']> }) {
  void view;
  const [open, setOpen] = useState(false);
  const text = JSON.stringify(state.doc, null, 2);
  return (
    <details className={s.doc} onToggle={(e) => setOpen((e.currentTarget as HTMLDetailsElement).open)}>
      <summary className={s.docSummary}>
        <Text weight="medium">State document</Text>
        <Text size="xs" tone="tertiary">
          {[state.step === undefined ? '' : state.step === 0 ? 'as spawned' : `at step ${state.step}`, state.release ? `written by release ${state.release}` : ''].filter(Boolean).join(' · ')}
        </Text>
        <span className={s.docOpen} aria-hidden="true"><Icon icon={ArrowRight} size="sm" /></span>
      </summary>
      {open && <JsonInput label="Its last committed state" value={text} onChange={() => {}} readOnly lines={Math.min(16, Math.max(3, text.split('\n').length))} />}
    </details>
  );
}
