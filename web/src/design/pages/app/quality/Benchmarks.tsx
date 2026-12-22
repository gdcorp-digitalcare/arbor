/*
 * The app's Benchmarks (docs/2026-11-07-design-console-pages.md §3.7.5 "Benchmarks"): Ship,
 * Evaluate. Question: across everything we score revisions on, where is each
 * revision strong and weak, and is it getting better? It reads one view,
 * view/quality/benchmarks (docs/2026-11-08-design-console-views.md §4.1); a cell's drawer reads
 * its run.
 *
 *   head        the eyebrow `App · Quality · Benchmarks`, the app's title row,
 *               the fact line. No action bar: Run is on a not-run cell, a new
 *               benchmark and a run of several revisions are the CLI's.
 *   above       the newest revision's profile in one line (`r2: 2 green · 1
 *               yellow · 1 red · 0 not run`) and whether it is serving; then the
 *               plain paragraph: what a benchmark is, its score, its bands, that
 *               yellow can be the accepted state of a hard one, that a drop is a
 *               regression, that nothing blocks.
 *   heat map    the dominant: the many axis vertical (the card's rule), so
 *               columns are the benchmarks (each its name, to its page, and its
 *               two bands) and rows the revisions newest first, the serving one
 *               marked with its ingresses. A cell is the benchmark's score for
 *               that revision on its band's soft surface (green, yellow, red;
 *               red carries the hazard's mark: never colour alone), the number
 *               inside; it opens the run that scored it (?peek=run:<id>). Not
 *               run is an empty cell with its one verb, Run. Reading down a
 *               column is the trend; across a row, a revision's profile.
 *   recipes     New benchmark; a run of several revisions.
 *
 * Responsive (a container query on the page's root): 1440 and 1024 every
 * column; 768 the bands under the names go to the key; 390 the cells narrow to
 * the number (the columns never scroll: benchmarks are a handful).
 */
