/*
 * The Quality section's two drawings.
 *
 * TrendChart (the eval's dominant, docs/2026-11-07-design-console-pages.md "The eval"): the mean
 * grade by day, one line per live revision in its lane's ink (the identity a
 * revision wears wherever it is drawn), the count as a band around the line
 * (thick where many grades, thin where few, gone where none), a day under the
 * eval's readable count drawn as a hollow mark, the eval's threshold a dashed
 * rule named at its end, and the version changes as ticks labelled `v2 → v3`
 * (a step at a tick is the ruler moving). One axis, the grade's 0..1 scale cut
 * to the tenth under the lowest value, so a small multiple of a measure shares
 * the same drawing. A legend always (two or more lines), each line also named
 * at its end; hover or the arrow keys read a day out.
 *
 * DayBars (the monitor's dominant, "The monitor"): per day the sample as a
 * stack, graded (the accent), clipped (the hazard's ink: matched and picked but
 * cut by the ceiling) and due (the muted ink: waiting on the trigger), with
 * each day's matched count under its bar; the spend by day under it as its own
 * small chart on the same days, not a second axis on the first.
 */
import { useCallback, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react';
import { Text } from '../../..';
import { formatMoney, formatNum } from '../../../values/format';
import type { MeanN, MonitorDay, Trend } from '../../../data/qualityViews';
import { gradeText } from './words';
import s from './Quality.module.css';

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

/** A day's short name on an axis: `Nov 3`. */
export const dayWords = (t: number) => new Date(t).toLocaleDateString('en-US', { month: 'short', day: 'numeric' });

/** The lowest tenth the axis starts at: under every value and the threshold, never above 0.5. */
export function axisFloor(values: readonly number[], threshold?: number): number {
  const lo = Math.min(0.5, ...values, ...(threshold !== undefined ? [threshold] : []));
  return Math.max(0, Math.floor((lo - 0.05) * 10) / 10);
}

/** The direct labels' heights at the lines' ends: in order top to bottom, at least `gap` apart. */
export function spread(ends: { key: string; at: number }[], gap: number): { key: string; at: number }[] {
  const out = [...ends].sort((a, b) => a.at - b.at).map((e) => ({ ...e }));
  for (let i = 1; i < out.length; i++) out[i]!.at = Math.max(out[i]!.at, out[i - 1]!.at + gap);
  return out;
}

/** The index of the last point a series has (its end, for the direct label); -1 when it has none. */
const lastIndex = (pts: readonly (MeanN | null)[]) => { for (let i = pts.length - 1; i >= 0; i--) if (pts[i]) return i; return -1; };

export interface TrendChartProps {
  trend: Trend;
  /** What it draws, for its accessible name: `the grade`, `sentiment`. */
  label: string;
  threshold?: number;
  readableN: number;
  ticks?: { bucket: number; from: string; to: string }[];
  /** The small multiple's height (a measure's) or the dominant's. */
  size?: 'lg' | 'sm';
}

export function TrendChart({ trend, label, threshold, readableN, ticks = [], size = 'lg' }: TrendChartProps) {
  const { ref, width } = useWidth(720);
  const [at, setAt] = useState<number | undefined>(undefined);
  const n = trend.buckets;
  const series = trend.series.filter((x) => x.points.some(Boolean));
  const height = size === 'sm' ? 150 : width < 600 ? 220 : 280;
  const m = { left: 36, right: 64, top: 18, bottom: 24 };
  const plotW = Math.max(40, width - m.left - m.right);
  const plotH = height - m.top - m.bottom;
  const values = series.flatMap((x) => x.points.flatMap((p) => (p ? [p.mean] : [])));
  const lo = axisFloor(values, threshold);
  const x = (i: number) => m.left + ((i + 0.5) * plotW) / Math.max(1, n);
  const y = (v: number) => m.top + plotH - ((v - lo) / (1 - lo)) * plotH;
  const maxN = Math.max(1, ...series.flatMap((x0) => x0.points.map((p) => p?.n ?? 0)));
  const bandHalf = (cnt: number) => 1 + (cnt / maxN) * (size === 'sm' ? 5 : 8);
  const start = Date.parse(trend.start);
  const every = Math.max(1, Math.ceil(n / (width < 600 ? 4 : 7)));
  const gridLines = Array.from({ length: Math.round((1 - lo) * 10) + 1 }, (_, i) => Math.round((lo + i / 10) * 10) / 10).filter((v, i, a) => a.length <= 6 || i % 2 === 0 || v === 1);

  /** The runs of consecutive days a series has, each a path (a gap where a day had no grade). */
  const runs = (pts: readonly (MeanN | null)[]) => {
    const out: number[][] = [];
    let cur: number[] = [];
    pts.forEach((p, i) => { if (p) cur.push(i); else if (cur.length) { out.push(cur); cur = []; } });
    if (cur.length) out.push(cur);
    return out;
  };
  const line = (pts: readonly (MeanN | null)[], idx: number[]) => idx.map((i, k) => `${k === 0 ? 'M' : 'L'}${x(i).toFixed(1)},${y(pts[i]!.mean).toFixed(1)}`).join('');
  const band = (pts: readonly (MeanN | null)[], idx: number[]) => {
    if (idx.length === 1) {
      const i = idx[0]!; const p = pts[i]!; const h = bandHalf(p.n);
      return `M${(x(i) - 3).toFixed(1)},${(y(p.mean) - h).toFixed(1)}h6v${(2 * h).toFixed(1)}h-6Z`;
    }
    const top = idx.map((i) => `${x(i).toFixed(1)},${(y(pts[i]!.mean) - bandHalf(pts[i]!.n)).toFixed(1)}`);
    const bottom = [...idx].reverse().map((i) => `${x(i).toFixed(1)},${(y(pts[i]!.mean) + bandHalf(pts[i]!.n)).toFixed(1)}`);
    return `M${top.join('L')}L${bottom.join('L')}Z`;
  };
  const ends = spread(series.map((x0) => { const i = lastIndex(x0.points); return { key: x0.revision, at: y(x0.points[i]!.mean) }; }), 14);

  const pick = (e: PointerEvent<SVGRectElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    setAt(Math.min(n - 1, Math.max(0, Math.floor(((e.clientX - r.left) / Math.max(1, r.width)) * n))));
  };
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault();
      const d = e.key === 'ArrowRight' ? 1 : -1;
      setAt((cur) => Math.min(n - 1, Math.max(0, cur === undefined ? (d > 0 ? 0 : n - 1) : cur + d)));
    } else if (e.key === 'Escape') setAt(undefined);
  };

  return (
    <figure className={s.chart} aria-label={`${label} by day over ${n} days`}>
      {series.length > 1 && (
        <ul className={s.legend} aria-label="Legend">
          {series.map((x0) => (
            <li key={x0.revision} className={s.legendItem}>
              <svg className={s.swatch} viewBox="0 0 16 8" aria-hidden="true"><line x1="0" x2="16" y1="4" y2="4" className={s.line} data-lane={x0.lane} /></svg>
              <Text size="sm" weight="medium">{x0.revision}</Text>
            </li>
          ))}
          {threshold !== undefined && (
            <li className={s.legendItem}>
              <svg className={s.swatch} viewBox="0 0 16 8" aria-hidden="true"><line x1="0" x2="16" y1="4" y2="4" className={s.threshold} /></svg>
              <Text size="xs" tone="tertiary">passing line {gradeText(threshold)}</Text>
            </li>
          )}
        </ul>
      )}
      <div className={s.readout} aria-live="polite">
        {at === undefined
          ? <Text size="xs" tone="tertiary">{n} days · the band is the count of grades · a hollow mark is under {readableN} grades · hover or use the arrow keys for a day</Text>
          : (
            <>
              <Text size="xs" weight="medium" tnum>{dayWords(start + at * trend.bucketMs + trend.bucketMs / 2)}</Text>
              {series.map((x0) => {
                const p = x0.points[at];
                return (
                  <span key={x0.revision} className={s.readoutItem}>
                    <svg className={s.dot} viewBox="0 0 8 8" aria-hidden="true"><circle cx="4" cy="4" r="3" className={s.mark} data-lane={x0.lane} /></svg>
                    <Text size="xs">{x0.revision}</Text>
                    <Text size="xs" tnum>{p ? `${gradeText(p.mean)} · n=${p.n}` : 'no grades'}</Text>
                  </span>
                );
              })}
            </>
          )}
      </div>
      <div ref={ref} className={s.canvas} tabIndex={0} role="group" aria-label={`${label}: the chart; arrow keys move through the days`} onKeyDown={key} onBlur={() => setAt(undefined)}>
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`${label} by day, ${series.length} ${series.length === 1 ? 'revision' : 'revisions'}${ticks.length ? `, ${ticks.length} version ${ticks.length === 1 ? 'change' : 'changes'}` : ''}`}>
          {gridLines.map((v) => (
            <g key={v}>
              <line className={v === lo ? s.base : s.rule} x1={m.left} x2={m.left + plotW} y1={y(v)} y2={y(v)} />
              <text className={s.axisText} x={m.left - 6} y={y(v)} dy="0.32em" textAnchor="end">{v.toFixed(1)}</text>
            </g>
          ))}
          {Array.from({ length: n }, (_, i) => i).filter((i) => (n - 1 - i) % every === 0).map((i) => (
            <text key={i} className={s.axisText} x={x(i)} y={height - 6} textAnchor="middle">{dayWords(start + i * trend.bucketMs + trend.bucketMs / 2)}</text>
          ))}
          {ticks.map((t) => {
            const tx = m.left + (t.bucket * plotW) / Math.max(1, n);
            return (
              <g key={`${t.from}${t.to}`}>
                <line className={s.tick} x1={tx} x2={tx} y1={m.top - 4} y2={m.top + plotH} />
                <text className={s.tickText} x={tx + 4} y={m.top - 6}>{t.from} → {t.to}</text>
              </g>
            );
          })}
          {threshold !== undefined && (
            <g>
              <line className={s.threshold} x1={m.left} x2={m.left + plotW} y1={y(threshold)} y2={y(threshold)} />
              {series.length <= 1 && <text className={s.axisText} x={m.left + plotW + 6} y={y(threshold)} dy="0.32em">line {gradeText(threshold)}</text>}
            </g>
          )}
          {series.map((x0) => runs(x0.points).map((idx) => <path key={`b-${x0.revision}-${idx[0]}`} className={s.band} data-lane={x0.lane} d={band(x0.points, idx)} />))}
          {series.map((x0) => runs(x0.points).map((idx) => <path key={`l-${x0.revision}-${idx[0]}`} className={s.line} data-lane={x0.lane} d={line(x0.points, idx)} />))}
          {series.map((x0) => x0.points.map((p, i) => (p && p.n < readableN
            ? <circle key={`u-${x0.revision}-${i}`} className={s.unread} data-lane={x0.lane} cx={x(i)} cy={y(p.mean)} r={4} />
            : null)))}
          {series.length > 1 && ends.map((e) => {
            const x0 = series.find((q) => q.revision === e.key)!;
            return <text key={`e-${e.key}`} className={s.endLabel} x={x(lastIndex(x0.points)) + 10} y={e.at} dy="0.32em">{e.key}</text>;
          })}
          {at !== undefined && (
            <g>
              <line className={s.cross} x1={x(at)} x2={x(at)} y1={m.top} y2={m.top + plotH} />
              {series.map((x0) => { const p = x0.points[at]; return p ? <circle key={`h-${x0.revision}`} className={s.mark} data-lane={x0.lane} cx={x(at)} cy={y(p.mean)} r={4} /> : null; })}
            </g>
          )}
          <rect className={s.hit} x={m.left} y={m.top} width={plotW} height={plotH} onPointerMove={pick} onPointerLeave={() => setAt(undefined)} />
        </svg>
      </div>
    </figure>
  );
}

