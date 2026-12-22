/*
 * A step of the Ledger (docs/2026-11-07-design-console-pages.md §3.8.5, the step's drawer): its
 * above-the-fold, peeked from the timeline (?peek=step:<n>), and the same
 * component whole as the step's page (?step=<n>).
 *
 *   head      the actor (kind mark, lane-dotted name), the step's number, the
 *             turn and its number in it, the time, the cost; its marks in words
 *   tabs      Commit · Trace (?tab=trace), the card's two, in the drawer's head;
 *             the page shows both side by side
 *   Commit    first its calls as Request and Response (LedgerExchange.tsx: a
 *             model call's window sent and its answer, from its exchange; a
 *             tool call's arguments and result), then what it consumed (each
 *             message a row that opens its payload), what it sent
 *             (each with its recipient, opening its payload), the state's keys
 *             that changed (added, changed, removed, with values) and the whole
 *             new state behind a disclosure, the labels it set, its notes, the
 *             node and the ledger position, and the step as recorded behind a
 *             disclosure (the payload raw)
 *   Trace     the turn's spans as an indented list: the turn, a span a step,
 *             this step's span highlighted with what ran under it, each with
 *             its duration and a bar placing it in the turn (the step's own
 *             work placed in the step, at its scale), an error in its words;
 *             another step's span opens that step's drawer
 *   verbs     in the drawer's foot (the page's action bar), the card's three, all one-choice and none mutating
 *             the session: Fork from here (where a fork may be taken), Try a
 *             change here, Keep as case; each logs the route it would call
 */
import type { ReactNode } from 'react';
import {
  ActionBar, ActorName, Button, DrawerBody, DrawerFoot, DrawerHead, DrawerSection, DrawerTabs, Duration, EntityRef, Icon, KindMark, Label, Money, Tag, Text, Time, Title,
} from '../..';
import { ArrowRight, GitFork, Keep, TryChange } from '../../icons';
import { cn } from '../../cn';
import { useQueryState } from '../../console/query';
import { stepLoaders, traceLoaders } from '../../data/ledger';
import { useView } from '../../data/useView';
import type {
  CredentialedRecord, LedgerMessageRead as LedgerMessage, LedgerSentMessageRead as LedgerSentMessage, LedgerStepRead as LedgerStep, LedgerStepDetailRead as LedgerStepDetail,
  SessionLedgerRead as SessionLedgerView, StateChange, StepTrace, TraceSpan,
} from '../../data/ledgerViews';
import { href, routes } from '../../console/paths';
import { ViewFailed } from '../../console/ViewState';
import { SessionHead } from './SessionHead';
import { MARK } from './LedgerWords';
import { Disclosure, HoldPanes, Json, ModelPanes, ToolPanes, type Hold } from './LedgerExchange';
import { holdOf } from './LedgerRow';
import { ActivityLink, Record } from './LedgerRecord';
import s from './LedgerStep.module.css';

/** A verb's stand-in until it is wired: logs what it would call. */
function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

const TABS = [{ value: 'commit', label: 'Commit' }, { value: 'trace', label: 'Trace' }];

/**
 * The step's drawer, whole: the head (the kind, `Step <n>`, Open page to the
 * step's page, the two tabs at its foot), the step's lead (who stepped, which
 * step of which turn, when, what it cost, its marks), the chosen tab, and the
 * verbs in the foot.
 */
