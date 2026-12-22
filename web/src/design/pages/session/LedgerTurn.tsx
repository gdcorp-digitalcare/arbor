/*
 * A turn's page (`/apps/{app}/sessions/{id}/ledger/turns/{actor}/{epoch}`;
 * docs/2026-11-07-design-console-pages.md §3.8.5): one claim of one actor and every step of it
 * (the owner, 2026-11-10: "here's a turn and all the ledger entries, then
 * drill into each").
 *
 *   head      the session's (SessionHead), `Session · Ledger`
 *   nav       ‹ Ledger (the Ledger at this turn's first step: ?at=), the
 *             title `extender · turn 9`, the actor's turn before and after
 *   facts     the node's turn summary (view/ledger `turns[]`, S11): what woke
 *             it, how it ended, its steps and their numbers, its span, its
 *             cost; the activity it belongs to, a link to the Activity page
 *   steps     its rows as the Ledger's table draws them (LedgerTable.tsx), a
 *             line a step; a row opens in place (?expand=) to its record and
 *             its ways on: its page, its drawer (?peek=step:<n>), its act
 *
 * It reads the Ledger's pages (LedgerPages), back as far as the turn's first
 * step.
 */
import { useEffect } from 'react';
import { ActorName, Drawer, KindMark, Money, PageIntro, Status, Text, Title, type StatusTone } from '../..';
import { useQueryState } from '../../console/query';
import { href, routes } from '../../console/paths';
import { ViewFailed, ViewLoading } from '../../console/ViewState';
import { formatDuration } from '../../values/format';
import type { LedgerTurnSummary, LedgerWoke, SessionLedgerRead as SessionLedgerView } from '../../data/ledgerViews';
import { SessionHead } from './SessionHead';
import { StepPeek } from './LedgerStep';
import { useLedgerPages, type LedgerPages } from './LedgerPages';
import { LedgerTable } from './LedgerTable';
import { useExpanded } from './Ledger';
import s from './Ledger.module.css';

export function LedgerTurn({ app, id, actor, epoch }: { app: string; id: string; actor: string; epoch: number }) {
  const q = useLedgerPages(app, id);
  if (q.pending) return <ViewLoading what="the turn" />;
  if (!q.pages) return <ViewFailed what="The session's ledger" error={q.error} source={q.source} />;
  return <TurnBody view={q.pages.view} pages={q.pages} actor={actor} epoch={epoch} />;
}

/** A turn's ending as a state: plain words, its tone. */
export const TURN_OUTCOME: Record<LedgerTurnSummary['outcome'], { tone: StatusTone; word: string }> = {
  replied: { tone: 'ok', word: 'Replied' },
  waiting: { tone: 'warn', word: 'Waited on a call' },
  handed: { tone: 'neutral', word: 'Handed on' },
  failed: { tone: 'bad', word: 'Failed' },
  running: { tone: 'live', word: 'Running' },
  done: { tone: 'neutral', word: 'Done' },
};

/** What woke a turn, literally: the kind of wake, its sender, the call it answered or serves. */
export function wokeWords(w: LedgerWoke | undefined): string {
  if (!w) return 'Woke with nothing consumed';
  const from = w.from ? ` from ${w.from}` : '';
  switch (w.kind) {
    case 'boot': return 'Woke at its boot';
    case 'stop': return `Woke to a stop${from}`;
    case 'timer': return `Woke to a timer${w.callId ? ` for ${w.callId}` : ''}`;
    case 'answer': return `Woke to the answer of ${w.tool ?? 'a call'}${w.callId ? ` (${w.callId})` : ''}`;
    default: return `Woke to a message${from || ' from outside'}${w.serves ? `, serving ${w.serves.callId}${w.serves.step ? ` from step ${w.serves.step}` : ''}` : ''}`;
  }
}

