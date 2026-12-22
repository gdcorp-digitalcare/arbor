/*
 * The experiment (docs/2026-11-07-design-console-pages.md §3.7.5 "The experiment"): Evaluate,
 * Ship. Question: where is this experiment, is quality going up, and do I run,
 * promote, or stop? It reads one view, view/quality/experiments/{id}
 * (docs/2026-11-08-design-console-views.md §4.1); its drawers read the run and the cell.
 *
 *   head        the eyebrow `App · Quality · Experiment`, the question as the
 *               title with its stage (and Confirmed once it is), the fact line
 *               (the base, who opened it and when, spend so far, the app), then
 *               the action bar: Run, Confirm, Promote, Abandon. Run opens a
 *               light form (which candidates, which evals; the CLI line under
 *               it, filled in); Confirm and Promote ask once, inline, with what
 *               they cost or change; Abandon asks once.
 *   above       the plain paragraph (base, candidate, objective, confirmation,
 *               in a line each); the live candidates as a strip (`c3 · 3 keys`),
 *               each opening its diff in a drawer (?peek=candidate:c3), with a
 *               link to every candidate (the Candidates page, where Drop and
 *               Restore live); the gather in plain words linking to the Cases.
 *   dominant    two halves of one block. Left, the scorecard of the latest
 *               run: rows the deciding evals (heaviest first), columns the
 *               baseline and each live candidate (dropped ones hidden), a cell
 *               the mean and count against the eval's line with its delta, the
 *               measures as a thin line under their eval, cost per column; set
 *               apart under it, the confirmation band (not confirmed yet, or
 *               its verdict). Right, the lineage: per deciding eval the
 *               baseline and the best candidate of each run.
 *   below       the run history (a line opens the run's drawer, ?peek=run:<id>,
 *               whose grid's cells open the cell's, ?peek=cell:…); the deciding
 *               evals with their weights; the CLI line of every verb.
 *
 * Departure from the card: Drop and Restore are on the Candidates page (the
 * card's "candidate manipulation lives on their list pages"), reached from the
 * strip; the brief asked for them here, the card keeps them off this page.
 *
 * Responsive (a container query on the page's root): 1440 the scorecard beside
 * the lineage; 1024 the lineage under it, two across; 768 the measures go from
 * the scorecard, the lineage one per row; 390 one column, the scorecard scrolls
 * inside its block past three arms, the run history two lines a row.
 */
