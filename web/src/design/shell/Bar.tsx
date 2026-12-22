/*
 * The bar: the same at every level. Left to right: the rail's collapse
 * control (when given, over the rail's edge) and the brand (the ring mark and
 * "arbor"); the drawer's toggle (inside a Shell with a rail, at or under 768
 * only); the Breadcrumb; the vitals, only while the rail is collapsed (so the
 * three numbers the rail's foot carries stay in sight); the palette trigger;
 * who I am (a button where the console signs in from it).
 *
 * At 1440 and 1024 as above. At or under 900 the brand drops its word and the
 * trigger its words (the glyph and ⌘K stay). At or under 768 the drawer's
 * toggle appears, the bar's vitals go (the drawer carries them) and the
 * breadcrumb is only its way up. At or under 390 the trigger keeps only its
 * glyph and who I am keeps only the subject. Above 768 the
 * breadcrumb folds its middle crumbs into one `…` menu when the whole trail
 * does not fit the room the bar leaves it (measured; see Breadcrumb), so the
 * environment, the level above the page and the page stay whole.
 */
import type { ReactNode } from 'react';
import { cn } from '../cn';
import { Icon } from '../icons';
import { ChevronLeft, ChevronRight, Menu, Search } from '../icons';
import { Text } from '../Text';
import { Status } from '../Status';
import { Participant } from '../values/Participant';
import { Ring } from '../values/Ring';
import { Breadcrumb, type Crumb } from './Breadcrumb';
import { useShellFrame } from './context';
import type { Vital } from './Rail';
import s from './Bar.module.css';

export interface BarProps {
  /** The brand at the left end; the ring mark and "arbor" by default. */
  brand?: ReactNode;
  crumbs: Crumb[];
  /** For stories only: the Breadcrumb's forceOpen (the crumb whose list is shown open). */
  forceOpen?: number;
  /** The palette's trigger; PaletteTrigger with onOpen by default. */
  trigger?: ReactNode;
  /** Opens the palette, for the default trigger. */
  onOpen?: () => void;
  /** Who I am. */
  you: { audience: string; subject?: string };
  /** Opens who I am (the console's sign-in): the chip becomes a button. */
  onYou?: () => void;
  /** The chip's name for assistive tech, when it is a button; "Sign in" by default. */
  youLabel?: string;
  /** The rail's collapse control at the bar's left end, when the page wants it there rather than at the rail's head. */
  railToggle?: { collapsed: boolean; onToggle: () => void };
  /** The level's vitals, shown at the right end only while the rail is collapsed. */
  vitals?: Vital[];
  /** The page's refresh indicator (a RefreshMark, or data/ViewRefresh over the page's reads), before the chip. */
  status?: ReactNode;
  /** The environment's chip (an EnvChip), before the trigger. */
  env?: ReactNode;
}

export function Bar({ brand, crumbs, forceOpen, trigger, onOpen, you, onYou, youLabel = 'Sign in', railToggle, vitals, status, env }: BarProps) {
  const frame = useShellFrame();
  const collapsed = railToggle?.collapsed ?? frame?.collapsed ?? false;
  return (
    <header className={s.bar}>
      {railToggle && (
        <button
          type="button"
          className={s.square}
          aria-label={railToggle.collapsed ? 'Expand the rail' : 'Collapse the rail'}
          title={railToggle.collapsed ? 'Expand the rail' : 'Collapse the rail'}
          aria-expanded={!railToggle.collapsed}
          onClick={railToggle.onToggle}
        >
          <Icon icon={railToggle.collapsed ? ChevronRight : ChevronLeft} size="sm" />
        </button>
      )}
      {frame?.hasRail && (
        <button
          type="button"
          className={cn(s.square, s.drawerToggle, frame.drawerOpen && s.pressed)}
          aria-label={frame.drawerOpen ? 'Close navigation' : 'Open navigation'}
          title={frame.drawerOpen ? 'Close navigation' : 'Open navigation'}
          aria-expanded={frame.drawerOpen}
          aria-controls={frame.railId}
          onClick={frame.toggleDrawer}
        >
          <Icon icon={Menu} size="md" />
        </button>
      )}
      <span className={s.brand}>{brand ?? <><Ring steps={9} /><span className={s.word}>arbor</span></>}</span>
      <Breadcrumb crumbs={crumbs} forceOpen={forceOpen} />
      {collapsed && vitals && vitals.length > 0 && (
        <dl className={s.vitals} aria-label="Vitals">
          {vitals.map((v) => (
            <div key={v.name} className={s.vital}>
              <dt><Text size="xs" tone="tertiary">{v.name}</Text></dt>
              <dd>{v.tone ? <Status tone={v.tone} size="sm">{v.value}</Status> : <Text size="xs" weight="medium" tnum>{v.value}</Text>}</dd>
            </div>
          ))}
        </dl>
      )}
      {status}
      {env && <span className={s.env}>{env}</span>}
      {trigger ?? <PaletteTrigger onOpen={onOpen} />}
      {onYou ? (
        <button type="button" className={cn(s.you, s.youButton)} aria-label={youLabel} title={youLabel} aria-haspopup="dialog" onClick={onYou}>
          <YouChip you={you} />
        </button>
      ) : (
        <span className={s.you}><YouChip you={you} /></span>
      )}
    </header>
  );
}

function YouChip({ you }: { you: BarProps['you'] }) {
  return (
    <>
      <span className={s.audience}><Participant audience={you.audience} subject={you.subject} /></span>
      <span className={s.subject}><Text size="sm">{you.subject ?? you.audience}</Text></span>
    </>
  );
}

export interface PaletteTriggerProps {
  onOpen?: () => void;
  /** The palette is open (its look, and aria-expanded). */
  open?: boolean;
}

/** The palette's trigger: "Jump to, or do…" and ⌘K, a field-like button. */
export function PaletteTrigger({ onOpen, open = false }: PaletteTriggerProps) {
  return (
    <button type="button" className={cn(s.trigger, open && s.triggerOpen)} aria-label="Open the palette" aria-expanded={open} aria-haspopup="dialog" onClick={onOpen}>
      <Icon icon={Search} size="sm" />
      <span className={s.triggerText}>Jump to, or do…</span>
      <kbd className={s.key}>⌘K</kbd>
    </button>
  );
}