export function TurnBody({ view, pages, actor, epoch }: { view: SessionLedgerView; pages?: LedgerPages; actor: string; epoch: number }) {
  const q = useQueryState();
  const peek = q.get('peek');
  const peeked = peek?.startsWith('step:') ? view.rows.find((r) => r.step === Number(peek.slice(5))) : undefined;
  const { expanded, toggle } = useExpanded();
  const turn = view.turns?.find((t) => t.actor === actor && t.epoch === epoch);
  const rows = view.rows.filter((r) => r.actor === actor && r.epoch === epoch);
  const whole = turn ? rows.some((r) => r.step === turn.firstStep) : view.rows.some((r) => r.actor === actor && r.epoch < epoch);
  // read back until the turn's first step is here
  const reaching = pages !== undefined && pages.next !== undefined && !whole;
  useEffect(() => {
    if (reaching && !pages!.loading && !pages!.failed) pages!.loadEarlier();
  }, [reaching, pages?.loading, pages?.next?.beforeStep]);
  const epochs = [...new Set([...view.rows.filter((r) => r.actor === actor).map((r) => r.epoch), ...(view.turns ?? []).filter((t) => t.actor === actor).map((t) => t.epoch)])].sort((a, b) => a - b);
  const prev = epochs.filter((e) => e < epoch).pop();
  const next = epochs.find((e) => e > epoch);
  const a = view.actors.find((x) => x.name === actor);
  const firstStep = turn?.firstStep ?? rows[0]?.step;
  const span = turn?.endedAt ? Date.parse(turn.endedAt) - Date.parse(turn.startedAt) : undefined;
  const out = turn ? TURN_OUTCOME[turn.outcome] : undefined;
  return (
    <div className={s.page}>
      <SessionHead head={view.head} labels={view.labels} page="Ledger" plate="session.turn" />
      <nav className={s.turnNav} aria-label="Turns">
        <a className={s.back} href={href(firstStep !== undefined ? routes.ledgerAt(view.head.app, view.head.id, firstStep) : routes.sessionPage(view.head.app, view.head.id, 'ledger'))}>‹ Ledger</a>
        <span className={s.turnTitle}>
          {a && <KindMark kind={a.kind} instanced={a.instanced} />}
          <Title level="section"><ActorName name={actor} lane={a?.lane} emphasis /> · turn {epoch}</Title>
        </span>
        <span className={s.turnSteps}>
          {prev !== undefined && <a className={s.back} href={href(routes.turn(view.head.app, view.head.id, actor, prev))}>‹ turn {prev}</a>}
          {next !== undefined && <a className={s.back} href={href(routes.turn(view.head.app, view.head.id, actor, next))}>turn {next} ›</a>}
        </span>
      </nav>
      <PageIntro>A turn is one claim of one actor: what woke it, then every step it committed until it waited or finished. Open a step to see what it asked and what came back.</PageIntro>
      {!turn && rows.length === 0 ? (
        <Text as="p" tone="tertiary">{reaching || pages?.loading ? `Reading back to ${actor}'s turn ${epoch}…` : `The ledger holds no turn ${epoch} of ${actor}.`}</Text>
      ) : (
        <>
          <div className={s.turnFacts}>
            <Text as="p" tone="secondary">{wokeWords(turn?.woke ?? rows[0]?.woke)}</Text>
            {turn && (
              <span className={s.turnTotals}>
                {out && <Status tone={out.tone} pulse={turn.outcome === 'running'}>{out.word}</Status>}
                <Text size="sm" tone="tertiary" tnum>
                  {turn.steps} {turn.steps === 1 ? 'step' : 'steps'} ({turn.firstStep === turn.lastStep ? `step ${turn.firstStep}` : `steps ${turn.firstStep}–${turn.lastStep}`}){span !== undefined && span > 0 ? ` · ${formatDuration(span)}` : ''}
                </Text>
                {turn.cost > 0 && <Money micros={turn.cost} />}
                {turn.activity && <a className={s.back} href={href(routes.activity(view.head.app, view.head.id, { activity: turn.activity }))}>its activity ›</a>}
              </span>
            )}
            {!whole && <Text as="p" size="xs" tone="tertiary">Its first steps are before the loaded ones.</Text>}
          </div>
          <section className={s.turnRows} aria-label="Turn">
            <LedgerTable view={view} rows={rows} windows={false} expanded={expanded} onToggle={(n) => toggle(n)} onPeek={(n) => q.set({ peek: `step:${n}` })} />
          </section>
        </>
      )}
      <Drawer open={peeked !== undefined} onClose={() => q.close('peek', 'tab')}>
        {peeked && <StepPeek view={view} row={peeked} />}
      </Drawer>
    </div>
  );
}