export function StepPeek({ view, row }: { view: SessionLedgerView; row: LedgerStep }) {
  const q = useQueryState();
  const tab = q.get('tab') === 'trace' ? 'trace' : 'commit';
  const { app, id } = view.head;
  const hold = holdOf(row, view);
  return (
    <>
      <DrawerHead kind="Step" title={`Step ${row.step}`} page={{ href: href(routes.step(app, id, row.step)), label: 'Open page' }}>
        <DrawerTabs label="The step's view" options={TABS} value={tab} onChange={(v) => q.set({ tab: v === 'trace' ? 'trace' : null }, { replace: true })} />
      </DrawerHead>
      <DrawerBody>
        <DrawerSection>
          <StepHead view={view} row={row} />
          <Record row={row} view={view} />
        </DrawerSection>
        {tab === 'commit'
          ? <Commit app={app} session={id} row={row} {...(hold ? { hold } : {})} onOpenStep={(n) => q.set({ peek: `step:${n}` }, { replace: true })} />
          : <Trace app={app} session={id} row={row} onOpenStep={(n) => q.set({ peek: `step:${n}` }, { replace: true })} />}
      </DrawerBody>
      <DrawerFoot label="Step actions" note={!row.forkPoint ? FORK_NOTE : undefined}>
        <StepVerbButtons view={view} row={row} />
      </DrawerFoot>
    </>
  );
}

/**
 * The step's page: the session's head, the way back (the Ledger at this
 * step, the step's turn), the step's neighbours, then the step whole: its
 * commit and its trace side by side.
 */
export function StepPage({ view, step, reading }: { view: SessionLedgerView; step: number; reading?: boolean }) {
  const { navigate } = useQueryState();
  const { app, id } = view.head;
  const row = view.rows.find((r) => r.step === step);
  const at = view.rows.findIndex((r) => r.step === step);
  const prev = at > 0 ? view.rows[at - 1] : undefined;
  const next = at >= 0 ? view.rows[at + 1] : undefined;
  const open = (n: number) => navigate(routes.step(app, id, n));
  const hold = row ? holdOf(row, view) : undefined;
  return (
    <div className={s.page}>
      <SessionHead head={view.head} labels={view.labels} page="Ledger" plate="session.step" />
      <nav className={s.pageNav} aria-label="Steps">
        <span className={s.parents}>
          <a className={s.back} href={href(routes.ledgerAt(app, id, step))}>‹ Ledger</a>
          {row && <a className={s.back} href={href(routes.turn(app, id, row.actor, row.epoch))}>{row.actor}, turn {row.epoch}</a>}
          {row && <ActivityLink row={row} app={app} session={id} />}
        </span>
        <Title level="section">Step {step}</Title>
        <span className={s.pageSteps}>
          {prev && <a className={s.back} href={href(routes.step(app, id, prev.step))}>‹ step {prev.step}</a>}
          {next && <a className={s.back} href={href(routes.step(app, id, next.step))}>step {next.step} ›</a>}
        </span>
      </nav>
      {!row ? <Text as="p" tone="tertiary">{reading ? `Reading back to step ${step}…` : `The ledger holds no step ${step}.`}</Text> : (
        <>
          <StepHead view={view} row={row} />
          <Record row={row} view={view} />
          <div className={s.whole}>
            <section className={s.half} aria-label="Commit"><Commit app={app} session={id} row={row} {...(hold ? { hold } : {})} onOpenStep={open} /></section>
            <section className={s.half} aria-label="Trace"><Trace app={app} session={id} row={row} onOpenStep={open} /></section>
          </div>
          <StepVerbs view={view} row={row} />
        </>
      )}
    </div>
  );
}

/* The head: who stepped, which step of which turn, when, what it cost; its marks in words. */

