/*
 * The experiment's two list pages (docs/2026-11-07-design-console-pages.md §3.7.5 "Candidates",
 * "Cases"), both on the experiment's view (view/quality/experiments/{id}:
 * its candidates, its cases and the gather's new matches; the views' own
 * reads, …/candidates and …/cases, are the same rows).
 *
 * Candidates: Evaluate. Question: what have we tried, and what is live?
 *   head        the eyebrow `App · Quality · Experiment · Candidates`, the
 *               question, the fact line (the base once; live · dropped).
 *   dominant    every candidate newest first, dropped ones greyed and shown
 *               (this is the history page): its number, the keys it changes as
 *               a minified diff, its note, the runs it was in, its best delta,
 *               its status; Drop on a live one, Restore on a dropped one.
 *   recipes     New candidate: the overlay is written with the CLI.
 *
 * Cases: Evaluate, Find. Question: what examples is this change tested
 * against, and are there more out there?
 *   head        the eyebrow `… · Cases`, the question, the fact line (tuning ·
 *               confirmation).
 *   above       the gather in plain words; the new matches since it last ran
 *               with Gather, and Keep or Skip on each.
 *   dominant    the cases: number, when kept, the session at the slice, found
 *               by, the role; Mark as confirmation (or tuning) and Remove on
 *               each; a row opens the case's drawer (?peek=case:<id>).
 *
 * Responsive: 1024 the note column goes (the drawer has it); 768 the runs
 * column goes; 390 a candidate on three lines (number and status; the diff;
 * the delta and the verb).
 */
