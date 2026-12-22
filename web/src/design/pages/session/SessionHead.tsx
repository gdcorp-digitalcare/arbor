/*
 * The session's head, the same on every page of the session (the owner,
 * 2026-11-09: "everything above the action bar, including the action bar,
 * should be on every session child page"; only the action bar's verbs are the
 * page's). On the Overview's grid, of the band's proportions:
 *
 *   title       the eyebrow (`Session`, the kind above the name; on a child
 *               page `Session · Topology`, the page after a middot), --space-1
 *               above the title row: the label as the page's one h1, the id
 *               tag that copies the whole id, the state; with no label the
 *               title is `session <short id>` and the tag is its copy button
 *               alone, so the figure shows once
 *   facts       one fact line in words, secondary (`support · revision r2 ·
 *               release … · ingress latest · partition default (many) ·
 *               placed store-east · open 1m25s`: each value after its word, in
 *               the sentence's own face at medium weight; it wraps, no line
 *               starting with a middot); the labels as quiet tags; the action
 *               bar under them, flush with their edge, exactly the verbs the
 *               page supplies (`actions`): the Overview's the session's
 *               lifecycle (SessionLifecycle: Terminate, Archive once closed),
 *               a child page's its own; none, no bar (the head ends at the tags)
 *   plate       right of them, the page's cyanotype plate (Cyanotype; one
 *               per page, figure/plates.ts; owner review 2026-11-10, in place
 *               of the Stand and the Bench): as tall as the text beside it and
 *               never taller than --figure-head, adding no height of its own,
 *               so the head is as tall as its text with or without it
 *
 * A page's own title row follows the head (the caller's, not the head's).
 *
 * Responsive (the head's own container): at or under 1100 the head on three
 * columns, the plate in the last; with the rail a drawer (the shell at or
 * under 768) the plate goes.
 */
import { useState, type ReactNode } from 'react';
import { ActionBar, Button, Cyanotype, EntityRef, IdTag, Label, Status, Tag, Text, Title, type StatusTone } from '../..';
import type { PageKey } from '../../figure/plates';
import { Archive, Stop } from '../../icons';
import { formatDuration, formatId, sessionName } from '../../values/format';
import { href, routes } from '../../console/paths';
import type { SessionHeadFacts, SessionOutcome, SessionState } from '../../data/views';
import s from './SessionHead.module.css';

export const SESSION_STATE: Record<SessionState, { tone: StatusTone; word: string }> = {
  running: { tone: 'live', word: 'Running' },
  waiting: { tone: 'warn', word: 'Waiting on a human' },
  idle: { tone: 'neutral', word: 'Idle' },
  parked: { tone: 'warn', word: 'Parked' },
  closing: { tone: 'neutral', word: 'Closing' },
  closed: { tone: 'neutral', word: 'Closed' },
  archived: { tone: 'neutral', word: 'Archived' },
};

/** A closed session's outcome as its state: the wire's status, in its tone (an unknown status at rest, its word as given). */
export const OUTCOME: Record<string, { tone: StatusTone; word: string }> = {
  succeeded: { tone: 'ok', word: 'Succeeded' },
  failed: { tone: 'bad', word: 'Failed' },
  cancelled: { tone: 'warn', word: 'Cancelled' },
  closed: { tone: 'neutral', word: 'Closed' },
};

/**
 * The state the head draws: once the session has closed (or been archived)
 * with an outcome, the outcome's status; else the session's state.
 */
export function stateOf(state: SessionState, outcome?: SessionOutcome | null): { tone: StatusTone; word: string } {
  if ((state === 'closed' || state === 'archived') && outcome) {
    return OUTCOME[outcome.status] ?? { tone: 'neutral', word: outcome.status.charAt(0).toUpperCase() + outcome.status.slice(1) };
  }
  return SESSION_STATE[state];
}

