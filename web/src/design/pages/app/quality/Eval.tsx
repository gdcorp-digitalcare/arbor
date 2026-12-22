/*
 * The eval (docs/2026-11-07-design-console-pages.md §3.7.5 "The eval"): Watch, Answer, Find.
 * Question: what does this eval test, and how are real sessions doing on it,
 * over time and by revision? It reads one view, view/quality/evals/{eval}
 * (docs/2026-11-08-design-console-views.md §4.1).
 *
 *   head        the eyebrow `App · Quality · Eval`, the eval's name with its
 *               version, the fact line (who wrote this version and when, how
 *               many versions, the app's environment), then the matcher on one
 *               line (`when triage runs · window: … · context: …`). No action
 *               bar: an eval runs nothing, and editing it is the CLI's.
 *   above       left, the eval in plain words, generated from its parts (the
 *               card's paragraph), then the author's note (why); right, the
 *               numbers: this week's mean and count per live revision (the
 *               matrix row), the judge's spend this week and per grade, and who
 *               uses it (the monitors that run it, on or off, sample and trigger
 *               in a phrase; the open experiments that decide by it; the
 *               benchmarks whose cases it fires on), each a link.
 *   trend       the dominant: the grade by day over 14 days, a line per live
 *               revision, the count as a band, the line dashed, the version
 *               changes as ticks; under it the measures as small multiples on
 *               the same days.
 *   definition  the judgements: the checks listed in words, the judge (its
 *               rubric, agent, model and the scores it answers, the grade
 *               marked); the grade rule in words; then the definition itself,
 *               read-only (JsonInput).
 *   below       the recent grades (when, session at the slice, revision, grade,
 *               measures, cost; a row's session opens its Ledger at the slice);
 *               the versions, each change in a line; the CLI's recipes (edit,
 *               with the current values; find matches).
 *
 * Departure from the card: Find matches is a recipe here, not a drawer: its
 * route (POST …/evals/{eval}/matches, handed) is not built and its drawer is
 * the next pass's, beside Keep into a benchmark.
 *
 * Responsive (a container query on the page's root): 1440 the plain words
 * beside the numbers; 1024 the numbers under the words; 768 the measures one
 * per row; 390 one column, the grades as two-line rows.
 */
