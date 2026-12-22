/*
 * The breadcrumb: where the operator is (environment › Apps › app › Sessions
 * › session), and the way up. A crumb with an href is a link to its level or
 * its list (a list page is a crumb of its own, owner review 2026-11-10, so
 * every level has a way back to the list it was found in); the last is the
 * current location. A crumb may carry a switcher for its siblings:
 *
 *   list    bounded siblings (apps, revisions, ingresses, actors): a chevron
 *           that opens a menu of them, the current one checked. A menu button:
 *           the trigger is aria-expanded, the menu opens on click and focuses
 *           the current item (or the first), the arrow keys, Home and End move
 *           within it, Escape closes it and returns to the trigger, Tab or a
 *           click outside closes it.
 *   search  unbounded siblings (sessions, eval runs): a search glyph that calls
 *           onOpen (the palette, scoped to them).
 *
 * A crumb with a switcher and no href is one button (its label opens the
 * switcher); with both, the label is the link and the glyph the switcher.
 *
 * A trail wider than the bar folds (measured, not guessed, the way the tables
 * count their shown columns: the trail's natural width against the bar's):
 * the first crumb (the environment), a `…` crumb, then the last two (the level
 * above the page and the page), whole; where that is still too wide the first
 * crumb is its `short` form too (the environment's mark). The `…` is a list switcher whose menu
 * is the folded crumbs, each a link to its level, so none is lost. Past that
 * (the last tier, about 768 on a session page beside the refresh mark) the
 * level above the page truncates, with an ellipsis; the page's own crumb
 * stays whole. Unfolded again as soon as the bar is wide enough for the whole
 * trail (1440: the whole trail; 1024: folded for a session page's six
 * crumbs, whole for an app page's four, by their width).
 *
 * At or under 768 (a container query on the enclosing Shell, `shell`; owner,
 * 2026-11-14: no breadcrumbs at small widths, until small screens get a
 * navigation of their own) there is no trail, only the way up: `‹ Apps`, a link to the nearest crumb before
 * the last with an href, named; the first crumb's `short` form (the
 * environment's dot) before it, unless the way up is the first crumb itself.
 * A trail with no way up shows its one crumb.
 */
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { cn } from '../cn';
import { Icon } from '../icons';
import { Check, ChevronDown, ChevronLeft, ChevronRight, Search } from '../icons';
import { Label } from '../Text';
import s from './Breadcrumb.module.css';

export interface CrumbListItem {
  label: ReactNode;
  hint?: ReactNode;
  current?: boolean;
  href: string;
}

export type CrumbSwitcher =
  | { kind: 'list'; /** the menu's heading ("Apps on local") */ title?: ReactNode; items: CrumbListItem[] }
  | { kind: 'search'; placeholder: string; onOpen: () => void };

export interface Crumb {
  label: ReactNode;
  /** The level's address; absent on a crumb that is only a switcher, or the current location. */
  href?: string;
  /** The crumb's name in words, where its label is not plain text ("support-main"); used to name its switcher and the up control. */
  name?: string;
  /** The first crumb's form on a narrow bar, before the way up (the environment's dot); none: it is left out there. */
  short?: ReactNode;
  /** A crumb that is one button and whose label is not words (the fold's `…`): its name for assistive tech and its title. */
  buttonName?: string;
  switcher?: CrumbSwitcher;
}

export interface BreadcrumbProps {
  crumbs: Crumb[];
  /** For stories only: open the list switcher of the crumb at this index without a click, and keep it open. A page never sets it. */
  forceOpen?: number;
}

const nameOf = (c: Crumb) => c.name ?? (typeof c.label === 'string' ? c.label : 'this level');

/** What a crumb is, for telling a trail changed from the same trail drawn again. */
const signature = (crumbs: Crumb[]) => crumbs.map((c) => `${c.href ?? ''}|${nameOf(c)}`).join('\n');

/** The folded crumb: the middle ones (not the first, not the last two) as one list switcher. */
function foldedCrumb(crumbs: Crumb[]): Crumb {
  const items: CrumbListItem[] = crumbs.slice(1, -2).filter((c) => c.href).map((c) => ({ label: c.label, href: c.href! }));
  return { label: '…', name: 'earlier levels', buttonName: 'Earlier levels', switcher: { kind: 'list', title: 'Earlier levels', items } };
}

/** How far the trail has given way: 0 whole; 1 its middle crumbs folded into `…`; 2 the first crumb also in its short form (the mark). */
type Tier = 0 | 1 | 2;

