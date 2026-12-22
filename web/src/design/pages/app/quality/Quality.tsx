/*
 * The app's Quality hub (docs/2026-11-07-design-console-pages.md §3.7.5 "Quality"): Watch,
 * Account, Evaluate. Question: is the app's quality healthy right now, what in
 * any quality component needs me, and what is quality costing? It reads one
 * view, the app's view/quality (docs/2026-11-08-design-console-views.md §4.1; data/
 * qualityViews.ts), from the current source.
 *
 * The page template, the app's head first (the Sessions page's):
 *
 *   head        the eyebrow `App · Quality`, the title row (the app's name and
 *               its state), the fact line (`environment local · ingress latest
 *               → r2 · 6 evals · 3 monitors on`), then the section's one line in
 *               plain words. No action bar: the card names no verb.
 *   attention   the dominant: one list across the five components, newest
 *               first (the tally rule: never reordered by severity; trouble is
 *               marked by its ink and its icon), each row the component's icon,
 *               its word, what in one sentence, since when, and one link into
 *               the page that owns it. Empty, a sentence.
 *   figures     a CardGrid: the mean grade this week against last week's, the
 *               grades taken, the quality spend this week split by component
 *               (2 wide), spend today.
 *   components  the five entries in the card's order (Evals · Monitors ·
 *               Experiments · Benchmarks · Probes), each its icon and name as
 *               the link, its live numbers, its trouble tally, and what it is
 *               in a line of plain words. Experiments, Benchmarks and Probes
 *               lead to pages not built yet (the next pass).
 *   paragraph   the plain one: which of them work on live traffic and which on
 *               saved conversations, and that nothing here blocks a deploy.
 *
 * New (no eval yet): the explanation and the recipe for the first eval.
 *
 * Responsive (a container query on the page's root): 1440 the components five
 * across; 1024 three; 768 two; 390 one column, an attention row on three
 * lines (icon and component; what; since and the link), the spend card its
 * total and change without the split (the app's Spend page has the quality
 * cut).
 */
import type { ReactNode } from 'react';
import { Card, CardGrid, Figure, Icon, Panel, Text, Time, Title, type IconGlyph } from '../../..';
import { Benchmark, Eval, Experiment, Monitor as MonitorIcon, Probe } from '../../../icons';
import { cn } from '../../../cn';
import { formatMoney, formatNum } from '../../../values/format';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { qualityHubLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import { QUALITY_COMPONENTS, type QualityComponent, type QualityEvent, type QualityHubView } from '../../../data/qualityViews';
import { AppFacts, AppState, Explain, Fact, QualityHead, Recipes, RouteLink } from './QualityCommon';
import { COMPONENT, EXPLAIN, deltaWords, gradeText, recipes } from './words';
import s from './Quality.module.css';

export function AppQuality({ name }: { name: string }) {
  const q = useView(['app.quality', name], qualityHubLoaders(name));
  if (q.isPending) return <ViewLoading what="the app's quality" />;
  if (q.isError) return <ViewFailed what="The app's quality" error={q.error} source={q.source} />;
  return <AppQualityBody view={q.data} />;
}

/** Each component's symbol (icons.ts). */
export const COMPONENT_ICON: Record<QualityComponent, IconGlyph> = { eval: Eval, monitor: MonitorIcon, experiment: Experiment, benchmark: Benchmark, probe: Probe };

export function AppQualityBody({ view }: { view: QualityHubView }) {
  const c = view.components;
  const app = view.head.name;
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality"
        eyebrow="App · Quality"
        title={app}
        marks={<AppState head={view.head} />}
        facts={(
          <>
            <AppFacts head={view.head} />
            <span><Fact>{c.evals.count}</Fact> {c.evals.count === 1 ? 'eval' : 'evals'}</span>
            <span><Fact>{c.monitors.on}</Fact> {c.monitors.on === 1 ? 'monitor' : 'monitors'} on</span>
          </>
        )}
      />
      <Text as="p" tone="secondary" size="md">
        Quality is how {app} checks that its conversations go well: evals score them, monitors pick which live ones to score, and experiments, benchmarks and probes try changes on saved ones before customers see them.
      </Text>
      {view.new ? <NewState app={app} /> : (
        <>
          <Attention view={view} />
          <Figures view={view} />
          <Components view={view} />
          <Explain label="Live and replayed">
            <Text as="p" size="sm" tone="secondary">
              <Text size="sm" weight="medium">Live and replayed.</Text> Evals and monitors work on real traffic: every number on the Evals and Monitors pages comes from real conversations, sampled. Experiments, benchmarks and probes replay saved conversations under a change, so their numbers are what would have happened. Nothing here blocks a deploy: the people who move an ingress read these pages and decide.
            </Text>
          </Explain>
        </>
      )}
    </div>
  );
}

