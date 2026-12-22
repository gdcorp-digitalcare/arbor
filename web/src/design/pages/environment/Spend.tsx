/*
 * The environment's Spend (docs/2026-11-07-design-console-pages.md §3.3): Account the
 * environment, the bill-reading page. Question: how is our burn rate, is it
 * alarming, and where is the money going? It reads one view, views/spend
 * (docs/2026-11-08-design-console-views.md §3; data/spendViews.ts), over the chosen window.
 *
 *   head        the kit's PageHead: the eyebrow `Environment`, the title
 *               `Spend` (the page's name; the environment's is the bar's chip),
 *               one fact line (the apps, the month so far, last month), the
 *               page's intro. No figure: the strip sits right under it.
 *   the strip   the five windows (1 d · 72 h · 7 d · 14 d · 1 m), each its money,
 *               its change against the equal span before and that span's
 *               money, a large rise in the hazard's ink: the window's choice,
 *               each card a button, the chosen one selected (its surface, its
 *               label at weight, "shown below"), the rest plainly clickable;
 *               then the burn rate: per hour now, and the month projected at it
 *               against last month (the "alarming" answer).
 *   the chart   the dominant: spend over time by app, a line each with the
 *               prior span ghosted behind, the window picked above it; an app
 *               in the legend links to its Spend. Calls no price sheet priced
 *               are said under it, since the figures understate while any.
 *   the tables  by app over the window (spend, share, change, the prior, the
 *               trend; each app to its Spend; the name column as wide as its
 *               names, the share bar taking the rest, so no void sits between a
 *               name and its money), then by provider and model (what
 *               we paid each provider; tools are no provider's, so the foot
 *               says the rest).
 *
 * Not here (the card): the price sheet and the model providers (Settings), actors,
 * revisions, sessions and caps (an app's Spend), tokens and calls (the app's
 * causes). No verbs: the page mutates nothing.
 *
 * Responsive (a container query on the page's root): 1440 the strip's seven
 * cards in one row; 1024 and 768 the strip wraps, the chart keeps the width;
 * 390 the strip is the chosen window and the projection, and the chart gives
 * way to the by-app table.
 */
import { Card, CardGrid, Label, PageHead, Cyanotype, PageIntro, Panel, Segmented, Text, Title } from '../..';
import { cn } from '../../cn';
import { formatMoney, formatPercent } from '../../values/format';
import { useQueryState } from '../../console/query';
import { envSpendLoaders } from '../../data/spend';
import { useView } from '../../data/useView';
import { SPEND_WINDOWS, type EnvSpendView, type SpendWindow } from '../../data/spendViews';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { Change, ShareBar, Sparkline, SpendChart, WINDOW_WORD, WindowCard, alarming, changeWords, priorWords } from '../spend/SpendParts';
import s from '../spend/Spend.module.css';

/** The window by the query (`?window=7d`), 7 d when none or not one of the five. */
export function windowOf(v: string | null): SpendWindow {
  return SPEND_WINDOWS.includes(v as SpendWindow) ? (v as SpendWindow) : '7d';
}

export function EnvSpend() {
  const q = useQueryState();
  const window = windowOf(q.get('window'));
  const v = useView(['env.spend', window], envSpendLoaders(window));
  if (v.isPending) return <ViewLoading what="the environment's spend" />;
  if (v.isError) return <ViewFailed what="The environment's spend" error={v.error} source={v.source} />;
  return <EnvSpendBody view={v.data} onWindow={(w) => q.set({ window: w }, { replace: true })} />;
}

const total = (xs: readonly number[]) => xs.reduce((a, b) => a + b, 0);

