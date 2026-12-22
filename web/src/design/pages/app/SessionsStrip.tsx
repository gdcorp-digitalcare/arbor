/*
 * The Sessions page's strip (Sessions.tsx): the sessions the view matched by
 * when they opened, a histogram over the list. It draws the view's `opened`
 * (console ask A7: the node's buckets, `step_seconds` wide, every bucket
 * present, counted under every filter but the state and never the paging), so
 * it charts the whole match, not the rows the list has read. A bar per bucket,
 * stacked from the foot up by the six states in the State filter's order
 * (Running, Waiting, Parked, Idle, Closed, Archived), each in its state's tone
 * (the kit's status roles). A reading aid only: no brushing, no click. Each bar
 * has a name and a hover title, its bucket and its count by state.
 *
 * What the buckets do not hold is said in words, never drawn as a bar: the
 * sessions that opened before the first bucket (`older`, "12 opened earlier").
 * When the view read only its newest sessions (`complete_from`), the buckets
 * before that moment, and the one holding it, are drawn as incomplete: a
 * dashed, pale column behind a dashed, pale bar (an empty one too, since an
 * empty incomplete bucket is not a zero), their names say "incomplete", and a
 * line says why. The caption counts the match (`Opened · 33 sessions`); a
 * view with no `opened` (a read by id) draws no strip. The legend lists only
 * the states the buckets carry; the axis labels the range's start, the quarter
 * ticks (each that says something the one before it does not) and its end.
 *
 * Responsive: the bars stretch to the list's width at every size (an SVG drawn
 * to its own frame, no page scroll); the quarter ticks keep only the middle one
 * under about 520 of the strip's width (1024 beside the column) and go under
 * about 300; at 390 the legend wraps under the caption.
 */
import { Status, Text, Time, type StatusTone } from '../..';
import { formatRelative } from '../../values/format';
import { SESSIONS_STATES, type SessionsOpened, type SessionsState } from '../../data/sessionsViews';
import { rowState } from './Sessions';
import s from './SessionsStrip.module.css';

/** The drawing's own units: a bucket's width (its bar and the gap after it) and the strip's height. */
const UNIT = 10;
const BAR = 8;
const HEIGHT = 40;

/** A state as the strip charts it: the row's word (the list's State column), its tone. */
const wordsOf = (st: SessionsState): { word: string; tone: StatusTone } => rowState({ state: st, outcome: null });

const countOf = (b: SessionsOpened['buckets'][number]) => SESSIONS_STATES.reduce((a, st) => a + b.counts[st], 0);

/** A bucket's span in milliseconds: the step, the last bucket's cut at the range's end. */
const spanOf = (o: SessionsOpened, i: number): [number, number] => {
  const from = Date.parse(o.buckets[i]!.at);
  return [from, Math.min(from + o.stepSeconds * 1000, Math.max(from, Date.parse(o.to)))];
};

/** Whether a bucket is incomplete: it starts before `complete_from` (so the one holding it is too). */
const incomplete = (o: SessionsOpened, i: number) => o.completeFrom !== undefined && Date.parse(o.buckets[i]!.at) < Date.parse(o.completeFrom);

/** A moment of a bucket's edge: `Nov 12, 9:40 AM`. */
const momentOf = (t: number) => new Date(t).toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });

/** A bucket in words, its span and its count by state: `Nov 12, 9:40 AM – 10:00 AM: 3 opened, 2 Running, 1 Waiting`; an incomplete one says so. */
export function bucketWords(o: SessionsOpened, i: number): string {
  const b = o.buckets[i]!;
  const [from, to] = spanOf(o, i);
  const same = new Date(from).toDateString() === new Date(to).toDateString();
  const span = `${momentOf(from)} – ${same ? new Date(to).toLocaleTimeString('en-US', { hour: 'numeric', minute: '2-digit' }) : momentOf(to)}`;
  const parts = SESSIONS_STATES.filter((st) => b.counts[st] > 0).map((st) => `${b.counts[st]} ${wordsOf(st).word}`);
  if (incomplete(o, i)) return `${span}: incomplete, ${countOf(b)} opened so far${parts.length > 0 ? `, ${parts.join(', ')}` : ''}`;
  return `${span}: ${countOf(b)} opened${parts.length > 0 ? `, ${parts.join(', ')}` : ''}`;
}

