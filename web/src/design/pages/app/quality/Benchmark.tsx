/*
 * The benchmark (docs/2026-11-07-design-console-pages.md §3.7.5 "The benchmark"): Answer, Ship.
 * Question: what does this benchmark measure and why, and how has each
 * revision scored on it? It reads one view, view/quality/benchmarks/{id}
 * (docs/2026-11-08-design-console-views.md §4.1); its drawers read the run and the cell.
 *
 *   head        the eyebrow `App · Quality · Benchmark`, its name with the
 *               newest revision's band, the fact line (cases, who made it and
 *               when, the app), the action bar: Run (pick the revisions; the
 *               newest not yet scored first) and Runs on every new revision as
 *               a switch.
 *   above       what it measures and why: the author's note first, then the
 *               generated line (cases, tuning · confirmation, where they came
 *               from, runs on every new revision) and the bands; then the plain
 *               paragraph (score, bands, a drop is a regression).
 *   dominant    the history by revision, this benchmark's column opened up: the
 *               score per revision against its two bands as a drawing, then the
 *               rows newest first, the score (its band) and one column per eval
 *               that fires on its cases (mean and count against that eval's
 *               line, so a yellow score decomposes into which evals hold it
 *               there), cost, and the run (its drawer).
 *   below       the cases (a row opens its drawer, where Mark as confirmation,
 *               Mark as regression check and Remove are), the evals with their
 *               lines, the run list; the bands and the note as a CLI recipe with
 *               the current values.
 *
 * Responsive: 1440 every column; 1024 the cost goes; 768 the per-eval columns
 * narrow to their means; 390 one column, the history's evals under the score.
 */
