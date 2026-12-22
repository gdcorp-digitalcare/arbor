// Query-string state for the current page: `?peek=…`, `?tab=…`, `?window=…`.
// A key a page sets with `set` is remembered in the history entry, so `close`
// goes Back when that key opened the entry (a drawer opened, Back closes it)
// and otherwise clears the key in place.
import { useCallback, useMemo } from 'react';
import { useLocation, useSearch } from 'wouter';

const OPENED = 'arborOpened';

export function useQueryState() {
  const search = useSearch();
  const [location, navigate] = useLocation();
  const params = useMemo(() => new URLSearchParams(search), [search]);
  const set = useCallback((changes: Record<string, string | null>, opts: { replace?: boolean } = {}) => {
    const next = new URLSearchParams(window.location.search);
    for (const [k, v] of Object.entries(changes)) {
      if (v === null || v === '') next.delete(k);
      else next.set(k, v);
    }
    const qs = next.toString();
    const replace = opts.replace ?? false;
    navigate(`${location}${qs ? `?${qs}` : ''}`, { replace, state: replace ? window.history.state : { [OPENED]: Object.keys(changes) } });
  }, [location, navigate]);
  const close = useCallback((...keys: string[]) => {
    const opened = (window.history.state as Record<string, unknown> | null)?.[OPENED];
    if (Array.isArray(opened) && keys.some((k) => opened.includes(k))) window.history.back();
    else set(Object.fromEntries(keys.map((k) => [k, null])), { replace: true });
  }, [set]);
  return { get: (k: string) => params.get(k), set, close, location, navigate };
}