/* The attention list. */

/** One line per event, newest first as the view gives them. */
function Attention({ view }: { view: QualityHubView }) {
  const n = view.events.length;
  const trouble = view.events.filter((e) => e.tone !== 'note').length;
  return (
    <section className={cn(s.attention, trouble > 0 && s.attentionTrouble)} aria-labelledby="quality-attention">
      <div className={s.blockHeadStart}>
        <Title level="section" id="quality-attention">Needs attention</Title>
        <Text size="sm" weight={trouble > 0 ? 'medium' : 'normal'} tone={trouble > 0 ? 'warn' : 'tertiary'} tnum>
          {n === 0 ? 'nothing' : trouble > 0 ? `${trouble} ${trouble === 1 ? 'problem' : 'problems'} · ${n - trouble} to read` : `${n} to read`}
        </Text>
      </div>
      {n === 0
        ? <Text as="p" tone="tertiary">Nothing in quality needs you: every eval on a live revision passes, the monitors grade within their ceilings, and no run waits to be read.</Text>
        : (
          <ul className={s.events} aria-label="Quality events">
            {view.events.map((e) => <EventRow key={`${e.component}:${e.kind}:${e.routes.open}`} event={e} asOf={view.asOf} />)}
          </ul>
        )}
    </section>
  );
}

function EventRow({ event: e, asOf }: { event: QualityEvent; asOf: string }) {
  return (
    <li className={s.event} data-tone={e.tone}>
      <span className={s.eventIcon}><Icon icon={COMPONENT_ICON[e.component]} size="md" /></span>
      <Text weight="medium">{COMPONENT[e.component].word}</Text>
      <span className={s.eventWhat}><Text tone={e.tone === 'bad' ? 'bad' : 'primary'}>{e.what}</Text></span>
      <span className={s.eventWhen}><Time form="relative" at={e.since} now={asOf} size="xs" /></span>
      <span className={s.eventLink}><RouteLink to={routes.page(e.routes.open)}>{e.action}</RouteLink></span>
    </li>
  );
}

/* The figures. */

const SPEND_WORD: Record<QualityHubView['spend']['byComponent'][number]['component'], string> = {
  monitors: 'Monitors', experiment_runs: 'Experiment runs', confirmations: 'Confirmations', benchmark_runs: 'Benchmark runs', probes: 'Probes', on_demand: 'On demand',
};

function Figures({ view }: { view: QualityHubView }) {
  const g = view.grades;
  const total = view.spend.byComponent.reduce((a, x) => a + x.spent, 0);
  const prior = view.spend.byComponent.reduce((a, x) => a + x.prior, 0);
  const peak = Math.max(1, ...view.spend.byComponent.map((x) => x.spent));
  return (
    <CardGrid label="Figures" columns={4}>
      {g ? (<>
      <Card>
        <Panel surface="panel" padding="md" label="Mean grade">
          <div className={s.stat}>
            <Figure size="md" label="Mean grade this week" value={g.week.n > 0 ? gradeText(g.week.mean) : '—'} sub={g.prior.n > 0 ? `${deltaWords(g.week.mean, g.prior.mean)} on ${gradeText(g.prior.mean)}` : 'none last week'} />
            <Text size="xs" tone="tertiary">0 is bad, 1 is good</Text>
          </div>
        </Panel>
      </Card>
      <Card>
        <Panel surface="panel" padding="md" label="Grades">
          <div className={s.stat}>
            <Figure size="md" label="Grades this week" value={formatNum(g.week.n)} sub={`${formatNum(g.prior.n)} last week`} />
            <Text size="xs" tone="tertiary">one per moment scored</Text>
          </div>
        </Panel>
      </Card>
      </>) : (
        <Card cols={2}>
          <Panel surface="panel" padding="md" label="Grades">
            <div className={s.stat}>
              <Figure size="md" label="Graded by monitors this week" value={formatNum(view.components.monitors.graded)} sub={`${formatNum(view.components.monitors.clipped)} clipped by a ceiling`} />
              <Text size="xs" tone="tertiary">one per live moment a monitor scored</Text>
            </div>
          </Panel>
        </Card>
      )}
      <Card cols={2}>
        <Panel surface="panel" padding="md" label="Quality spend this week">
          <div className={s.spendCard}>
            <Figure size="md" label="Quality spend this week" value={formatMoney(total)} sub={`last week ${formatMoney(prior)}${view.spend.today !== undefined ? ` · today ${formatMoney(view.spend.today)} on monitors` : ''}`} />
            <ul className={s.split} aria-label="By component">
              {view.spend.byComponent.map((x) => (
                <li key={x.component} className={s.splitRow}>
                  <Text size="xs" tone="secondary">{SPEND_WORD[x.component]}</Text>
                  <svg className={s.splitBar} viewBox="0 0 100 6" preserveAspectRatio="none" role="img" aria-label={`${SPEND_WORD[x.component]}: ${formatMoney(x.spent)}`}>
                    <rect className={s.splitTrack} x="0" y="0" width="100" height="6" rx="1" />
                    <rect className={s.splitFill} x="0" y="0" width={Math.max(0.5, (x.spent / peak) * 100)} height="6" rx="1" />
                  </svg>
                  <Text size="xs" tnum>{formatMoney(x.spent)}</Text>
                </li>
              ))}
            </ul>
          </div>
        </Panel>
      </Card>
    </CardGrid>
  );
}

