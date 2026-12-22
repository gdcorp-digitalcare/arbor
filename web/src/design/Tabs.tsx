/*
 * Tabs: a page's sections as a strip of tabs over one panel (the WAI-ARIA tabs
 * pattern). The strip is a tablist; each tab a button with its label, its
 * count (a Count) and, when it holds something to fix, the hazard's mark. One
 * tab is in the tab order (roving tabindex): the arrow keys move between tabs
 * and choose (automatic activation), Home and End go to the ends. The page
 * owns the choice, so it can keep it in the URL (`?tab=`): Tabs is told the
 * value and says when it changes. The panel is a TabPanel with the same id
 * root, so the tab controls it and the panel is named by it.
 *
 * 1440 to 768: one line of tabs, a rule under the strip. At or under 520 the
 * strip scrolls sideways inside itself (the page never does).
 */
import { useRef, type KeyboardEvent, type ReactNode } from 'react';
import { cn } from './cn';
import { Alert, Icon } from './icons';
import { Count } from './Tag';
import s from './Tabs.module.css';

export interface TabItem {
  value: string;
  label: string;
  /** A count beside the label (how many rows, how many matches). */
  count?: ReactNode;
  /** The tab holds something to fix: the hazard's mark, and this said to a screen reader. */
  hazard?: string;
}

export interface TabsProps {
  /** The strip's name. */
  label: string;
  /** The id root shared with the TabPanel: `<id>-tab-<value>`, `<id>-panel`. */
  id: string;
  items: readonly TabItem[];
  value: string;
  onChange: (value: string) => void;
}

const tabId = (id: string, value: string) => `${id}-tab-${value}`;
const panelId = (id: string) => `${id}-panel`;

export function Tabs({ label, id, items, value, onChange }: TabsProps) {
  const refs = useRef<Record<string, HTMLButtonElement | null>>({});
  const go = (i: number) => {
    const t = items[(i + items.length) % items.length];
    if (!t) return;
    onChange(t.value);
    refs.current[t.value]?.focus();
  };
  const key = (e: KeyboardEvent<HTMLButtonElement>, i: number) => {
    if (e.key === 'ArrowRight') { e.preventDefault(); go(i + 1); }
    else if (e.key === 'ArrowLeft') { e.preventDefault(); go(i - 1); }
    else if (e.key === 'Home') { e.preventDefault(); go(0); }
    else if (e.key === 'End') { e.preventDefault(); go(items.length - 1); }
  };
  return (
    <div className={s.strip}>
      <div role="tablist" aria-label={label} className={s.list}>
        {items.map((t, i) => {
          const selected = t.value === value;
          return (
            <button
              key={t.value}
              ref={(el) => { refs.current[t.value] = el; }}
              type="button"
              role="tab"
              id={tabId(id, t.value)}
              aria-selected={selected}
              aria-controls={panelId(id)}
              tabIndex={selected ? 0 : -1}
              className={cn(s.tab, selected && s.selected)}
              onClick={() => onChange(t.value)}
              onKeyDown={(e) => key(e, i)}
            >
              <span>{t.label}</span>
              {t.count !== undefined && <Count>{t.count}</Count>}
              {t.hazard && <span className={s.hazard} title={t.hazard}><Icon icon={Alert} size="xs" /><span className={s.hidden}>{t.hazard}</span></span>}
            </button>
          );
        })}
      </div>
    </div>
  );
}

export interface TabPanelProps {
  /** The Tabs' id root. */
  id: string;
  /** The chosen tab's value (it names the panel). */
  value: string;
  children?: ReactNode;
}

/** The chosen tab's panel, named by its tab. */
export function TabPanel({ id, value, children }: TabPanelProps) {
  return (
    <div role="tabpanel" id={panelId(id)} aria-labelledby={tabId(id, value)} tabIndex={0} className={s.panel}>
      {children}
    </div>
  );
}
