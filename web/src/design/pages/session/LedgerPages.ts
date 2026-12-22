// The Ledger's pages: the newest kept current (data/follow.ts: on the node,
// read forward on the session's stream while it is open and the session has not
// ended, else read again on the view's interval), the
// others read once each as the reader asks for them, all merged into one view
// (data/ledger.ts mergePages). The node's view pages from now backwards by
// its `next` cursor (`before_step`: the steps a page holds are counted, not
// ledger positions); the mock's pages the same way.
//
// A link or a jump to a step the loaded steps do not hold reads the page that
// holds it in one request (`around_step`) and shows that page, not the newest:
// from there the reader goes earlier (the older cursor, as ever) and later
// (the forward read, `after` the newer cursor, Later steps). While the steps
// loaded do not reach the newest page, its rows are not merged (they would be
// drawn as the steps after a gap): the poll goes on, but the page it reads
// joins the rest only when the later reads arrive at it.
import { useCallback, useMemo, useRef, useState } from 'react';
import { useQueries } from '@tanstack/react-query';
import { ledgerFollow, ledgerLoaders, mergePages, pageLoaders } from '../../data/ledger';
import { useFollowedView } from '../../data/follow';
import { envelopeOf } from '../../data/errors';
import { useSource } from '../../data/source';
import { VIEW_KEY } from '../../data/useView';
import { readLate } from './AsOf';
import type { LedgerCursor, LedgerForward, LedgerRead, LedgerStepRead, SessionLedgerRead } from '../../data/ledgerViews';

export interface LedgerPages {
  /** The pages read so far, as one view. */
  view: SessionLedgerRead;
  /** Steps before the loaded ones remain: the cursor the next older read takes. */
  next?: LedgerCursor;
  /** Steps after the loaded ones are not here (the newest page is not joined): where the forward read starts. */
  later?: LedgerForward;
  /** A page is being read. */
  loading: boolean;
  /** A later page is being read. */
  loadingLater: boolean;
  /** An earlier page's read (or the one of the step the reader went to) failed: its words. */
  failed?: string;
  /** A later page's read failed: its words. */
  failedLater?: string;
  /** The step the reader went to and the session does not have. */
  missing?: number;
  /** How many forward reads the view holds: a change is the reader's own act. */
  laterReads: number;
  /** Read the next older page (once; a second call while it reads does nothing). */
  loadEarlier: () => void;
  /** Read the next forward page (once; a second call while it reads does nothing). */
  loadLater: () => void;
}

const sameCursor = (a: LedgerCursor, b: LedgerCursor) => a.beforeStep === b.beforeStep;

interface Reads {
  /** The step an around page was read for. */
  around?: number;
  cursors: LedgerCursor[];
  /** The forward reads asked for (Load later steps), each from a `newer` as served: its position and its state. */
  afters: Pick<LedgerForward, 'after' | 'state'>[];
}

const words = (e: unknown) => (e instanceof Error ? e.message : 'the read failed');

/**
 * `step` is the step the page was opened on or the reader went to (?at=,
 * ?step=, an opened peek): when the loaded steps do not hold it, the page that
 * does is read, once.
 */
