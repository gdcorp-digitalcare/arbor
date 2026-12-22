/*
 * The Activity page's table (Activity.tsx says the page): one table of acts, an
 * activity a section header row, every act a row with the same eight cells in
 * the same order (COLUMNS), a held call's callout and the activity's other
 * notes rows spanning the table, an act opened in place to its details.
 */
import { Fragment, useLayoutEffect, useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react';
import { ActorName, Duration, Icon, KindMark, Label, Markdown, Money, Status, Text, Time, type ActorKind } from '../..';
import { Alert, Held } from '../../icons';
import { cn } from '../../cn';
import { useQueryState } from '../../console/query';
import { href, routes } from '../../console/paths';
import { dayBreaks, formatDuration, formatMoney } from '../../values/format';
import type { Lane } from '../../values/ActorName';
import type { Act, ActClause, ActPart, Activity as ActivityItem, ActivityActor, SessionActivityView } from '../../data/activityViews';
import type { TableRow } from './ActivityDrawings';
import { actRowAttrs, parseOpenActs, refOf } from './ActivityKeys';
import {
  ACTIONS, OUTCOME, actIconKey, actOutcomeOf, actWords, actionOf, addresseeWords, clauseWords, firstStepOf, iconOf, personName, stepRangeOf, stepsWords,
  summaryOf, summaryWords, totalsWords, wokeWords,
} from './ActivityWords';
import { promptHead } from './HeldVerbs';
import s from './ActivityTable.module.css';

/** What every part of the page reads: the view, the session, the lanes, the switches, what is marked, how to open an act's drawer. */
export interface Ctx {
  view: SessionActivityView;
  app: string;
  session: string;
  lanes: Map<string, Lane>;
  mechanics: boolean;
  marked?: { activity: string; act?: string };
  byId: Map<string, ActivityItem>;
  onPeek: (activity: string, key: string) => void;
}

/** Each actor's lane, in the view's tree order: one of the kit's eight, cycled (as the Ledger's). */
export const lanesOf = (actors: readonly ActivityActor[]) => new Map(actors.map((a, i) => [a.id, ((i % 8) + 1) as Lane]));
export const kindOf = (k: string): ActorKind => (k === 'agent' || k === 'relay' || k === 'a2a' ? k : 'actor');

/** The table's columns, in their order: every act row has a cell of each, and an activity's header row too. */
export const COLUMNS = ['time', 'actor', 'action', 'summary', 'outcome', 'steps', 'cost', 'took'] as const;
type Column = (typeof COLUMNS)[number];
const HEAD: Record<Column, string> = { time: 'Time', actor: 'Actor', action: 'Action', summary: 'Summary', outcome: 'Outcome', steps: 'Steps', cost: 'Cost', took: 'Took' };
const NUMERIC = new Set<Column>(['steps', 'cost', 'took']);
const col = (c: Column) => cn(s.col, s[`c_${c}`], NUMERIC.has(c) && s.num);

/** How many columns show at the table's width (its stylesheet drops some), so a spanning row spans exactly those (the Ledger table's rule). */
function useShownColumns() {
  const head = useRef<HTMLTableRowElement>(null);
  const [n, setN] = useState<number>(COLUMNS.length);
  useLayoutEffect(() => {
    const el = head.current;
    if (!el) return;
    const read = () => {
      const shown = Array.from(el.children).filter((c) => getComputedStyle(c).display !== 'none').length;
      setN(shown > 0 ? shown : COLUMNS.length);
    };
    read();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return { head, n };
}

/** The instant a row's Time cell shows (a header's start, an act's moment); a row that has none (a callout, a note) is undated and breaks no day. */
const instantOf = (r: TableRow) => (r.k === 'head' ? r.a.startedAt : r.k === 'act' ? r.x.at : undefined);

/** The query key of the acts opened in place: `<activity>#<key>`, each part encoded, comma-separated (ActivityKeys.ts). */
export const ACTS = 'acts';

/** The acts opened in place, as the URL holds them (a set of `refOf` strings), and the toggle of one. */
function useOpenActs() {
  const q = useQueryState();
  const open = new Set(parseOpenActs(q.get(ACTS)).map((r) => refOf(r.activity, r.key)));
  const toggle = (activity: string, key: string) => {
    const ref = refOf(activity, key);
    const next = new Set(open);
    if (next.has(ref)) next.delete(ref); else next.add(ref);
    q.set({ [ACTS]: next.size > 0 ? [...next].join(',') : null }, { replace: true });
  };
  return { open, toggle };
}

export function ActsTable({ ctx, rows }: { ctx: Ctx; rows: readonly TableRow[] }) {
  const { head, n } = useShownColumns();
  const { open, toggle } = useOpenActs();
  if (rows.length === 0) return null;
  const days = dayBreaks(rows.map(instantOf), ctx.view.asOf);
  return (
    <div className={s.list}>
      <div className={s.frame}>
        <table className={s.table} aria-label="Acts">
          <thead>
            <tr ref={head}>
              {COLUMNS.map((c) => <th key={c} className={col(c)} scope="col"><Label>{HEAD[c]}</Label></th>)}
            </tr>
          </thead>
          <tbody>
            {rows.map((r, j) => (
              <Fragment key={`${r.k}:${r.a.id}:${r.k === 'act' ? r.x.key : j}`}>
                {days[j] && <tr className={s.dayRow} data-day={days[j]}><td colSpan={n}><Text size="xs" weight="medium" tone="secondary">{days[j]}</Text></td></tr>}
                <Row r={r} ctx={ctx} span={n} open={open} onToggle={toggle} />
              </Fragment>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function Row({ r, ctx, span, open, onToggle }: { r: TableRow; ctx: Ctx; span: number; open: Set<string>; onToggle: (activity: string, key: string) => void }) {
  switch (r.k) {
    case 'head': return <HeadRow a={r.a} depth={r.depth} ctx={ctx} />;
    case 'act': return <ActRows a={r.a} x={r.x} depth={r.depth} ctx={ctx} span={span} open={open.has(refOf(r.a.id, r.x.key))} onToggle={onToggle} />;
    default: return <NoteRow r={r} ctx={ctx} span={span} />;
  }
}

const Indent = ({ depth, children }: { depth: number; children: ReactNode }) => (
  <span className={s.indent} data-depth={Math.min(depth, 4) || undefined}>{children}</span>
);

/**
 * An activity's section header row: the same columns as its acts, its figures
 * in the table's own (when it began, the actor, `Activity 3`, what woke it and
 * the totals that have no column, its outcome, steps, cost and span), set off
 * by weight and the room above it. Its tokens are not in the table (the opened
 * act rows have each model call's).
 */
function HeadRow({ a, depth, ctx }: { a: ActivityItem; depth: number; ctx: Ctx }) {
  const actor = ctx.view.actors.find((x) => x.id === a.actor);
  const out = OUTCOME[a.outcome];
  const marked = ctx.marked?.activity === a.id && ctx.marked.act === undefined;
  const range = stepRangeOf(a);
  const woke = wokeWords(a, ctx.view);
  const summary = [woke ? woke.charAt(0).toUpperCase() + woke.slice(1) : '', totalsWords(a)].filter(Boolean).join(' · ');
  return (
    <tr className={s.headRow} data-activity={a.id} data-depth={depth || undefined} data-marked={marked || undefined} data-mechanical={a.mechanical || undefined}
      data-outcome={a.outcome} aria-label={`${a.name}, activity ${a.n}`}>
      <td className={col('time')}><Time at={a.startedAt} size="xs" tone="secondary" /></td>
      <td className={col('actor')}><Indent depth={depth}><ActorLink ctx={ctx} id={a.actor} name={a.name} size="xs" emphasis /></Indent></td>
      <td className={col('action')}>
        <span className={s.action}>
          <span className={s.mark}>{actor && <KindMark kind={kindOf(actor.kind)} />}</span>
          <span className={s.phrase}>Activity {a.n}</span>
        </span>
      </td>
      <td className={col('summary')} title={summary}>
        <span className={s.headSummary}>
          {/* where the actor column is gone (under 600) the header names its actor in its summary; where the action's phrase is (390), its activity too */}
          <span className={s.narrowWho}><ActorLink ctx={ctx} id={a.actor} name={a.name} size="xs" emphasis /> · </span>
          <span className={s.narrowN}>Activity {a.n} · </span>
          {summary}
        </span>
      </td>
      <td className={col('outcome')}><span title={out.term ?? out.word}><Status tone={out.tone} size="sm" pulse={a.outcome === 'running'}><span className={s.word}>{out.word}</span></Status></span></td>
      <td className={col('steps')}>
        {range && (
          <a className={s.stepLink} href={href(routes.ledgerAt(ctx.app, ctx.session, range.from))} aria-label={stepsWords([range])} title={`This activity in the Ledger: ${stepsWords([range])}`}>
            {range.from === range.to ? range.from : `${range.from}–${range.to}`}
          </a>
        )}
      </td>
      <td className={col('cost')}>{a.cost > 0 && <Money micros={a.cost} size="xs" />}</td>
      <td className={col('took')}>{a.durationMs !== undefined && a.durationMs > 0 && <Duration ms={a.durationMs} size="xs" tone="secondary" />}</td>
    </tr>
  );
}

/** The steps cell: the first run (`12`, `6–7`), `, …` after it where there are more; the link's name and title say them all (`steps 6–7, 11`). */
const runsShort = (x: Act) => {
  const [r, ...more] = [...x.steps].sort((p, q) => p.from - q.from);
  if (!r) return '';
  return `${r.from === r.to ? r.from : `${r.from}–${r.to}`}${more.length > 0 ? ', …' : ''}`;
};

/** An act's row (the eight cells, the action the button that opens it), and its opened row under it while it is open. */
function ActRows({ a, x, depth, ctx, span, open, onToggle }: {
  a: ActivityItem; x: Act; depth: number; ctx: Ctx; span: number; open: boolean; onToggle: (activity: string, key: string) => void;
}) {
  const key = refOf(a.id, x.key);
  const first = firstStepOf(x);
  const marked = ctx.marked?.activity === a.id && ctx.marked.act === x.key;
  const lane = ctx.lanes.get(a.actor);
  const action = ACTIONS[actionOf(x)];
  const sum = summaryOf(x, ctx.mechanics);
  const out = actOutcomeOf(x);
  const words = actWords(x, ctx.mechanics);
  const detailId = `act-${key}`;
  const onRow = (e: MouseEvent) => { if (!(e.target as HTMLElement).closest('a, button')) onToggle(a.id, x.key); };
  const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape' && open) { e.preventDefault(); onToggle(a.id, x.key); } };
  return (
    <>
      <tr className={s.row} {...actRowAttrs(a.id, x.key)} data-kind={x.kind} data-open={open || undefined} data-marked={marked || undefined}
        data-mechanical={x.mechanical || x.lead.mechanical || undefined} data-copy={x.copy ? x.copy.kind : undefined} data-needs={x.needs ? x.needs.kind : undefined}
        aria-label={words} onClick={onRow} onKeyDown={onKey}>
        <td className={col('time')}><Time at={x.at} size="xs" /></td>
        <td className={col('actor')}><Indent depth={depth}><ActorName name={a.name} {...(lane ? { lane } : {})} size="xs" /></Indent></td>
        <td className={col('action')}>
          <button type="button" className={s.action} aria-expanded={open} aria-controls={open ? detailId : undefined} onClick={() => onToggle(a.id, x.key)} title={words}>
            <span className={s.mark} data-act={actIconKey(x)} data-tone={x.lead.tone}><Icon icon={iconOf(actIconKey(x))} size="sm" /></span>
            <span className={s.phrase}>{action}</span>
          </button>
        </td>
        <td className={col('summary')} title={summaryWords(x, ctx.mechanics)}>
          <span className={s.summary}>
            <Parts parts={sum.lead} ctx={ctx} />
            {sum.rest.map((c, j) => <span key={j} className={s.restBit} data-tone={c.tone}>{clauseWords(c)}</span>)}
          </span>
        </td>
        <td className={col('outcome')}>{out && <span title={out.word}><Status tone={out.tone} size="sm"><span className={s.word}>{out.word}</span></Status></span>}</td>
        <td className={col('steps')}>
          {first !== undefined && <a className={s.stepLink} href={href(routes.ledgerAt(ctx.app, ctx.session, first))} aria-label={stepsWords(x.steps)} title={`This act in the Ledger: ${stepsWords(x.steps)}`}>{runsShort(x)}</a>}
        </td>
        <td className={col('cost')}>{x.cost !== undefined && x.cost > 0 && <Money micros={x.cost} size="xs" />}</td>
        {/* a held call's wait is the node's own rest clause (`Approved by ops after 3m12s`): not said twice */}
        <td className={col('took')}>{x.durationMs !== undefined && x.durationMs > 0 && x.kind !== 'asked_person' && <Duration ms={x.durationMs} size="xs" tone="tertiary" />}</td>
      </tr>
      {open && (
        <tr className={s.detailRow} id={detailId} data-detail={x.key}>
          <td colSpan={span}><Indent depth={depth}><ActDetail a={a} x={x} ctx={ctx} /></Indent></td>
        </tr>
      )}
    </>
  );
}

/** An act opened in place: its sentence whole, the model and its figures in full, its output and its whole text, its ways on. */
function ActDetail({ a, x, ctx }: { a: ActivityItem; x: Act; ctx: Ctx }) {
  const first = firstStepOf(x);
  const peekable = x.kind === 'said' || (x.tool !== undefined && x.steps.length > 0);
  const quote = x.lead.parts.find((y) => y.k === 'quote');
  const longer = x.text !== undefined && x.text.length > 0 && (x.kind === 'replied' || x.kind === 'noted' || x.kind === 'said') && (quote === undefined || quote.v !== x.text);
  const n = (v: number) => v.toLocaleString('en-US');
  const facts: ReactNode[] = [];
  if (x.kind === 'said' && x.model) facts.push(<span className={s.model}>{x.model}{x.provider ? ` · ${x.provider}` : ''}</span>);
  if (x.kind === 'said' && x.tokensIn !== undefined) facts.push(`${n(x.tokensIn)} tokens in${x.tokensCached ? ` (${n(x.tokensCached)} cached)` : ''}, ${n(x.tokensOut ?? 0)} out`);
  if (x.cost !== undefined && x.cost > 0) facts.push(formatMoney(x.cost));
  if (x.durationMs !== undefined && x.durationMs > 0 && x.kind !== 'asked_person') facts.push(`took ${formatDuration(x.durationMs)}`);
  const rest = x.rest.filter((c) => ctx.mechanics || !c.mechanical);
  return (
    <div className={s.detail}>
      <div className={s.whole}>
        <p className={s.sentence}><Clause c={x.lead} ctx={ctx} /></p>
        {rest.map((c, j) => <p key={j} className={cn(s.sentence, s.rest)}><Clause c={c} ctx={ctx} /></p>)}
      </div>
      {facts.length > 0 && (
        <p className={s.facts}>{facts.map((f, j) => <span key={j} className={s.fact}><Text size="xs" tone="tertiary" tnum>{f}</Text></span>)}</p>
      )}
      {x.output && x.output.length > 0 && (
        <div className={s.outputWrap}>
          <pre className={s.output} aria-label="Output">{x.output.join('\n')}</pre>
          {x.outputMore ? <Text size="xs" tone="tertiary">{x.outputMore} more {x.outputMore === 1 ? 'line' : 'lines'}{first !== undefined ? ' in the Ledger' : ''}</Text> : null}
        </div>
      )}
      {longer && (
        <div className={s.wholeText} aria-label={x.kind === 'replied' ? 'The whole reply' : 'The whole text'}>
          {x.kind === 'noted' ? <pre className={s.plain}>{x.text}</pre> : <Markdown source={x.text!} from={5} />}
          {x.textCut && <Text as="p" size="xs" tone="tertiary">Cut at 64 KiB: the whole is in the Ledger.</Text>}
        </div>
      )}
      <nav className={s.ways} aria-label="This act's pages">
        {first !== undefined && <a className={s.way} href={href(routes.ledgerAt(ctx.app, ctx.session, first))}>{stepsWords(x.steps)} in the Ledger</a>}
        {peekable && <button type="button" className={s.way} aria-haspopup="dialog" onClick={() => ctx.onPeek(a.id, x.key)}>The request and the response</button>}
        {x.grade && <a className={s.way} href={href(routes.sessionGrade(ctx.app, ctx.session, x.grade.id))} title="The grade on the session's Quality page">the grade</a>}
        <a className={s.way} href={href(routes.activity(ctx.app, ctx.session, { activity: a.id, act: x.key }))}>A link to this act</a>
      </nav>
    </div>
  );
}

/** A row spanning the table: a held call's callout, why it failed, a timer's start, a quiet run, who it still waits on, a child not loaded. */
function NoteRow({ r, ctx, span }: { r: Exclude<TableRow, { k: 'head' | 'act' }>; ctx: Ctx; span: number }) {
  let body: ReactNode;
  switch (r.k) {
    case 'need': body = <NeedBlock a={{ ...r.a, needs: r.need }} ctx={ctx} />; break;
    case 'failure': body = <FailureBlock a={r.a} />; break;
    case 'follows': body = <Follows a={r.a} ctx={ctx} />; break;
    case 'quiet': body = (
      <p className={cn(s.line, s.quiet)} data-quiet={r.q.kind}>
        <Clause c={r.q.lead} ctx={ctx} />
        <a className={s.stepLink} href={href(routes.ledgerAt(ctx.app, ctx.session, r.q.steps.from))}>{stepsWords([r.q.steps])}</a>
      </p>
    ); break;
    case 'expecting': body = (
      <p className={s.line}>
        <Text size="xs" tone="tertiary">Still waiting on </Text>
        {r.a.expecting!.map((e, i) => <span key={e.actor}>{i > 0 && <Text size="xs" tone="tertiary">, </Text>}<ActorLink ctx={ctx} id={e.actor} name={e.name} size="xs" /></span>)}
      </p>
    ); break;
    case 'missing': body = (
      <Text as="p" size="xs" tone="tertiary">
        Its activity is not on the loaded pages: <a className={s.quietLink} href={href(routes.activity(ctx.app, ctx.session, { activity: r.x.activity! }))}>read it</a>
      </Text>
    ); break;
  }
  return (
    <tr className={s.noteRow} data-note={r.k}>
      <td colSpan={span}><Indent depth={r.depth}>{body}</Indent></td>
    </tr>
  );
}

/** A timer's activity: the activity, and the step, that set the timer. */
function Follows({ a, ctx }: { a: ActivityItem; ctx: Ctx }) {
  const f = a.follows!;
  const by = ctx.byId.get(f.activity);
  return (
    <p className={s.line}>
      <Text size="xs" tone="tertiary">Began on the timer set at </Text>
      <a className={s.stepLink} href={href(routes.ledgerAt(ctx.app, ctx.session, f.step))}>step {f.step}</a>
      <Text size="xs" tone="tertiary"> in </Text>
      <a className={s.quietLink} href={href(routes.activity(ctx.app, ctx.session, { activity: f.activity }))}>{by ? `${by.name}'s activity ${by.n}` : 'an earlier activity'}</a>
    </p>
  );
}

/**
 * What waits on a person: the attention block (the hazard's edge on the soft
 * paper, as the Overview's Needs me). Why, as the node serves it: the app's
 * reason quoted, or the node's own words for the declared hold; then who may
 * answer, since when, and where to answer it.
 */
function NeedBlock({ a, ctx }: { a: ActivityItem; ctx: Ctx }) {
  const n = a.needs!;
  return (
    <section className={s.attention} aria-label="Needs a person">
      <span className={s.attIcon}><Icon icon={Held} size="md" /></span>
      <div className={s.attText}>
        <Text weight="medium" {...(n.promptBy === 'app' ? { title: 'The app\'s reason' } : {})}>{n.promptBy === 'app' ? `“${promptHead(n.prompt)}”` : promptHead(n.prompt)}</Text>
        <span className={s.line}>
          <Text size="xs" tone="secondary">Who may answer: {addresseeWords(n.to, ctx.view.people)}</Text>
          {n.since && <Text size="xs" tone="tertiary"> · since <Time form="relative" at={n.since} now={ctx.view.asOf} size="xs" /></Text>}
          <Text size="xs" tone="tertiary"> · </Text>
          <a className={s.quietLink} href={href(routes.session(ctx.app, ctx.session))}>Answer it on the Overview</a>
        </span>
      </div>
    </section>
  );
}

function FailureBlock({ a }: { a: ActivityItem }) {
  const f = a.failure!;
  const tries = f.retrying ? `retrying${f.attempt ? `, attempt ${f.attempt}` : ''}` : f.attempt ? `after ${f.attempt} attempts` : undefined;
  return (
    <section className={cn(s.attention, s.failure)} aria-label="Failure">
      <span className={s.attIcon}><Icon icon={Alert} size="md" /></span>
      <div className={s.attText}>
        <Text weight="medium" tone="bad">Failed: {f.reason}</Text>
        <Text size="xs" tone="tertiary"><Text size="xs" tone="tertiary" mono>{f.code}</Text>{tries ? ` · ${tries}` : ''}</Text>
      </div>
    </section>
  );
}

/** A clause whole, as the node wrote it: its verb, then its parts. */
function Clause({ c, ctx }: { c: ActClause; ctx: Ctx }) {
  const gap = c.verb && c.parts.length > 0 && !/^[(:,’']|^ /.test(c.parts[0]!.v) ? ' ' : '';
  return (
    <span className={s.clause} data-tone={c.tone} data-mechanical={c.mechanical || undefined}>
      {c.verb && <span className={s.verb}>{c.verb}</span>}
      {gap}
      <Parts parts={c.parts} ctx={ctx} />
    </span>
  );
}

function Parts({ parts, ctx }: { parts: ActPart[]; ctx: Ctx }) {
  return (
    <>
      {parts.map((p, i) => {
        switch (p.k) {
          case 'actor': return <ActorLink key={i} ctx={ctx} id={p.id} name={p.v} size="xs" />;
          case 'person': {
            const who = ctx.view.people.find((x) => x.id === p.id);
            return <span key={i} className={s.person} title={who ? `${personName(who)}: ${who.role}, ${who.audience}` : p.v}>{p.v}</span>;
          }
          case 'tool': return <span key={i} className={s.tool}>{p.v}</span>;
          case 'code': return <span key={i} className={s.code}>{p.v}</span>;
          case 'quote': return <span key={i} className={s.quote}>“{p.v}”</span>;
          default: return <span key={i}>{p.v}</span>;
        }
      })}
    </>
  );
}

/** An actor named in a sentence: a link to its page, its lane's dot. */
export function ActorLink({ ctx, id, name, size = 'sm', emphasis }: { ctx: Ctx; id?: string; name: string; size?: 'xs' | 'sm'; emphasis?: boolean }) {
  const lane = id ? ctx.lanes.get(id) : undefined;
  return (
    <a className={s.actorLink} href={href(routes.actor(ctx.app, ctx.session, name))}>
      <ActorName name={name} {...(lane ? { lane } : {})} size={size} {...(emphasis ? { emphasis } : {})} />
    </a>
  );
}