function StepHead({ view, row: r }: { view: SessionLedgerView; row: LedgerStep }) {
  const actor = view.actors.find((a) => a.name === r.actor);
  return (
    <div className={s.head}>
      <span className={s.headLine}>
        {actor && <KindMark kind={actor.kind} instanced={actor.instanced} />}
        <ActorName name={r.actor} lane={actor?.lane} emphasis />
        <Text mono weight="medium">step {r.step}</Text>
        <span className={s.cost}><Money micros={r.cost} /></span>
      </span>
      <Text size="xs" tone="tertiary" tnum>
        <a className={s.turnLink} href={href(routes.turn(view.head.app, view.head.id, r.actor, r.epoch))}>turn {r.epoch}</a> · its step {r.turnStep}{r.final ? ', the last' : ''} · <Time form="precise" at={r.at} now={view.asOf} size="xs" />
      </Text>
      {r.marks.length > 0 && (
        <ul className={s.marks} aria-label="Marks">
          {r.marks.map((m) => (
            <li key={m.kind + m.detail} className={s.mark} data-mark={m.kind} data-open={m.open || undefined}>
              <span className={s.markIcon}><Icon icon={MARK[m.kind].icon} size="sm" /></span>
              <Text size="sm" tone={m.kind === 'failed' ? 'bad' : m.kind === 'held' || m.kind === 'park' || m.kind === 'cap' ? 'warn' : 'secondary'}>{m.detail}</Text>
              {m.open && <Text size="xs" tone="tertiary">needs you</Text>}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/* Commit: the four slots, the labels, the notes, the raw. */

function Commit({ app, session, row, hold, onOpenStep }: { app: string; session: string; row: LedgerStep; hold?: Hold; onOpenStep: (step: number) => void }) {
  const q = useView(['session.ledger.step', app, session, row.step], stepLoaders(app, session, row.step, row));
  if (q.isPending) return <Text tone="tertiary" as="p">Reading step {row.step}…</Text>;
  if (q.isError) return <ViewFailed what={`Step ${row.step}`} error={q.error} source={q.source} />;
  return <CommitBody app={app} session={session} d={q.data} row={row} {...(hold ? { hold } : {})} onOpenStep={onOpenStep} />;
}

export function CommitBody({ app, session, d, row, hold, onOpenStep }: { app: string; session: string; d: LedgerStepDetail; row?: LedgerStep; hold?: Hold; onOpenStep: (step: number) => void }) {
  const calls = d.calls ?? (d.call ? [d.call] : []);
  const models = d.models ?? (d.model ? [d.model] : []);
  // the message that carried a held call to the actor serving it: the step's send to another actor
  const carried = d.sent.find((m) => m.to !== null && m.to !== d.actor && !m.spawn);
  const rowCalls = row?.calls ?? (row?.call ? [row.call] : []);
  // how long a call took: the row's call by its id (the node copies its result's duration there), else by its tool
  const durationOf = (c: { tool: string; callId?: string }) =>
    (c.callId ? rowCalls.find((x) => x.callId === c.callId) : undefined)?.durationMs ?? rowCalls.find((x) => x.tool === c.tool)?.durationMs;
  return (
    <div className={s.commit}>
      {(models.length > 0 || calls.length > 0 || hold) && (
        <div className={s.calls}>
          {hold && calls.length === 0 && <HoldPanes hold={hold} {...(carried ? { sent: carried } : {})} onOpenStep={onOpenStep} />}
          {models.map((m, i) => <ModelPanes key={`m${i}`} app={app} session={session} m={m} index={i} />)}
          {calls.map((c, i) => (
            <ToolPanes key={c.callId ?? `${c.tool}${i}`} c={c} onOpenStep={onOpenStep}
              {...(carried && c.held ? { sent: carried } : {})}
              {...(durationOf(c) !== undefined ? { durationMs: durationOf(c)! } : {})} />
          ))}
        </div>
      )}
      <Label as="h3">The commit</Label>
      <Slot title="Consumed" count={d.consumed.length} empty="nothing: a step inside its turn">
        <ul className={s.list}>{d.consumed.map((m) => <li key={m.seq}><MessageIn m={m} onOpenStep={onOpenStep} /></li>)}</ul>
      </Slot>
      {d.credentialed && d.credentialed.length > 0 && (
        <Slot title="Acted for" empty="the app">
          <ul className={s.list} aria-label="Acted for">
            {actedLines(d.credentialed).map((line) => <li key={line}><Text size="sm" tone="secondary">{line}</Text></li>)}
          </ul>
        </Slot>
      )}
      <Slot title="Sent" count={d.sent.length} empty="nothing">
        <ul className={s.list}>{d.sent.map((m, i) => <li key={i}><MessageOut m={m} /></li>)}</ul>
      </Slot>
      {d.state && 'after' in d.state && (
        <>
          <Slot title="State" empty="unchanged">
            {d.state.changed.length > 0 && (
              <ul className={s.changes} aria-label="Keys changed">{d.state.changed.map((c) => <Change key={c.key} c={c} />)}</ul>
            )}
          </Slot>
          <Disclosure summary="The new state">
            <Json label="The new state" value={d.state.after} />
          </Disclosure>
        </>
      )}
      {/* the node keeps a step's state as its hash: whether it changed, and the document while it is still the actor's */}
      {d.state && !('after' in d.state) && (
        <>
          <Slot title="State" empty="unchanged">
            {d.state.changed && (
              <Text size="sm" tone="secondary">
                changed{d.state.sha256 && <> · <Text size="xs" mono tone="tertiary">{d.state.sha256.slice(0, 12)}</Text></>}
                {d.state.document === undefined && <Text size="xs" tone="tertiary"> · the actor has moved on since: the document is not kept</Text>}
              </Text>
            )}
          </Slot>
          {d.state.document !== undefined && (
            <Disclosure summary="The new state">
              <Json label="The new state" value={d.state.document} />
            </Disclosure>
          )}
        </>
      )}
      {d.labels && d.labels.length > 0 && (
        <div className={s.slot}>
          <Label as="h3">Labels set</Label>
          <span className={s.tags}>{d.labels.map((l) => <Tag key={l.key} name={l.key}>{l.value}</Tag>)}</span>
        </div>
      )}
      {d.notes.length > 0 && (
        <div className={s.slot}>
          <Label as="h3">Notes</Label>
          <ul className={s.list}>{d.notes.map((n, i) => <li key={i} className={s.note}><Text size="xs" mono>{n.type}</Text>{n.body !== undefined && <> <Text size="xs" tone="secondary" mono>{JSON.stringify(n.body)}</Text></>}</li>)}</ul>
        </div>
      )}
      <Text as="p" size="xs" tone="tertiary" tnum>{d.node && <>committed on <EntityRef kind="node" id={d.node} /> · </>}ledger position {d.pos}{d.forkPoint ? ' · a fork point' : ''}</Text>
      <Disclosure summary="The step as recorded">
        <Json label="The step as recorded" value={d.raw} lines={12} />
      </Disclosure>
    </div>
  );
}

/**
 * The credentialed records in words, one line each, a repeat said once:
 * `acted for Ana through orders` (a connection's token), `acted for Ana` (a
 * call of a bound actor), `through orders (the app's)` (the app's token).
 */
export function actedLines(records: readonly CredentialedRecord[]): string[] {
  const lines = records.map((c) => {
    const via = c.connection ? ` through ${c.connection}` : '';
    if (c.actedFor) return `acted for ${c.actedFor}${via}`;
    return c.connection ? `through ${c.connection} (${c.holder === 'partition' ? "the partition's" : "the app's"})` : '';
  }).filter(Boolean);
  // a line with its connection says all its plain twin does
  return [...new Set(lines)].filter((l, _i, all) => !(l.indexOf(' through ') < 0 && all.some((o) => o.startsWith(`${l} through `))));
}

/** A slot: its label (with a count where it lists), then its content, or the empty words when it has none. */
function Slot({ title, count, empty, children }: { title: string; count?: number; empty: string; children?: ReactNode }) {
  const has = count === undefined ? children !== undefined && children !== false && children !== null : count > 0;
  return (
    <section className={s.slot} aria-label={title}>
      <span className={s.slotHead}>
        <Label as="h3">{title}</Label>
        {count !== undefined && count > 0 && <Text size="xs" tone="tertiary" tnum>{count}</Text>}
      </span>
      {has ? children : <Text size="sm" tone="tertiary">{empty}</Text>}
    </section>
  );
}

/** A message's line, opening its payload; a message read without one (the node's step) is the line alone. */
function Payload({ summary, meta, label, payload }: { summary: ReactNode; meta?: ReactNode; label: string; payload: unknown }) {
  if (payload === undefined) return <span className={s.toggle}><span className={s.toggleText}>{summary}</span>{meta}</span>;
  return (
    <Disclosure summary={summary} meta={meta}>
      <Json label={label} value={payload} />
    </Disclosure>
  );
}

function MessageIn({ m, onOpenStep }: { m: LedgerMessage; onOpenStep: (step: number) => void }) {
  return (
    <div className={s.message}>
      <Payload summary={<><Text mono weight="medium">{m.kind}</Text> <Text tone="secondary">from {m.from ?? m.speaker ?? 'the session'}</Text></>} meta={<Text size="xs" tone="tertiary" mono>seq {m.seq}</Text>} label={`${m.kind}'s payload`} payload={m.payload} />
      {m.fromStep !== undefined && (
        <button type="button" className={s.stepLink} onClick={() => onOpenStep(m.fromStep!)}>
          sent at step {m.fromStep} <Icon icon={ArrowRight} size="xs" />
        </button>
      )}
    </div>
  );
}

function MessageOut({ m }: { m: LedgerSentMessage }) {
  const to = m.to === null ? 'the outside' : m.to;
  return (
    <div className={s.message}>
      <Payload summary={<><Text mono weight="medium">{m.kind}</Text> <Text tone="secondary">→ {to}{m.via ? ` (${m.via})` : ''}</Text></>} meta={m.spawn ? <Tag>spawned</Tag> : m.to === null ? <Text size="xs" tone="tertiary">the outbox</Text> : undefined} label={`${m.kind}'s payload`} payload={m.payload} />
      {m.wakesAt && <Text size="xs" tone="tertiary">a timer: wakes at <Time at={m.wakesAt} size="xs" /></Text>}
    </div>
  );
}

const CHANGE_SIGN: Record<StateChange['change'], string> = { added: '+', changed: '~', removed: '−' };
const short = (v: unknown) => JSON.stringify(v);

function Change({ c }: { c: StateChange }) {
  return (
    <li className={s.change} data-change={c.change}>
      <span className={s.sign} aria-label={c.change}>{CHANGE_SIGN[c.change]}</span>
      <Text size="sm" mono weight="medium">{c.key}</Text>
      <Text size="sm" mono tone="secondary" truncate>
        {c.change === 'added' ? short(c.after) : c.change === 'removed' ? short(c.before) : `${short(c.before)} → ${short(c.after)}`}
      </Text>
    </li>
  );
}

/* Trace: the turn's spans, this step's highlighted with what ran under it. */

function Trace({ app, session, row, onOpenStep }: { app: string; session: string; row: LedgerStep; onOpenStep: (step: number) => void }) {
  const q = useView(['session.ledger.trace', app, session, row.step], traceLoaders(app, session, row.step));
  if (q.isPending) return <Text tone="tertiary" as="p">Reading the turn's trace…</Text>;
  if (q.isError) return <ViewFailed what="The turn's trace" error={q.error} source={q.source} />;
  return <TraceBody t={q.data} onOpenStep={onOpenStep} />;
}

export function TraceBody({ t, onOpenStep }: { t: StepTrace; onOpenStep: (step: number) => void }) {
  const root = t.spans[0];
  const total = Math.max(1, root?.duration ?? 1);
  const depthOf = (sp: TraceSpan): number => (sp.parent === undefined ? 0 : sp.parent === root?.id ? 1 : 2);
  // the turn, its step spans, and only this step's work under it
  const shown = t.spans.filter((sp) => depthOf(sp) < 2 || sp.parent === t.stepSpan);
  const errors = t.spans.filter((sp) => sp.status === 'error' && sp.parent !== undefined && sp.parent !== root?.id).length;
  // the turn and its steps drawn against the turn; the step's own work against the step, where milliseconds of a turn of seconds would not show
  const own = t.spans.find((sp) => sp.id === t.stepSpan);
  const place = (sp: TraceSpan) => (depthOf(sp) === 2 && own
    ? { x: ((sp.start - own.start) / Math.max(1, own.duration)) * 100, w: (sp.duration / Math.max(1, own.duration)) * 100 }
    : { x: (sp.start / total) * 100, w: (sp.duration / total) * 100 });
  return (
    <div className={s.trace}>
      <Text as="p" size="xs" tone="tertiary" tnum>
        turn {t.epoch} · {t.spans.length} spans · <Duration ms={total} size="xs" tone="tertiary" />{errors > 0 ? ` · ${errors} failed` : ''} · trace <Text size="xs" mono tone="tertiary">{t.traceId.slice(0, 8)}</Text>
      </Text>
      <ol className={s.spans} aria-label="Spans">
        {shown.map((sp) => {
          const depth = depthOf(sp);
          const mine = sp.id === t.stepSpan;
          const other = depth === 1 && !mine && sp.step !== undefined;
          return (
            <li key={sp.id} className={cn(s.span, mine && s.current)} data-depth={depth} data-span={sp.name} data-current={mine || undefined} data-status={sp.status}>
              <span className={s.spanName}>
                {other
                  ? <button type="button" className={s.spanStep} onClick={() => onOpenStep(sp.step!)}><Text size="xs" mono>{sp.name}</Text> <Text size="xs" tone="secondary">{sp.subject}</Text></button>
                  : <><Text size="xs" mono weight={mine ? 'medium' : 'normal'}>{sp.name}</Text>{sp.subject && <Text size="xs" tone="secondary">{sp.subject}</Text>}</>}
              </span>
              <span className={s.spanBar} aria-hidden="true">
                <svg viewBox="0 0 100 4" preserveAspectRatio="none" className={s.bar}>
                  <rect x={place(sp).x} y="0" width={Math.max(0.6, place(sp).w)} height="4" />
                </svg>
              </span>
              <span className={s.spanDur}><Duration ms={sp.duration} size="xs" tone={mine || depth === 2 ? 'primary' : 'secondary'} /></span>
              {sp.error && <span className={s.spanError}><Text size="xs" tone="bad">{sp.error}</Text></span>}
            </li>
          );
        })}
      </ol>
    </div>
  );
}

/* The verbs, on the step: one-choice, none mutating the session. */

const FORK_NOTE = 'A fork is taken where a write ends (a turn\'s last step, a held call); this step is inside one.';

function StepVerbButtons({ view, row }: { view: SessionLedgerView; row: LedgerStep }) {
  const { app, id } = view.head;
  return (
    <>
      {/* TODO: session.fork (POST /v1/apps/{app}/sessions/{id}/fork {at}) as the operator; evals' probe (POST /v1/apps/{app}/m/evals/probe); evals' cases (POST /v1/apps/{app}/m/evals/cases {origin: {session, at}}) */}
      <Button icon={GitFork} disabled={!row.forkPoint} onClick={() => would('session.fork', 'fork from here', { session: id, at: row.forkAt ?? row.pos })}>Fork from here</Button>
      <Button icon={TryChange} onClick={() => would('evals.probe', 'try a change here', { app, session: id, at: row.pos })}>Try a change…</Button>
      <Button icon={Keep} onClick={() => would('evals.cases.create', 'keep as case', { app, origin: { session: id, at: row.pos } })}>Keep as case…</Button>
    </>
  );
}

/** The step page's verbs: the same three as the drawer's foot, as the page's action bar. */
function StepVerbs({ view, row }: { view: SessionLedgerView; row: LedgerStep }) {
  return (
    <div className={s.verbs}>
      <ActionBar label="Step actions"><StepVerbButtons view={view} row={row} /></ActionBar>
      {!row.forkPoint && <Text as="p" size="xs" tone="tertiary">{FORK_NOTE}</Text>}
    </div>
  );
}
