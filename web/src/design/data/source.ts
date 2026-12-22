// Where the console's pages read their views from: the mock (the kit's
// fixtures, mapped into the views' shapes) or the API (the node's views, as
// they are built). A page never knows which; useView asks this.
//
// Resolution: the query's `?source=mock|api` first (so a link carries it), then
// what this operator last chose (localStorage `arbor.source`), then the default:
// the mock on the dev server (design work), the node everywhere a built console
// runs (an operator opening /ui/ on a node wants that node's data).
// Storage may be off (a private window, a blocked origin): every read and write
// is in a try, and a failure falls through to the next rule.
import { useCallback, useEffect } from 'react';
import { useQueryState } from '../console/query';

export type Source = 'mock' | 'api';

export const SOURCES: readonly Source[] = ['mock', 'api'];
export const SOURCE_KEY = 'arbor.source';
/** The source with no link and no stored choice: the mock in development, the node in a build. */
export const defaultSource = (dev: boolean = import.meta.env.DEV): Source => (dev ? 'mock' : 'api');
export const DEFAULT_SOURCE: Source = defaultSource();

const isSource = (v: unknown): v is Source => v === 'mock' || v === 'api';

/** The storage's choice, or undefined when there is none or storage is off. */
export function storedSource(storage: Pick<Storage, 'getItem'> | undefined = safeLocalStorage()): Source | undefined {
  try {
    const v = storage?.getItem(SOURCE_KEY);
    return isSource(v) ? v : undefined;
  } catch {
    return undefined;
  }
}

/** Remembers the choice; a storage that refuses it is ignored. */
export function storeSource(s: Source, storage: Pick<Storage, 'setItem'> | undefined = safeLocalStorage()): void {
  try {
    storage?.setItem(SOURCE_KEY, s);
  } catch {
    /* storage is off: the URL still carries it */
  }
}

/** The source for a query string: the query's, else the storage's, else the mock. */
export function resolveSource(search: string, storage: Pick<Storage, 'getItem'> | undefined = safeLocalStorage()): Source {
  const q = new URLSearchParams(search).get('source');
  if (isSource(q)) return q;
  return storedSource(storage) ?? DEFAULT_SOURCE;
}

/** Whether the switch is shown: in development, or when the link names a source. */
export const showsSwitch = (search: string, dev: boolean = import.meta.env.DEV): boolean => dev || new URLSearchParams(search).has('source');

/** window.localStorage, or undefined where reading the accessor itself throws. */
function safeLocalStorage(): Storage | undefined {
  try {
    return typeof window === 'undefined' ? undefined : window.localStorage;
  } catch {
    return undefined;
  }
}

/**
 * The current source and a setter. Setting writes the query (replacing the
 * entry, so Back does not walk through switches) and the storage. A source
 * that came from storage is written into the query once, so the link the
 * operator copies carries it.
 */
export function useSource(): [Source, (s: Source) => void] {
  const q = useQueryState();
  const fromQuery = q.get('source');
  const source = resolveSource(isSource(fromQuery) ? `source=${fromQuery}` : '');
  const { set } = q;

  useEffect(() => {
    if (isSource(fromQuery)) storeSource(fromQuery);
    else if (storedSource() !== undefined) set({ source: source }, { replace: true });
  }, [fromQuery, source, set]);

  const choose = useCallback((s: Source) => {
    storeSource(s);
    set({ source: s }, { replace: true });
  }, [set]);
  return [source, choose];
}