export interface SessionTitleProps {
  id: string;
  /** The caller's name for it; none: the title is the short id. */
  label?: string;
  state: SessionState;
  /** A closed session's outcome: its status is the state word. */
  outcome?: SessionOutcome | null;
  /** A replay's origin: a quiet tag after the state. */
  replayOf?: { session: string; step: number };
  /** The child page's name, the eyebrow's second word (`Session · Topology`); none on the Overview. */
  page?: string;
}

/** The eyebrow and the title row: the session's name, its id tag, its state (a replay's tag after it), nothing else. */
export function SessionTitle({ id, label, state, outcome, replayOf, page }: SessionTitleProps) {
  const st = stateOf(state, outcome);
  return (
    <div className={s.block}>
      <Label>{page ? `Session · ${page}` : 'Session'}</Label>
      <span className={s.title}>
        <Title level="page">{sessionName({ id, label })}</Title>
        {/* a title that is the fallback `session <short id>` already shows the id: the copy button alone */}
        <IdTag id={id} size="md" copy stamp={label !== undefined} />
        <Status tone={st.tone} pulse={st.tone === 'live'}>{st.word}</Status>
        {replayOf && <Tag name="replay">of {formatId(replayOf.session)}@{replayOf.step}</Tag>}
      </span>
    </div>
  );
}

/** An end reason in words: `max_lifetime` → `max lifetime`. */
const reasonWords = (r: string) => r.replace(/_/g, ' ');

export interface SessionHeadProps {
  head: SessionHeadFacts;
  /** The labels a step set: the quiet tags under the fact line. */
  labels: readonly { key: string; value: string }[];
  /** The child page's name, after `Session` in the eyebrow; none on the Overview. */
  page?: string;
  /**
   * The page's action bar, exactly the verbs it supplies (an ActionBar, or
   * SessionLifecycle on the Overview); none: no bar, the head ends at the tags.
   */
  actions?: ReactNode;
  /** The page whose cyanotype plate sits right of the text (figure/plates.ts). */
  plate: PageKey;
}

/** A verb's stand-in until it is wired: logs what it would call. */
function would(route: string, what: string, args: Record<string, unknown> = {}) {
  console.info(`[console] ${what} → ${route}`, args);
}

/** How far the session's clock runs ahead of the node's: `+1d`, `+2h 00m`; none at zero. */
export const clockWords = (ms: number | undefined): string | undefined => (ms && ms > 0 ? `+${formatDuration(ms)}` : undefined);

/** The session's head, the same on every page of it; the action bar's page verbs are the caller's. */
export function SessionHead({ head: h, labels, page, actions, plate }: SessionHeadProps) {
  const ended = h.state === 'closed' || h.state === 'archived';
  const replay = h.kind === 'replay' ? h.replayOf : undefined;
  const clock = clockWords(h.clockOffset);
  const ending = ended && h.outcome ? (h.outcome.summary ?? (h.outcome.reason ? `ended: ${reasonWords(h.outcome.reason)}` : undefined)) : undefined;
  return (
    <header className={s.frame}>
      <div className={s.head}>
        <div className={s.titleBlock}><SessionTitle id={h.id} label={h.label} state={h.state} outcome={h.outcome} replayOf={replay} page={page} /></div>
        <div className={s.headFacts}>
          <Text as="p" tone="secondary">
            <Parts>
              {replay && (
                <span>replay of <a className={s.factLink} href={href(routes.step(h.app, replay.session, replay.step))}><Fact>{formatId(replay.session)}</Fact></a></span>
              )}
              <span><EntityRef kind="app" app={h.app} /></span>
              <span>revision <EntityRef kind="revision" app={h.app} id={h.revision} weight="medium" /></span>
              <span>release <EntityRef kind="release" app={h.app} id={h.release} weight="medium" /></span>
              <span>ingress <EntityRef kind="ingress" app={h.app} id={h.ingress} weight="medium" /></span>
              {h.partition && <span>partition <EntityRef kind="partition" app={h.app} id={h.partition.name} weight="medium" /> ({h.partition.mode})</span>}
              <span>placed <EntityRef kind="placement" id={h.placement} weight="medium" /></span>
              <span>{ended ? 'was open' : 'open'} <Fact>{formatDuration(h.elapsed) ?? '—'}</Fact></span>
              {clock && <span title="The session's clock is advanced past the node's: its timers fire on its own time.">clock <Fact>{clock}</Fact></span>}
            </Parts>
          </Text>
          {/* how it ended, in the root's own words (or the end reason's): a fact, quiet */}
          {ending && <Text as="p" size="sm" tone="tertiary">{ending}</Text>}
          {labels.length > 0 && (
            <div className={s.labels} aria-label="Labels">
              {labels.map((l) => <Tag key={l.key} name={l.key}>{l.value}</Tag>)}
            </div>
          )}
          {actions !== undefined && <div className={s.actions}>{actions}</div>}
        </div>
        <div className={s.figure} aria-hidden="true"><Cyanotype page={plate} /></div>
      </div>
    </header>
  );
}