import {
  Button, Drawer, DrawerHead, EntityRef, Label, Text, Title, Tooltip,
} from '../../..';
import { cn } from '../../../cn';
import { useQueryState } from '../../../console/query';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { benchmarksLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import { QUALITY_ROUTES, type BenchmarksView } from '../../../data/qualityViews';
import { AppFacts, AppState, Explain, Fact, PEEK, QualityHead, Recipes, would } from './QualityCommon';
import { BandMark, CellPeek, RunPeek, Terms, pageHref, peekOf } from './Offline';
import { BAND_WORDS, EXPLAIN, gradeText, listWords, recipes } from './words';
import s from './Quality.module.css';

export function AppBenchmarks({ name }: { name: string }) {
  const q = useView(['app.quality.benchmarks', name], benchmarksLoaders(name));
  if (q.isPending) return <ViewLoading what="the benchmarks" />;
  if (q.isError) return <ViewFailed what="The app's benchmarks" error={q.error} source={q.source} />;
  return <AppBenchmarksBody view={q.data} />;
}

/** Run one benchmark on one revision: what it would call. */
export function runBenchmark(app: string, benchmark: string, revisions: string[]) {
  // TODO: quality.benchmark.run (the evals module's route)
  would(QUALITY_ROUTES.benchmarkRun, 'run the benchmark', { app, benchmark, revisions });
}

export function AppBenchmarksBody({ view }: { view: BenchmarksView }) {
  const qs = useQueryState();
  const app = view.head.name;
  const peek = peekOf(qs.get(PEEK));
  const newest = view.revisions[0];
  const profile = newest ? view.cells.filter((c) => c.revision === newest.revision) : [];
  const count = (b: string) => profile.filter((c) => c.band === b).length;
  const notRun = profile.filter((c) => c.state === 'not_run').length;
  const cell = (b: string, r: string) => view.cells.find((c) => c.benchmark === b && c.revision === r);
  const runIds = new Map(view.cells.filter((c) => c.run).map((c) => [c.run!, c] as const));
  const openRun = peek?.kind === 'run' ? runIds.get(peek.run) : undefined;
  const openCellRun = peek?.kind === 'cell' ? runIds.get(peek.run) : undefined;
  const benchOf = (id: string) => view.benchmarks.find((b) => b.id === id);
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.benchmarks"
        eyebrow="App · Quality · Benchmarks"
        title={app}
        marks={<AppState head={view.head} />}
        facts={(
          <>
            <AppFacts head={view.head} />
            <span><Fact>{view.benchmarks.length}</Fact> {view.benchmarks.length === 1 ? 'benchmark' : 'benchmarks'}</span>
            <span><Fact>{view.revisions.length}</Fact> {view.revisions.length === 1 ? 'revision' : 'revisions'} scored</span>
          </>
        )}
      />
      {newest && (
        <Text as="p" size="md" tnum>
          <Text size="md" weight="medium"><EntityRef kind="revision" app={view.head.name} id={newest.revision} weight="medium" /></Text>, the newest{newest.serving.length > 0 ? `, serving ${listWords(newest.serving)}` : ', not serving'}: {count('good')} green · {count('acceptable')} yellow · <Text size="md" tone={count('below') > 0 ? 'bad' : 'primary'} weight={count('below') > 0 ? 'medium' : 'normal'}>{count('below')} red</Text> · {notRun} not run.
        </Text>
      )}
      <Explain>
        <Terms items={[
          ['Benchmark', EXPLAIN.benchmarkLong],
          ['Score', EXPLAIN.score],
          ['Bands', EXPLAIN.bands],
          ['Nothing blocks', 'A red cell does not stop anything: the people who move an ingress read this map and decide. Each run costs money (every case replayed, every judged grade a model call), so a revision is scored once unless someone asks again.'],
        ]} />
      </Explain>
      <section className={s.matrixBlock} aria-labelledby="bench-map">
        <div className={s.blockHead}>
          <Title level="section" id="bench-map">Revisions × benchmarks</Title>
          <ul className={s.key} aria-label="What the colours say">
            {([['pass', 'good: green'], ['near', 'acceptable: yellow'], ['fail', 'under acceptable: red']] as const).map(([t, w]) => <li key={t} className={s.keyItem}><span className={s.keySwatch} data-tone={t} aria-hidden="true" /><Text size="xs" tone="tertiary">{w}</Text></li>)}
          </ul>
        </div>
        <div className={s.tableHost}>
          <table className={cn(s.table, s.heat)} aria-labelledby="bench-map">
            <thead>
              <tr>
                <th scope="col" className={s.cRevision}><Label>Revision</Label></th>
                {view.benchmarks.map((b) => (
                  <th key={b.id} scope="col" className={s.cHeat}>
                    <span className={s.heatHead}>
                      <a className={s.nameLink} href={href(routes.quality(app, `benchmarks/${b.id}`))}><Text size="sm" weight="medium">{b.name}</Text></a>
                      <span className={s.heatBands}><Text size="xs" tone="tertiary" tnum>≥ {gradeText(b.bands.good)} · ≥ {gradeText(b.bands.acceptable)}</Text></span>
                    </span>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {view.revisions.map((r) => (
                <tr key={r.revision}>
                  <th scope="row" className={s.cRevision}>
                    <span className={s.revRow}>
                      <Text weight="medium"><EntityRef kind="revision" app={view.head.name} id={r.revision} weight="medium" /></Text>
                      {r.serving.length > 0 ? <Text size="xs" tone="accent">▸ {listWords(r.serving)}</Text> : <Text size="xs" tone="tertiary">not serving</Text>}
                    </span>
                  </th>
                  {view.benchmarks.map((b) => {
                    const c = cell(b.id, r.revision);
                    if (!c || c.state === 'not_run' || c.score === undefined) {
                      return (
                        <td key={b.id} className={s.cHeat}>
                          <span className={s.notRun}>
                            <Text size="xs" tone="tertiary">not run</Text>
                            <Button size="sm" variant="tertiary" onClick={() => runBenchmark(app, b.id, [r.revision])} aria-label={`Run ${b.name} on ${r.revision}`}>Run</Button>
                          </span>
                        </td>
                      );
                    }
                    const words = `${b.name} on ${r.revision}: ${gradeText(c.score)}, ${BAND_WORDS[c.band!]}`;
                    return (
                      <td key={b.id} className={s.cHeat}>
                        <Tooltip label={<>{words}. Open the run.</>}>
                          <button type="button" className={s.heatCell} data-band={c.band} onClick={() => qs.set({ [PEEK]: `run:${c.run}` })} aria-label={words}>
                            <BandMark score={c.score} bands={b.bands} size="md" label={words} />
                          </button>
                        </Tooltip>
                      </td>
                    );
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <Text as="p" size="xs" tone="tertiary">Down a column is a benchmark over time; across a row is a revision’s profile. A cell opens the run that scored it.</Text>
      </section>
      <Recipes
        id="bench-recipes"
        title="New benchmarks and wider runs"
        note="A benchmark's cases come from an eval's matches or an experiment's cases (Keep into a benchmark); scoring several revisions at once (a backfill, a re-measure after an eval changed) is the CLI's."
        lines={[
          { what: 'Add a benchmark', line: recipes.newBenchmark(app) },
          { what: 'Run one on several revisions', line: recipes.runBenchmark(app, view.benchmarks[0]?.id ?? '<name>', view.revisions.map((r) => r.revision).reverse()) },
        ]}
      />
      <Drawer open={openRun !== undefined} onClose={() => qs.close(PEEK)}>
        {openRun && (
          <DrawerHead
            kind="Run"
            title={`${benchOf(openRun.benchmark)?.name ?? openRun.benchmark} on ${openRun.revision}`}
            page={{ href: pageHref(app, `benchmarks/${openRun.benchmark}/runs/${openRun.run}`), label: 'Open page' }}
          />
        )}
        {peek?.kind === 'run' && openRun && <RunPeek app={app} run={peek.run} onCell={(c, a) => qs.set({ [PEEK]: `cell:${peek.run}:${c}:${a}` })} />}
      </Drawer>
      <Drawer open={openCellRun !== undefined} onClose={() => qs.close(PEEK)}>
        <DrawerHead kind="Cell" title={peek?.kind === 'cell' ? `A case under ${peek.arm}` : 'Cell'} />
        {peek?.kind === 'cell' && <CellPeek app={app} run={peek.run} kase={peek.case} arm={peek.arm} />}
      </Drawer>
    </div>
  );
}
