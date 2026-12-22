/*
 * The app's Probes (docs/2026-11-07-design-console-pages.md §3.7.5 "Probes", re-nouned in "The
 * children"): Evaluate. Question: what has someone been trying lately, what
 * did it cost, and what came of it? It reads one view, view/quality/probes
 * (docs/2026-11-08-design-console-views.md §4.1).
 *
 *   head        the eyebrow `App · Quality · Probes`, the app's title row, the
 *               fact line. No action bar: probing is the CLI's inner loop (the
 *               recipe below) and the Ledger's Try a change here.
 *   above       a plain line of what a probe is; the probes listed and their
 *               total cost; the paragraph (graded by every eval that fires;
 *               keep and formalize).
 *   the list    the dominant: the probes newest first, each in plain words:
 *               who and when, the session at the step (to the Ledger), the
 *               change as a minified diff, what it did in a sentence, its grades
 *               (every eval that fired, against its line), its cost, and what
 *               was kept (a case · an experiment · nothing). On a probe nothing
 *               was kept from, its two exits: Keep as case (one choice: the
 *               owner, in a drawer, ?peek=form:keep.<probe>) and Formalize (a
 *               new experiment; asked once, inline).
 *   recipes     A probe; keep and formalize as the CLI says them.
 *
 * Departures from the card: the verbs are on the list's rows, because the
 * probe's own page (the cell with the left column fixed to the original) is
 * not built; the filter by who and by session waits until there are more than
 * a handful of probes.
 *
 * Responsive: 1440 a probe on two lines (who, session, change; what it did,
 * grades, cost, kept, the verbs); 768 the change under the session; 390 every
 * part on its own line.
 */
import { useState } from 'react';
import {
  Button, Drawer, DrawerBody, DrawerFoot, DrawerHead, DrawerSection, EntityRef, Label, Text, Time, Title,
} from '../../..';
import { formatMoney } from '../../../values/format';
import { useQueryState } from '../../../console/query';
import { routes } from '../../../console/paths';
import { ViewFailed, ViewLoading } from '../../../console/ViewState';
import { probesLoaders } from '../../../data/quality';
import { useView } from '../../../data/useView';
import { QUALITY_ROUTES, type ProbeRow, type ProbesView, type QualityOwner } from '../../../data/qualityViews';
import { AskBar } from './Experiment';
import { Changes, GradeChips, Terms, ownerPath } from './Offline';
import { AppFacts, AppState, Explain, Fact, PEEK, QualityHead, Recipes, RouteLink, would } from './QualityCommon';
import { EXPLAIN, recipes } from './words';
import s from './Quality.module.css';

export function AppProbes({ name }: { name: string }) {
  const q = useView(['app.quality.probes', name], probesLoaders(name));
  if (q.isPending) return <ViewLoading what="the probes" />;
  if (q.isError) return <ViewFailed what="The app's probes" error={q.error} source={q.source} />;
  return <AppProbesBody view={q.data} />;
}

/** Keep as case into an owner: what it would call. */
export function keepAsCase(app: string, probe: string, owner: QualityOwner) {
  // TODO: quality.probe.keep (the evals module's route: copies the probe's point into the owner's cases)
  would(QUALITY_ROUTES.probeKeep, 'keep the probe as a case', { app, probe, owner: `${owner.kind}:${owner.id}` });
}

/** Formalize into a new experiment: what it would call. */
export function formalize(app: string, probe: string) {
  // TODO: quality.probe.formalize (the evals module's route: a new experiment, the change its c1, the point its first case)
  would(QUALITY_ROUTES.probeFormalize, 'formalize the probe into an experiment', { app, probe });
}

const KEPT = 'form:keep.';

export function AppProbesBody({ view }: { view: ProbesView }) {
  const qs = useQueryState();
  const app = view.head.name;
  const raw = qs.get(PEEK) ?? '';
  const keeping = raw.startsWith(KEPT) ? view.probes.find((p) => p.id === raw.slice(KEPT.length)) : undefined;
  const total = view.probes.reduce((a, p) => a + p.cost, 0);
  // the recipes name a probe nothing was kept from, when there is one
  const open = view.probes.find((p) => !p.kept) ?? view.probes[0];
  return (
    <div className={s.page}>
      <QualityHead
        plate="app.quality.probes"
        eyebrow="App · Quality · Probes"
        title={app}
        marks={<AppState head={view.head} />}
        facts={(
          <>
            <AppFacts head={view.head} />
            <span><Fact>{view.probes.length}</Fact> recent {view.probes.length === 1 ? 'probe' : 'probes'}</span>
            <span><Fact>{formatMoney(total)}</Fact> in all</span>
          </>
        )}
      />
      <Text as="p" size="md" tone="secondary">{EXPLAIN.probeShort}</Text>
      <Explain>
        <Terms items={[
          ['Probe', EXPLAIN.probe],
          ['Keep as case', EXPLAIN.keep],
          ['Formalize', EXPLAIN.formalize],
        ]} />
      </Explain>
      <section className={s.block} aria-labelledby="probes-list">
        <div className={s.blockHead}>
          <Title level="section" id="probes-list">Recent probes</Title>
          <Text size="xs" tone="tertiary">newest first · a session opens at the step in its Ledger</Text>
        </div>
        {view.probes.length === 0
          ? <Text as="p" tone="tertiary">No probes yet. The Ledger’s Try a change here starts one, or the CLI below.</Text>
          : <ul className={s.probeList} aria-label="Probes">{view.probes.map((p) => <ProbeLine key={p.id} app={app} p={p} asOf={view.asOf} onKeep={() => qs.set({ [PEEK]: `${KEPT}${p.id}` })} />)}</ul>}
      </section>
      <Recipes
        id="probes-recipes"
        title="Probing, as the CLI says it"
        note="A probe's change is written where it is asked: in the CLI, or the Ledger's Try a change here on a step."
        lines={[
          { what: 'Probe a step', line: recipes.probe(app) },
          { what: 'Keep as case', line: recipes.keepCase(app, open?.id ?? '<probe>', view.owners?.[0]) },
          { what: 'Formalize', line: recipes.formalize(app, open?.id ?? '<probe>') },
        ]}
      />
      <Drawer open={keeping !== undefined} onClose={() => qs.close(PEEK)}>
        <DrawerHead kind="Probe" title={keeping ? `Keep ${keeping.id} as a case` : 'Keep as case'} />
        {keeping && <KeepForm app={app} p={keeping} owners={view.owners ?? []} onDone={() => qs.close(PEEK)} />}
      </Drawer>
    </div>
  );
}