import {
  Button, Drawer, DrawerHead, Label, Status, Text, Time, Title, type StatusTone,
} from '../../..';
import { cn } from '../../../cn';
import { useQueryState } from '../../../console/query';
import { routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { experimentLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import { QUALITY_ROUTES, type Candidate, type ExperimentView } from '../../../data/qualityViews';
import { CaseFoot, CasePeek, CasesTable, Changes, Delta, Terms, casePath, pageHref, peekOf } from './Offline';
import { Explain, Fact, PEEK, QualityHead, Recipes, RouteLink, would } from './QualityCommon';
import { EXPLAIN, recipes } from './words';
import { GatherLine } from './Experiment';
import s from './Quality.module.css';

export function AppExperimentCandidates({ name, id }: { name: string; id: string }) {
  const q = useView(['app.quality.experiment', name, id], experimentLoaders(name, id));
  if (q.isPending) return <ViewLoading what="the candidates" />;
  if (q.isError) return <ViewFailed what={`The experiment ${id}`} error={q.error} source={q.source} />;
  return <CandidatesBody view={q.data} />;
}

export function AppExperimentCases({ name, id }: { name: string; id: string }) {
  const q = useView(['app.quality.experiment', name, id], experimentLoaders(name, id));
  if (q.isPending) return <ViewLoading what="the cases" />;
  if (q.isError) return <ViewFailed what={`The experiment ${id}`} error={q.error} source={q.source} />;
  return <CasesBody view={q.data} />;
}

const CANDIDATE_STATUS: Record<Candidate['status'], { word: string; tone: StatusTone }> = {
  proposed: { word: 'Not run', tone: 'warn' }, run: { word: 'Live', tone: 'live' }, dropped: { word: 'Dropped', tone: 'neutral' }, promoted: { word: 'Promoted', tone: 'ok' },
};

/** Drop or Restore: what it would call. */
export function dropOrRestore(app: string, experiment: string, c: Pick<Candidate, 'id' | 'status'>) {
  const restore = c.status === 'dropped';
  // TODO: quality.candidate.drop / .restore (the evals module's routes)
  would(restore ? QUALITY_ROUTES.candidateRestore : QUALITY_ROUTES.candidateDrop, restore ? 'restore the candidate' : 'drop the candidate', { app, experiment, candidate: c.id });
}

export function CandidatesBody({ view }: { view: ExperimentView }) {
  const app = view.head.name;
  const x = view.experiment;
  const live = view.candidates.filter((c) => c.status !== 'dropped').length;
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.candidates"
        eyebrow="App · Quality · Experiment · Candidates"
        title={x.question}
        facts={(
          <>
            <span>base <Fact>{x.base}</Fact></span>
            <span><Fact>{live}</Fact> live</span>
            <span><Fact>{view.candidates.length - live}</Fact> dropped</span>
            <span><RouteLink to={routes.quality(app, `experiments/${x.id}`)}>the experiment</RouteLink></span>
          </>
        )}
      />
      <Explain>
        <Terms items={[['Candidate', EXPLAIN.candidate], ['Dropped', 'A dropped candidate did not work out: it is hidden from the experiment’s scorecard but kept here and in the run history, and Restore brings it back.'], ['Best delta', 'The most its objective score beat the base by, over the runs it was in: one number for “did it ever help”.']]} />
      </Explain>
      <section className={s.block} aria-labelledby="cand-list">
        <Title level="section" id="cand-list">Every candidate</Title>
        <div className={s.tableHost}>
          <table className={cn(s.table, s.candidates)} aria-labelledby="cand-list">
            <thead>
              <tr>
                <th scope="col"><Label>Candidate</Label></th>
                <th scope="col" className={s.cDiff}><Label>Keys changed on {x.base}</Label></th>
                <th scope="col" className={s.cNote}><Label>Why</Label></th>
                <th scope="col" className={s.cRuns}><Label>Runs</Label></th>
                <th scope="col" className={s.num}><Label>Best delta</Label></th>
                <th scope="col" className={s.cVerb}><span className={s.hidden}>Drop or restore</span></th>
              </tr>
            </thead>
            <tbody>
              {view.candidates.map((c) => {
                const st = CANDIDATE_STATUS[c.status];
                return (
                  <tr key={c.id} className={s.candidateRow} data-dropped={c.status === 'dropped' || undefined}>
                    <th scope="row">
                      <span className={s.candidateName}>
                        <Text weight="medium">{c.id}</Text>
                        <Status tone={st.tone} size="sm">{st.word}</Status>
                        <Text size="xs" tone="tertiary">{c.by} <Time form="relative" at={c.at} now={view.asOf} size="xs" /></Text>
                      </span>
                    </th>
                    <td className={s.cDiff}><Changes changes={c.changes} /></td>
                    <td className={s.cNote}><Text size="sm" tone="secondary">{c.note}</Text></td>
                    <td className={s.cRuns}><Text size="sm" tone={c.runs.length ? 'secondary' : 'tertiary'} tnum>{c.runs.length ? c.runs.map((r) => `run ${r}`).join(', ') : 'none'}</Text></td>
                    <td className={s.num}>{c.best !== undefined ? <Delta d={c.best} size="sm" /> : <Text size="xs" tone="tertiary">—</Text>}</td>
                    <td className={s.cVerb}>
                      {c.status !== 'promoted' && <Button size="sm" variant="tertiary" onClick={() => dropOrRestore(app, x.id, c)} aria-label={`${c.status === 'dropped' ? 'Restore' : 'Drop'} ${c.id}`}>{c.status === 'dropped' ? 'Restore' : 'Drop'}</Button>}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>
      <Recipes
        id="cand-recipes"
        title="A new candidate"
        note="A candidate is the keys it changes on the base: written with the CLI (the probe's change form is the other way in). It is never edited; a tweak is a new one."
        lines={[{ what: 'Add a candidate', line: recipes.newCandidate(app, x.id) }, ...view.candidates.slice(0, 1).map((c) => ({ what: c.status === 'dropped' ? `Restore ${c.id}` : `Drop ${c.id}`, line: recipes.dropCandidate(app, x.id, c.id, c.status === 'dropped') }))]}
      />
    </div>
  );
}

export function CasesBody({ view }: { view: ExperimentView }) {
  const qs = useQueryState();
  const app = view.head.name;
  const x = view.experiment;
  const peek = peekOf(qs.get(PEEK));
  const openCase = peek?.kind === 'case' ? view.cases?.find((c) => c.id === peek.case) : undefined;
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.cases"
        eyebrow="App · Quality · Experiment · Cases"
        title={x.question}
        facts={(
          <>
            <span><Fact>{x.cases.tuning}</Fact> tuning</span>
            <span><Fact>{x.cases.confirmation}</Fact> confirmation</span>
            <span><RouteLink to={routes.quality(app, `experiments/${x.id}`)}>the experiment</RouteLink></span>
          </>
        )}
      />
      <Explain>
        <Terms items={[['Case', EXPLAIN.case], ['Gather', EXPLAIN.gather], ['Confirmation cases', EXPLAIN.confirmation]]} />
      </Explain>
      <section className={s.block} aria-labelledby="cases-gather">
        <div className={s.blockHead}>
          <Title level="section" id="cases-gather">New matches</Title>
          <Button size="sm" onClick={() => {
            // TODO: quality.experiment.gather (the evals module's route: re-runs the saved find-matches query)
            would(QUALITY_ROUTES.experimentGather, 'gather again', { app, experiment: x.id });
          }}>Gather</Button>
        </div>
        <GatherLine x={x} asOf={view.asOf} />
        {view.matches.length === 0
          ? <Text as="p" tone="tertiary">Nothing new since the last gather.</Text>
          : (
            <ul className={s.matchList} aria-label="New matches">
              {view.matches.map((m) => (
                <li key={m.id} className={s.matchItem}>
                  <RouteLink to={routes.step(app, m.session.id, m.slice.from)}>{m.session.label}</RouteLink>
                  <Text size="xs" tone="tertiary" tnum>{m.slice.to !== undefined ? `steps ${m.slice.from}–${m.slice.to}` : `at ${m.slice.from}`}</Text>
                  <Text size="xs" tone="secondary">{m.preview ?? ''}</Text>
                  {m.at ? <Time form="relative" at={m.at} now={view.asOf} size="xs" /> : <span />}
                  <span className={s.askButtons}>
                    <Button size="sm" onClick={() => would(QUALITY_ROUTES.matchKeep, 'keep the match as a case', { app, experiment: x.id, match: m.id })}>Keep</Button>
                    <Button size="sm" variant="tertiary" onClick={() => would(QUALITY_ROUTES.matchSkip, 'skip the match', { app, experiment: x.id, match: m.id })}>Skip</Button>
                  </span>
                </li>
              ))}
            </ul>
          )}
      </section>
      <section className={s.block} aria-labelledby="cases-list">
        <div className={s.blockHead}>
          <Title level="section" id="cases-list">The cases</Title>
          <Text size="xs" tone="tertiary">a row opens the case</Text>
        </div>
        {view.cases === undefined && <Text as="p" tone="tertiary">The experiment’s view does not list its cases; the module’s cases view names them without the numbers and provenance this table draws.</Text>}
        <CasesTable cases={view.cases ?? []} onOpen={(id) => qs.set({ [PEEK]: `case:${id}` })} label="The experiment's cases" asOf={view.asOf} />
      </section>
      <Recipes id="cases-recipes" title="Gather, as the CLI says it" lines={[{ what: 'Gather', line: recipes.gather(app, x.id) }]} />
      <Drawer open={openCase !== undefined} onClose={() => qs.close(PEEK)}>
        {openCase && (
          <>
            <DrawerHead kind="Case" title={`Case #${openCase.number}`} page={{ href: pageHref(app, casePath(openCase)), label: 'Open page' }} />
            <CasePeek app={app} c={openCase} />
            <CaseFoot app={app} c={openCase} />
          </>
        )}
      </Drawer>
    </div>
  );
}