/** The monitor's days: the sample stacked (graded, clipped, due), matched under each bar, the spend by day as its own small chart. */
export function DayBars({ days }: { days: readonly MonitorDay[] }) {
  const { ref, width } = useWidth(720);
  const [at, setAt] = useState<number | undefined>(undefined);
  const n = days.length;
  const m = { left: 44, right: 12, top: 8, bottom: 40 };
  const plotW = Math.max(40, width - m.left - m.right);
  const height = width < 600 ? 200 : 240;
  const plotH = height - m.top - m.bottom;
  const top = niceMax(Math.max(1, ...days.map((d) => d.graded + d.clipped + d.due)));
  const slot = plotW / Math.max(1, n);
  const barW = Math.max(3, Math.min(28, slot - 4));
  const bx = (i: number) => m.left + i * slot + (slot - barW) / 2;
  const h = (v: number) => (v / top) * plotH;
  const every = Math.max(1, Math.ceil(n / (width < 600 ? 5 : 10)));
  // the spend's own small chart, the same days
  const spendH = 72;
  const spendTop = niceMax(Math.max(1, ...days.map((d) => d.spend)));
  const sh = (v: number) => (v / spendTop) * (spendH - 18);

  const pick = (e: PointerEvent<SVGRectElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    setAt(Math.min(n - 1, Math.max(0, Math.floor(((e.clientX - r.left) / Math.max(1, r.width)) * n))));
  };
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault();
      const d = e.key === 'ArrowRight' ? 1 : -1;
      setAt((cur) => Math.min(n - 1, Math.max(0, cur === undefined ? (d > 0 ? 0 : n - 1) : cur + d)));
    } else if (e.key === 'Escape') setAt(undefined);
  };
  const d = at !== undefined ? days[at] : undefined;

  return (
    <figure className={s.chart} aria-label={`the monitor's days, ${n} of them`}>
      <ul className={s.legend} aria-label="Legend">
        <li className={s.legendItem}><svg className={s.swatchBox} viewBox="0 0 10 10" aria-hidden="true"><rect width="10" height="10" rx="2" className={s.graded} /></svg><Text size="sm" weight="medium">Graded</Text></li>
        <li className={s.legendItem}><svg className={s.swatchBox} viewBox="0 0 10 10" aria-hidden="true"><rect width="10" height="10" rx="2" className={s.clipped} /></svg><Text size="sm" weight="medium">Clipped</Text><Text size="xs" tone="tertiary">picked, but the hourly ceiling was reached</Text></li>
        <li className={s.legendItem}><svg className={s.swatchBox} viewBox="0 0 10 10" aria-hidden="true"><rect width="10" height="10" rx="2" className={s.due} /></svg><Text size="sm" weight="medium">Due</Text><Text size="xs" tone="tertiary">waiting on the trigger</Text></li>
      </ul>
      <div className={s.readout} aria-live="polite">
        {d
          ? (
            <>
              <Text size="xs" weight="medium" tnum>{dayWords(Date.parse(d.day))}</Text>
              <Text size="xs" tnum>{formatNum(d.matched)} matched · {d.graded} graded · {d.clipped} clipped · {d.due} due · {formatMoney(d.spend)}</Text>
            </>
          )
          : <Text size="xs" tone="tertiary">{n} days · the number under a bar is the day's matches · hover or use the arrow keys for a day</Text>}
      </div>
      <div ref={ref} className={s.canvas} tabIndex={0} role="group" aria-label="the monitor's days: the chart; arrow keys move through the days" onKeyDown={key} onBlur={() => setAt(undefined)}>
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`graded, clipped and due by day over ${n} days`}>
          {[0, 0.5, 1].map((f) => (
            <g key={f}>
              <line className={f === 0 ? s.base : s.rule} x1={m.left} x2={m.left + plotW} y1={m.top + plotH - h(top * f)} y2={m.top + plotH - h(top * f)} />
              <text className={s.axisText} x={m.left - 6} y={m.top + plotH - h(top * f)} dy="0.32em" textAnchor="end">{formatNum(top * f)}</text>
            </g>
          ))}
          {days.map((day, i) => {
            const base = m.top + plotH;
            const gH = h(day.graded); const cH = h(day.clipped); const dH = h(day.due);
            // a 2px surface gap between the stacked fills
            const gap = (v: number) => (v > 0 ? 2 : 0);
            return (
              <g key={day.day} data-at={i === at || undefined}>
                {day.graded > 0 && <rect className={s.graded} x={bx(i)} y={base - gH} width={barW} height={gH} rx={2} />}
                {day.clipped > 0 && <rect className={s.clipped} x={bx(i)} y={base - gH - gap(gH) - cH} width={barW} height={cH} rx={2} />}
                {day.due > 0 && <rect className={s.due} x={bx(i)} y={base - gH - gap(gH) - cH - gap(cH) - dH} width={barW} height={dH} rx={2} />}
                <text className={s.axisText} x={bx(i) + barW / 2} y={base + 13} textAnchor="middle">{formatNum(day.matched)}</text>
                {(n - 1 - i) % every === 0 && <text className={s.axisText} x={bx(i) + barW / 2} y={base + 30} textAnchor="middle">{dayWords(Date.parse(day.day))}</text>}
              </g>
            );
          })}
          {at !== undefined && <rect className={s.focus} x={m.left + at * slot} y={m.top} width={slot} height={plotH} />}
          <rect className={s.hit} x={m.left} y={m.top} width={plotW} height={plotH} onPointerMove={pick} onPointerLeave={() => setAt(undefined)} />
        </svg>
        <svg width={width} height={spendH} viewBox={`0 0 ${width} ${spendH}`} role="img" aria-label={`spend by day over ${n} days, up to ${formatMoney(spendTop)}`}>
          <text className={s.axisText} x={m.left - 6} y={10} dy="0.32em" textAnchor="end">{formatMoney(spendTop)}</text>
          <text className={s.axisLabel} x={m.left} y={10} dy="0.32em">Spend</text>
          <line className={s.base} x1={m.left} x2={m.left + plotW} y1={spendH - 1} y2={spendH - 1} />
          {days.map((day, i) => day.spend > 0 && (
            <rect key={day.day} className={s.spendBar} data-at={i === at || undefined} x={bx(i)} y={spendH - 1 - sh(day.spend)} width={barW} height={sh(day.spend)} rx={2} />
          ))}
        </svg>
      </div>
    </figure>
  );
}