/**
 * The tier the trail is drawn at. No crumb shrinks, so the trail's scroll width is its natural width at the tier it
 * is drawn at; each tier's is kept as it is drawn, and the least tier whose width is known to fit the bar is the one
 * chosen (a tier not yet drawn is tried by drawing it). A changed trail forgets them and starts whole.
 */
function useTier(sig: string, foldable: boolean) {
  const nav = useRef<HTMLElement>(null);
  const trail = useRef<HTMLOListElement>(null);
  const widths = useRef<number[]>([-1, -1, -1]);
  const [tier, setTier] = useState<Tier>(0);
  useLayoutEffect(() => { widths.current = [-1, -1, -1]; setTier(0); }, [sig]);
  useLayoutEffect(() => {
    const el = nav.current;
    if (!el || !foldable) return;
    const fit = () => {
      if (trail.current) widths.current[tier] = trail.current.scrollWidth;
      const room = el.clientWidth;
      const fits = widths.current.findIndex((w) => w >= 0 && w <= room);
      setTier((fits >= 0 ? fits : Math.min(tier + 1, 2)) as Tier);
    };
    fit();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(fit);
    ro.observe(el);
    return () => ro.disconnect();
  }, [sig, tier, foldable]);
  return { nav, trail, tier: foldable ? tier : 0 };
}

export function Breadcrumb({ crumbs, forceOpen }: BreadcrumbProps) {
  const last = crumbs.length - 1;
  let upAt = -1;
  for (let i = last - 1; i >= 0; i--) if (crumbs[i]!.href) { upAt = i; break; }
  const up = upAt >= 0 ? crumbs[upAt] : undefined;
  const root = crumbs[0];
  const { nav, trail, tier } = useTier(signature(crumbs), crumbs.length > 3);
  // folded: the first (its mark at tier 2), the folded crumb, the last two (indices into the whole trail, so a forced-open crumb keeps its place)
  const first: Crumb = tier === 2 && root?.short !== undefined ? { ...root, label: root.short, name: nameOf(root) } : crumbs[0]!;
  const shown: { crumb: Crumb; at: number }[] = tier > 0
    ? [{ crumb: first, at: 0 }, { crumb: foldedCrumb(crumbs), at: -1 }, { crumb: crumbs[last - 1]!, at: last - 1 }, { crumb: crumbs[last]!, at: last }]
    : crumbs.map((crumb, at) => ({ crumb, at }));
  return (
    <nav ref={nav} className={s.breadcrumb} aria-label="Where you are" data-up={up ? '' : undefined} data-tier={tier || undefined}>
      {/* the narrow bar's trail: the root's short form, then the way up, named; with no way up the crumbs stay */}
      {up && (
        <span className={s.narrow}>
          {upAt > 0 && root?.short !== undefined && <span className={s.short}>{root.short}</span>}
          <a className={s.up} href={up.href} aria-label={`Up to ${nameOf(up)}`} title={`Up to ${nameOf(up)}`}>
            <Icon icon={ChevronLeft} size="sm" />
            <span className={s.upLabel}>{up.label}</span>
          </a>
        </span>
      )}
      <ol ref={trail} className={s.crumbs}>
        {shown.map(({ crumb, at }) => (
          <CrumbItem key={at} crumb={crumb} current={at === last} forceOpen={forceOpen === at} />
        ))}
      </ol>
    </nav>
  );
}

function CrumbItem({ crumb, current, forceOpen }: { crumb: Crumb; current: boolean; forceOpen: boolean }) {
  const sw = crumb.switcher;
  const segment = cn(s.segment, current && s.here);
  const glyph = sw?.kind === 'list' ? ChevronDown : Search;
  return (
    <li className={cn(s.crumb, current && s.last)}>
      <span className={s.sep} aria-hidden><Icon icon={ChevronRight} size="xs" /></span>
      {!sw && (crumb.href
        ? <a className={segment} href={crumb.href} aria-current={current ? 'location' : undefined}>{crumb.label}</a>
        : <span className={segment} aria-current={current ? 'location' : undefined}>{crumb.label}</span>)}
      {sw?.kind === 'search' && (crumb.href ? (
        <span className={s.pair}>
          <a className={segment} href={crumb.href} aria-current={current ? 'location' : undefined}>{crumb.label}</a>
          <button type="button" className={s.glyphButton} aria-label={`${sw.placeholder}`} title={sw.placeholder} aria-haspopup="dialog" onClick={sw.onOpen}><Icon icon={glyph} size="xs" /></button>
        </span>
      ) : (
        <button type="button" className={segment} aria-current={current ? 'location' : undefined} aria-haspopup="dialog" title={sw.placeholder} onClick={sw.onOpen}>
          {crumb.label}<span className={s.glyph}><Icon icon={glyph} size="xs" /></span>
        </button>
      ))}
      {sw?.kind === 'list' && <ListSwitcher crumb={crumb} items={sw.items} title={sw.title} current={current} forceOpen={forceOpen} />}
    </li>
  );
}

