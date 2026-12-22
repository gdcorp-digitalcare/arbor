/*
 * The app's Monitors (docs/2026-11-07-design-console-pages.md §3.7.5 "Monitors"): Watch,
 * Account. Question: what are we watching on live sessions, what is it
 * costing, and is anything not covered? It reads one view,
 * view/quality/monitors (docs/2026-11-08-design-console-views.md §4.1).
 *
 *   head        the eyebrow `App · Quality · Monitors`, the app's title row,
 *               the fact line. No action bar: a new monitor is four choices,
 *               past the one-choice rule, so it is the CLI's recipe below.
 *   above       the week's totals (spend on monitors with its change, grades
 *               taken, due now); the line the matrix depends on, `2 evals are
 *               run by no monitor`, each named and linked; then the plain
 *               paragraph (what a monitor is, why it samples, what clipped and
 *               due mean, that every judged grade is a model call).
 *   the list    the dominant: a row per monitor in the view's order (never by
 *               trouble): its name (to its page) and On or Off, the policy as
 *               one sentence under it; this week's graded of matched (the
 *               coverage, `143 of ~1,560`), clipped by the ceiling (with the
 *               days it happened, the hazard's ink while not zero), due now, the
 *               week's spend, the newest grade; the On/Off verb at the end. An
 *               off monitor greyed, shown.
 *   recipes     New monitor, the CLI's line.
 *
 * Departure from the brief: no "fired" column. A monitor fires nothing in the
 * model (docs/2026-11-08-design-eval-v2.md §3: it grades); the card's numbers are graded,
 * matched, clipped, due and spend, and the newest grade stands for "last
 * fired".
 *
 * Responsive (a container query on the page's root): 1440 every column; 1024
 * the newest grade goes; 768 due goes too, the policy wraps; 390 a monitor on
 * three lines (name and state; the policy; graded of matched, spend, the verb).
 */
import { Button, Label, Status, Text, Time, Title } from '../../..';
import { cn } from '../../../cn';
import { formatMoney, formatNum } from '../../../values/format';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { monitorsLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import { QUALITY_ROUTES, type MonitorRow, type MonitorsView } from '../../../data/qualityViews';
import { AppFacts, AppState, Explain, Fact, QualityHead, Recipes, RouteLink, Term, would } from './QualityCommon';
import { EXPLAIN, policyWords, recipes } from './words';
import s from './Quality.module.css';

export function AppMonitors({ name }: { name: string }) {
  const q = useView(['app.quality.monitors', name], monitorsLoaders(name));
  if (q.isPending) return <ViewLoading what="the monitors" />;
  if (q.isError) return <ViewFailed what="The app's monitors" error={q.error} source={q.source} />;
  return <AppMonitorsBody view={q.data} />;
}

/** The change of a sum against its prior span, in words: `up 35%`, `down 12%`, `new`. */
export function changeWords(now: number, prior: number): string {
  if (prior <= 0) return now > 0 ? 'new this week' : 'none either week';
  const d = Math.round(((now - prior) / prior) * 100);
  return d === 0 ? 'level with last week' : `${d > 0 ? 'up' : 'down'} ${Math.abs(d)}% on last week`;
}

/** The On/Off verb: what it would call. */
export function toggle(app: string, m: Pick<MonitorRow, 'name' | 'on'>) {
  // TODO: quality.monitor.on / .off (the evals module's routes)
  would(m.on ? QUALITY_ROUTES.monitorOff : QUALITY_ROUTES.monitorOn, m.on ? 'turn the monitor off' : 'turn the monitor on', { app, monitor: m.name });
}

export function AppMonitorsBody({ view }: { view: MonitorsView }) {
  const app = view.head.name;
  const on = view.monitors.filter((m) => m.on).length;
  const t = view.totals;
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.monitors"
        eyebrow="App · Quality · Monitors"
        title={app}
        marks={<AppState head={view.head} />}
        facts={(
          <>
            <AppFacts head={view.head} />
            <span><Fact>{view.monitors.length}</Fact> {view.monitors.length === 1 ? 'monitor' : 'monitors'}, <Fact>{on}</Fact> on</span>
          </>
        )}
      />
      <div className={s.totals} role="group" aria-label="This week">
        <div className={s.total}><Label>Spend this week</Label><Text size="xl" tnum>{formatMoney(t.spend)}</Text><Text size="xs" tone="tertiary">{t.prior !== undefined ? changeWords(t.spend, t.prior) : 'the last 7 days'}</Text></div>
        <div className={s.total}><Label>Grades taken</Label><Text size="xl" tnum>{formatNum(t.graded)}</Text><Text size="xs" tone="tertiary">this week, across monitors</Text></div>
        <div className={s.total}><Label>Due now</Label><Text size="xl" tnum>{formatNum(t.due)}</Text><Text size="xs" tone="tertiary">matched, waiting on a trigger</Text></div>
      </div>
      {view.unmonitored.length > 0 && (
        <Text as="p" size="sm" tone="warn">
          {view.unmonitored.length} {view.unmonitored.length === 1 ? 'eval is' : 'evals are'} run by no monitor that is on:{' '}
          {view.unmonitored.map((ev, i) => (
            <span key={ev}>{i > 0 && (i === view.unmonitored.length - 1 ? ' and ' : ', ')}<RouteLink to={routes.quality(app, `evals/${ev}`)}>{ev}</RouteLink></span>
          ))}
          . The Evals matrix shows {view.unmonitored.length === 1 ? 'it' : 'them'} as not run.
        </Text>
      )}
      <Explain>
        <Term term="Monitor">{EXPLAIN.monitor}</Term>
        <Term term="Sample and ceiling">{EXPLAIN.sample}</Term>
        <Term term="Clipped">{EXPLAIN.clipped}</Term>
        <Term term="Due">{EXPLAIN.due}</Term>
        <Term term="Spend">Every grade an eval with a judge takes is one model call, and its cost is counted here; checks are free.</Term>
      </Explain>
      <section className={s.block} aria-labelledby="monitors-list">
        <Title level="section" id="monitors-list">Monitors</Title>
        <div className={s.tableHost}>
          <table className={cn(s.table, s.monitors)} aria-labelledby="monitors-list">
            <thead>
              <tr>
                <th scope="col" className={s.cMonitorName}><Label>Monitor · policy</Label></th>
                <th scope="col" className={s.num}><Label>Graded of matched</Label></th>
                <th scope="col" className={s.num}><Label>Clipped</Label></th>
                <th scope="col" className={cn(s.num, s.cDue)}><Label>Due</Label></th>
                <th scope="col" className={s.num}><Label>Spend</Label></th>
                <th scope="col" className={cn(s.num, s.cLast)}><Label>Newest grade</Label></th>
                <th scope="col" className={s.cVerb}><span className={s.hidden}>On or off</span></th>
              </tr>
            </thead>
            <tbody>
              {view.monitors.map((m) => <MonitorLine key={m.name} app={app} m={m} asOf={view.asOf} />)}
            </tbody>
          </table>
        </div>
        <Text as="p" size="xs" tone="tertiary">This week’s numbers. Matched is the conversations the filter caught; graded is how many the sample and the ceiling let through.</Text>
      </section>
      <Recipes id="monitors-recipes" title="A new monitor" note="Four choices (which sessions, how many, which evals, when) make a form we do not build: the CLI's line, with the parts to fill in." lines={[{ what: 'Add a monitor', line: recipes.newMonitor(app) }]} />
    </div>
  );
}

