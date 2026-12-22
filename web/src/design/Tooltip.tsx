import { cloneElement, useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type ReactElement, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { Text } from './Text';
import s from './Tooltip.module.css';

/** How long the pointer rests before a tooltip shows, in ms. */
export const TOOLTIP_DELAY_MS = 250;
/** After one closes, how long the next opens at once (moving along a row of triggers), in ms. */
export const TOOLTIP_WARM_MS = 300;

/** The moment the warm window ends (shared by every tooltip: moving between triggers keeps it warm). */
let warmUntil = 0;

export interface TooltipProps {
  /** What it names: a short label (the full id, "instanced agent"). */
  label: ReactNode;
  /** The trigger: one element; it gets aria-describedby while the tooltip shows. */
  children: ReactElement<{ 'aria-describedby'?: string }>;
}

/**
 * An atom: a small label for a trigger, shown on hover after a short rest
 * (at once while another has just closed) and on focus at once, hidden on
 * leave, blur or Escape. A bubble of paper with a hairline edge above the
 * trigger, below it where there is no room, in a portal at the trigger's
 * scheme root so no drawer or table clips it. No arrow; no fade under reduced
 * motion. The native title takes seconds to show; this does not.
 */
export function Tooltip({ label, children }: TooltipProps) {
  const id = useId();
  const anchor = useRef<HTMLSpanElement>(null);
  const bubble = useRef<HTMLSpanElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const [open, setOpen] = useState(false);
  const [at, setAt] = useState<{ x: number; y: number; below: boolean } | null>(null);

  const show = useCallback((now: boolean) => {
    clearTimeout(timer.current);
    if (now || Date.now() < warmUntil) setOpen(true);
    else timer.current = setTimeout(() => setOpen(true), TOOLTIP_DELAY_MS);
  }, []);
  const hide = useCallback(() => {
    clearTimeout(timer.current);
    setOpen((was) => {
      if (was) warmUntil = Date.now() + TOOLTIP_WARM_MS;
      return false;
    });
    setAt(null);
  }, []);
  useEffect(() => () => clearTimeout(timer.current), []);
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') hide(); };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [open, hide]);

  // place it: centred above the trigger, below where the top has no room
  useLayoutEffect(() => {
    if (!open || !anchor.current || !bubble.current) return;
    const r = anchor.current.getBoundingClientRect();
    const b = bubble.current.getBoundingClientRect();
    const gap = 6;
    const below = r.top - b.height - gap < 0;
    setAt({ x: Math.max(gap, r.left + r.width / 2 - b.width / 2), y: below ? r.bottom + gap : r.top - b.height - gap, below });
  }, [open]);

  const root = anchor.current?.closest('[data-scheme]') ?? (typeof document !== 'undefined' ? document.body : null);
  return (
    <span
      ref={anchor}
      className={s.anchor}
      onPointerEnter={() => show(false)}
      onPointerLeave={hide}
      onFocus={() => show(true)}
      onBlur={hide}
    >
      {cloneElement(children, open ? { 'aria-describedby': id } : {})}
      {open && root && createPortal(
        <span
          ref={bubble}
          id={id}
          role="tooltip"
          className={s.bubble}
          data-placed={at ? (at.below ? 'below' : 'above') : undefined}
          style={at ? ({ '--tip-x': `${at.x}px`, '--tip-y': `${at.y}px` } as CSSProperties) : undefined}
        >
          <Text size="xs">{label}</Text>
        </span>,
        root,
      )}
    </span>
  );
}