/** Where a probe forked: at a step, or at a ledger position where the view gives that. */
const pointWords = (p: ProbeRow) => (p.step !== undefined ? `at step ${p.step}` : `at position ${p.position ?? '?'}`);

function keptWords(p: ProbeRow) {
  if (!p.kept) return 'nothing kept';
  return p.kept.kind === 'case' ? `kept as a case of ${p.kept.owner.kind === 'benchmark' ? `the ${p.kept.owner.name} benchmark` : `“${p.kept.owner.name}”`}` : `formalized as “${p.kept.name}”`;
}

function ProbeLine({ app, p, asOf, onKeep }: { app: string; p: ProbeRow; asOf: string; onKeep: () => void }) {
  const [asking, setAsking] = useState(false);
  return (
    <li className={s.probe}>
      <div className={s.probeHead}>
        {p.by && <Text size="sm" weight="medium">{p.by}</Text>}
        <Time form="relative" at={p.at} now={asOf} size="xs" />
        <Text size="sm" tone="secondary">probed <RouteLink to={p.step !== undefined ? routes.step(app, p.session.id, p.step) : routes.sessionPage(app, p.session.id, 'ledger')}>{p.session.label} {pointWords(p)}</RouteLink> on <EntityRef kind="revision" app={app} id={p.revision} /></Text>
        {p.status !== 'done' && <Text size="xs" tone={p.status === 'failed' ? 'bad' : 'accent'}>{p.status}</Text>}
      </div>
      <div className={s.probeBody}>
        <div className={s.probeChange}>
          <Label>The change</Label>
          <Changes changes={p.changes} />
        </div>
        <div className={s.probeResult}>
          {p.outcome && <Text as="p" size="sm">{p.outcome}</Text>}
          {p.grades && <GradeChips grades={p.grades} />}
        </div>
        <div className={s.probeEnd}>
          <Text size="sm" tnum>{formatMoney(p.cost)}</Text>
          <Text size="xs" tone={p.kept ? 'secondary' : 'tertiary'}>
            {p.kept ? <RouteLink to={routes.quality(app, p.kept.kind === 'case' ? ownerPath(p.kept.owner) : `experiments/${p.kept.id}`)}>{keptWords(p)}</RouteLink> : keptWords(p)}
          </Text>
        </div>
      </div>
      {!p.kept && p.status === 'done' && (asking
        ? <AskBar asking="formalize" words={`Formalize ${p.id}: a new experiment on ${p.revision}, its change as c1, ${p.session.label} ${pointWords(p)} its first case${p.grades ? `, and ${p.grades.map((g) => g.eval).join(', ')} deciding` : ''}.`} onYes={() => { formalize(app, p.id); setAsking(false); }} onNo={() => setAsking(false)} />
        : (
          <span className={s.askButtons}>
            <Button size="sm" onClick={onKeep}>Keep as case</Button>
            <Button size="sm" onClick={() => setAsking(true)}>Formalize</Button>
          </span>
        ))}
    </li>
  );
}

/** Keep as case: one choice, the owner (a benchmark or an open experiment). */
function KeepForm({ app, p, owners, onDone }: { app: string; p: ProbeRow; owners: QualityOwner[]; onDone: () => void }) {
  const [owner, setOwner] = useState<QualityOwner | undefined>(owners[0]);
  return (
    <>
      <DrawerBody>
        <DrawerSection>
          <Text as="p" size="sm" tone="secondary">{p.session.label} {pointWords(p)} becomes a case of the owner picked: everything up to the step as the prefix, what happened after it as the original outcome. The owner’s next run replays it.</Text>
        </DrawerSection>
        <DrawerSection title="Into">
          <ul className={s.ownerList} aria-label="Into">
            {owners.map((o) => {
              const on = owner?.kind === o.kind && owner.id === o.id;
              return (
                <li key={`${o.kind}:${o.id}`}>
                  <button type="button" className={s.ownerChoice} aria-pressed={on} onClick={() => setOwner(o)}>
                    <Text size="xs" tone="tertiary">{o.kind}</Text>
                    <Text size="sm" weight={on ? 'medium' : 'normal'}>{o.name}</Text>
                  </button>
                </li>
              );
            })}
          </ul>
        </DrawerSection>
      </DrawerBody>
      <DrawerFoot label="Keep actions" note={owner ? <Text size="xs" tone="tertiary" mono>{recipes.keepCase(app, p.id, owner)}</Text> : undefined}>
        <Button variant="primary" disabled={!owner} onClick={() => { if (owner) keepAsCase(app, p.id, owner); onDone(); }}>Keep</Button>
        <Button variant="tertiary" onClick={onDone}>Cancel</Button>
      </DrawerFoot>
    </>
  );
}
