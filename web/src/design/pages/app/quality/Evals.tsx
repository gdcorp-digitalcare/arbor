/*
 * The app's Evals (docs/2026-11-07-design-console-pages.md §3.7.5 "Evals"): Evaluate, Watch.
 * Question: on the revisions serving right now, which evals are failing, and
 * what evals are there? It reads one view, view/quality/evals (docs/console-
 * views.md §4.1), for the window; a cell's drawer reads its grades
 * (view/quality/evals/{eval}/grades, added).
 *
 *   head        the eyebrow `App · Quality · Evals`, the app's title row, the
 *               fact line. No action bar: the window switch is a view, and a
 *               new eval is the CLI's.
 *   above       the window (24h · 7d · 30d, ?window=, 7d by default); the
 *               not-run line (`2 evals are run by no monitor`, to Monitors: the
 *               tier means unwatched, not passing); then the plain paragraph.
 *   the matrix  the dominant, transposed as agreed: a column per live revision
 *               (headed with the ingresses that serve it and its release), a
 *               row per eval in the card's three tiers (failing · not run ·
 *               passing, a ruled heading each with its count; by name within a
 *               tier). The row: the eval's name (to its page), its version, its
 *               condition in words (`when lookup_order is called`), a marker
 *               when an open experiment decides by it; then the cells; then what
 *               a grade costs and the week's spend. A cell is the monitors' mean
 *               grade and its count over the window, coloured against the eval's
 *               line (passing, close to it, under it with the hazard's mark); a
 *               mean over too few grades is grey with its count, never coloured;
 *               a dash is no grade. Its tooltip says it in words; it opens the
 *               cell's drawer (?peek=cell:<eval>:<revision>): its grades, newest
 *               first, each to the session's Ledger at the slice.
 *   recipes     New eval, the CLI's line.
 *
 * Not here (the card): offline results, measures, configuration.
 *
 * Responsive (a container query on the page's root): 1440 every column; 1024
 * the week's spend goes; 768 the cost goes too, the condition under the name;
 * 390 the eval's column narrows to its name and the cells keep their room (the
 * columns never scroll: a live revision is few).
 */