import { EntityRef, Icon, JsonInput, Label, Status, Tag, Text, Time, Title } from '../../..';
import { Monitor as MonitorIcon, MonitorOff } from '../../../icons';
import { formatMoney } from '../../../values/format';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { evalLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import type { EvalView } from '../../../data/qualityViews';
import { TrendChart } from './Charts';
import { AppFacts, Explain, Fact, GradesTable, MeanMark, QualityHead, Recipes, RouteLink, Term } from './QualityCommon';
import { EXPLAIN, checkWords, contextWords, evalSentences, gradeText, matcherLine, recipes, ruleWords, sampleWords, thresholdWords, triggerWords } from './words';
import s from './Quality.module.css';

export function AppEval({ name, ev }: { name: string; ev: string }) {
  const q = useView(['app.quality.eval', name, ev], evalLoaders(name, ev));
  if (q.isPending) return <ViewLoading what="the eval" />;
  if (q.isError) return <ViewFailed what={`The eval ${ev}`} error={q.error} source={q.source} />;
  return <AppEvalBody view={q.data} />;
}

export function AppEvalBody({ view }: { view: EvalView }) {
  const e = view.eval;
  const def = e.definition;
  const app = view.head.name;
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.eval"
        eyebrow="App · Quality · Eval"
        title={e.name}
        marks={<Tag mono>{e.version}</Tag>}
        facts={(
          <>
            <span>{e.version} written by <Fact>{e.author}</Fact> <Time form="relative" at={e.at} now={view.asOf} size="sm" /></span>
            <span><Fact>{view.versions.length}</Fact> {view.versions.length === 1 ? 'version' : 'versions'}</span>
            <span>app <RouteLink to={routes.quality(app)}>{app}</RouteLink></span>
            <AppFacts head={view.head} />
          </>
        )}
      />
      <Text as="p" size="sm" tone="secondary" mono>{matcherLine(def)}</Text>
      <div className={s.evalTop}>
        <section className={s.words} aria-labelledby="eval-words">
          <Title level="section" id="eval-words">In plain words</Title>
          {evalSentences(def).map((line) => <Text key={line} as="p" tone="secondary">{line}</Text>)}
          <Text as="p" size="sm" tone="tertiary">Why, in its author’s words: “{e.note}”</Text>
        </section>
        <aside className={s.numbers} aria-label="This week">
          <div className={s.numberBlock}>
            <Label>This week, by live revision</Label>
            <ul className={s.liveList}>
              {view.live.map((l) => (
                <li key={l.revision} className={s.liveItem}>
                  <Text size="sm" weight="medium"><EntityRef kind="revision" app={view.head.name} id={l.revision} weight="medium" /></Text>
                  <MeanMark cell={l.cell} threshold={def.threshold} readableN={def.readableN} />
                </li>
              ))}
            </ul>
            <Text size="xs" tone="tertiary">{thresholdWords(def)}</Text>
          </div>
          <div className={s.numberBlock}>
            <Label>Judge spend this week</Label>
            <Text size="md" tnum>{def.judge ? formatMoney(view.spend.week) : 'free'}</Text>
            <Text size="xs" tone="tertiary">{def.judge ? `${formatMoney(view.spend.perGrade)} a grade · last week ${formatMoney(view.spend.prior)}` : 'checks only: a grade costs nothing'}</Text>
          </div>
          <div className={s.numberBlock}>
            <Label>Who uses it</Label>
            {view.usedBy.monitors.length === 0 && <Text size="sm" tone="warn">No monitor runs it: nothing grades live conversations with it.</Text>}
            <ul className={s.usedList}>
              {view.usedBy.monitors.map((m) => (
                <li key={m.name} className={s.usedItem}>
                  <Icon icon={m.on ? MonitorIcon : MonitorOff} size="sm" />
                  <RouteLink to={routes.quality(app, `monitors/${m.name}`)}>{m.name}</RouteLink>
                  <Status tone={m.on ? 'live' : 'neutral'} size="sm">{m.on ? 'On' : 'Off'}</Status>
                  <Text size="xs" tone="tertiary">{sampleWords(m.sample)}, {triggerWords(m.trigger)}</Text>
                </li>
              ))}
              {view.usedBy.experiments.map((x) => (
                <li key={x.id} className={s.usedItem}>
                  <Text size="xs" tone="tertiary">experiment</Text>
                  <RouteLink to={routes.quality(app, `experiments/${x.id}`)}>{x.question}</RouteLink>
                </li>
              ))}
              {view.usedBy.benchmarks.map((b) => (
                <li key={b.id} className={s.usedItem}>
                  <Text size="xs" tone="tertiary">benchmark</Text>
                  <RouteLink to={routes.quality(app, `benchmarks/${b.id}`)}>{b.name}</RouteLink>
                </li>
              ))}
            </ul>
          </div>
        </aside>
      </div>
      <section className={s.block} aria-labelledby="eval-trend">
        <div className={s.blockHead}>
          <Title level="section" id="eval-trend">The grade by day</Title>
          <Text size="xs" tone="tertiary">live grades only; replayed ones live on their experiments</Text>
        </div>
        {view.usedBy.monitors.length === 0 && view.trend.series.every((x) => x.points.every((p) => !p))
          ? <Text as="p" tone="tertiary">No grades yet: a monitor has to run this eval before there is anything to draw.</Text>
          : <TrendChart trend={view.trend} label={`${e.name}'s grade`} threshold={def.threshold} readableN={def.readableN} ticks={view.trend.ticks} />}
        <Text as="p" size="xs" tone="tertiary">{EXPLAIN.version}</Text>
        {view.measures.length > 0 && (
          <div className={s.measures}>
            <Text as="p" size="sm" tone="secondary">{EXPLAIN.measure}</Text>
            <div className={s.multiples}>
              {view.measures.map((m) => (
                <div key={m.name} className={s.multiple}>
                  <Label>{m.name}</Label>
                  <TrendChart trend={m.trend} label={m.name} readableN={def.readableN} size="sm" />
                </div>
              ))}
            </div>
          </div>
        )}
      </section>
      <section className={s.block} aria-labelledby="eval-definition">
        <Title level="section" id="eval-definition">How it judges</Title>
        <Explain label="The parts">
          <Term term="Matcher">{EXPLAIN.matcher}</Term>
          <Term term="Check">{EXPLAIN.check}</Term>
          <Term term="Judge">{EXPLAIN.judge}</Term>
        </Explain>
        <dl className={s.defList}>
          <dt><Label>Checks</Label></dt>
          <dd>
            {def.checks.length === 0
              ? <Text size="sm" tone="tertiary">none</Text>
              : <ul className={s.plainList}>{def.checks.map((c) => <li key={checkWords(c)}><Text size="sm">{checkWords(c)}</Text></li>)}</ul>}
          </dd>
          <dt><Label>Judge</Label></dt>
          <dd>
            {def.judge
              ? (
                <span className={s.judge}>
                  <Text size="sm">the “{def.judge.rubric}” rubric, by <Text size="sm" mono>{def.judge.agent}</Text>{def.judge.model && <> on <Text size="sm" mono>{def.judge.model}</Text></>}, reading {contextWords(def.matcher.context)}</Text>
                  <span className={s.scores}>
                    {def.judge.scores.map((sc) => <Tag key={sc} tone={sc === def.judge!.grade ? 'accent' : 'neutral'}>{sc === def.judge!.grade ? `${sc}: the grade` : `${sc}: a measure`}</Tag>)}
                  </span>
                </span>
              )
              : <Text size="sm" tone="tertiary">none: checks only, so it costs nothing</Text>}
          </dd>
          <dt><Label>Grade rule</Label></dt>
          <dd><Text size="sm">{ruleWords(def)}</Text></dd>
          <dt><Label>Passing</Label></dt>
          <dd><Text size="sm">{gradeText(def.threshold)} or more, read once there are {def.readableN} grades</Text></dd>
        </dl>
        <JsonInput label="The definition, as the CLI wrote it" value={JSON.stringify(def, null, 2)} onChange={() => {}} readOnly lines={14} hint="Read-only: an edit is a new version, made with the CLI (below)." />
      </section>
      <section className={s.block} aria-labelledby="eval-grades">
        <div className={s.blockHead}>
          <Title level="section" id="eval-grades">Recent grades</Title>
          <Text size="xs" tone="tertiary">newest first · a session opens at the slice in its Ledger</Text>
        </div>
        <GradesTable app={app} grades={view.recent} asOf={view.asOf} label={`${e.name}'s recent grades`} thresholdOf={() => def.threshold} show={{ revision: true, monitor: true, measures: view.measures.length > 0 }} />
      </section>
      <section className={s.block} aria-labelledby="eval-versions">
        <Title level="section" id="eval-versions">Versions</Title>
        <ol className={s.versions}>
          {view.versions.map((v) => (
            <li key={v.version} className={s.version}>
              <Tag mono>{v.version}</Tag>
              <Text size="sm">{v.change}</Text>
              <Text size="xs" tone="tertiary">by {v.by} <Time form="relative" at={v.at} now={view.asOf} size="xs" /></Text>
            </li>
          ))}
        </ol>
      </section>
      <Recipes
        id="eval-recipes"
        title="Changing it, and where else it fires"
        note="An edit makes a new version (grades keep the version they were taken by). Finding matches reads past conversations and grades nothing."
        lines={[
          { what: 'Edit, with the current values', line: recipes.setEval(app, e.name, def) },
          { what: 'Find matches over the last week', line: `arbor quality eval matches ${e.name} --app ${app}` },
        ]}
      />
      <a className={s.backLink} href={href(routes.quality(app, 'evals'))}>All evals</a>
    </div>
  );
}