export function useLedgerPages(app: string, id: string, step?: number): { pending: boolean; error?: unknown; source: ReturnType<typeof useSource>[0]; pages?: LedgerPages } {
  const newest = useFollowedView(app, id, ['session.ledger', app, id], ledgerLoaders(app, id), ledgerFollow(app, id));
  const [source] = useSource();
  const [reads, setReads] = useState<Reads & { app: string; id: string }>({ app, id, cursors: [], afters: [] });
  const cur: Reads = reads.app === app && reads.id === id ? reads : { cursors: [], afters: [] };
  const key = (kind: string, n: number | string) => [VIEW_KEY, source, 'session.ledger.' + kind, app, id, n];
  const afterKey = (a: Reads['afters'][number]) => `${a.after}|${a.state ?? ''}`;
  const read = (kind: string, n: number | string, what: LedgerRead) => ({
    queryKey: key(kind, n), queryFn: pageLoaders(app, id, what)[source], retry: false, staleTime: Number.POSITIVE_INFINITY,
  });
  const aroundRes = useQueries({ queries: (cur.around === undefined ? [] : [cur.around]).map((n) => read('around', n, { around: n })) })[0];
  const olderQ = useQueries({ queries: cur.cursors.map((c) => read('page', c.beforeStep, { before: c })) });
  const laterQ = useQueries({ queries: cur.afters.map((a) => read('after', afterKey(a), { after: a.after, ...(a.state !== undefined ? { state: a.state } : {}) })) });
  const around = aroundRes?.data;
  // a page is read for a step once: a refusal (the session has no such step) is not read again
  const missing = aroundRes?.isError && envelopeOf(aroundRes.error).code === 'not_found.step' ? cur.around : undefined;

  // every row any read has held, so a newest page that moved on leaves no gap behind it; a new around page starts afresh
  const seen = useRef<{ k: string; rows: Map<number, LedgerStepRead> }>({ k: '', rows: new Map() });
  // an around page that has arrived starts the rows afresh: what was held while it was read is not its neighbour
  const seenKey = `${source}|${app}|${id}|${cur.around ?? ''}|${around ? 'read' : ''}`;
  if (seen.current.k !== seenKey) seen.current = { k: seenKey, rows: new Map() };
  const loadedOlder = olderQ.map((q) => q.data).filter((d): d is SessionLedgerRead => d !== undefined);
  const loadedLater = laterQ.map((q) => q.data).filter((d): d is SessionLedgerRead => d !== undefined);
  // the reads, as one key: a dependency list must keep its length
  const readsKey = [aroundRes, ...olderQ, ...laterQ].map((q) => q?.dataUpdatedAt ?? 0).join(',');
  // when a read of the node's came back older than it was built: the page says so (AsOf); a current view carries nothing, so it keeps its identity
  const readAt = readLate(newest.data?.asOf, source, newest.dataUpdatedAt);
  const view = useMemo(
    () => (newest.data ? { ...mergePages(newest.data, { ...(around ? { around } : {}), older: loadedOlder, later: loadedLater }, seen.current.rows), ...(readAt !== undefined ? { readAt } : {}) } : undefined),
    [newest.data, readsKey, seenKey, readAt],
  );

  // the step the reader went to, not among the loaded ones: its page, in one read
  const held = view?.rows.some((r) => r.step === step) ?? false;
  if (step !== undefined && view && !held && cur.around !== step) {
    setReads({ app, id, around: step, cursors: [], afters: [] });
  }

  const loading = olderQ.some((q) => q.isPending) || (aroundRes?.isPending ?? false);
  const loadingLater = laterQ.some((q) => q.isPending);
  const failedQ = [aroundRes, ...olderQ].find((q) => q?.isError && !(q === aroundRes && missing !== undefined));
  const failedLaterQ = laterQ.find((q) => q.isError);
  const next = view?.older;
  const later = view?.newer;
  const loadEarlier = useCallback(() => {
    if (!next) return;
    setReads((r) => {
      const base = r.app === app && r.id === id ? r : { app, id, cursors: [], afters: [] };
      return base.cursors.some((c) => sameCursor(c, next)) ? base : { ...base, cursors: [...base.cursors, next] };
    });
  }, [next?.beforeStep, app, id]);
  const loadLater = useCallback(() => {
    if (!later) return;
    setReads((r) => {
      const base = r.app === app && r.id === id ? r : { app, id, cursors: [], afters: [] };
      const at = { after: later.after, ...(later.state !== undefined ? { state: later.state } : {}) };
      return base.afters.some((a) => afterKey(a) === afterKey(at)) ? base : { ...base, afters: [...base.afters, at] };
    });
  }, [later?.after, later?.state, app, id]);
  if (newest.isPending) return { pending: true, source };
  if (newest.isError || !view) return { pending: false, error: newest.error, source };
  // opened on a far step: nothing is drawn until its page is here, so the newest page is never shown first
  if (aroundRes?.isPending || (step !== undefined && !held && cur.around !== step)) return { pending: true, source };
  return {
    pending: false, source,
    pages: {
      view, loading, loadingLater, loadEarlier, loadLater, laterReads: loadedLater.length,
      ...(next ? { next } : {}),
      ...(later ? { later } : {}),
      ...(missing !== undefined ? { missing } : {}),
      ...(failedQ ? { failed: words(failedQ.error) } : {}),
      ...(failedLaterQ ? { failedLater: words(failedLaterQ.error) } : {}),
    },
  };
}