/* The five components. */

function Components({ view }: { view: QualityHubView }) {
  const app = view.head.name;
  const c = view.components;
  const b = c.benchmarks;
  const entry: Record<QualityComponent, { figure: ReactNode; tally: ReactNode; trouble: boolean }> = {
    eval: {
      figure: <>{c.evals.count} {c.evals.count === 1 ? 'eval' : 'evals'}</>,
      tally: <>{c.evals.failing} failing on a live revision{c.evals.notRun !== undefined ? <> · {c.evals.notRun} run by no monitor</> : null}</>,
      trouble: c.evals.failing > 0,
    },
    monitor: {
      figure: <>{c.monitors.on} on{c.monitors.off ? `, ${c.monitors.off} off` : ''}</>,
      tally: <>{formatNum(c.monitors.graded)} graded this week · {c.monitors.clipped} clipped</>,
      trouble: c.monitors.clipped > 0 || (c.monitors.off ?? 0) > 0,
    },
    experiment: {
      figure: <>{c.experiments.open} open</>,
      tally: <>{c.experiments.awaitingRun} awaiting a run · {c.experiments.ready} ready to promote</>,
      trouble: false,
    },
    benchmark: {
      figure: <>{b.revision}: {b.green} green · {b.yellow} yellow · {b.red} red</>,
      tally: b.red > 0 ? <>{b.red} under its acceptable band · {b.notRun} not run</> : <>{b.notRun} not run on the newest revision</>,
      trouble: b.red > 0,
    },
    probe: {
      figure: <>{c.probes.recent} recent</>,
      tally: c.probes.running !== undefined ? <>{c.probes.running} running</> : <>in the window</>,
      trouble: false,
    },
  };
  return (
    <section className={s.components} aria-labelledby="quality-components">
      <Title level="section" id="quality-components">The five parts</Title>
      <ul className={s.componentList}>
        {QUALITY_COMPONENTS.map((k) => {
          const e = entry[k];
          return (
            <li key={k} className={s.component}>
              <a className={s.componentLink} href={href(routes.quality(app, COMPONENT[k].path))}>
                <Icon icon={COMPONENT_ICON[k]} size="md" />
                <Text size="md" weight="medium">{COMPONENT[k].plural}</Text>
              </a>
              <Text size="md" tnum>{e.figure}</Text>
              <Text size="xs" tone={e.trouble ? 'warn' : 'tertiary'} tnum>{e.tally}</Text>
              <Text as="p" size="sm" tone="secondary">{COMPONENT[k].explain}</Text>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

/* No eval yet: the explanation and the first recipe. */

function NewState({ app }: { app: string }) {
  return (
    <>
      <Explain label="Start here">
        <Text as="p" size="sm" tone="secondary">{EXPLAIN.eval}</Text>
        <Text as="p" size="sm" tone="secondary">{EXPLAIN.monitor}</Text>
      </Explain>
      <Recipes id="quality-first" title="The first eval" note="Evals are written with the CLI; this page shows them once one exists." lines={[{ what: 'Add an eval', line: recipes.newEval(app) }]} />
    </>
  );
}