/** A value inside the fact line's sentence: the sentence's own face and ink at medium weight, never the mono (values/Ref.tsx says when a ref is mono). */
function Fact({ children }: { children: ReactNode }) {
  return <Text tone="secondary" weight="medium">{children}</Text>;
}

/**
 * A value's parts on one line with a middot between them, each wrapping whole;
 * a part that starts a line has its middot clipped, so no line starts with one.
 */
function Parts({ children }: { children: ReactNode }) {
  return <span className={s.parts}><span className={s.partsIn}>{children}</span></span>;
}

/**
 * The session's lifecycle verbs as the Overview's action bar (the Overview's
 * alone: a child page's bar holds only its own verbs): Terminate while it runs
 * (danger, confirmed, the blast radius stated); Archive once closed. The
 * confirmation is what guards them, and while it asks it takes the bar's place.
 */
export function SessionLifecycle({ head, actors, held }: {
  head: SessionHeadFacts;
  /** How many actors Terminate closes, and how many held calls it drops: the confirmation's blast radius. */
  actors: number;
  held: number;
}) {
  const [asking, setAsking] = useState<'terminate' | 'archive' | null>(null);
  const closed = head.state === 'closed';
  const ended = closed || head.state === 'archived';
  if (asking) {
    const terminate = asking === 'terminate';
    return (
      <div className={s.confirm} role="group" aria-label={terminate ? 'Confirm terminate' : 'Confirm archive'}>
        <Text tone="secondary">
          {terminate
            ? `Terminate ${actors} ${actors === 1 ? 'actor' : 'actors'}${held > 0 ? `; ${held === 1 ? 'the held call is' : `${held} held calls are`} dropped` : ''}.`
            : "Archive: the rows move to one file; the session stays listed."}
        </Text>
        <Button size="sm" danger={terminate} icon={terminate ? Stop : Archive} onClick={() => {
          // TODO: sessions.terminate (DELETE /v1/apps/{app}/sessions/{id}, through @arbor/client's session.close); sessions.archive (POST /v1/admin/sessions/{id}/archive)
          would(terminate ? 'sessions.terminate' : 'sessions.archive', terminate ? 'terminate' : 'archive', { session: head.id });
          setAsking(null);
        }}>{terminate ? 'Terminate' : 'Archive'}</Button>
        <Button size="sm" variant="tertiary" onClick={() => setAsking(null)}>Cancel</Button>
      </div>
    );
  }
  if (!closed && ended) return null;
  return (
    <ActionBar label="Session actions">
      {closed && <Button icon={Archive} onClick={() => setAsking('archive')}>Archive</Button>}
      {!ended && <Button danger icon={Stop} onClick={() => setAsking('terminate')}>Terminate</Button>}
    </ActionBar>
  );
}
