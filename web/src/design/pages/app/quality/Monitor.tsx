/*
 * The monitor (docs/2026-11-07-design-console-pages.md §3.7.5 "The monitor"): Watch, Account.
 * Question: is this monitor covering what it should, within what it may
 * spend, and what is waiting? It reads one view, view/quality/monitors/{id}
 * (docs/2026-11-08-design-console-views.md §4.1).
 *
 *   head        the eyebrow `App · Quality · Monitor`, its name and On or Off,
 *               the fact line (who turned it on or off and when, how many evals,
 *               the app), the policy as one sentence, then the action bar: the
 *               card's one verb, Turn off or Turn on.
 *   above       the policy broken into its four parts (which sessions · how
 *               many · which evals · when), each its value in words and why it
 *               matters in a line; per eval it runs, this week's mean and count
 *               against the eval's line, linking to the eval for the trend.
 *   the days    the dominant: by day over 7 or 30 days (a view switch), graded,
 *               clipped and due stacked, the day's matches under each bar, the
 *               spend by day as its own small chart under it (the card's spend
 *               line, kept off a second axis).
 *   below       the due list (session, eval, due when, the trigger's reason in
 *               words: `quiet since 15:24`), recent grades (each opening the
 *               session at the slice), and the CLI's recipe for every other
 *               change, the current values filled in.
 *
 * Responsive (a container query on the page's root): 1440 the four parts two
 * by two beside the per-eval means; 1024 the means under them; 768 the parts
 * one per row; 390 one column, the due list two lines a row.
 */
import { useState } from 'react';
import { Button, Label, Segmented, Status, Text, Time, Title } from '../../..';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { monitorLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import type { DueItem, MonitorView } from '../../../data/qualityViews';
import { DayBars } from './Charts';
import { toggle } from './Monitors';
import { AppFacts, Explain, Fact, GradesTable, MeanMark, QualityHead, Recipes, RouteLink, Term } from './QualityCommon';
import { EXPLAIN, durationWords, gradeText, filterWords, listWords, policyWords, recipes, sampleWords, triggerWords } from './words';
import s from './Quality.module.css';

export function AppMonitor({ name, id }: { name: string; id: string }) {
  const q = useView(['app.quality.monitor', name, id], monitorLoaders(name, id));
  if (q.isPending) return <ViewLoading what="the monitor" />;
  if (q.isError) return <ViewFailed what={`The monitor ${id}`} error={q.error} source={q.source} />;
  return <AppMonitorBody view={q.data} />;
}

/** A clock time in the operator's day: `15:24`. */
const clock = (at: string) => new Date(at).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });

/** Why a match waits, in words. */
export function dueWords(d: DueItem): string {
  switch (d.reason.kind) {
    case 'after': return `matched at ${clock(d.reason.since)}`;
    case 'quiet': return `quiet since ${clock(d.reason.since)}`;
    case 'at_close': return 'waits for the session to close';
  }
}