function ListSwitcher({ crumb, items, title, current, forceOpen }: { crumb: Crumb; items: CrumbListItem[]; title?: ReactNode; current: boolean; forceOpen: boolean }) {
  const [open, setOpen] = useState(false);
  const shown = open || forceOpen;
  const menuId = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const root = useRef<HTMLSpanElement>(null);

  const close = useCallback((refocus: boolean) => {
    setOpen(false);
    if (refocus) trigger.current?.focus();
  }, []);

  // On a click's open, focus the current item (or the first); a story's forced open takes no focus.
  useEffect(() => {
    if (!open) return;
    const els = menuItems(menu.current);
    (els.find((el) => el.getAttribute('aria-checked') === 'true') ?? els[0])?.focus();
    const onDown = (e: PointerEvent) => { if (!root.current?.contains(e.target as Node)) setOpen(false); };
    document.addEventListener('pointerdown', onDown);
    return () => document.removeEventListener('pointerdown', onDown);
  }, [open]);

  const onMenuKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const els = menuItems(menu.current);
    const at = els.indexOf(document.activeElement as HTMLElement);
    const go = (i: number) => { e.preventDefault(); els[(i + els.length) % els.length]?.focus(); };
    if (e.key === 'ArrowDown') go(at + 1);
    else if (e.key === 'ArrowUp') go(at < 0 ? els.length - 1 : at - 1);
    else if (e.key === 'Home') go(0);
    else if (e.key === 'End') go(els.length - 1);
    else if (e.key === 'Escape') { e.preventDefault(); close(true); }
    else if (e.key === 'Tab') close(false);
  };
  const onTriggerKey = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); setOpen(true); }
  };

  const triggerProps = {
    ref: trigger,
    type: 'button' as const,
    'aria-haspopup': 'menu' as const,
    'aria-expanded': shown,
    'aria-controls': shown ? menuId : undefined,
    onClick: () => setOpen((o) => !o),
    onKeyDown: onTriggerKey,
  };
  return (
    <span ref={root} className={s.anchor}>
      {crumb.href ? (
        <span className={cn(s.pair, shown && s.open)}>
          <a className={cn(s.segment, current && s.here)} href={crumb.href} aria-current={current ? 'location' : undefined}>{crumb.label}</a>
          <button {...triggerProps} className={s.glyphButton} aria-label={`Switch from ${nameOf(crumb)}`} title={`Switch from ${nameOf(crumb)}`}><Icon icon={ChevronDown} size="xs" /></button>
        </span>
      ) : (
        <button {...triggerProps} className={cn(s.segment, current && s.here, shown && s.open)} aria-current={current ? 'location' : undefined} {...(crumb.buttonName ? { 'aria-label': crumb.buttonName, title: crumb.buttonName } : {})}>
          {crumb.label}<span className={s.glyph}><Icon icon={ChevronDown} size="xs" /></span>
        </button>
      )}
      {shown && (
        <div ref={menu} id={menuId} className={s.menu} role="menu" aria-label={`Switch from ${nameOf(crumb)}`} onKeyDown={onMenuKey}>
          {title && <div className={s.menuHead} role="presentation"><Label>{title}</Label></div>}
          {items.map((it) => (
            <a key={it.href} href={it.href} role="menuitemradio" aria-checked={Boolean(it.current)} tabIndex={-1} className={s.option} onClick={() => setOpen(false)}>
              <span className={s.check}>{it.current && <Icon icon={Check} size="sm" />}</span>
              <span className={cn(s.optionLabel, it.current && s.optionCurrent)}>{it.label}</span>
              {it.hint !== undefined && <span className={s.hint}>{it.hint}</span>}
            </a>
          ))}
        </div>
      )}
    </span>
  );
}

const menuItems = (m: HTMLElement | null) => (m ? Array.from(m.querySelectorAll<HTMLElement>('[role^="menuitem"]')) : []);