export function EnvSpendBody({ view, onWindow }: { view: EnvSpendView; onWindow: (w: SpendWindow) => void }) {
  const chosen = view.strip.find((t) => t.window === view.window)!;
  const appLink = (app: string) => href(routes.appPage(app, 'spend'));
  return (
    <div className={s.page}>
      <Head view={view} />
      <Strip view={view} onWindow={onWindow} />
      <section className={cn(s.block, s.wideOnly)} aria-labelledby="spend-chart">
        <div className={s.blockHead}>
          <div className={s.blockHeadStart}>
            <Title level="section" id="spend-chart">Spend over time</Title>
            <Text size="sm" tone="tertiary">by app, the last {WINDOW_WORD[view.window]}</Text>
          </div>
          <Segmented label="Window" size="sm" value={view.window} onChange={(w) => onWindow(w as SpendWindow)} options={SPEND_WINDOWS.map((w) => ({ value: w, label: WINDOW_WORD[w] }))} />
        </div>
        <SpendChart chart={view.chart} window={view.window} label="spend by app" linkFor={appLink} />
        {view.unpriced > 0 && (
          <span className={s.note}>
            <Text size="xs" tone="warn" weight="medium">{view.unpriced} {view.unpriced === 1 ? 'call' : 'calls'} unpriced</Text>
            <Text size="xs" tone="tertiary">in the window: no price sheet priced them, so these figures are low by their cost.</Text>
            <a className={s.inlineLink} href={href(`${routes.envPage('settings')}?tab=prices`)}><Text size="xs" tone="accent">Price them in Settings</Text></a>
          </span>
        )}
        {view.truncated && (
          <span className={s.note}>
            <Text size="xs" tone="warn" weight="medium">the read stopped short of every session, so these figures are partial</Text>
          </span>
        )}
      </section>
      {/* 390: the window control moves above the table the chart gives way to */}
      <div className={s.narrowOnly}>
        <Segmented label="Window" size="sm" value={view.window} onChange={(w) => onWindow(w as SpendWindow)} options={SPEND_WINDOWS.map((w) => ({ value: w, label: WINDOW_WORD[w] }))} />
      </div>
      <ByApp view={view} spent={chosen.spent} appLink={appLink} />
      <ByModel view={view} spent={chosen.spent} />
    </div>
  );
}

/** The page's intro (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10). */
export const INTRO = 'What this environment has spent on model calls and tools, by app and by model provider, over the window you choose against the span before it. A call to a model with no price counts as free, so the figures read low while any call is marked unpriced.';

function Head({ view }: { view: EnvSpendView }) {
  return (
    <PageHead
      banner={<Cyanotype page="env.spend" />}
      eyebrow="Environment"
      title="Spend"
      facts={(
        <Text as="p" tone="secondary">
          <span className={s.parts}>
            <span className={s.partsIn}>
              <span><Text tone="secondary" weight="medium">{view.apps.length}</Text> {view.apps.length === 1 ? 'app' : 'apps'}</span>
              <span>this month so far <Text tone="secondary" weight="medium">{formatMoney(view.rate.monthToDate)}</Text></span>
              <span>last month <Text tone="secondary" weight="medium">{formatMoney(view.rate.lastMonth)}</Text></span>
            </span>
          </span>
        </Text>
      )}
      intro={<PageIntro>{INTRO}</PageIntro>}
    />
  );
}

/** The totals strip: the five windows, then the burn rate; at 390 the chosen window and the projection. */
function Strip({ view, onWindow }: { view: EnvSpendView; onWindow: (w: SpendWindow) => void }) {
  const r = view.rate;
  const chosen = view.strip.find((t) => t.window === view.window)!;
  const rate = (
    <Panel surface="panel" padding="md" label="Burn rate">
      <div className={s.stat}>
        <Label>Burn rate</Label>
        <span className={s.line2}>
          <Text size="lg" weight="heavy" tnum>{formatMoney(r.perHour)}</Text>
          <Text size="sm" tone="secondary">an hour now</Text>
        </span>
        <span className={s.line2}>
          <Text size="sm" tone="secondary">month projected</Text>
          <Text size="sm" weight="medium" tone={alarming(r.monthProjected, r.lastMonth) ? 'warn' : 'primary'} tnum>{formatMoney(r.monthProjected)}</Text>
          <Text size="xs" tone="tertiary" tnum>last month {formatMoney(r.lastMonth)} · {changeWords(r.monthProjected, r.lastMonth)}</Text>
        </span>
      </div>
    </Panel>
  );
  return (
    <div>
      <div className={s.wideOnly}>
        <CardGrid label="Totals">
          {view.strip.map((t) => (
            <Card key={t.window}>
              <Panel surface="none" label={`Spend over ${WINDOW_WORD[t.window]}`}>
                <WindowCard total={t} chosen={t.window === view.window} onChoose={onWindow} />
              </Panel>
            </Card>
          ))}
          <Card cols={2}>{rate}</Card>
        </CardGrid>
      </div>
      <div className={s.narrowOnly}>
        <CardGrid label="Totals at a phone's width">
          <Card>
            <Panel surface="panel" padding="md" label={`Spend over ${WINDOW_WORD[chosen.window]}`}>
              <WindowCard total={chosen} chosen />
            </Panel>
          </Card>
          <Card cols={2}>{rate}</Card>
        </CardGrid>
      </div>
    </div>
  );
}

