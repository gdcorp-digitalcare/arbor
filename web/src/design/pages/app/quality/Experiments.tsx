/*
 * The app's Experiments (docs/2026-11-07-design-console-pages.md §3.7.5 "Experiments"):
 * Evaluate, Ship. Question: what changes are we trying, and is any of them
 * ready to promote? It reads one view, view/quality/experiments
 * (docs/2026-11-08-design-console-views.md §4.1).
 *
 *   head        the eyebrow `App · Quality · Experiments`, the app's title row,
 *               the fact line. No action bar: a new experiment is the CLI's
 *               recipe (the usual entrance is Formalize on a probe).
 *   above       the totals in one line (open · awaiting a run · ready), ready
 *               marked as a nudge, never a gate; then the plain paragraph:
 *               what an experiment is and its steps (probe → formalize →
 *               gather → run → drop or promote), each term explained.
 *   the list    the dominant: the open experiments newest first, one row each:
 *               the question (to its page) and its stage; the base and the
 *               current candidate (`c3 · 3 keys`, dropped before it); the cases
 *               (tuning · confirmation); the latest run's verdict against the
 *               baseline (`c2 best, +0.05 · better on 2 of 2`, or not run
 *               yet) with its cost. Concluded ones greyed and hidden behind a
 *               switch, as archived sessions are.
 *   recipes     New experiment.
 *
 * Responsive (a container query on the page's root): 1440 every column; 1024
 * the cases column goes (the experiment's page has them); 768 the cost goes,
 * the candidate under the question; 390 a row on three lines (the question and
 * its stage; base and candidate; the verdict).
 */
import { useState } from 'react';
import { Label, Money, Status, Switch, Text, Time, Title, type StatusTone } from '../../..';
import { cn } from '../../../cn';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { experimentsLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import type { ExperimentRow, ExperimentStage, ExperimentsView } from '../../../data/qualityViews';
import { AppFacts, AppState, Explain, Fact, QualityHead, Recipes } from './QualityCommon';
import { Delta, Terms } from './Offline';
import { EXPLAIN, recipes } from './words';
import s from './Quality.module.css';

export function AppExperiments({ name }: { name: string }) {
  const q = useView(['app.quality.experiments', name], experimentsLoaders(name));
  if (q.isPending) return <ViewLoading what="the experiments" />;
  if (q.isError) return <ViewFailed what="The app's experiments" error={q.error} source={q.source} />;
  return <AppExperimentsBody view={q.data} />;
}

/** Each stage's word and tone: ready is the nudge (the good ink), a run to read is news, awaiting a run waits on someone. */
export const STAGE: Record<ExperimentStage, { word: string; tone: StatusTone; says: string }> = {
  awaiting_run: { word: 'Awaiting a run', tone: 'warn', says: 'its newest candidate has never been run' },
  to_read: { word: 'Run to read', tone: 'live', says: 'a run finished; read it, then tweak, drop or Confirm' },
  ready: { word: 'Ready', tone: 'ok', says: 'confirmed: the confirmation cases graded, green on every deciding eval' },
  concluded: { word: 'Concluded', tone: 'neutral', says: 'promoted or abandoned; the record is kept' },
};

export function AppExperimentsBody({ view }: { view: ExperimentsView }) {
  const app = view.head.name;
  const [concluded, setConcluded] = useState(false);
  const t = view.totals;
  const rows = view.experiments.filter((x) => concluded || x.stage !== 'concluded');
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.experiments"
        eyebrow="App · Quality · Experiments"
        title={app}
        marks={<AppState head={view.head} />}
        facts={(
          <>
            <AppFacts head={view.head} />
            <span><Fact>{t.open}</Fact> open</span>
            {t.concluded > 0 && <span><Fact>{t.concluded}</Fact> concluded</span>}
          </>
        )}
      />
      <div className={s.totals} role="group" aria-label="Where they stand">
        <div className={s.total}><Label>Open</Label><Text size="xl" tnum>{t.open}</Text><Text size="xs" tone="tertiary">being tried now</Text></div>
        <div className={s.total}><Label>Awaiting a run</Label><Text size="xl" tnum>{t.awaitingRun}</Text><Text size="xs" tone="tertiary">a candidate never run</Text></div>
        <div className={s.total}><Label>Ready</Label><Text size="xl" tnum tone={t.ready > 0 ? 'ok' : 'primary'}>{t.ready}</Text><Text size="xs" tone="tertiary">confirmed; promoting is still yours</Text></div>
      </div>
      <Explain>
        <Terms items={[
          ['Experiment', <>{EXPLAIN.experiment} It holds one question, the change being tried, the conversations it is tried on, and every run’s result.</>],
          ['The steps', 'A probe answers one what-if on one conversation; formalize it and it becomes an experiment. The gather finds more conversations like it and keeps them as cases. A run replays every case with and without each candidate; the evals grade every replay. A candidate that does not help is dropped and tweaked into a new one; the winner is confirmed on cases it was never tuned on, then promoted into the draft.'],
          ['Candidate', EXPLAIN.candidate],
          ['Confirmation cases', EXPLAIN.confirmation],
        ]} />
      </Explain>
      <section className={s.block} aria-labelledby="experiments-list">
        <div className={s.blockHead}>
          <Title level="section" id="experiments-list">Experiments</Title>
          {t.concluded > 0 && <Switch checked={concluded} onChange={setConcluded} label={`Show concluded (${t.concluded})`} />}
        </div>
        {rows.length === 0
          ? <Text as="p" tone="tertiary">No experiment is open. The usual way in is a probe: try a change on one conversation, then Formalize it.</Text>
          : (
            <div className={s.tableHost}>
              <table className={cn(s.table, s.experiments)} aria-labelledby="experiments-list">
                <thead>
                  <tr>
                    <th scope="col" className={s.cQuestion}><Label>Question · stage</Label></th>
                    <th scope="col" className={s.cCandidate}><Label>Base · candidate</Label></th>
                    <th scope="col" className={cn(s.num, s.cCases)}><Label>Cases</Label></th>
                    <th scope="col" className={s.cVerdict}><Label>Latest run</Label></th>
                    <th scope="col" className={cn(s.num, s.cCost)}><Label>Spent</Label></th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((x) => <ExperimentLine key={x.id} app={app} x={x} asOf={view.asOf} />)}
                </tbody>
              </table>
            </div>
          )}
      </section>
      <Recipes id="experiments-recipes" title="A new experiment" note="An experiment is a question, a base, the eval whose condition gathers its cases, and the evals that decide: a form we do not build. The usual entrance is Formalize on a probe." lines={[{ what: 'Start an experiment', line: recipes.newExperiment(app) }, { what: 'Or probe first', line: recipes.probe(app) }]} />
    </div>
  );
}