import { useState } from 'react';
import {
  ActionBar, Button, Drawer, DrawerBody, DrawerFoot, DrawerHead, DrawerSection, EntityRef, Label, Money, Status, Switch, Text, Time, Title,
} from '../../..';
import { cn } from '../../../cn';
import { formatMoney } from '../../../values/format';
import { useQueryState } from '../../../console/query';
import { routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { experimentLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import { QUALITY_ROUTES, type Candidate, type DecidingEval, type ExperimentView, type Scorecard } from '../../../data/qualityViews';
import { Lineage } from './Charts';
import { STAGE } from './Experiments';
import { CasePeek, CellPeek, Changes, Delta, RunPeek, RunsList, Terms, casePath, pageHref, peekOf, runPath } from './Offline';
import { Explain, Fact, PEEK, QualityHead, Recipes, RouteLink, would } from './QualityCommon';
import { EXPLAIN, boundsWords, deltaText, gradeText, listWords, recipes, whenWords } from './words';
import s from './Quality.module.css';

export function AppExperiment({ name, id }: { name: string; id: string }) {
  const q = useView(['app.quality.experiment', name, id], experimentLoaders(name, id));
  if (q.isPending) return <ViewLoading what="the experiment" />;
  if (q.isError) return <ViewFailed what={`The experiment ${id}`} error={q.error} source={q.source} />;
  return <AppExperimentBody view={q.data} />;
}

type Asking = 'confirm' | 'promote' | 'abandon' | null;

export function AppExperimentBody({ view }: { view: ExperimentView }) {
  const qs = useQueryState();
  const app = view.head.name;
  const x = view.experiment;
  const peek = peekOf(qs.get(PEEK));
  const [asking, setAsking] = useState<Asking>(null);
  const live = view.candidates.filter((c) => c.status !== 'dropped' && c.status !== 'promoted');
  const best = x.latest && live.some((c) => c.id === x.latest!.best) ? x.latest.best : live[0]?.id;
  const st = STAGE[x.stage];
  const open = (p: string) => qs.set({ [PEEK]: p });
  const openCase = peek?.kind === 'case' ? view.cases?.find((c) => c.id === peek.case) : undefined;
  const openCandidate = peek?.kind === 'candidate' ? view.candidates.find((c) => c.id === peek.candidate) : undefined;
  const runOf = (id: string) => view.runs.find((r) => r.id === id);
  const latestCost = view.runs.find((r) => r.kind === 'run');
  const perReplay = latestCost?.progress ? latestCost.cost / Math.max(1, latestCost.progress.of) : 0;
  const confirmCost = perReplay * (x.cases.confirmation ?? 0) * 2;
  const concluded = x.stage === 'concluded';

  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.experiment"
        eyebrow="App · Quality · Experiment"
        title={x.question}
        marks={<><Status tone={st.tone}>{st.word}</Status>{x.confirmed && <Status tone={x.confirmed.green === false ? 'warn' : 'ok'}>{x.confirmed.green === false ? 'Confirmed, not green' : 'Confirmed'}</Status>}</>}
        facts={(
          <>
            <span>base <Fact>{x.base}</Fact></span>
            <span>opened{x.by ? <> by <Fact>{x.by}</Fact></> : null} <Time form="relative" at={x.opened} now={view.asOf} size="sm" /></span>
            <span>spent <Fact>{formatMoney(x.spend)}</Fact></span>
            <span>app <RouteLink to={routes.quality(app, 'experiments')}>{app}</RouteLink></span>
          </>
        )}
        actionsLabel="Experiment actions"
        actions={concluded ? undefined : asking ? (
          <AskBar
            asking={asking}
            words={asking === 'confirm'
              ? `Confirm grades the ${x.cases.confirmation !== undefined ? `${x.cases.confirmation} ` : ''}confirmation ${x.cases.confirmation === 1 ? 'case' : 'cases'} under ${x.base} and ${best ?? 'the best candidate'}${x.cases.confirmation !== undefined ? `: about ${formatMoney(confirmCost)}` : ''}. They are graded once; after this they no longer count as unseen.`
              : asking === 'promote'
                ? `Promote ${best}: its ${view.candidates.find((c) => c.id === best)?.changes.length ?? 0} keys go into ${app}'s draft. The experiment concludes; nothing goes live until the draft is published.`
                : 'Abandon: the experiment concludes with no candidate promoted. Its runs and cases are kept.'}
            onYes={() => {
              // TODO: quality.experiment.confirm / .promote / .abandon (the evals module's routes)
              if (asking === 'confirm') would(QUALITY_ROUTES.experimentConfirm, 'confirm the experiment', { app, experiment: x.id });
              if (asking === 'promote') would(QUALITY_ROUTES.experimentPromote, 'promote the candidate into the draft', { app, experiment: x.id, candidate: best });
              if (asking === 'abandon') would(QUALITY_ROUTES.experimentAbandon, 'abandon the experiment', { app, experiment: x.id });
              setAsking(null);
            }}
            onNo={() => setAsking(null)}
          />
        ) : (
          <ActionBar label="Experiment actions">
            {x.stage === 'awaiting_run' ? <Button variant="primary" onClick={() => open('form:run')}>Run</Button> : <Button onClick={() => open('form:run')}>Run</Button>}
            <Button onClick={() => setAsking('confirm')} disabled={live.length === 0 || x.cases.confirmation === 0}>Confirm</Button>
            {x.stage === 'ready'
              ? <Button variant="primary" onClick={() => setAsking('promote')} disabled={!best}>{best ? `Promote ${best}` : 'Promote'}</Button>
              : <Button onClick={() => setAsking('promote')} disabled={!best}>{best ? `Promote ${best}` : 'Promote'}</Button>}
            <Button variant="tertiary" danger onClick={() => setAsking('abandon')}>Abandon</Button>
          </ActionBar>
        )}
      />
      {x.stage === 'ready' && <Text as="p" size="sm" tone="ok">Confirmed: {best} held up on the confirmation cases, green on every deciding eval. Promoting it is still a person’s call.</Text>}
      {x.stage === 'awaiting_run' && <Text as="p" size="sm" tone="warn">{x.current?.id ?? 'The newest candidate'} has not been run yet: Run gives it a result against the base.</Text>}
      {x.note && <Text as="p" tone="secondary">{x.note}</Text>}
      <Explain>
        <Terms items={[
          ['Base', EXPLAIN.base],
          ['Candidate', EXPLAIN.candidate],
          ['Objective', <>{EXPLAIN.objective} Here: {x.decides.map((d) => (d.weight !== undefined ? `${d.eval} × ${d.weight}` : d.eval)).join(', ')}{x.costWeight !== undefined ? `, less ${x.costWeight} per dollar a replay costs` : ''}.</>],
          ['Confirmation cases', EXPLAIN.confirmation],
        ]} />
      </Explain>

      <div className={s.strip}>
        <section className={s.stripPart} aria-labelledby="exp-candidates">
          <div className={s.blockHead}>
            <Title level="section" id="exp-candidates">Live candidates</Title>
            <RouteLink to={routes.quality(app, `experiments/${x.id}/candidates`)}>All {view.candidates.length} candidates{x.dropped > 0 ? `, ${x.dropped} dropped` : ''}</RouteLink>
          </div>
          <ul className={s.candidateStrip}>
            {live.map((c) => (
              <li key={c.id}>
                <button type="button" className={s.candidateChip} onClick={() => open(`candidate:${c.id}`)} aria-label={`${c.id}, ${c.changes.length} keys changed: open its diff`}>
                  <Text weight="medium">{c.id}</Text>
                  <Text size="xs" tone="tertiary">{c.changes.length} {c.changes.length === 1 ? 'key' : 'keys'} changed</Text>
                  {c.best !== undefined && <Delta d={c.best} />}
                </button>
              </li>
            ))}
            {live.length === 0 && <li><Text size="sm" tone="tertiary">No live candidate: add one with the CLI.</Text></li>}
          </ul>
        </section>
        <section className={s.stripPart} aria-labelledby="exp-gather">
          <div className={s.blockHead}>
            <Title level="section" id="exp-gather">The gather</Title>
            <RouteLink to={routes.quality(app, `experiments/${x.id}/cases`)}>{casesCount(x.cases)}</RouteLink>
          </div>
          <GatherLine x={x} asOf={view.asOf} />
        </section>
      </div>

      <section className={s.block} aria-labelledby="exp-evidence">
        <Title level="section" id="exp-evidence">Is it getting better</Title>
        <div className={s.halves}>
          <div className={s.half}>
            {view.scorecard ? <ScorecardTable app={app} sc={view.scorecard} decides={x.decides} title={`Run ${view.scorecard.run}, on the ${x.cases.tuning !== undefined ? `${x.cases.tuning} ` : ''}tuning cases`} onRun={() => { const r = view.runs.find((k) => k.kind === 'run' && k.number === view.scorecard!.run); if (r) open(`run:${r.id}`); }} /> : <Text as="p" tone="tertiary">Not run yet: Run replays the cases under the base and each candidate.</Text>}
            <div className={s.confirmBand}>
              <Label>Confirmation cases</Label>
              {view.confirmation
                ? (
                  <>
                    <Text as="p" size="sm" tone={view.confirmation.green ? 'ok' : 'warn'}>
                      Confirmed <Time form="relative" at={view.confirmation.at} now={view.asOf} size="sm" />{view.confirmation.green === undefined ? '.' : view.confirmation.green ? ': green on every deciding eval, and at or over the base.' : ': not green on every deciding eval.'}
                    </Text>
                    <ScorecardTable app={app} sc={view.confirmation} decides={x.decides} title={`On the ${x.cases.confirmation !== undefined ? `${x.cases.confirmation} ` : ''}confirmation cases`} compact />
                  </>
                )
                : <Text as="p" size="sm" tone="tertiary">Not confirmed yet. {x.cases.confirmation !== undefined ? `${x.cases.confirmation} ${x.cases.confirmation === 1 ? 'case is' : 'cases are'}` : 'The confirmation cases are'} held back; Confirm grades them once, when a candidate looks like the winner.</Text>}
            </div>
          </div>
          <div className={s.half}>
            <Label>Across the runs</Label>
            <Text as="p" size="xs" tone="tertiary">Per deciding eval, the base’s mean (dashed) and the best candidate’s in each run: rising means the tweaks are working.</Text>
            {view.lineage[0]?.points.length
              ? (
                <div className={s.lineages}>
                  {view.lineage.map((l) => <Lineage key={l.eval} evalName={l.eval} points={l.points} threshold={x.decides.find((d) => d.eval === l.eval)?.threshold} />)}
                </div>
              )
              : <Text as="p" size="sm" tone="tertiary">No run yet.</Text>}
          </div>
        </div>
      </section>

      <section className={s.block} aria-labelledby="exp-runs">
        <div className={s.blockHead}>
          <Title level="section" id="exp-runs">Runs</Title>
          <Text size="xs" tone="tertiary">newest first · a run opens its grid</Text>
        </div>
        <Explain label="Run"><Terms items={[['Run', EXPLAIN.run], ['Replay', EXPLAIN.replay]]} /></Explain>
        <RunsList runs={view.runs} onOpen={(id) => open(`run:${id}`)} asOf={view.asOf} label="The run history" />
      </section>

      <section className={s.block} aria-labelledby="exp-decides">
        <Title level="section" id="exp-decides">The deciding evals</Title>
        <ul className={s.usedList}>
          {x.decides.map((d) => (
            <li key={d.eval} className={s.usedItem}>
              <RouteLink to={routes.quality(app, `evals/${d.eval}`)}>{d.eval}</RouteLink>
              <Text size="xs" tone="tertiary">{decidingWords(d)}</Text>
            </li>
          ))}
        </ul>
      </section>

      <Recipes
        id="exp-recipes"
        title="Every verb, as the CLI says it"
        note="The verbs above call these; writing a candidate's overlay or changing the evals that decide is the CLI's alone."
        lines={[
          { what: 'Run', line: recipes.runExperiment(app, x.id, live.map((c) => c.id), x.decides.map((d) => d.eval)) },
          { what: 'Confirm', line: recipes.confirm(app, x.id) },
          ...(best ? [{ what: 'Promote', line: recipes.promote(app, x.id, best) }] : []),
          { what: 'Abandon', line: recipes.abandon(app, x.id) },
          { what: 'A new candidate', line: recipes.newCandidate(app, x.id) },
        ]}
      />

      <Drawer open={peek?.kind === 'form'} onClose={() => qs.close(PEEK)}>
        <DrawerHead kind="Experiment" title="Run" />
        {peek?.kind === 'form' && <RunForm app={app} view={view} live={live} onDone={() => qs.close(PEEK)} />}
      </Drawer>
      <Drawer open={openCandidate !== undefined} onClose={() => qs.close(PEEK)}>
        {openCandidate && (
          <>
            <DrawerHead kind="Candidate" title={`${openCandidate.id} on ${x.base}`} state={<Status tone={openCandidate.status === 'dropped' ? 'neutral' : openCandidate.status === 'promoted' ? 'ok' : 'live'} size="sm">{openCandidate.status}</Status>} page={{ href: pageHref(app, `experiments/${x.id}/candidates/${openCandidate.id}`), label: 'Open page' }} />
            <CandidatePeek app={app} c={openCandidate} base={x.base} />
          </>
        )}
      </Drawer>
      <Drawer open={peek?.kind === 'run'} onClose={() => qs.close(PEEK)}>
        {peek?.kind === 'run' && <DrawerHead kind="Run" title={runTitle(runOf(peek.run))} page={runOf(peek.run) ? { href: pageHref(app, runPath(runOf(peek.run)!)), label: 'Open page' } : undefined} />}
        {peek?.kind === 'run' && <RunPeek app={app} run={peek.run} onCell={(c, a) => open(`cell:${peek.run}:${c}:${a}`)} />}
      </Drawer>
      <Drawer open={peek?.kind === 'cell'} onClose={() => qs.close(PEEK)}>
        {peek?.kind === 'cell' && (
          <DrawerHead
            kind="Cell"
            title={view.cases?.find((c) => c.id === peek.case) ? `Case #${view.cases.find((c) => c.id === peek.case)!.number} under ${peek.arm}` : `A case under ${peek.arm}`}
            page={runOf(peek.run) ? { href: pageHref(app, `${runPath(runOf(peek.run)!)}/${view.cases?.find((c) => c.id === peek.case)?.number ?? ''}/${peek.arm}`), label: 'Open page' } : undefined}
          />
        )}
        {peek?.kind === 'cell' && <CellPeek app={app} run={peek.run} kase={peek.case} arm={peek.arm} />}
      </Drawer>
      <Drawer open={openCase !== undefined} onClose={() => qs.close(PEEK)}>
        {openCase && <DrawerHead kind="Case" title={`Case #${openCase.number}`} page={{ href: pageHref(app, casePath(openCase)), label: 'Open page' }} />}
        {openCase && <CasePeek app={app} c={openCase} />}
      </Drawer>
    </div>
  );
}

/** The cases as the gather's link counts them; `the cases` where the view does not count them. */
export function casesCount(c: ExperimentView['experiment']['cases']): string {
  const n = c.total ?? (c.tuning !== undefined || c.confirmation !== undefined ? (c.tuning ?? 0) + (c.confirmation ?? 0) : undefined);
  return n === undefined ? 'the cases' : `${n} cases`;
}

/** A deciding eval's line: its weight, its line, its readable count, each where the view gives it. */
export function decidingWords(d: DecidingEval): string {
  const parts = [d.weight !== undefined ? `weight ${d.weight}` : 'no weight given'];
  if (d.threshold !== undefined) parts.push(`its line ${gradeText(d.threshold)}`);
  if (d.readableN !== undefined) parts.push(`a mean needs ${d.readableN} grades to be read`);
  return parts.join(' · ');
}

/** The gather in plain words: its condition (where the view carries it), its bounds, the cases kept, when it last ran, what is new. */
export function GatherLine({ x, asOf }: { x: ExperimentView['experiment']; asOf: string }) {
  const g = x.gather;
  if (!g) return <Text as="p" size="sm" tone="tertiary">No gather: the experiment saves no find-matches query.</Text>;
  const kept = x.cases.tuning !== undefined && x.cases.confirmation !== undefined ? `; ${x.cases.tuning} kept for tuning and ${x.cases.confirmation} held back to confirm` : '';
  const since = g.newSince > 0 ? `, ${g.newSince} new ${g.newSince === 1 ? 'match' : 'matches'} since` : ', nothing new since';
  return (
    <Text as="p" size="sm" tone="secondary">
      {g.when ? `When ${whenWords(g.when)} (${g.eval})` : `Where ${g.eval} matches`}, over {boundsWords(g.bounds)}{kept}; {g.lastAt ? <>gathered <Time form="relative" at={g.lastAt} now={asOf} size="sm" />{since}</> : `never gathered yet${since}`}.
    </Text>
  );
}

export const runTitle = (r: { kind: string; number: number } | undefined) => (r ? (r.kind === 'confirm' ? `Confirm (run ${r.number})` : `Run ${r.number}`) : 'Run');

/** An inline ask in the action bar's place: what the verb does and costs, then yes or no. */
export function AskBar({ asking, words, onYes, onNo }: { asking: string; words: string; onYes: () => void; onNo: () => void }) {
  const verb = asking.charAt(0).toUpperCase() + asking.slice(1);
  return (
    <div className={s.ask} role="group" aria-label={`Confirm ${asking}`}>
      <Text tone="secondary">{words}</Text>
      <span className={s.askButtons}>
        {asking === 'abandon' ? <Button size="sm" danger onClick={onYes}>{verb}</Button> : <Button size="sm" variant="primary" onClick={onYes}>{verb}</Button>}
        <Button size="sm" variant="tertiary" onClick={onNo}>Cancel</Button>
      </span>
    </div>
  );
}

/** The scorecard: rows the deciding evals, columns the baseline and the live candidates; a cell the mean and count against the line, its delta; measures under; cost per column. */
function ScorecardTable({ app, sc, decides, title, compact, onRun }: { app: string; sc: Scorecard; decides: readonly DecidingEval[]; title: string; compact?: boolean; onRun?: () => void }) {
  const arms = sc.rows[0]?.cells.map((c) => c.arm) ?? [];
  return (
    <div className={s.scorecard}>
      <div className={s.blockHead}>
        <Text size="sm" weight="medium">{title}</Text>
        {onRun && <button type="button" className={s.linkButton} onClick={onRun}>Open the run</button>}
      </div>
      <div className={s.tableHost}>
        <table className={cn(s.table, s.scoreTable)} aria-label={title}>
          <thead>
            <tr>
              <th scope="col"><Label>Eval</Label></th>
              {arms.map((a, i) => <th key={a} scope="col" className={s.cCell}><span className={s.armHead}><Text size="sm" weight="medium">{a}</Text>{i === 0 && <Text size="xs" tone="tertiary">base</Text>}</span></th>)}
            </tr>
          </thead>
          <tbody>
            {sc.rows.map((r) => {
              const d = decides.find((k) => k.eval === r.eval)!;
              return [
                <tr key={r.eval}>
                  <th scope="row"><span className={s.evalName}><RouteLink to={routes.quality(app, `evals/${r.eval}`)}>{r.eval}</RouteLink>{d.weight !== undefined && <Text size="xs" tone="tertiary">× {d.weight}</Text>}</span></th>
                  {r.cells.map((c) => (
                    <td key={c.arm} className={s.cCell}>
                      {c.cell
                        ? (
                          <span className={s.scoreCell} data-sign={c.delta === undefined ? 'base' : c.delta > 0.005 ? 'up' : c.delta < -0.005 ? 'down' : 'level'} title={`${r.eval} under ${c.arm}: ${gradeText(c.cell.mean)} over ${c.cell.n} replays${c.delta !== undefined ? `, ${deltaText(c.delta)} against the base` : ''}${d.threshold !== undefined ? `; its line is ${gradeText(d.threshold)}` : ''}`}>
                            <span className={s.scoreMean}>{gradeText(c.cell.mean)}</span>
                            <Text size="2xs" tone="tertiary" tnum>n={c.cell.n}</Text>
                            {c.delta !== undefined && <Delta d={c.delta} />}
                          </span>
                        )
                        : <Text size="xs" tone="tertiary">didn’t fire</Text>}
                    </td>
                  ))}
                </tr>,
                ...(!compact ? (r.cells[0]?.measures ?? []).map((m) => (
                  <tr key={`${r.eval}:${m.name}`} className={s.measureRow}>
                    <th scope="row"><Text size="xs" tone="tertiary">{m.name}, a measure</Text></th>
                    {r.cells.map((c) => {
                      const v = c.measures.find((x0) => x0.name === m.name)?.cell;
                      return <td key={c.arm} className={s.cCell}><Text size="xs" tone="tertiary" tnum>{v ? `${gradeText(v.mean)} · n=${v.n}` : '—'}</Text></td>;
                    })}
                  </tr>
                )) : []),
              ];
            })}
            <tr className={s.costRow}>
              <th scope="row"><Text size="xs" tone="tertiary">cost</Text></th>
              {sc.cost.map((c) => <td key={c.arm} className={s.cCell}><Money micros={c.cost} /></td>)}
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  );
}

/** The candidate's drawer: its note, who and when, the minified diff against the base, the runs it was in. */
function CandidatePeek({ app, c, base }: { app: string; c: Candidate; base: string }) {
  return (
    <DrawerBody>
      <DrawerSection>
        <Text as="p" size="sm" tone="secondary">{c.id}, by {c.by}: “{c.note}”. {c.changes.length} {c.changes.length === 1 ? 'key differs' : 'keys differ'} from <EntityRef kind="revision" app={app} id={base} />; {c.runs.length > 0 ? `in ${c.runs.length === 1 ? 'run' : 'runs'} ${listWords(c.runs.map(String))}, its best delta ${c.best !== undefined ? (c.best >= 0 ? '+' : '−') + Math.abs(c.best).toFixed(2) : 'unknown'}` : 'not run yet'}.</Text>
      </DrawerSection>
      <DrawerSection title="Its overlay">
        <Changes changes={c.changes} />
        <Text as="p" size="xs" tone="tertiary">Immutable: a tweak is a new candidate, so every run keeps describing what it ran.</Text>
      </DrawerSection>
    </DrawerBody>
  );
}

/** Run, the light form: which live candidates (all by default), which evals decide (all by default); the CLI line under it, filled in. */
function RunForm({ app, view, live, onDone }: { app: string; view: ExperimentView; live: Candidate[]; onDone: () => void }) {
  const x = view.experiment;
  const [arms, setArms] = useState<string[]>(live.map((c) => c.id));
  const [evals, setEvals] = useState<string[]>(x.decides.map((d) => d.eval));
  const toggle = (xs: string[], v: string, on: boolean) => (on ? [...xs, v] : xs.filter((k) => k !== v));
  const latest = view.runs.find((r) => r.kind === 'run');
  const estimate = latest?.progress ? (latest.cost / Math.max(1, latest.progress.of)) * (x.cases.tuning ?? 0) * (arms.length + 1) : 0;
  return (
    <>
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="sm" tone="secondary">A run replays the {x.cases.tuning !== undefined ? `${x.cases.tuning} ` : ''}tuning cases under {x.base} (the baseline) and each candidate picked, and every eval that fires grades every replay; the evals picked here are the ones its verdict decides by.</Text>
        </DrawerSection>
        <DrawerSection title="Candidates">
          <div className={s.fieldset}>
            {live.map((c) => <Switch key={c.id} checked={arms.includes(c.id)} onChange={(on) => setArms(toggle(arms, c.id, on))} label={`${c.id} · ${c.changes.length} keys`} />)}
          </div>
        </DrawerSection>
        <DrawerSection title="Deciding evals">
          <div className={s.fieldset}>
            {x.decides.map((d) => <Switch key={d.eval} checked={evals.includes(d.eval)} onChange={(on) => setEvals(toggle(evals, d.eval, on))} label={`${d.eval} · weight ${d.weight}`} />)}
          </div>
        </DrawerSection>
        <DrawerSection>
          <Text size="sm" tone="secondary">{x.cases.tuning !== undefined && latest?.progress ? `About ${formatMoney(estimate)}: ${x.cases.tuning * (arms.length + 1)} replays.` : `${arms.length + 1} arms over the tuning cases.`}</Text>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Run actions" note={<Text size="xs" tone="tertiary" mono>{recipes.runExperiment(app, x.id, arms, evals)}</Text>}>
        <Button variant="primary" disabled={arms.length === 0 || evals.length === 0} onClick={() => {
          // TODO: quality.experiment.run (the evals module's route)
          would(QUALITY_ROUTES.experimentRun, 'run the experiment', { app, experiment: x.id, candidates: arms, evals });
          onDone();
        }}>Run</Button>
        <Button variant="tertiary" onClick={onDone}>Cancel</Button>
      </DrawerFoot>
    </>
  );
}