/**
 * The experiment's lineage (the card's right half), one small multiple per
 * deciding eval on one shared 0..1 scale cut like the trend's: per run the
 * baseline's mean (the muted ink, dashed, so it reads as the floor it is) and
 * the best candidate's (the accent, the point named with its candidate), the
 * eval's line dashed and named, the runs on the axis. "Going up or down over
 * the runs" is read before any number; hover or the arrow keys read a run out.
 */
export function Lineage({ evalName, points, threshold }: { evalName: string; points: readonly { run: number; baseline: number; best: number; candidate: string }[]; threshold?: number }) {
  const { ref, width } = useWidth(320);
  const [at, setAt] = useState<number | undefined>(undefined);
  const n = points.length;
  const height = 150;
  const m = { left: 30, right: 34, top: 14, bottom: 22 };
  const plotW = Math.max(40, width - m.left - m.right);
  const plotH = height - m.top - m.bottom;
  // the floor the tenth under the lowest value or the line (not held to 0.5 like the trend's: a small multiple wants its room)
  const lo = Math.max(0, Math.floor((Math.min(...(threshold !== undefined ? [threshold] : []), ...points.flatMap((p) => [p.baseline, p.best])) - 0.05) * 10) / 10);
  const x = (i: number) => m.left + (n <= 1 ? plotW / 2 : (i * plotW) / (n - 1));
  const y = (v: number) => m.top + plotH - ((v - lo) / (1 - lo)) * plotH;
  const path = (key: 'baseline' | 'best') => points.map((p, i) => `${i === 0 ? 'M' : 'L'}${x(i).toFixed(1)},${y(p[key]).toFixed(1)}`).join('');
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault();
      const d = e.key === 'ArrowRight' ? 1 : -1;
      setAt((cur) => Math.min(n - 1, Math.max(0, cur === undefined ? (d > 0 ? 0 : n - 1) : cur + d)));
    } else if (e.key === 'Escape') setAt(undefined);
  };
  const pick = (e: PointerEvent<SVGRectElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    setAt(Math.min(n - 1, Math.max(0, Math.round(((e.clientX - r.left) / Math.max(1, r.width)) * Math.max(1, n - 1)))));
  };
  const p = at !== undefined ? points[at] : undefined;
  return (
    <figure className={s.chart} aria-label={`${evalName} across the runs`}>
      <div className={s.readout} aria-live="polite">
        {p
          ? <Text size="xs" tnum>run {p.run} · baseline {gradeText(p.baseline)} · best {p.candidate} {gradeText(p.best)}</Text>
          : <Text size="xs" weight="medium">{evalName}</Text>}
      </div>
      <div ref={ref} className={s.canvas} tabIndex={0} role="group" aria-label={`${evalName}: the lineage; arrow keys move through the runs`} onKeyDown={key} onBlur={() => setAt(undefined)}>
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`${evalName} by run: ${points.map((q) => `run ${q.run} baseline ${gradeText(q.baseline)}, best ${q.candidate} ${gradeText(q.best)}`).join('; ')}`}>
          {[lo, 1].map((v) => (
            <g key={v}>
              <line className={v === lo ? s.base : s.rule} x1={m.left} x2={m.left + plotW} y1={y(v)} y2={y(v)} />
              <text className={s.axisText} x={m.left - 6} y={y(v)} dy="0.32em" textAnchor="end">{v.toFixed(1)}</text>
            </g>
          ))}
          {threshold !== undefined && <line className={s.threshold} x1={m.left} x2={m.left + plotW} y1={y(threshold)} y2={y(threshold)} />}
          {threshold !== undefined && <text className={s.axisText} x={m.left + plotW + 4} y={y(threshold)} dy="0.32em">line</text>}
          {points.map((q, i) => <text key={q.run} className={s.axisText} x={x(i)} y={height - 6} textAnchor="middle">run {q.run}</text>)}
          <path className={s.lineageBase} d={path('baseline')} />
          <path className={s.lineageBest} d={path('best')} />
          {points.map((q, i) => <circle key={`b-${q.run}`} className={s.lineageBaseMark} cx={x(i)} cy={y(q.baseline)} r={3} />)}
          {points.map((q, i) => <circle key={`c-${q.run}`} className={s.lineageBestMark} cx={x(i)} cy={y(q.best)} r={4} />)}
          {points.map((q, i) => <text key={`l-${q.run}`} className={s.endLabel} x={x(i)} y={y(q.best) - 9} textAnchor="middle">{q.candidate}</text>)}
          {at !== undefined && <line className={s.cross} x1={x(at)} x2={x(at)} y1={m.top} y2={m.top + plotH} />}
          <rect className={s.hit} x={m.left - 8} y={m.top} width={plotW + 16} height={plotH} onPointerMove={pick} onPointerLeave={() => setAt(undefined)} />
        </svg>
      </div>
    </figure>
  );
}

