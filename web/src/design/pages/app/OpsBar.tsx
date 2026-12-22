/*
 * The operations bar: one thin row that sums up how the app is running, the whole of it a link to the Operations page.
 * The Overview draws it flush under its introduction band; the app level's shell (console/Console.tsx) draws it, thinner,
 * above every other app page except Operations itself. Its segments, from the start:
 *
 *   needs you   how many items wait on the reader and the oldest named (in the hazard's ink), else "Nothing needs you"
 *   spend       spend today and its hours as a small bar graph, the hour now in the accent
 *   sessions    live now and opened today
 *   steps       steps today, steps per second and the error rate of turns
 *   Operations  the way to the page
 *
 * Only spend has a graph: the view serves a series of spend by the hour and none for sessions or steps, so those are
 * figures alone. All of it reads the app's view/overview, the one the shell already holds.
 *
 * Responsive (its own container, the bar's width, since the shell draws it outside the page):
 *   1440, 1024  one line
 *   768         the segments wrap to two lines at most, needs you on the first alone
 *   390         needs you and spend, and the link; sessions and steps drop out
 */
import { useId } from 'react';
import { Label, Text } from '../..';
import { formatMoney, formatNum, formatPercent, formatRelative, sessionName } from '../../values/format';
import { waitingOn } from '../../data/views';
import type { AppOverviewView } from '../../data/appViews';
import { href, routes } from '../../console/paths';
import { KIND, sinceOf } from './Operations';
import s from './OpsBar.module.css';

/** The hours as a sparkline: the bars of Operations' Hours, small, the hour now in the accent. */
function Spark({ hourly }: { hourly: readonly number[] }) {
  const peak = Math.max(...hourly, 1);
  const now = hourly.length - 1;
  const id = useId();
  return (
    <svg className={s.spark} viewBox="0 0 240 48" preserveAspectRatio="none" role="img" aria-labelledby={id}>
      <title id={id}>spend by the hour today</title>
      {hourly.map((v, i) => {
        const h = Math.max(0.5, (v / peak) * 46);
        return <rect key={i} x={i * 10 + 1.5} y={48 - h} width={7} height={h} data-now={i === now || undefined} />;
      })}
    </svg>
  );
}

export function OpsBar({ view, thin }: { view: AppOverviewView; thin?: boolean }) {
  const waiting = waitingOn(view.needsMe);
  const oldest = waiting[0];
  const turns = view.turnsToday;
  return (
    <div className={s.host}>
      <a className={thin ? s.barThin : s.bar} href={href(routes.appPage(view.head.name, 'operations'))} aria-label="Operations">
        <span className={s.seg}>
          {oldest ? (
            <>
              <Text size="sm" weight="medium" tone="warn" tnum>{waiting.length} {waiting.length === 1 ? 'needs' : 'need'} you</Text>
              <span className={s.oldest}><Text size="xs" tone="tertiary" truncate>oldest: {KIND[oldest.kind].word.toLowerCase()} in {sessionName(oldest.session)}, {formatRelative(new Date(sinceOf(oldest)), new Date(view.asOf))}</Text></span>
            </>
          ) : <Text size="sm" tone="tertiary">Nothing needs you</Text>}
        </span>
        <span className={s.seg}>
          <Label>Spend today</Label>
          <Text size="sm" weight="medium" tnum>{formatMoney(view.spendToday.spent)}</Text>
          <Spark hourly={view.spendToday.hourly} />
        </span>
        <span className={s.segWide}>
          <Label>Sessions</Label>
          <Text size="sm" tnum><b>{view.sessions.count}</b> live · {view.sessions.openedToday} opened today</Text>
        </span>
        <span className={s.segWide}>
          <Label>Steps</Label>
          <Text size="sm" tnum><b>{formatNum(view.steps.today)}</b> today · {view.steps.perSecond.toFixed(1)}/s · {turns.turns > 0 ? formatPercent(turns.failed / turns.turns) : '—'} errors</Text>
        </span>
        <span className={s.go}><Text size="sm" tone="accent">Operations →</Text></span>
      </a>
    </div>
  );
}