export function AppMonitorBody({ view }: { view: MonitorView }) {
  const m = view.monitor;
  const app = view.head.name;
  const [span, setSpan] = useState<'7' | '30'>('7');
  const days = span === '7' ? view.days.slice(-7) : view.days;
  const parts = [
    { name: 'Which sessions', value: filterWords(m.filter), why: 'Only conversations the filter catches can be graded; anything outside it is invisible to the evals below.' },
    { name: 'How many', value: sampleWords(m.sample), why: 'Grading every match would cost too much, so it grades a share; the ceiling caps an hour’s spend and cuts the busiest hours first.' },
    { name: 'Which evals', value: listWords(m.evals), why: 'Each eval it runs is a grade per match; an eval with a judge costs a model call each time.' },
    { name: 'When', value: triggerWords(m.trigger), why: m.trigger.kind === 'after' || m.trigger.kind === 'quiet' ? `Waiting ${durationWords(m.trigger.ms)} lets the conversation play out before it is judged; until then a match is due.` : m.trigger.kind === 'at_close' ? 'Grading at the end judges the whole conversation; one that never closes is never graded.' : 'Grading at once is fastest, but judges the moment before anything after it happened.' },
  ];
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.monitor"
        eyebrow="App · Quality · Monitor"
        title={m.name}
        marks={<Status tone={m.on ? 'live' : 'neutral'}>{m.on ? 'On' : 'Off'}</Status>}
        facts={(
          <>
            {m.toggled ? <span>turned {m.on ? 'on' : 'off'} by <Fact>{m.toggled.by}</Fact> <Time form="relative" at={m.toggled.at} now={view.asOf} size="sm" /></span> : <span>{m.on ? 'on' : 'off'}</span>}
            <span><Fact>{m.evals.length}</Fact> {m.evals.length === 1 ? 'eval' : 'evals'}</span>
            <span>app <RouteLink to={routes.quality(app, 'monitors')}>{app}</RouteLink></span>
            <AppFacts head={view.head} />
          </>
        )}
        actionsLabel="Monitor actions"
        actions={<Button onClick={() => toggle(app, m)}>{m.on ? 'Turn off' : 'Turn on'}</Button>}
      />
      <Text as="p" tone="secondary" size="md">It {policyWords(m)}.{!m.on && ' It is off: nothing it watches is being graded.'}</Text>
      <div className={s.monitorTop}>
        <section className={s.parts4} aria-labelledby="monitor-policy">
          <Title level="section" id="monitor-policy">The policy, in four parts</Title>
          <dl className={s.partList}>
            {parts.map((p) => (
              <div key={p.name} className={s.part}>
                <dt><Label>{p.name}</Label></dt>
                <dd>
                  <Text as="p" weight="medium">{p.value}</Text>
                  <Text as="p" size="xs" tone="tertiary">{p.why}</Text>
                </dd>
              </div>
            ))}
          </dl>
        </section>
        <aside className={s.numbers} aria-labelledby="monitor-evals">
          <Title level="section" id="monitor-evals">Its evals this week</Title>
          <ul className={s.perEval}>
            {view.perEval.map((e) => (
              <li key={e.eval} className={s.perEvalItem}>
                <RouteLink to={routes.quality(app, `evals/${e.eval}`)}>{e.eval}</RouteLink>
                {e.threshold !== undefined && e.readableN !== undefined
                  ? <MeanMark cell={e.cell} threshold={e.threshold} readableN={e.readableN} />
                  : <Text size="xs" tone="secondary" tnum>{e.cell ? `${gradeText(e.cell.mean)} · n=${e.cell.n}` : '—'}</Text>}
              </li>
            ))}
          </ul>
          <Text size="xs" tone="tertiary">From this monitor’s grades only; the eval’s page has them all, by revision and over time.</Text>
        </aside>
      </div>
      <section className={s.block} aria-labelledby="monitor-days">
        <div className={s.blockHead}>
          <Title level="section" id="monitor-days">What it did, by day</Title>
          <Segmented size="sm" label="Days" value={span} onChange={(v) => setSpan(v as '7' | '30')} options={[{ value: '7', label: '7 days' }, { value: '30', label: '30 days' }]} />
        </div>
        <Text as="p" size="sm" tone="secondary">Clipped is the first number to read after graded: a ceiling silently tilts the grades toward the quiet hours. {m.week.clipped > 0 ? `This week ${m.week.clipped} picked matches went ungraded${m.clippedDays !== undefined ? `, on ${m.clippedDays} ${m.clippedDays === 1 ? 'day' : 'days'}` : ''}.` : 'Nothing was clipped this week.'}</Text>
        <DayBars days={days} />
        {span === '30' && view.days.length < 30 && <Text as="p" size="xs" tone="tertiary">{view.days.length} days: the monitor is that old.</Text>}
      </section>
      <section className={s.block} aria-labelledby="monitor-due">
        <div className={s.blockHead}>
          <Title level="section" id="monitor-due">Due</Title>
          <Text size="xs" tone="tertiary" tnum>{view.due.length} waiting</Text>
        </div>
        <Explain label="Due"><Term term="Due">{EXPLAIN.due}</Term></Explain>
        {view.due.length === 0
          ? <Text as="p" tone="tertiary">{m.trigger.kind === 'on_match' ? 'Nothing waits: this monitor grades as soon as a match is made.' : 'Nothing waits on the trigger right now.'}</Text>
          : (
            <ul className={s.dueList}>
              {view.due.map((d) => (
                <li key={`${d.session.id}:${d.eval}`} className={s.dueItem}>
                  <a className={s.inlineLink} href={href(routes.session(app, d.session.id))}>{d.session.label}</a>
                  <Text size="sm" tone="secondary">{d.eval}</Text>
                  <Text size="xs" tone="tertiary">{dueWords(d)}</Text>
                  <span className={s.dueWhen}>{d.dueAt ? <Text size="xs" tnum>graded <Time form="relative" at={d.dueAt} now={view.asOf} size="xs" /></Text> : <Text size="xs" tone="tertiary">at close</Text>}</span>
                </li>
              ))}
            </ul>
          )}
      </section>
      <section className={s.block} aria-labelledby="monitor-grades">
        <div className={s.blockHead}>
          <Title level="section" id="monitor-grades">Recent grades</Title>
          <Text size="xs" tone="tertiary">newest first · a session opens at the slice in its Ledger</Text>
        </div>
        <GradesTable app={app} grades={view.recent} asOf={view.asOf} label={`${m.name}'s recent grades`} thresholdOf={(g) => view.perEval.find((e) => e.eval === g.eval)?.threshold} show={{ eval: true, revision: true }} />
      </section>
      <Recipes
        id="monitor-recipes"
        title="Changing the policy"
        note="Each part is one field, but together they are the edit form we do not build: the CLI's line, with the values it has now."
        lines={[{ what: 'Set the sample, the ceiling, the trigger and the evals', line: recipes.setMonitor(app, m) }]}
      />
    </div>
  );
}