/**
 * A benchmark's score per revision against its two bands (the benchmark's
 * card: "its score per revision against its two bands"): the revisions oldest
 * to newest across, the score on the 0..1 scale up, the bands as three quiet
 * zones (the status roles' soft surfaces, named at the right edge), the scores
 * joined by a line in the ink, each a mark with its number; a revision not run
 * is a gap named on the axis. Hover or the arrow keys read a revision out.
 */
export function BandChart({ points, bands }: { points: readonly { revision: string; score?: number }[]; bands: { good: number; acceptable: number } }) {
  const { ref, width } = useWidth(480);
  const [at, setAt] = useState<number | undefined>(undefined);
  const n = points.length;
  const height = 180;
  const m = { left: 30, right: 120, top: 12, bottom: 22 };
  const plotW = Math.max(40, width - m.left - m.right);
  const plotH = height - m.top - m.bottom;
  const lo = axisFloor(points.flatMap((p) => (p.score !== undefined ? [p.score] : [])), bands.acceptable);
  const x = (i: number) => m.left + (n <= 1 ? plotW / 2 : (i * plotW) / (n - 1));
  const y = (v: number) => m.top + plotH - ((Math.max(lo, v) - lo) / (1 - lo)) * plotH;
  const done = points.map((p, i) => ({ ...p, i })).filter((p) => p.score !== undefined);
  const path = done.map((p, k) => `${k === 0 ? 'M' : 'L'}${x(p.i).toFixed(1)},${y(p.score!).toFixed(1)}`).join('');
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault();
      const d = e.key === 'ArrowRight' ? 1 : -1;
      setAt((cur) => Math.min(n - 1, Math.max(0, cur === undefined ? (d > 0 ? 0 : n - 1) : cur + d)));
    } else if (e.key === 'Escape') setAt(undefined);
  };
  const pick = (e: PointerEvent<SVGRectElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    setAt(Math.min(n - 1, Math.max(0, Math.round(((e.clientX - r.left) / Math.max(1, r.width)) * Math.max(1, n - 1)))));
  };
  const p = at !== undefined ? points[at] : undefined;
  const zone = (from: number, to: number) => ({ y: y(to), h: Math.max(0, y(Math.max(lo, from)) - y(to)) });
  const zones = [
    { k: 'good', words: `good ≥ ${gradeText(bands.good)}`, ...zone(bands.good, 1) },
    { k: 'acceptable', words: `acceptable ≥ ${gradeText(bands.acceptable)}`, ...zone(bands.acceptable, bands.good) },
    { k: 'below', words: 'under acceptable', ...zone(lo, bands.acceptable) },
  ];
  return (
    <figure className={s.chart} aria-label="the score by revision against the bands">
      <div className={s.readout} aria-live="polite">
        {p
          ? <Text size="xs" tnum>{p.revision}: {p.score !== undefined ? gradeText(p.score) : 'not run'}</Text>
          : <Text size="xs" tone="tertiary">the score by revision, oldest to newest · the shaded zones are its bands · hover or use the arrow keys</Text>}
      </div>
      <div ref={ref} className={s.canvas} tabIndex={0} role="group" aria-label="the score by revision: arrow keys move through the revisions" onKeyDown={key} onBlur={() => setAt(undefined)}>
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`score by revision: ${points.map((q) => `${q.revision} ${q.score !== undefined ? gradeText(q.score) : 'not run'}`).join(', ')}`}>
          {zones.map((z) => (
            <g key={z.k}>
              <rect className={s.bandZone} data-band={z.k} x={m.left} y={z.y} width={plotW} height={z.h} />
              {z.h > 10 && <text className={s.axisText} x={m.left + plotW + 6} y={z.y + z.h / 2} dy="0.32em">{z.words}</text>}
            </g>
          ))}
          {[lo, 1].map((v) => <text key={v} className={s.axisText} x={m.left - 6} y={y(v)} dy="0.32em" textAnchor="end">{v.toFixed(1)}</text>)}
          {points.map((q, i) => <text key={q.revision} className={s.axisText} x={x(i)} y={height - 6} textAnchor="middle">{q.revision}{q.score === undefined ? ' · not run' : ''}</text>)}
          <path className={s.bandLine} d={path} />
          {done.map((q) => (
            <g key={q.revision}>
              <circle className={s.bandMark} cx={x(q.i)} cy={y(q.score!)} r={4} />
              <text className={s.endLabel} x={x(q.i)} y={y(q.score!) - 9} textAnchor="middle">{gradeText(q.score!)}</text>
            </g>
          ))}
          {at !== undefined && <line className={s.cross} x1={x(at)} x2={x(at)} y1={m.top} y2={m.top + plotH} />}
          <rect className={s.hit} x={m.left - 8} y={m.top} width={plotW + 16} height={plotH} onPointerMove={pick} onPointerLeave={() => setAt(undefined)} />
        </svg>
      </div>
    </figure>
  );
}

/** A round top for an axis: 1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8 times a power of ten. */
export function niceMax(v: number): number {
  if (v <= 0) return 1;
  const p = 10 ** Math.floor(Math.log10(v));
  for (const k of [1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10]) if (k * p >= v) return k * p;
  return 10 * p;
}