import { useState } from 'react';
import {
  ActionBar, Button, Drawer, DrawerBody, DrawerFoot, DrawerHead, DrawerSection, EntityRef, Label, Money, Status, Switch, Text, Time, Title,
} from '../../..';
import { cn } from '../../../cn';
import { useQueryState } from '../../../console/query';
import { routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { benchmarkLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import type { Band, BenchmarkView } from '../../../data/qualityViews';
import { runBenchmark } from './Benchmarks';
import { BandChart } from './Charts';
import { runTitle } from './Experiment';
import { BandMark, CaseFoot, CasePeek, CasesTable, CellPeek, RunPeek, RunsList, Terms, casePath, pageHref, peekOf, runPath } from './Offline';
import { Explain, Fact, MeanMark, PEEK, QualityHead, Recipes, RouteLink, would } from './QualityCommon';
import { BAND_WORDS, EXPLAIN, gradeText, listWords, recipes } from './words';
import s from './Quality.module.css';

export function AppBenchmark({ name, id }: { name: string; id: string }) {
  const q = useView(['app.quality.benchmark', name, id], benchmarkLoaders(name, id));
  if (q.isPending) return <ViewLoading what="the benchmark" />;
  if (q.isError) return <ViewFailed what={`The benchmark ${id}`} error={q.error} source={q.source} />;
  return <AppBenchmarkBody view={q.data} />;
}

const BAND_STATUS: Record<Band, { tone: 'ok' | 'warn' | 'bad'; word: string }> = { good: { tone: 'ok', word: 'Green' }, acceptable: { tone: 'warn', word: 'Yellow' }, below: { tone: 'bad', word: 'Red' } };

export function AppBenchmarkBody({ view }: { view: BenchmarkView }) {
  const qs = useQueryState();
  const app = view.head.name;
  const b = view.benchmark;
  const peek = peekOf(qs.get(PEEK));
  const [every, setEvery] = useState(b.everyRevision);
  const newest = view.history[0];
  const tuning = view.cases.filter((c) => c.role === 'tuning').length;
  const sources = [...new Set(view.cases.flatMap((c) => (c.foundBy ? [c.foundBy.kind === 'grade' ? `${c.foundBy.eval} matches` : 'probes'] : [])))];
  const copied = view.cases.filter((c) => c.copiedFrom);
  const openCase = peek?.kind === 'case' ? view.cases.find((c) => c.id === peek.case) : undefined;
  const runOf = (id: string) => view.runs.find((r) => r.id === id);
  const notScored = view.history.filter((h) => h.score === undefined).map((h) => h.revision);
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.benchmark"
        eyebrow="App · Quality · Benchmark"
        title={b.name}
        marks={newest?.band ? <Status tone={BAND_STATUS[newest.band].tone}>{BAND_STATUS[newest.band].word} on {newest.revision}</Status> : undefined}
        facts={(
          <>
            <span><Fact>{b.cases}</Fact> cases</span>
            <span>made by <Fact>{b.by}</Fact> <Time form="relative" at={b.at} now={view.asOf} size="sm" /></span>
            <span>app <RouteLink to={routes.quality(app, 'benchmarks')}>{app}</RouteLink></span>
          </>
        )}
        actionsLabel="Benchmark actions"
        actions={(
          <ActionBar label="Benchmark actions">
            {notScored.length > 0 ? <Button variant="primary" onClick={() => qs.set({ [PEEK]: 'form:run' })}>Run</Button> : <Button onClick={() => qs.set({ [PEEK]: 'form:run' })}>Run</Button>}
            <Switch checked={every} onChange={(on) => { setEvery(on); would('quality.benchmark.set', on ? 'run on every new revision' : 'stop running on every new revision', { app, benchmark: b.id, everyRevision: on }); }} label="Runs on every new revision" />
          </ActionBar>
        )}
      />
      <section className={s.words} aria-labelledby="bench-why">
        <Title level="section" id="bench-why">What it measures, and why</Title>
        <Text as="p" tone="secondary">“{b.note}”</Text>
        <Text as="p" size="sm" tone="secondary">
          {b.cases ?? 0} cases, {tuning} tuning · {(b.cases ?? 0) - tuning} confirmation{sources.length > 0 ? `, from ${listWords(sources)}` : ''}{copied.length > 0 ? `; ${copied.length} copied from ${listWords([...new Set(copied.map((c) => `the “${c.copiedFrom!.name}” experiment`))])}` : ''}; {every ? 'runs on every new revision' : 'runs only when asked'}. Green at {gradeText(b.bands.good)} or more, yellow at {gradeText(b.bands.acceptable)} or more, red under that.
        </Text>
      </section>
      <Explain>
        <Terms items={[['Score', EXPLAIN.score], ['Bands', EXPLAIN.bands], ['Case', EXPLAIN.case]]} />
      </Explain>
      <section className={s.block} aria-labelledby="bench-history">
        <Title level="section" id="bench-history">By revision</Title>
        <BandChart points={[...view.history].reverse().map((h) => ({ revision: h.revision, ...(h.score !== undefined ? { score: h.score } : {}) }))} bands={b.bands} />
        <div className={s.tableHost}>
          <table className={cn(s.table, s.history)} aria-label="The history by revision">
            <thead>
              <tr>
                <th scope="col" className={s.cRevision}><Label>Revision</Label></th>
                <th scope="col"><Label>Score</Label></th>
                {view.evals.map((e) => <th key={e.eval} scope="col"><span className={s.armHead}><Text size="sm" weight="medium">{e.eval}</Text>{e.threshold !== undefined && <Text size="xs" tone="tertiary">line {gradeText(e.threshold)}</Text>}</span></th>)}
                <th scope="col" className={cn(s.num, s.cCost)}><Label>Cost</Label></th>
                <th scope="col"><Label>Run</Label></th>
              </tr>
            </thead>
            <tbody>
              {view.history.map((h) => (
                <tr key={h.revision}>
                  <th scope="row" className={s.cRevision}>
                    <span className={s.revRow}><Text weight="medium"><EntityRef kind="revision" app={view.head.name} id={h.revision} weight="medium" /></Text>{h.serving && h.serving.length > 0 && <Text size="xs" tone="accent">▸ {listWords(h.serving)}</Text>}</span>
                  </th>
                  <td>{h.score !== undefined ? <span className={s.tags}><BandMark score={h.score} bands={b.bands} /><Text size="xs" tone="tertiary">{BAND_WORDS[h.band!].split(',')[0]}</Text></span> : <Text size="xs" tone="tertiary">{h.run ? 'run, no score' : 'not run'}</Text>}</td>
                  {h.perEval.map((p) => {
                    const e = view.evals.find((k) => k.eval === p.eval);
                    // without the eval's line (the view names the eval alone) the mean is drawn bare, not toned
                    return <td key={p.eval}>{e?.threshold !== undefined ? <MeanMark cell={p.cell} threshold={e.threshold} readableN={e.readableN ?? 1} whole /> : <Text size="sm" tnum>{p.cell ? `${gradeText(p.cell.mean)} · n=${p.cell.n}` : '—'}</Text>}</td>;
                  })}
                  <td className={cn(s.num, s.cCost)}>{h.cost > 0 ? <Money micros={h.cost} /> : <Text size="xs" tone="tertiary">—</Text>}</td>
                  <td>
                    {h.run
                      ? <button type="button" className={s.linkButton} onClick={() => qs.set({ [PEEK]: `run:${h.run}` })}>{runTitle(runOf(h.run))}</button>
                      : <Button size="sm" variant="tertiary" onClick={() => runBenchmark(app, b.id, [h.revision])} aria-label={`Run ${b.name} on ${h.revision}`}>Run</Button>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <Text as="p" size="xs" tone="tertiary">An eval’s column is its mean over this benchmark’s run, every case replayed once, against that eval’s own line: a yellow score decomposes into which evals hold it there.</Text>
      </section>
      <section className={s.block} aria-labelledby="bench-cases">
        <div className={s.blockHead}>
          <Title level="section" id="bench-cases">Cases</Title>
          <Text size="xs" tone="tertiary">a row opens the case</Text>
        </div>
        <CasesTable cases={view.cases} onOpen={(id) => qs.set({ [PEEK]: `case:${id}` })} label="The benchmark's cases" asOf={view.asOf} />
      </section>
      <section className={s.block} aria-labelledby="bench-runs">
        <Title level="section" id="bench-runs">Runs</Title>
        <RunsList runs={view.runs} onOpen={(id) => qs.set({ [PEEK]: `run:${id}` })} asOf={view.asOf} label="The benchmark's runs" />
      </section>
      <Recipes
        id="bench-recipes"
        title="The bands and the note"
        note="Set with the CLI, with the values it has now; a run of several revisions at once is the CLI's too."
        lines={[{ what: 'Set the bands and the note', line: recipes.setBenchmark(app, b.id, b.bands) }, { what: 'Run several revisions', line: recipes.runBenchmark(app, b.id, view.history.map((h) => h.revision).reverse()) }]}
      />
      <Drawer open={peek?.kind === 'form'} onClose={() => qs.close(PEEK)}>
        <DrawerHead kind="Benchmark" title={`Run ${b.name}`} />
        {peek?.kind === 'form' && <RunRevisions app={app} benchmark={b.id} revisions={view.history.map((h) => ({ revision: h.revision, scored: h.score !== undefined }))} onDone={() => qs.close(PEEK)} />}
      </Drawer>
      <Drawer open={peek?.kind === 'run'} onClose={() => qs.close(PEEK)}>
        {peek?.kind === 'run' && <DrawerHead kind="Run" title={runTitle(runOf(peek.run))} page={runOf(peek.run) ? { href: pageHref(app, runPath(runOf(peek.run)!)), label: 'Open page' } : undefined} />}
        {peek?.kind === 'run' && <RunPeek app={app} run={peek.run} onCell={(c, a) => qs.set({ [PEEK]: `cell:${peek.run}:${c}:${a}` })} />}
      </Drawer>
      <Drawer open={peek?.kind === 'cell'} onClose={() => qs.close(PEEK)}>
        {peek?.kind === 'cell' && <DrawerHead kind="Cell" title={(() => { const c = view.cases.find((k) => k.id === peek.case); return `${c?.number !== undefined ? `Case #${c.number}` : c?.name ? `“${c.name}”` : 'A case'} on ${peek.arm}`; })()} />}
        {peek?.kind === 'cell' && <CellPeek app={app} run={peek.run} kase={peek.case} arm={peek.arm} />}
      </Drawer>
      <Drawer open={openCase !== undefined} onClose={() => qs.close(PEEK)}>
        {openCase && (
          <>
            <DrawerHead kind="Case" title={openCase.number !== undefined ? `Case #${openCase.number}` : openCase.name ?? 'The case'} page={{ href: pageHref(app, casePath(openCase)), label: 'Open page' }} />
            <CasePeek app={app} c={openCase} />
            <CaseFoot app={app} c={openCase} regression />
          </>
        )}
      </Drawer>
    </div>
  );
}

/** Run, the light form: which revisions (the ones not yet scored first, picked by default), each its own row of the history. */
function RunRevisions({ app, benchmark, revisions, onDone }: { app: string; benchmark: string; revisions: { revision: string; scored: boolean }[]; onDone: () => void }) {
  const first = revisions.find((r) => !r.scored)?.revision ?? revisions[0]?.revision;
  const [picked, setPicked] = useState<string[]>(first ? [first] : []);
  return (
    <>
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="sm" tone="secondary">Each revision picked replays every case and lands as its own row. A revision already scored is scored again (after an eval changed, say).</Text>
        </DrawerSection>
        <DrawerSection title="Revisions">
          <div className={s.fieldset}>
            {revisions.map((r) => <Switch key={r.revision} checked={picked.includes(r.revision)} onChange={(on) => setPicked(on ? [...picked, r.revision] : picked.filter((k) => k !== r.revision))} label={`${r.revision}${r.scored ? ' · scored' : ' · not run'}`} />)}
          </div>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Run actions" note={<Text size="xs" tone="tertiary" mono>{recipes.runBenchmark(app, benchmark, picked)}</Text>}>
        <Button variant="primary" disabled={picked.length === 0} onClick={() => { runBenchmark(app, benchmark, picked); onDone(); }}>Run</Button>
        <Button variant="tertiary" onClick={onDone}>Cancel</Button>
      </DrawerFoot>
    </>
  );
}
