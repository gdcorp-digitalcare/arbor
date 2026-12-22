// The shell's remembered state, kept out of the components so it is tested
// plainly: the rail's width, clamped to its bounds, and whether it is
// collapsed, read from and written to localStorage under arbor.shell.<key>
// (every read and write wrapped: storage may be off, and the shell renders
// the same without it, the state lasting the visit).
//
// The clamp is split.ts's (ui/kit/split.ts) in px rather than as a ratio: the
// kit may not import the old kit (the lint's "the kit stands alone"), so the
// arithmetic is restated here, with the same treatment of a value that is not
// a number.
import { useCallback, useEffect, useRef, useState } from 'react';

/** The rail's default width in px. It repeats --width-rail from tokens.css, because a drag works in numbers; change both together. */
export const RAIL_WIDTH = 240;
export const RAIL_MIN = 200;
export const RAIL_MAX = 400;
/** Arrow keys on the grip move the rail's edge this many px. */
export const RAIL_STEP = 16;

export interface ShellState {
  /** The rail's width in px. */
  width: number;
  /** The rail folded to its strip. */
  collapsed: boolean;
}

/** A width held to [min, max]; a value that is not a finite number is the default, held the same way. */
export function clampWidth(width: number, min = RAIL_MIN, max = RAIL_MAX): number {
  const w = Number.isFinite(width) ? width : RAIL_WIDTH;
  if (min > max) return min;
  return Math.round(Math.min(max, Math.max(min, w)));
}

/** A stored shell state, or the fallback where the value is absent, unreadable or of the wrong type; a stored width is clamped. */
export function parseShellState(raw: string | null, fallback: ShellState, min = RAIL_MIN, max = RAIL_MAX): ShellState {
  if (!raw) return fallback;
  try {
    const v = JSON.parse(raw) as Partial<ShellState> | null;
    if (!v || typeof v !== 'object') return fallback;
    return {
      width: typeof v.width === 'number' && Number.isFinite(v.width) ? clampWidth(v.width, min, max) : fallback.width,
      collapsed: typeof v.collapsed === 'boolean' ? v.collapsed : fallback.collapsed,
    };
  } catch { return fallback; }
}

/** The storage key of a shell's state. */
export const shellKey = (key: string) => `arbor.shell.${key}`;

export function loadShellState(key: string, fallback: ShellState, min = RAIL_MIN, max = RAIL_MAX): ShellState {
  try { return parseShellState(localStorage.getItem(shellKey(key)), fallback, min, max); } catch { return fallback; }
}

export function storeShellState(key: string, s: ShellState): void {
  try { localStorage.setItem(shellKey(key), JSON.stringify(s)); } catch { /* storage unavailable: the state lasts the visit */ }
}

export interface ShellStateOptions {
  /** The width and collapse before anything is remembered (default RAIL_WIDTH, expanded). */
  initial?: Partial<ShellState>;
  minWidth?: number;
  maxWidth?: number;
}

export interface ShellStateHandle extends ShellState {
  /** For Rail's onResize: the width, clamped, remembered. */
  onResize: (width: number) => void;
  /** For Rail's and Bar's onToggle: collapse or expand, remembered. */
  onToggle: () => void;
  setCollapsed: (collapsed: boolean) => void;
}

/**
 * The rail's width and collapse for one shell, remembered per operator under
 * arbor.shell.<key>. A new key reads its own state. Returns the handlers Rail
 * and Bar take.
 */
export function useShellState(key: string, { initial, minWidth = RAIL_MIN, maxWidth = RAIL_MAX }: ShellStateOptions = {}): ShellStateHandle {
  const fallback: ShellState = { width: clampWidth(initial?.width ?? RAIL_WIDTH, minWidth, maxWidth), collapsed: initial?.collapsed ?? false };
  const [state, setState] = useState<ShellState>(() => loadShellState(key, fallback, minWidth, maxWidth));
  const loaded = useRef(key);
  useEffect(() => {
    if (loaded.current === key) return;
    loaded.current = key;
    setState(loadShellState(key, fallback, minWidth, maxWidth));
    // the fallback is read once with its key
  }, [key]);

  const update = useCallback((next: (s: ShellState) => ShellState) => {
    setState((s) => {
      const n = next(s);
      if (n.width === s.width && n.collapsed === s.collapsed) return s;
      storeShellState(key, n);
      return n;
    });
  }, [key]);

  const onResize = useCallback((width: number) => update((s) => ({ ...s, width: clampWidth(width, minWidth, maxWidth) })), [update, minWidth, maxWidth]);
  const onToggle = useCallback(() => update((s) => ({ ...s, collapsed: !s.collapsed })), [update]);
  const setCollapsed = useCallback((collapsed: boolean) => update((s) => ({ ...s, collapsed })), [update]);
  return { ...state, onResize, onToggle, setCollapsed };
}
