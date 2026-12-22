/*
 * What the two Spend pages share (docs/2026-11-07-design-console-pages.md §3.3 and §3.7.6: "the
 * same instrument"): the window's words, a change in words, the totals strip's
 * card, the spend-over-time chart, a share bar and a sparkline.
 *
 * The chart (the dataviz method, the kit's roles as its palette): one 2px line
 * per series in its lane (--lane-N, the identity an actor already wears in the
 * kit; the folded rest in the muted ink), the prior span's line ghosted behind
 * it, thin and dashed in the same lane, so a rise is seen, not computed. One
 * axis, money, from zero, three recessive rules; time along the bottom. A
 * legend always (two or more series), each entry naming the series, its total
 * and its change, and, while five or fewer, the names direct at the lines' ends
 * too, so identity is never colour alone (the lanes are muted by design and do
 * not clear the method's chroma floor; the labels, the legend and the table
 * below are the secondary encoding). The last bucket is still filling: its
 * point is hollow. Hover, or the arrow keys on the focused chart, moves a
 * crosshair over a bucket and the readout above names each series' money there
 * against the prior span's; Escape clears it. The plot is drawn at its
 * measured width (a ResizeObserver), so its text and strokes keep their size.
 */
import { useCallback, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react';
import { Label, Text } from '../..';
import { cn } from '../../cn';
import { formatMoney } from '../../values/format';
import type { SpendChart as Chart, SpendSeries, SpendWindow, WindowTotal } from '../../data/spendViews';
import s from './Spend.module.css';

/** The windows as the cards write them (docs/2026-11-07-design-console-pages.md §3.3). */
export const WINDOW_WORD: Record<SpendWindow, string> = { '24h': '1 d', '72h': '72 h', '7d': '7 d', '14d': '14 d', '1m': '1 m' };

/** The window's prior span in words, for a change's foot: `the 7 d before`. */
export const priorWords = (w: SpendWindow) => `the ${WINDOW_WORD[w]} before`;

/** A change past this is an anomaly the strip marks (the card: "a window whose change is large"). */
export const ALARM = 0.5;

/** A change in words: `+12.3%`, `−4.1%`, `no change`, `new` (nothing before). */
export function changeWords(value: number, prior: number): string {
  if (prior <= 0) return value > 0 ? 'new' : 'no change';
  const f = (value - prior) / prior;
  if (Math.abs(f) < 0.0005) return 'no change';
  return `${f > 0 ? '+' : '−'}${(Math.abs(f) * 100).toFixed(1)}%`;
}

/** Whether a change is large enough to mark. */
export const alarming = (value: number, prior: number) => prior > 0 && (value - prior) / prior > ALARM;

/** A change, in the muted ink; past ALARM in the hazard's. */
export function Change({ value, prior, size = 'xs' }: { value: number; prior: number; size?: 'xs' | 'sm' }) {
  return <Text size={size} tone={alarming(value, prior) ? 'warn' : 'tertiary'} weight={alarming(value, prior) ? 'medium' : 'normal'} tnum>{changeWords(value, prior)}</Text>;
}

/**
 * A bucket's start as the axis writes it (a day's buckets their date; shorter
 * ones their time, midnight as the date) and as the readout does (the date and
 * the time).
 */
export function bucketWords(start: number, bucketMs: number, readout = false): string {
  const d = new Date(start);
  const time = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  const day = d.toLocaleDateString('en-US', { month: 'short', day: 'numeric' });
  if (bucketMs >= 86_400_000) return day;
  if (readout) return `${day} ${time}`;
  return time === '00:00' ? day : time;
}

const total = (xs: readonly number[]) => xs.reduce((a, b) => a + b, 0);

/** A round top for the money axis: the first of 1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8 times a power of ten at or over the peak. */
export function niceMax(v: number): number {
  if (v <= 0) return 1;
  const p = 10 ** Math.floor(Math.log10(v));
  for (const m of [1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10]) if (m * p >= v) return m * p;
  return 10 * p;
}

/** The canvas's width, as a ResizeObserver reads it (none: the fallback). */
function useWidth(fallback: number) {
  const [w, setW] = useState(0);
  const ro = useRef<ResizeObserver | null>(null);
  const ref = useCallback((el: HTMLDivElement | null) => {
    ro.current?.disconnect();
    ro.current = null;
    if (!el || typeof ResizeObserver === 'undefined') return;
    ro.current = new ResizeObserver(([entry]) => {
      const r = entry?.contentRect;
      if (r) setW((cur) => (cur === Math.round(r.width) ? cur : Math.round(r.width)));
    });
    ro.current.observe(el);
  }, []);
  return { ref, width: w > 0 ? w : fallback };
}

export interface SpendChartProps {
  chart: Chart;
  window: SpendWindow;
  /** What the chart draws, for its accessible name: `spend by app`. */
  label: string;
  /** A series' name as a link (the environment's apps, to their Spend); none: plain. */
  linkFor?: (key: string) => string | undefined;
}

/**
 * Up to this many lines are named at their ends too. The method's four, and a
 * fifth: the fold keeps a fifth line rather than fold one alone (an app's five
 * actors), and the lanes need the name beside the line more than the method's
 * own palette would.
 */
const DIRECT = 5;

/** Where the direct labels go: at least this far apart, in px. */
const LABEL_GAP = 16;

export function SpendChart({ chart, window, label, linkFor }: SpendChartProps) {
  const { ref, width } = useWidth(960);
  const [at, setAt] = useState<number | undefined>(undefined);
  const series = chart.series;
  const n = series[0]?.buckets.length ?? 0;
  const direct = series.length <= DIRECT;
  const height = width < 600 ? 220 : 280;
  const m = { left: 56, right: direct ? 132 : 12, top: 12, bottom: 28 };
  const plotW = Math.max(40, width - m.left - m.right);
  const plotH = height - m.top - m.bottom;
  const start = Date.parse(chart.start);
  const top = niceMax(Math.max(1, ...series.flatMap((x) => [...x.buckets, ...x.prior])));
  const x = (i: number) => m.left + ((i + 0.5) * plotW) / Math.max(1, n);
  const y = (v: number) => m.top + plotH - (v / top) * plotH;
  const path = (vs: readonly number[]) => vs.map((v, i) => `${i === 0 ? 'M' : 'L'}${x(i).toFixed(1)},${y(v).toFixed(1)}`).join('');
  const ticks = Math.max(1, Math.ceil(n / (width < 600 ? 4 : 6)));

  // the direct labels at the lines' ends, nudged apart, kept in the plot's height
  const labels = direct ? endLabels(series.map((x0) => ({ key: x0.key, at: y(x0.buckets[n - 1] ?? 0) })), m.top + plotH) : [];

  const pick = (e: PointerEvent<SVGRectElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    const i = Math.floor(((e.clientX - r.left) / Math.max(1, r.width)) * n);
    setAt(Math.min(n - 1, Math.max(0, i)));
  };
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault();
      const step = e.key === 'ArrowRight' ? 1 : -1;
      setAt((cur) => Math.min(n - 1, Math.max(0, cur === undefined ? (step > 0 ? 0 : n - 1) : cur + step)));
    } else if (e.key === 'Escape') setAt(undefined);
  };

  const name = (x0: SpendSeries): ReactNode => {
    const to = linkFor?.(x0.key);
    // the name in the text's ink, never the series' (the swatch carries identity); a link underlines on hover
    return to ? <a className={s.inkLink} href={to}>{x0.label}</a> : <Text size="sm" weight="medium">{x0.label}</Text>;
  };

  return (
    <figure className={s.chartBlock} aria-label={`${label} over the last ${WINDOW_WORD[window]}`}>
      <ul className={s.legend} aria-label="Legend">
        {series.map((x0) => (
          <li key={x0.key} className={s.legendItem}>
            <svg className={s.swatch} viewBox="0 0 16 8" aria-hidden="true"><line x1="0" x2="16" y1="4" y2="4" className={s.line} data-lane={x0.lane ?? 'rest'} /></svg>
            {name(x0)}
            <Text size="sm" tnum>{formatMoney(total(x0.buckets))}</Text>
            <Change value={total(x0.buckets)} prior={total(x0.prior)} />
          </li>
        ))}
        <li className={s.legendItem} data-ghost>
          <svg className={s.swatch} viewBox="0 0 16 8" aria-hidden="true"><line x1="0" x2="16" y1="4" y2="4" className={s.ghost} data-lane="rest" /></svg>
          <Text size="xs" tone="tertiary">{priorWords(window)}</Text>
        </li>
      </ul>
      <div className={s.readout} aria-live="polite">
        {at === undefined
          ? <Text size="xs" tone="tertiary">{n} {bucketNoun(chart.bucketMs)} · hover or use the arrow keys for a {bucketNoun(chart.bucketMs, 1)}'s money</Text>
          : (
            <>
              <Text size="xs" weight="medium" tnum>{bucketWords(start + at * chart.bucketMs, chart.bucketMs, true)}{at === n - 1 ? ' (filling)' : ''}</Text>
              {series.map((x0) => (
                <span key={x0.key} className={s.readoutItem}>
                  <svg className={s.dot} viewBox="0 0 8 8" aria-hidden="true"><circle cx="4" cy="4" r="3" className={s.mark} data-lane={x0.lane ?? 'rest'} /></svg>
                  <Text size="xs">{x0.label}</Text>
                  <Text size="xs" tnum>{formatMoney(x0.buckets[at] ?? 0)}</Text>
                  <Text size="xs" tone="tertiary" tnum>was {formatMoney(x0.prior[at] ?? 0)}</Text>
                </span>
              ))}
            </>
          )}
      </div>
      <div ref={ref} className={s.canvas} tabIndex={0} role="group" aria-label={`${label}: the chart; arrow keys move through the ${bucketNoun(chart.bucketMs)}`} onKeyDown={key} onBlur={() => setAt(undefined)}>
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`${label}, ${series.length} ${series.length === 1 ? 'line' : 'lines'}, ${n} ${bucketNoun(chart.bucketMs)}, the ${WINDOW_WORD[window]} before ghosted`}>
          {[0, 0.5, 1].map((f) => (
            <g key={f}>
              <line className={f === 0 ? s.base : s.rule} x1={m.left} x2={m.left + plotW} y1={y(top * f)} y2={y(top * f)} />
              <text className={s.axisText} x={m.left - 8} y={y(top * f)} dy="0.32em" textAnchor="end">{formatMoney(top * f)}</text>
            </g>
          ))}
          {Array.from({ length: n }, (_, i) => i).filter((i) => i % ticks === 0).map((i) => (
            <text key={i} className={s.axisText} x={x(i)} y={height - 8} textAnchor="middle">{bucketWords(start + i * chart.bucketMs, chart.bucketMs)}</text>
          ))}
          {series.map((x0) => <path key={`p-${x0.key}`} className={s.ghost} data-lane={x0.lane ?? 'rest'} d={path(x0.prior)} />)}
          {series.map((x0) => <path key={`c-${x0.key}`} className={s.line} data-lane={x0.lane ?? 'rest'} d={path(x0.buckets)} />)}
          {series.map((x0) => (
            <circle key={`f-${x0.key}`} className={s.filling} data-lane={x0.lane ?? 'rest'} cx={x(n - 1)} cy={y(x0.buckets[n - 1] ?? 0)} r={4} />
          ))}
          {labels.map((l) => {
            const x0 = series.find((q) => q.key === l.key)!;
            return <text key={`l-${l.key}`} className={s.endLabel} x={x(n - 1) + 10} y={l.at} dy="0.32em">{x0.label}</text>;
          })}
          {at !== undefined && (
            <g>
              <line className={s.cross} x1={x(at)} x2={x(at)} y1={m.top} y2={m.top + plotH} />
              {series.map((x0) => <circle key={`h-${x0.key}`} className={s.mark} data-lane={x0.lane ?? 'rest'} cx={x(at)} cy={y(x0.buckets[at] ?? 0)} r={4} />)}
            </g>
          )}
          <rect className={s.hit} x={m.left} y={m.top} width={plotW} height={plotH} onPointerMove={pick} onPointerLeave={() => setAt(undefined)} />
        </svg>
      </div>
    </figure>
  );
}