import {
  Drawer, DrawerBody, DrawerHead, DrawerSection, EntityRef, Icon, Label, Money, Segmented, Text, Title, Tooltip,
} from '../../..';
import { Experiment } from '../../../icons';
import { cn } from '../../../cn';
import { formatMoney } from '../../../values/format';
import { useQueryState } from '../../../console/query';
import { href, routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { evalGradesLoaders, evalsMatrixLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import { EVAL_TIERS, QUALITY_WINDOWS, type EvalRow, type EvalTier, type EvalsMatrixView, type QualityWindow } from '../../../data/qualityViews';
import { AppFacts, AppState, Explain, Fact, GradesTable, MeanMark, PEEK, QualityHead, Recipes, RouteLink, Term, toneWords } from './QualityCommon';
import { EXPLAIN, cellTone, gradeText, listWords, recipes, thresholdWords, whenWords } from './words';
import s from './Quality.module.css';

const WINDOW = 'window';
const isWindow = (v: string | null): v is QualityWindow => v !== null && (QUALITY_WINDOWS as readonly string[]).includes(v);

export function AppEvals({ name }: { name: string }) {
  const qs = useQueryState();
  const raw = qs.get(WINDOW);
  const window: QualityWindow = isWindow(raw) ? raw : '7d';
  const q = useView(['app.quality.evals', name, window], evalsMatrixLoaders(name, window));
  if (q.isPending) return <ViewLoading what="the evals" />;
  if (q.isError) return <ViewFailed what="The app's evals" error={q.error} source={q.source} />;
  return <AppEvalsBody view={q.data} />;
}

export const WINDOW_WORDS: Record<QualityWindow, string> = { '24h': 'the last 24 hours', '7d': 'the last 7 days', '30d': 'the last 30 days' };

export const TIER: Record<EvalTier, { word: string; says: string }> = {
  failing: { word: 'Failing', says: 'under its line on a live revision, over enough grades to read' },
  not_run: { word: 'Not run', says: 'no monitor that is on grades it, so nothing is watching it' },
  passing: { word: 'Passing', says: 'at or over its line wherever it has enough grades' },
};

/** A cell's sentence: `r2 (latest, canary): 0.74 over 45 grades, under the line of 0.80`. */
export function cellWords(row: Pick<EvalRow, 'threshold' | 'readableN'>, rev: { revision: string; ingresses: string[] }, cell: EvalRow['cells'][number]['cell'], window: QualityWindow): string {
  const where = `${rev.revision} (${listWords(rev.ingresses)})`;
  if (!cell) return `${where}: no grades in ${WINDOW_WORDS[window]}`;
  const tone = cellTone(cell, row.threshold, row.readableN);
  if (tone === 'unread') return `${where}: ${cell.n} ${cell.n === 1 ? 'grade' : 'grades'}, too few to read (it needs ${row.readableN})`;
  return `${where}: ${gradeText(cell.mean)} over ${cell.n} grades, ${toneWords(tone)} of ${gradeText(row.threshold)}`;
}

export function AppEvalsBody({ view }: { view: EvalsMatrixView }) {
  const qs = useQueryState();
  const app = view.head.name;
  const peek = qs.get(PEEK);
  const opened = peek?.startsWith('cell:') ? peek.slice('cell:'.length).split(':') : undefined;
  const [openEval, openRev] = opened ?? [];
  const notRun = view.rows.filter((r) => r.tier === 'not_run');
  const open = (ev: string, rev: string) => qs.set({ [PEEK]: `cell:${ev}:${rev}` });
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.evals"
        eyebrow="App · Quality · Evals"
        title={app}
        marks={<AppState head={view.head} />}
        facts={(
          <>
            <AppFacts head={view.head} />
            <span><Fact>{view.rows.length}</Fact> {view.rows.length === 1 ? 'eval' : 'evals'}</span>
            <span><Fact>{view.revisions.length}</Fact> live {view.revisions.length === 1 ? 'revision' : 'revisions'}</span>
          </>
        )}
      />
      <div className={s.above}>
        <span className={s.choice}>
          <Label>Window</Label>
          <Segmented size="sm" label="Window" value={view.window} onChange={(v) => qs.set({ [WINDOW]: v === '7d' ? null : v }, { replace: true })} options={QUALITY_WINDOWS.map((w) => ({ value: w, label: w }))} />
        </span>
        {notRun.length > 0 && (
          <Text as="p" size="sm" tone="warn">
            {notRun.length} {notRun.length === 1 ? 'eval is' : 'evals are'} run by no monitor ({listWords(notRun.map((r) => r.name))}): nothing is grading {notRun.length === 1 ? 'it' : 'them'}, which is not the same as passing. <RouteLink to={routes.quality(app, 'monitors')}>Monitors</RouteLink>
          </Text>
        )}
      </div>
      <Explain>
        <Term term="Eval">{EXPLAIN.eval}</Term>
        <Term term="Grade">{EXPLAIN.grade}</Term>
        <Term term="Where the numbers come from">Each cell is the mean of the grades real conversations got on that revision over {WINDOW_WORDS[view.window]}, taken by the monitors, which grade a sample. {EXPLAIN.threshold}</Term>
      </Explain>
      <section className={s.matrixBlock} aria-labelledby="evals-matrix">
        <div className={s.blockHead}>
          <Title level="section" id="evals-matrix">Live revisions × evals</Title>
          <Key />
        </div>
        <div className={s.tableHost}>
          <table className={cn(s.table, s.matrix)} aria-labelledby="evals-matrix">
            <thead>
              <tr>
                <th scope="col" className={s.cEval}><Label>Eval</Label></th>
                {view.revisions.map((r) => (
                  <th key={r.revision} scope="col" className={s.cCell}>
                    <span className={s.revHead}>
                      <Text size="sm" weight="medium"><EntityRef kind="revision" app={view.head.name} id={r.revision} weight="medium" /></Text>
                      <Text size="xs" tone="tertiary">{listWords(r.ingresses)}</Text>
                    </span>
                  </th>
                ))}
                <th scope="col" className={cn(s.num, s.cCost)}><Label>Per grade</Label></th>
                <th scope="col" className={cn(s.num, s.cSpend)}><Label>This week</Label></th>
              </tr>
            </thead>
            {EVAL_TIERS.map((t) => {
              const rows = view.rows.filter((r) => r.tier === t);
              if (rows.length === 0) return null;
              return (
                <tbody key={t} data-tier={t}>
                  <tr className={s.tierRow}>
                    <th scope="rowgroup" colSpan={view.revisions.length + 3}>
                      <span className={s.tierHead}>
                        <Text size="sm" weight="medium" tone={t === 'failing' ? 'bad' : t === 'not_run' ? 'warn' : 'secondary'}>{TIER[t].word}</Text>
                        <Text size="xs" tone="tertiary" tnum>{rows.length}</Text>
                        <Text size="xs" tone="tertiary">{TIER[t].says}</Text>
                      </span>
                    </th>
                  </tr>
                  {rows.map((r) => <MatrixRow key={r.name} app={app} row={r} view={view} onOpen={open} />)}
                </tbody>
              );
            })}
          </table>
        </div>
      </section>
      <Recipes id="evals-recipes" title="A new eval" note="Evals are written with the CLI: a condition, its checks, at most one judge. The matrix shows it once a monitor runs it." lines={[{ what: 'Add an eval', line: recipes.newEval(app) }]} />
      <Drawer open={openEval !== undefined && openRev !== undefined} onClose={() => qs.close(PEEK)}>
        {openEval && openRev && (
          <>
            <DrawerHead kind="Grades" title={`${openEval} on ${openRev}`} page={{ href: href(routes.quality(app, `evals/${openEval}`)), label: 'Open the eval' }} />
            <CellPeek app={app} ev={openEval} revision={openRev} window={view.window} />
          </>
        )}
      </Drawer>
    </div>
  );
}

/** What the cells' colours say, in words, beside a swatch each. */
function Key() {
  const tones: [string, string][] = [['pass', 'passing'], ['near', 'close to the line'], ['fail', 'under the line'], ['unread', 'too few to read']];
  return (
    <ul className={s.key} aria-label="What the colours say">
      {tones.map(([t, w]) => <li key={t} className={s.keyItem}><span className={s.keySwatch} data-tone={t} aria-hidden="true" /><Text size="xs" tone="tertiary">{w}</Text></li>)}
    </ul>
  );
}

function MatrixRow({ app, row: r, view, onOpen }: { app: string; row: EvalRow; view: EvalsMatrixView; onOpen: (ev: string, rev: string) => void }) {
  return (
    <tr className={s.matrixRow}>
      <th scope="row" className={s.cEval}>
        <span className={s.evalName}>
          <a className={s.nameLink} href={href(routes.quality(app, `evals/${r.name}`))}><Text weight="medium">{r.name}</Text></a>
          <Text size="xs" tone="tertiary">{r.version}</Text>
          {r.experiment && (
            <span className={s.expMark} title={r.experiment.question ? `An open experiment decides by it: ${r.experiment.question}` : 'An open experiment decides or gathers by it'}>
              <Icon icon={Experiment} size="xs" />
              <span className={s.hidden}>{r.experiment.question ? `an open experiment decides by it: ${r.experiment.question}` : 'an open experiment decides or gathers by it'}</span>
            </span>
          )}
        </span>
        {r.when && <span className={s.evalWhen}><Text size="xs" tone="secondary">when {whenWords(r.when)}{r.once ? ', once a session' : ''}</Text></span>}
      </th>
      {r.cells.map((c) => {
        const rev = view.revisions.find((x) => x.revision === c.revision)!;
        const words = cellWords(r, rev, c.cell, view.window);
        return (
          <td key={c.revision} className={s.cCell}>
            <Tooltip label={<>{words}{c.cell ? '. Open its grades.' : ''}</>}>
              <button type="button" className={s.cellButton} aria-label={`${r.name}, ${words}`} disabled={!c.cell} onClick={() => onOpen(r.name, c.revision)}>
                <MeanMark cell={c.cell} threshold={r.threshold} readableN={r.readableN} />
              </button>
            </Tooltip>
          </td>
        );
      })}
      <td className={cn(s.num, s.cCost)}>{(r.judged ?? r.costPerGrade > 0) ? <Money micros={r.costPerGrade} /> : <Text size="xs" tone="tertiary">free</Text>}</td>
      <td className={cn(s.num, s.cSpend)}>{r.spendWeek > 0 ? <Money micros={r.spendWeek} /> : <Text size="xs" tone="tertiary">{formatMoney(0)}</Text>}</td>
    </tr>
  );
}

/* A cell's drawer: its grades. */

function CellPeek({ app, ev, revision, window }: { app: string; ev: string; revision: string; window: QualityWindow }) {
  const q = useView(['app.quality.cell', app, ev, revision, window], evalGradesLoaders(app, ev, revision, window));
  if (q.isPending) return <DrawerBody><Text tone="tertiary">Reading the grades…</Text></DrawerBody>;
  if (q.isError) return <DrawerBody><ViewFailed what="The cell's grades" error={q.error} source={q.source} /></DrawerBody>;
  const v = q.data;
  return (
    <DrawerBody>
      <DrawerSection>
        <span className={s.peekFigure}>
          <MeanMark cell={v.cell} threshold={v.threshold} readableN={v.readableN} size="md" />
          <Text size="sm" tone="secondary">{v.cell ? `mean of ${v.cell.n} ${v.cell.n === 1 ? 'grade' : 'grades'}` : 'no grades'} on <EntityRef kind="revision" app={app} id={revision} /> over {WINDOW_WORDS[v.window]}</Text>
        </span>
        <Text as="p" size="sm" tone="tertiary">{thresholdWords(v)} Each row is one moment a monitor had graded; its session opens at the slice in the Ledger.</Text>
      </DrawerSection>
      <DrawerSection title="The grades" aside={v.cell && v.cell.n > v.grades.length ? <Text size="xs" tone="tertiary">the newest {v.grades.length} of {v.cell.n}</Text> : undefined}>
        <GradesTable app={app} grades={v.grades} asOf={v.asOf} label={`${ev} grades on ${revision}`} thresholdOf={() => v.threshold} show={{ measures: true }} />
      </DrawerSection>
    </DrawerBody>
  );
}