function ExperimentLine({ app, x, asOf }: { app: string; x: ExperimentRow; asOf: string }) {
  const st = STAGE[x.stage];
  return (
    <tr className={s.experimentRow} data-concluded={x.stage === 'concluded' || undefined}>
      <th scope="row" className={s.cQuestion}>
        <span className={s.question}>
          <a className={s.nameLink} href={href(routes.quality(app, `experiments/${x.id}`))}><Text weight="medium">{x.question}</Text></a>
          <span className={s.questionMeta}>
            <Status tone={st.tone} size="sm">{st.word}</Status>
            <Text size="xs" tone="tertiary">opened{x.by ? ` by ${x.by}` : ''} <Time form="relative" at={x.opened} now={asOf} size="xs" /></Text>
          </span>
        </span>
      </th>
      <td className={s.cCandidate}>
        <Text size="sm">{x.base}</Text>
        {x.current && <Text size="sm"> · <Text size="sm" weight="medium">{x.current.id}</Text></Text>}
        <span className={s.sub}><Text size="xs" tone="tertiary">{x.current ? `${x.current.keys} ${x.current.keys === 1 ? 'key' : 'keys'} changed` : 'no live candidate'}{x.dropped > 0 ? ` · ${x.dropped} dropped` : ''}</Text></span>
      </td>
      <td className={cn(s.num, s.cCases)}><Text size="sm" tnum>{x.cases.total ?? x.cases.tuning ?? 0}</Text>{x.cases.confirmation !== undefined && <> <Text size="xs" tone="tertiary" tnum>+ {x.cases.confirmation} held back</Text></>}</td>
      <td className={s.cVerdict}>
        {x.latest
          ? (
            <span className={s.verdict}>
              <Text size="sm">{x.latest.best} best <Delta d={x.latest.delta} size="sm" /></Text>
              <Text size="xs" tone="tertiary">better on {x.latest.better} of {x.latest.of} deciding evals{x.latest.number !== undefined ? ` · run ${x.latest.number}` : ''}{x.latest.at && <> <Time form="relative" at={x.latest.at} now={asOf} size="xs" /></>}{x.stage === 'awaiting_run' ? ` · ${x.current?.id ?? 'the new candidate'} not run yet` : ''}{x.confirmed ? ` · confirmed${x.confirmed.green === undefined ? '' : x.confirmed.green ? ' green' : ' not green'}` : ''}</Text>
            </span>
          )
          : <Text size="sm" tone="tertiary">not run yet</Text>}
      </td>
      <td className={cn(s.num, s.cCost)}><Money micros={x.spend} /></td>
    </tr>
  );
}