/** The direct labels' heights: in the lines' order top to bottom, at least LABEL_GAP apart, none below the plot's foot. */
export function endLabels(ends: { key: string; at: number }[], foot: number): { key: string; at: number }[] {
  const out = [...ends].sort((a, b) => a.at - b.at).map((e) => ({ ...e }));
  for (let i = 1; i < out.length; i++) out[i]!.at = Math.max(out[i]!.at, out[i - 1]!.at + LABEL_GAP);
  const over = (out.at(-1)?.at ?? 0) - foot;
  if (over > 0) for (const e of out) e.at -= over;
  return out;
}

/** The bucket's noun, plural unless one: hours, 3-hour spans, days. */
function bucketNoun(ms: number, count = 2): string {
  const one = count === 1;
  if (ms >= 86_400_000) return one ? 'day' : 'days';
  if (ms === 3_600_000) return one ? 'hour' : 'hours';
  const h = ms / 3_600_000;
  return one ? `${h}-hour span` : `${h}-hour spans`;
}

/**
 * One window of the totals strip: its words, its money, its change; a large
 * rise tagged. With `onChoose` the strip is the window's segmented choice:
 * each card a button (its own surface, pressed when chosen), the chosen one
 * selected (the accent's soft surface and edge, its label at weight), the
 * others plainly clickable (a hover surface); without it, a card that marks the
 * chosen one only.
 */