export interface SessionsStripProps {
  /** The view's `opened`; none (a read by id): no strip. */
  opened?: SessionsOpened;
  asOf: string;
}

export function SessionsStrip({ opened, asOf }: SessionsStripProps) {
  if (!opened) return null;
  const { buckets, older } = opened;
  const start = Date.parse(opened.from);
  const end = Date.parse(opened.to);
  const total = buckets.reduce((a, b) => a + countOf(b), 0) + older;
  const most = Math.max(1, ...buckets.map(countOf));
  const per = new Map<SessionsState, number>(SESSIONS_STATES.map((st) => [st, buckets.reduce((a, b) => a + b.counts[st], 0)]));
  const states = SESSIONS_STATES.filter((st) => per.get(st)! > 0);
  const iso = (t: number) => new Date(t).toISOString();
  // the quarter ticks, each left out where it would say what the label before it says (a range of a day and a half reads `1d ago` twice)
  const ticks: { k: number; at: string }[] = [];
  let said = formatRelative(new Date(start), new Date(end));
  for (const k of [1, 2, 3]) {
    const at = start + ((end - start) * k) / 4;
    const words = formatRelative(new Date(at), new Date(end));
    if (words !== said) ticks.push({ k, at: iso(at) });
    said = words;
  }
  const width = Math.max(1, buckets.length) * UNIT;
  return (
    <section className={s.strip} aria-label="Sessions by when they opened">
      <div className={s.head}>
        <span className={s.caption}>
          <Text size="xs" tone="tertiary">Opened · {total} {total === 1 ? 'session' : 'sessions'}</Text>
          {older > 0 ? <Text size="xs" tone="tertiary">{older} opened earlier</Text> : null}
        </span>
        <span className={s.legend} role="list" aria-label="Legend">
          {states.map((st) => (
            <span key={st} className={s.legendItem} role="listitem"><Status tone={wordsOf(st).tone} size="sm">{wordsOf(st).word}</Status><Text size="xs" tone="tertiary" tnum>{per.get(st)}</Text></span>
          ))}
        </span>
      </div>
      {opened.completeFrom ? (
        <Text size="xs" tone="tertiary">Earlier sessions are incomplete: only the newest were read, back to {momentOf(Date.parse(opened.completeFrom))}. Dashed bars are not counts.</Text>
      ) : null}
      <svg className={s.bars} viewBox={`0 0 ${width} ${HEIGHT}`} preserveAspectRatio="none" role="group" aria-label={`${total} sessions by when they opened, in ${buckets.length} buckets`}>
        <line className={s.baseline} x1={0} x2={width} y1={HEIGHT} y2={HEIGHT} />
        {buckets.map((b, i) => {
          const part = incomplete(opened, i);
          if (countOf(b) === 0 && !part) return null;
          const words = bucketWords(opened, i);
          let y = HEIGHT;
          return (
            <g key={b.at} role="img" aria-label={words} className={part ? s.incomplete : undefined} data-incomplete={part ? 'true' : undefined}>
              <title>{words}</title>
              {part ? <rect className={s.unknown} x={i * UNIT} y={0} width={UNIT} height={HEIGHT} /> : null}
              {states.map((st) => {
                const k = b.counts[st];
                if (k === 0) return null;
                const h = (k / most) * HEIGHT;
                y -= h;
                return <rect key={st} className={s[`bar-${wordsOf(st).tone}`]} x={i * UNIT + (UNIT - BAR) / 2} y={y} width={BAR} height={h} />;
              })}
            </g>
          );
        })}
      </svg>
      <div className={s.axis} aria-hidden="true">
        <span className={s.from}><Time form="relative" at={iso(start)} now={asOf} size="xs" /></span>
        {ticks.map((t) => <span key={t.k} className={s[`q${t.k}`]}><Time form="relative" at={t.at} now={asOf} size="xs" /></span>)}
        <span className={s.to}><Text size="xs" tone="tertiary">now</Text></span>
      </div>
    </section>
  );
}
