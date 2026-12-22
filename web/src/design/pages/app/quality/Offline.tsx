/*
 * What the offline pages share (docs/2026-11-07-design-console-pages.md §3.7.5 from Experiments
 * on, "The children, re-nouned", "Peek and drill"): a benchmark's score in its
 * band, a delta against the baseline, a candidate's overlay as a minified diff,
 * a replay's grades as chips, a case's transcript with its window marked, the
 * case and run lists, and the three drawers: the run (its footer, then the
 * grid's first rows), the cell (the window around the first divergence, the
 * grades under it) and the case (the sentence with role and provenance, the
 * window in the prefix's last steps, the original outcome, the evals that match
 * it; no history). A drawer is its page's above-the-fold, read-only, Open page
 * at its top, deep-linked by `?peek=run:<id>`, `?peek=cell:<run>:<case>:<arm>`,
 * `?peek=case:<id>`.
 */
import { useState, type ReactNode } from 'react';
import {
  Button, DrawerBody, DrawerFoot, DrawerSection, Icon, Label, Money, Segmented, Tag, Text, Time,
} from '../../..';
import { Alert } from '../../../icons';
import { cn } from '../../../cn';
import { formatId, formatMoney } from '../../../values/format';
import { href, routes } from '../../../console/paths';
import { ViewFailed } from '../../../console/ViewState';
import { cellLoaders, runLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import type { Band, Bands, CaseLine, CaseRow, OverlayChange, QualityCase, QualityOwner, ReplayGrade, RunGridCell, RunSummary, RunView } from '../../../data/qualityViews';
import { GradeValue, RouteLink, Term, would } from './QualityCommon';
import { BAND_WORDS, EXPLAIN, deltaText, gradeText, listWords } from './words';
import s from './Quality.module.css';

/* Addresses. */

/** The owner's page under the app's Quality. */
export const ownerPath = (o: QualityOwner) => `${o.kind === 'experiment' ? 'experiments' : 'benchmarks'}/${o.id}`;
/** A run's page (the card's child): `experiments/{id}/runs/{n}`. */
export const runPath = (r: Pick<RunSummary, 'owner' | 'number'>) => `${ownerPath(r.owner)}/runs/${r.number}`;
/** A case's page: `experiments/{id}/cases/{n}` (its id where the view gives no number). */
export const casePath = (c: Pick<CaseRow, 'id' | 'owner' | 'number'>) => `${ownerPath(c.owner)}/cases/${c.number ?? c.id}`;

/** The drawer a page has open, from `?peek=`: a run, a cell, a case, a candidate, a form. */
export type Peek =
  | { kind: 'run'; run: string }
  | { kind: 'cell'; run: string; case: string; arm: string }
  | { kind: 'case'; case: string }
  | { kind: 'candidate'; candidate: string }
  | { kind: 'form'; form: string }
  | undefined;

export function peekOf(raw: string | null): Peek {
  if (!raw) return undefined;
  const [kind, ...rest] = raw.split(':');
  if (kind === 'run' && rest[0]) return { kind, run: rest[0] };
  if (kind === 'cell' && rest.length === 3) return { kind, run: rest[0]!, case: rest[1]!, arm: rest[2]! };
  if (kind === 'case' && rest[0]) return { kind, case: rest[0] };
  if (kind === 'candidate' && rest[0]) return { kind, candidate: rest[0] };
  if (kind === 'form' && rest[0]) return { kind, form: rest[0] };
  return undefined;
}

/* Marks. */

const BAND_TONE: Record<Band, 'pass' | 'near' | 'fail'> = { good: 'pass', acceptable: 'near', below: 'fail' };

/** A benchmark's score in its band: the number on the band's soft surface; red carries the hazard's mark (never colour alone). */
export function BandMark({ score, bands, size = 'sm', label }: { score: number; bands: Bands; size?: 'sm' | 'md'; label?: string }) {
  const band: Band = score >= bands.good ? 'good' : score >= bands.acceptable ? 'acceptable' : 'below';
  return (
    <span className={cn(s.mean, s[`mean_${size}`])} data-tone={BAND_TONE[band]} aria-label={label ?? `${gradeText(score)}, ${BAND_WORDS[band]}`} role="img">
      {band === 'below' && <Icon icon={Alert} size="xs" />}
      <span className={s.meanValue}>{gradeText(score)}</span>
    </span>
  );
}

/** A delta against the baseline: its sign and two decimals, better in the good ink, worse in the bad (the sign says it too). */
export function Delta({ d, size = 'xs' }: { d: number; size?: 'xs' | 'sm' }) {
  const r = Math.round(d * 100) / 100;
  return <span className={cn(s.delta, size === 'sm' && s.deltaSm)} data-sign={r > 0 ? 'up' : r < 0 ? 'down' : 'level'}>{deltaText(r)}</span>;
}

/** A candidate's overlay as a minified diff, one key a line. */
export function Changes({ changes, limit }: { changes: readonly OverlayChange[]; limit?: number }) {
  const shown = limit !== undefined ? changes.slice(0, limit) : changes;
  return (
    <ul className={s.changes} aria-label="Keys changed">
      {shown.map((c) => (
        <li key={c.key} className={s.change}>
          <Text size="xs" mono tone="secondary">{c.key}</Text>
          {c.from !== undefined && <><Text size="xs" mono tone="tertiary">{c.from}</Text><Text size="xs" tone="tertiary">→</Text></>}
          <Text size="xs" mono>{c.to}</Text>
        </li>
      ))}
      {shown.length < changes.length && <li><Text size="xs" tone="tertiary">and {changes.length - shown.length} more</Text></li>}
    </ul>
  );
}

/** A replay's grades as chips, one per eval that fired (the scalar against the eval's line), and the evals that didn't fire. */
export function GradeChips({ grades, didNotFire = [] }: { grades: readonly ReplayGrade[]; didNotFire?: readonly string[] }) {
  return (
    <span className={s.chips}>
      {grades.map((g) => (
        <span key={g.eval} className={s.chip} title={`${g.eval}: ${gradeText(g.scalar)}, ${g.scalar < g.threshold ? 'under' : 'at or over'} its line of ${gradeText(g.threshold)}`}>
          <Text size="xs" tone="tertiary">{g.eval}</Text>
          <GradeValue value={g.scalar} threshold={g.threshold} />
        </span>
      ))}
      {didNotFire.map((e) => (
        <span key={`x-${e}`} className={s.chip} data-missed title={`${e} matched the original but not this replay`}>
          <Text size="xs" tone="tertiary">{e}</Text>
          <Text size="xs" tone="warn">didn’t fire</Text>
        </span>
      ))}
    </span>
  );
}

/** A case's lines: step, who, what; the window (the part judged) marked at its start. */
export function CaseLines({ lines, label }: { lines: readonly CaseLine[]; label: string }) {
  return (
    <ol className={s.lines} aria-label={label}>
      {lines.map((l) => (
        <li key={`${l.step}:${l.who}:${l.text}`} className={s.line2} data-window={l.window || undefined}>
          <Text size="xs" tone="tertiary" tnum>{l.step}</Text>
          <Text size="xs" weight="medium">{l.who}</Text>
          <Text size="sm" tone={l.window ? 'primary' : 'secondary'}>{l.text}</Text>
        </li>
      ))}
    </ol>
  );
}

const ROLE_WORD: Record<QualityCase['role'], string> = { tuning: 'tuning', confirmation: 'confirmation' };

/** A case's role as a quiet tag: tuning, confirmation, and regression check when marked. */
export function RoleTags({ c }: { c: Pick<QualityCase, 'role' | 'regression'> }) {
  return (
    <span className={s.tags}>
      <Tag tone={c.role === 'confirmation' ? 'accent' : 'neutral'}>{ROLE_WORD[c.role]}</Tag>
      {c.regression && <Tag tone="neutral">regression check</Tag>}
    </span>
  );
}

/** Where a case came from, in words: `found by a resolution grade of 0.42`, `kept from probe p_0b41`; `copied from …`. */
export function provenanceWords(c: Pick<QualityCase, 'foundBy' | 'copiedFrom'>): string {
  const found = c.foundBy.kind === 'grade' ? `found by a ${c.foundBy.eval} grade of ${gradeText(c.foundBy.scalar)}` : `kept from probe ${c.foundBy.probe}`;
  return c.copiedFrom ? `${found}; copied from ${c.copiedFrom.kind === 'experiment' ? `the experiment “${c.copiedFrom.name}”` : `the ${c.copiedFrom.name} benchmark`}` : found;
}

/** The case's sentence (the card's above-the-fold): `Case #3, from refund-request-125 at steps 40–46 on r2, kept by richard on 7 Nov; tuning; found by …`. */
export function caseSentence(c: CaseRow): string {
  const day = c.at ? new Date(c.at).toLocaleDateString('en-GB', { day: 'numeric', month: 'short' }) : undefined;
  const role = c.role === undefined ? undefined : c.role === 'confirmation' ? 'a confirmation case' : 'a tuning case';
  const name = c.number !== undefined ? `Case #${c.number}` : `The case “${c.name ?? c.id}”`;
  const where = [c.session ? `from ${c.session.label}` : '', c.slice ? `at steps ${c.slice.from}–${c.slice.to}` : '', c.revision ? `on ${c.revision}` : ''].filter(Boolean).join(' ');
  const kept = c.by || day ? `kept${c.by ? ` by ${c.by}` : ''}${day ? ` on ${day}` : ''}` : '';
  const head = [name, where, kept].filter(Boolean).join(', ');
  const tail = [role ? `${role}${c.regression ? ' and a regression check' : ''}` : '', c.foundBy ? provenanceWords({ foundBy: c.foundBy, ...(c.copiedFrom ? { copiedFrom: c.copiedFrom } : {}) }) : ''].filter(Boolean).join(', ');
  return `${head}${tail ? `: ${tail}` : ''}.`;
}

/** The cases as a list: number, the session at the slice, the slice in one line, found by, role; a row opens its drawer. */
export function CasesTable({ cases, onOpen, label, asOf }: { cases: readonly CaseRow[]; onOpen: (id: string) => void; label: string; asOf: string }) {
  if (cases.length === 0) return <Text as="p" tone="tertiary">No cases yet.</Text>;
  return (
    <div className={s.tableHost}>
      <table className={cn(s.table, s.casesTable)} aria-label={label}>
        <thead>
          <tr>
            <th scope="col" className={s.num}><Label>#</Label></th>
            <th scope="col" className={s.cWhen}><Label>Kept</Label></th>
            <th scope="col" className={s.cCase}><Label>Session · steps</Label></th>
            <th scope="col" className={s.cFound}><Label>Found by</Label></th>
            <th scope="col"><Label>Role</Label></th>
          </tr>
        </thead>
        <tbody>
          {cases.map((c) => (
            <tr key={c.id}>
              <td className={s.num}><Text size="sm" tone="tertiary" tnum>{c.number ?? ''}</Text></td>
              <td className={s.cWhen}>{c.at ? <Time form="relative" at={c.at} now={asOf} size="xs" /> : null}</td>
              <td className={s.cCase}>
                <button type="button" className={s.rowButton} onClick={() => onOpen(c.id)} aria-label={`${c.number !== undefined ? `Case #${c.number}` : c.name ?? c.id}${c.session ? `, ${c.session.label}` : ''}${c.slice ? `, steps ${c.slice.from} to ${c.slice.to}` : ''}`}>
                  <Text size="sm" weight="medium">{c.name ?? c.session?.label ?? c.id}</Text>
                  {c.slice ? <Text size="xs" tone="tertiary" tnum>{c.slice.from}–{c.slice.to}</Text> : c.name && c.session ? <Text size="xs" tone="tertiary">{c.session.label}</Text> : null}
                </button>
              </td>
              <td className={s.cFound}><Text size="xs" tone="secondary">{c.foundBy ? provenanceWords({ foundBy: c.foundBy, ...(c.copiedFrom ? { copiedFrom: c.copiedFrom } : {}) }) : ''}</Text></td>
              <td>{c.role !== undefined && <RoleTags c={{ role: c.role, regression: c.regression ?? false }} />}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const STATUS_WORD: Record<RunSummary['status'], string> = { planned: 'planned', running: 'running', done: 'done', failed: 'failed', cancelled: 'cancelled' };

/** The run's verdict in a phrase: `c2 best, +0.05 · better on 2 of 2`; a benchmark's `0.62 on r2`. */
export function verdictWords(r: RunSummary): string {
  if (r.verdict) return `${r.verdict.best} best, ${deltaText(r.verdict.delta)} · better on ${r.verdict.better} of ${r.verdict.of}`;
  if (r.scores) return r.scores.map((x) => `${gradeText(x.score)} on ${x.arm}`).join(', ');
  return '—';
}

/** The run history: one line per run (when, which arms, the verdict, cost; flagged when the eval versions moved), a line opens the run's drawer. */
export function RunsList({ runs, onOpen, asOf, label }: { runs: readonly RunSummary[]; onOpen: (id: string) => void; asOf: string; label: string }) {
  if (runs.length === 0) return <Text as="p" tone="tertiary">Not run yet.</Text>;
  return (
    <ul className={s.runs} aria-label={label}>
      {runs.map((r) => (
        <li key={r.id} className={s.runRow}>
          <button type="button" className={s.rowButton} onClick={() => onOpen(r.id)} aria-label={`${r.kind === 'confirm' ? 'Confirm' : 'Run'} ${r.number}: ${verdictWords(r)}`}>
            <Text size="sm" weight="medium">{r.kind === 'confirm' ? `Confirm (run ${r.number})` : `Run ${r.number}`}</Text>
          </button>
          <Time form="relative" at={r.at} now={asOf} size="xs" />
          <Text size="xs" tone="secondary">{r.arms.join(' · ')}</Text>
          <Text size="sm" tnum>{verdictWords(r)}</Text>
          <span className={s.runEnd}>
            {r.versionsChanged && <Tag tone="warn">eval versions changed</Tag>}
            <Text size="xs" tone={r.status === 'failed' ? 'bad' : 'tertiary'}>{STATUS_WORD[r.status]}{r.by ? ` · by ${r.by}` : ''}</Text>
            <Money micros={r.cost} />
          </span>
        </li>
      ))}
    </ul>
  );
}

/* The run's grid. */

/**
 * The grid: a row per case, a column per arm (the baseline first and marked).
 * The evals that fired on the case are named once, beside the case; each arm's
 * cell stacks its replay's grades in that order (the scalar against the eval's
 * line), `didn’t fire` where an eval matched the original but not this replay.
 * A cell opens its drawer.
 */
export function RunGrid({ view, onCell, limit }: { view: RunView; onCell: (caseId: string, arm: string) => void; limit?: number }) {
  const arms = view.run.arms;
  const rows = limit !== undefined ? view.cases.slice(0, limit) : view.cases;
  const cellOf = (c: string, a: string): RunGridCell | undefined => view.cells.find((x) => x.case === c && x.arm === a);
  const evalsOf = (c: string) => {
    const seen: string[] = [];
    for (const k of view.cells.filter((x) => x.case === c)) for (const e of [...k.grades.map((g) => g.eval), ...k.didNotFire]) if (!seen.includes(e)) seen.push(e);
    return seen;
  };
  return (
    <div className={s.tableHost}>
      <table className={cn(s.table, s.grid)} aria-label={`${view.run.number !== undefined ? `Run ${view.run.number}` : 'The run'}: cases × arms`}>
        <thead>
          <tr>
            <th scope="col" className={s.cCase}><Label>Case</Label></th>
            <th scope="col"><Label>Eval</Label></th>
            {arms.map((a, i) => <th key={a} scope="col" className={s.cArm}><span className={s.armHead}><Text size="sm" weight="medium">{a}</Text>{i === 0 && <Text size="xs" tone="tertiary">baseline</Text>}</span></th>)}
          </tr>
        </thead>
        <tbody>
          {rows.map((c) => {
            const evals = evalsOf(c.id);
            return (
              <tr key={c.id}>
                <th scope="row" className={s.cCase}>
                  <span className={s.caseName}>{c.number !== undefined && <Text size="xs" tone="tertiary" tnum>#{c.number}</Text>}<Text size="sm">{c.session?.label ?? c.summary ?? c.id}</Text></span>
                </th>
                <td><span className={s.stack}>{evals.map((e) => <Text key={e} size="sm" tone="tertiary">{e}</Text>)}</span></td>
                {arms.map((a) => {
                  const cell = cellOf(c.id, a);
                  return (
                    <td key={a} className={s.cArm}>
                      {cell
                        ? (
                          <button type="button" className={s.gridCell} onClick={() => onCell(c.id, a)} aria-label={`case ${c.number !== undefined ? `#${c.number}` : c.session?.label ?? c.id} under ${a}: ${cell.failed ? `failed${cell.failed.reason ? `, ${cell.failed.reason}` : ''}` : cell.grades.map((g) => `${g.eval} ${g.scalar === null ? 'not taken' : gradeText(g.scalar)}`).join(', ')}${cell.didNotFire.length ? `; ${listWords(cell.didNotFire)} didn’t fire` : ''}`}>
                            <span className={s.stack}>
                              {cell.failed && <Text size="sm" tone="bad">failed</Text>}
                              {evals.map((e) => {
                                const g = cell.grades.find((x) => x.eval === e);
                                if (g) return g.scalar === null ? <Text key={e} size="sm" tone="tertiary">not taken</Text> : <GradeValue key={e} value={g.scalar} threshold={g.threshold} />;
                                return cell.didNotFire.includes(e) ? <Text key={e} size="sm" tone="warn">didn’t fire</Text> : <Text key={e} size="sm" tone="tertiary">—</Text>;
                              })}
                            </span>
                          </button>
                        )
                        : <Text size="xs" tone="tertiary">—</Text>}
                    </td>
                  );
                })}
              </tr>
            );
          })}
        </tbody>
      </table>
      {rows.length < view.cases.length && <Text size="xs" tone="tertiary">the first {rows.length} of {view.cases.length} cases; the run’s page has them all</Text>}
    </div>
  );
}

/** The run's footer: an experiment's ranking with cost per arm; a benchmark's score per arm in its band. */
export function RunFooter({ view }: { view: RunView }) {
  const f = view.footer;
  if (f.kind === 'ranking') {
    return (
      <ol className={s.ranking} aria-label="Ranking by the objective">
        {[...f.arms].sort((a, b) => a.rank - b.rank).map((a) => (
          <li key={a.arm} className={s.rank} data-first={a.rank === 1 || undefined}>
            <Text size="sm" tone="tertiary" tnum>{a.rank}</Text>
            <Text size="sm" weight="medium">{a.arm}{a.arm === view.run.arms[0] ? ' (baseline)' : ''}</Text>
            <Text size="sm" tnum>{gradeText(a.score)}</Text>
            {a.arm !== view.run.arms[0] ? <Delta d={a.delta} size="sm" /> : <span />}
            <Money micros={a.cost} />
          </li>
        ))}
      </ol>
    );
  }
  return (
    <ul className={s.ranking} aria-label="Score per arm">
      {f.arms.map((a) => (
        <li key={a.arm} className={s.rank}>
          <span />
          <Text size="sm" weight="medium">{a.arm}</Text>
          {a.score !== undefined ? <BandMark score={a.score} bands={f.bands} /> : <Text size="sm" tone="tertiary">no score</Text>}
          <Text size="xs" tone="tertiary">{a.band ? BAND_WORDS[a.band] : a.score === undefined ? 'nothing graded' : ''}</Text>
          <Money micros={a.cost} />
        </li>
      ))}
    </ul>
  );
}

/** The run's drawer's body: the head in a line, the footer, then the grid's first rows. */
export function RunPeek({ app, run, onCell }: { app: string; run: string; onCell: (caseId: string, arm: string) => void }) {
  const q = useView(['app.quality.run', app, run], runLoaders(app, run));
  if (q.isPending) return <DrawerBody><Text tone="tertiary">Reading the run…</Text></DrawerBody>;
  if (q.isError) return <DrawerBody><ViewFailed what="The run" error={q.error} source={q.source} /></DrawerBody>;
  const v = q.data;
  const r = v.run;
  return (
    <DrawerBody>
      <DrawerSection>
        <Text as="p" size="sm" tone="secondary">
          {r.kind === 'confirm' ? 'A Confirm' : r.number !== undefined ? `Run ${r.number}` : 'A run'} of {r.owner.kind === 'experiment' ? `“${r.owner.name}”` : `the ${r.owner.name} benchmark`}: {r.arms.length === 1 ? r.arms[0] : `${r.arms[0]} (the baseline) against ${listWords(r.arms.slice(1))}`}, started{r.by ? ` by ${r.by}` : ''} <Time form="relative" at={r.at} now={v.asOf} size="sm" />; {r.progress ? `${r.progress.done} of ${r.progress.of} replays ${r.status}` : r.status}; {formatMoney(r.cost)}.
        </Text>
        <Text as="p" size="xs" tone="tertiary">
          {r.evalVersions ? `Graded by ${r.evalVersions.map((e) => `${e.eval} ${e.version}`).join(', ')}${r.versionsChanged ? ' (changed since the run before: a jump may be the ruler moving)' : ''}. ` : ''}The evals fired on {v.fired.fired} of {v.fired.of} replays where they fired on the original.
        </Text>
      </DrawerSection>
      <DrawerSection title="The result"><RunFooter view={v} /></DrawerSection>
      <DrawerSection title="The grid"><RunGrid view={v} onCell={onCell} limit={6} /></DrawerSection>
    </DrawerBody>
  );
}

/** The cell's drawer's body: the sentence, the two columns around the first divergence (baseline or original on the left), the grades under them. */
export function CellPeek({ app, run, kase, arm }: { app: string; run: string; kase: string; arm: string }) {
  const [left, setLeft] = useState<'baseline' | 'original'>('baseline');
  const q = useView(['app.quality.cell', app, run, kase, arm], cellLoaders(app, run, kase, arm));
  if (q.isPending) return <DrawerBody><Text tone="tertiary">Reading the cell…</Text></DrawerBody>;
  if (q.isError) return <DrawerBody><ViewFailed what="The cell" error={q.error} source={q.source} /></DrawerBody>;
  const v = q.data;
  const c = v.case;
  const isBase = v.arm === v.baseline;
  const failed = v.grades.filter((g) => g.scalar !== null && g.threshold !== undefined && g.scalar < g.threshold).length;
  const lined = v.grades.some((g) => g.threshold !== undefined);
  return (
    <DrawerBody>
      <DrawerSection>
        <Text as="p" size="sm" tone="secondary">
          {c.number !== undefined ? `Case #${c.number}` : `The case “${c.name ?? c.id}”`}{c.session ? ` from ${c.session.label}` : ''}{c.slice ? ` at step ${c.slice.from}` : ''}, under {isBase ? `the baseline ${v.arm}` : `${v.arm} against the baseline ${v.baseline}`}; {v.grades.length} {v.grades.length === 1 ? 'grade' : 'grades'}{lined ? `, ${failed} under the line` : ''}; {formatMoney(v.cost)}.{v.divergence !== undefined ? ` The first difference is at step ${v.divergence}.` : ''}
        </Text>
      </DrawerSection>
      <DrawerSection title="The replays" aside={<Segmented size="sm" label="Left column" value={left} onChange={(x) => setLeft(x as 'baseline' | 'original')} options={[{ value: 'baseline', label: 'Baseline' }, { value: 'original', label: 'Original' }]} />}>
        <div className={s.columns}>
          <section className={s.column} aria-label={left === 'baseline' ? `The baseline, ${v.baseline}` : 'The original conversation'}>
            <Label>{left === 'baseline' ? `Baseline · ${v.baseline}` : 'Original'}</Label>
            <CaseLines lines={left === 'baseline' ? v.columns.baseline : v.columns.original} label={left === 'baseline' ? 'The baseline replay' : 'The original'} />
          </section>
          <section className={s.column} aria-label={`This replay, ${v.arm}`}>
            <Label>{isBase ? `Baseline · ${v.arm}` : `Candidate · ${v.arm}`}</Label>
            <CaseLines lines={v.columns.arm} label={`The replay under ${v.arm}`} />
          </section>
        </div>
      </DrawerSection>
      <DrawerSection title="The grades">
        <ul className={s.gradeList}>
          {v.grades.map((g, i) => (
            <li key={`${g.eval}:${i}`} className={s.gradeItem}>
              <span className={s.gradeLine}>
                <RouteLink to={routes.quality(app, `evals/${g.eval}`)}>{g.eval}</RouteLink>
                {g.version && <Text size="xs" tone="tertiary">{g.version}</Text>}
                {g.scalar === null ? <Text size="xs" tone="tertiary">not taken</Text> : <GradeValue value={g.scalar} threshold={g.threshold} />}
                {g.threshold !== undefined && <Text size="xs" tone="tertiary">line {gradeText(g.threshold)}</Text>}
                {g.cost ? <Money micros={g.cost} /> : <Text size="xs" tone="tertiary">free</Text>}
              </span>
              <Text size="xs" tone="secondary">{[
                g.checks ? `checks: ${g.checks.passed} passed${g.checks.failed.length ? `; failed: ${g.checks.failed.join('; ')}` : ''}` : '',
                ...(g.measures ?? []).map((m) => `${m.name} ${gradeText(m.value)}`),
              ].filter(Boolean).join(' · ')}</Text>
              {g.reasoning && <Text as="p" size="sm" tone="secondary">{g.reasoning}</Text>}
            </li>
          ))}
          {(v.didNotFire ?? []).map((e) => (
            <li key={`x-${e}`} className={s.gradeItem}>
              <Text size="sm"><Text size="sm" weight="medium">{e}</Text> matched the original here but not this replay.</Text>
            </li>
          ))}
        </ul>
      </DrawerSection>
    </DrawerBody>
  );
}

/** The case's drawer's body: the sentence with role and provenance, the window in the prefix's last steps and the original outcome, the evals that match it. */
export function CasePeek({ app, c }: { app: string; c: CaseRow }) {
  return (
    <DrawerBody>
      <DrawerSection>
        <Text as="p" size="sm" tone="secondary">{caseSentence(c)}</Text>
        <span className={s.tags}>{c.role !== undefined && <RoleTags c={{ role: c.role, regression: c.regression ?? false }} />}<Tag tone="neutral">{c.owner.kind === 'experiment' ? 'experiment' : 'benchmark'}: {c.owner.name}</Tag></span>
      </DrawerSection>
      {c.lines && (
        <DrawerSection title="The situation, and what happened">
          <Text as="p" size="xs" tone="tertiary">The marked lines are the window, the part the evals judge; a replay starts at its first step.</Text>
          <CaseLines lines={c.lines} label="The prefix's last steps and the original outcome" />
        </DrawerSection>
      )}
      {c.matches && (
        <DrawerSection title="Which evals match it">
          <Text as="p" size="sm" tone="secondary">
            {listWords(c.matches)} {c.matches.length === 1 ? 'fires' : 'fire'} on this case: every replay of it is graded by {c.matches.length === 1 ? 'it' : 'them'}. A case has no checks of its own; what good looks like is the evals’.
          </Text>
          <span className={s.tags}>{c.matches.map((e) => <RouteLink key={e} to={routes.quality(app, `evals/${e}`)}>{e}</RouteLink>)}</span>
        </DrawerSection>
      )}
      {c.session && (
        <DrawerSection>
          <Text size="xs" tone="tertiary">{c.slice
            ? <RouteLink to={routes.step(app, c.session.id, c.slice.from)}>Open {c.session.label} ({formatId(c.session.id)}) at step {c.slice.from}</RouteLink>
            : <RouteLink to={routes.session(app, c.session.id)}>Open {c.session.label} ({formatId(c.session.id)})</RouteLink>}</Text>
        </DrawerSection>
      )}
    </DrawerBody>
  );
}

/**
 * The case's verbs, the drawer's foot: its role (tuning or confirmation), a
 * benchmark's regression mark, Remove. Each logs its route until wired.
 */
export function CaseFoot({ app, c, regression }: { app: string; c: CaseRow; regression?: boolean }) {
  return (
    <DrawerFoot label="Case actions">
      <Button onClick={() => would('quality.case.role', c.role === 'confirmation' ? 'mark as tuning' : 'mark as confirmation', { app, case: c.id })}>{c.role === 'confirmation' ? 'Mark as tuning' : 'Mark as confirmation'}</Button>
      {regression && <Button onClick={() => would('quality.case.regression', c.regression ? 'unmark the regression check' : 'mark as a regression check', { app, case: c.id })}>{c.regression ? 'Not a regression check' : 'Mark as regression check'}</Button>}
      <Button variant="tertiary" danger onClick={() => would('quality.case.remove', 'remove the case', { app, case: c.id })}>Remove</Button>
    </DrawerFoot>
  );
}

/** Plain terms and their explanations, for the offline pages' paragraphs. */
export function Terms({ items }: { items: [string, ReactNode][] }) {
  return <>{items.map(([t, body]) => <Term key={t} term={t}>{body}</Term>)}</>;
}

/** The didn't-fire term, where a grid first shows it. */
export const DID_NOT_FIRE = EXPLAIN.didNotFire;
/** A console route as a plain link's href (the drawers' Open page). */
export const pageHref = (app: string, path: string) => href(routes.quality(app, path));
