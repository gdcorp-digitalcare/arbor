/*
 * What a step recorded, as the Ledger's open row, the step's drawer and the
 * step's page show it (docs/2026-11-07-design-console-pages.md §3.8.5): its record, a line a
 * slot (LedgerRow.recordOf: consumed, model, called, result, sent, withdrew,
 * state, notes) with the node's previews; the link to the act that tells it
 * on the Activity page; and the marks that need a reader's eye (held, failed,
 * parked, a cap, acted for), each an icon with its words.
 */
import { ActorName, Icon, Text, Tooltip } from '../..';
import { ActsFor } from '../../icons';
import { href, routes } from '../../console/paths';
import type { LedgerActor, LedgerStepRead as LedgerStep, SessionLedgerRead as SessionLedgerView } from '../../data/ledgerViews';
import { MARK } from './LedgerWords';
import { recordOf, type RecordPart } from './LedgerRow';
import s from './LedgerRecord.module.css';

const actorOf = (view: SessionLedgerView, name: string): LedgerActor | undefined => view.actors.find((a) => a.name === name);

/** A record line's runs: words, an actor's name in its lane, a tool, quoted content, a code value, a step (a link to it in the Ledger). */
function Parts({ parts, view }: { parts: RecordPart[]; view: SessionLedgerView }) {
  return (
    <>
      {parts.map((p, i) => {
        switch (p.k) {
          case 'actor': return <ActorName key={i} name={p.v} lane={actorOf(view, p.v)?.lane} size="xs" />;
          case 'tool': return <span key={i} className={s.tool}>{p.v}</span>;
          case 'code': return <span key={i} className={s.code}>{p.v}</span>;
          case 'quote': return <span key={i} className={s.quote}>“{p.v}”</span>;
          case 'step': return <a key={i} className={s.inlineStep} href={href(routes.ledgerAt(view.head.app, view.head.id, p.step))}>{p.v}</a>;
          default: return <span key={i}>{p.v}</span>;
        }
      })}
    </>
  );
}

/** What a step recorded, a line a slot; a step that recorded nothing says so. */
export function Record({ row, view }: { row: LedgerStep; view: SessionLedgerView }) {
  const lines = recordOf(row);
  if (lines.length === 0) return <span className={s.record}><Text size="xs" tone="tertiary">nothing recorded</Text></span>;
  return (
    <span className={s.record}>
      {lines.map((l, i) => (
        <span key={i} className={s.recordLine} data-slot={l.slot} data-tone={l.tone}>
          <span className={s.slot}>{l.slot}</span>
          <span className={s.recordText}><Parts parts={l.parts} view={view} /></span>
        </span>
      ))}
    </span>
  );
}

/** The link from a step to the act that tells it on the Activity page; a quiet step's to its activity. */
export function ActivityLink({ row, app, session }: { row: LedgerStep; app: string; session: string }) {
  if (!row.activity) return null;
  return (
    <a className={s.activityLink} href={href(routes.activity(app, session, { activity: row.activity.id, ...(row.activity.key !== undefined ? { act: row.activity.key } : {}) }))}
      title={row.activity.key !== undefined ? 'The act that tells this step, on the Activity page' : 'The activity this quiet step belongs to'}>
      in Activity
    </a>
  );
}

/** A step that acted for someone: the person, shielded, whom in its tooltip. */
export function ActedForMark({ who }: { who?: string[] }) {
  if (!who || who.length === 0) return null;
  const words = `acted for ${who.join(', ')}`;
  return (
    <Tooltip label={words}>
      <span className={s.mark} data-mark="acted" role="img" aria-label={words} tabIndex={0}><Icon icon={ActsFor} size="sm" /></span>
    </Tooltip>
  );
}

/** The marks that need a reader's eye beside the step: held, failed, parked, a cap. */
export function Marks({ row }: { row: LedgerStep }) {
  const shown = row.marks.filter((m) => m.kind === 'held' || m.kind === 'failed' || m.kind === 'park' || m.kind === 'cap');
  if (shown.length === 0) return null;
  return (
    <>
      {shown.map((m) => (
        <Tooltip key={m.kind + m.detail} label={m.open ? `${m.detail}: needs you` : m.detail}>
          <span className={s.mark} data-mark={m.kind} data-open={m.open || undefined} role="img" aria-label={`${MARK[m.kind].word}: ${m.detail}${m.open ? ', needs you' : ''}`} tabIndex={0}>
            <Icon icon={MARK[m.kind].icon} size="sm" />
          </span>
        </Tooltip>
      ))}
    </>
  );
}