/** By app over the window: the chart's numbers with the change, each app to its Spend. */
function ByApp({ view, spent, appLink }: { view: EnvSpendView; spent: number; appLink: (a: string) => string }) {
  const rows = [...view.apps].sort((a, b) => b.spent - a.spent);
  return (
    <section className={s.block} aria-labelledby="spend-apps">
      <div className={s.blockHeadStart}>
        <Title level="section" id="spend-apps">By app</Title>
        <Text size="sm" tone="tertiary">the last {WINDOW_WORD[view.window]}</Text>
      </div>
      <ul className={cn(s.table, s.tApps)} aria-label="Spend by app">
        <li className={cn(s.row, s.headRow)} aria-hidden="true">
          <Text size="xs" tone="tertiary">app</Text>
          <span className={s.num}><Text size="xs" tone="tertiary">spend</Text></span>
          <span className={s.cause}><Text size="xs" tone="tertiary">share</Text></span>
          <span className={s.num}><Text size="xs" tone="tertiary">change</Text></span>
          <span className={cn(s.num, s.cause)}><Text size="xs" tone="tertiary">{priorWords(view.window)}</Text></span>
          <span className={s.cause}><Text size="xs" tone="tertiary">trend</Text></span>
        </li>
        {rows.map((a) => {
          const series = view.chart.series.find((x) => x.key === a.name);
          const share = spent > 0 ? a.spent / spent : 0;
          return (
            <li key={a.name} className={s.row} data-app={a.name}>
              <span className={s.nameCell}><a className={s.link} href={appLink(a.name)}>{a.name}</a></span>
              <span className={s.num}><Text size="sm" tnum>{formatMoney(a.spent)}</Text></span>
              <span className={cn(s.mid, s.cause)}><ShareBar share={share} lane={a.lane} label={`${formatPercent(share)} of the environment's spend`} /></span>
              <span className={s.num}><Change value={a.spent} prior={a.prior} size="sm" /></span>
              <span className={cn(s.num, s.cause)}><Text size="sm" tone="tertiary" tnum>{formatMoney(a.prior)}</Text></span>
              <span className={cn(s.mid, s.cause)}>{series && <Sparkline values={series.buckets} lane={a.lane} label={`${a.name}'s spend over the window`} />}</span>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

/** By provider and model over the window: what we paid each provider; tool money is no provider's. */
function ByModel({ view, spent }: { view: EnvSpendView; spent: number }) {
  const paid = total(view.models.map((m) => m.spent));
  const rest = spent - paid;
  return (
    <section className={s.block} aria-labelledby="spend-models">
      <div className={s.blockHeadStart}>
        <Title level="section" id="spend-models">By model provider and model</Title>
        <Text size="sm" tone="tertiary">what each model provider is paid, the last {WINDOW_WORD[view.window]}</Text>
      </div>
      <ul className={cn(s.table, s.tModels)} aria-label="Spend by model provider and model">
        <li className={cn(s.row, s.headRow)} aria-hidden="true">
          <Text size="xs" tone="tertiary">model provider · model</Text>
          <span className={s.num}><Text size="xs" tone="tertiary">spend</Text></span>
          <span className={s.cause}><Text size="xs" tone="tertiary">share</Text></span>
          <span className={s.num}><Text size="xs" tone="tertiary">change</Text></span>
        </li>
        {view.models.map((m) => {
          const share = spent > 0 ? m.spent / spent : 0;
          return (
            <li key={`${m.provider ?? ''}:${m.model}`} className={s.row}>
              <span className={s.nameCell}>{m.provider && <><Text size="sm" tone="secondary">{m.provider}</Text><Text size="sm" tone="tertiary">·</Text></>}<Text size="sm" weight="medium" mono>{m.model}</Text></span>
              <span className={s.num}><Text size="sm" tnum>{formatMoney(m.spent)}</Text></span>
              <span className={cn(s.mid, s.cause)}><ShareBar share={share} label={`${formatPercent(share)} of the environment's spend`} /></span>
              <span className={s.num}><Change value={m.spent} prior={m.prior} size="sm" /></span>
            </li>
          );
        })}
      </ul>
      {rest > 0 && <span className={s.note}><Text size="xs" tone="tertiary">and {formatMoney(rest)} on tool calls, which no model provider is paid for; an app's Spend splits them by tool</Text></span>}
    </section>
  );
}