function MonitorLine({ app, m, asOf }: { app: string; m: MonitorRow; asOf: string }) {
  const w = m.week;
  return (
    <tr className={s.monitorRow} data-off={!m.on || undefined}>
      <th scope="row" className={s.cMonitorName}>
        <span className={s.monitorName}>
          <a className={s.nameLink} href={href(routes.quality(app, `monitors/${m.name}`))}><Text weight="medium">{m.name}</Text></a>
          <Status tone={m.on ? 'live' : 'neutral'} size="sm">{m.on ? 'On' : 'Off'}</Status>
        </span>
        <span className={s.policy}><Text size="xs" tone="secondary">{policyWords(m)}</Text></span>
      </th>
      <td className={s.num}><Text size="sm" tnum>{formatNum(w.graded)}</Text> <Text size="xs" tone="tertiary" tnum>of ~{formatNum(w.matched)}</Text></td>
      <td className={s.num}>
        {w.clipped > 0
          ? m.clippedDays !== undefined
            ? <span title={`clipped on ${m.clippedDays} ${m.clippedDays === 1 ? 'day' : 'days'} this week`}><Text size="sm" tone="warn" tnum>{w.clipped}</Text> <Text size="xs" tone="tertiary" tnum>on {m.clippedDays} {m.clippedDays === 1 ? 'day' : 'days'}</Text></span>
            : <Text size="sm" tone="warn" tnum>{w.clipped}</Text>
          : <Text size="sm" tone="tertiary" tnum>0</Text>}
      </td>
      <td className={cn(s.num, s.cDue)}><Text size="sm" tone={w.due > 0 ? 'primary' : 'tertiary'} tnum>{w.due}</Text></td>
      <td className={s.num}>{w.spend > 0 ? <Text size="sm" tnum>{formatMoney(w.spend)}</Text> : <Text size="xs" tone="tertiary">free</Text>}</td>
      <td className={cn(s.num, s.cLast)}>{m.lastGraded ? <Time form="relative" at={m.lastGraded} now={asOf} size="xs" /> : <Text size="xs" tone="tertiary">never</Text>}</td>
      <td className={s.cVerb}>
        <Button size="sm" onClick={() => toggle(app, m)} aria-label={`${m.on ? 'Turn off' : 'Turn on'} ${m.name}`}>{m.on ? 'Turn off' : 'Turn on'}</Button>
      </td>
    </tr>
  );
}