export function WindowCard({ total: t, chosen, onChoose }: { total: WindowTotal; chosen: boolean; onChoose?: (w: SpendWindow) => void }) {
  const body = (
    <>
      <span className={s.windowLabel}><Label>{WINDOW_WORD[t.window]}</Label>{chosen && onChoose && <span className={s.chosenWord}>shown below</span>}</span>
      <Text size="lg" weight="heavy" tnum>{formatMoney(t.spent)}</Text>
      <span className={s.windowFoot}>
        <Change value={t.spent} prior={t.prior} />
        <Text size="xs" tone="tertiary" tnum>on {formatMoney(t.prior)}</Text>
      </span>
    </>
  );
  if (!onChoose) return <div className={cn(s.window, chosen && s.chosen)} aria-current={chosen || undefined}>{body}</div>;
  return (
    <button
      type="button"
      className={cn(s.window, s.choice, chosen && s.chosen)}
      aria-pressed={chosen}
      aria-current={chosen || undefined}
      aria-label={`${WINDOW_WORD[t.window]}: ${formatMoney(t.spent)}${chosen ? ', shown below' : ', show it below'}`}
      onClick={() => onChoose(t.window)}
    >
      {body}
    </button>
  );
}

/** A share of a whole as a thin bar (an svg rect, so no inline style), the lane's ink. */
export function ShareBar({ share, lane, label }: { share: number; lane?: number; label: string }) {
  const w = Math.max(0, Math.min(1, share)) * 100;
  return (
    <svg className={s.share} viewBox="0 0 100 6" preserveAspectRatio="none" role="img" aria-label={label}>
      <rect className={s.shareTrack} x="0" y="0" width="100" height="6" />
      <rect className={s.shareFill} data-lane={lane ?? 'rest'} x="0" y="0" width={w} height="6" />
    </svg>
  );
}

/** A series as a small line, its own peak at the top, in its lane. */
export function Sparkline({ values, lane, label }: { values: readonly number[]; lane?: number; label: string }) {
  const n = values.length;
  const peak = Math.max(1, ...values);
  const d = values.map((v, i) => `${i === 0 ? 'M' : 'L'}${((i / Math.max(1, n - 1)) * 60).toFixed(1)},${(17 - (v / peak) * 15).toFixed(1)}`).join('');
  return (
    <svg className={s.spark} viewBox="0 0 60 18" preserveAspectRatio="none" role="img" aria-label={label}>
      <path className={s.sparkLine} data-lane={lane ?? 'rest'} d={d} vectorEffect="non-scaling-stroke" />
    </svg>
  );
}
