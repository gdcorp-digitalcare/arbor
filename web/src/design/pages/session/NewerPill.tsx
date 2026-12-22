import { Icon } from '../..';
import { ArrowDown } from '../../icons';
import s from './NewerPill.module.css';

/*
 * The indicator of a held list (held.ts): what the live read holds that the
 * page does not show yet (`3 new steps`), a button that shows it. It overlays
 * the list's foot and takes no room in the layout, so neither its arrival nor
 * its count moves anything: `box` sits over the foot of a scroll box (the
 * Ledger's, inside a positioned wrapper), `page` is a zero-height strip held
 * to the foot of the viewport while its list is on screen (Activity's, in the
 * page's own scroll). Its slot is a polite live region, always there, so a
 * change of count is announced once and never assertively.
 */
export function NewerPill({ words, onClick, at }: { words?: string; onClick: () => void; at: 'box' | 'page' }) {
  return (
    <div className={s.slot} data-at={at} role="status" aria-live="polite">
      {words && (
        <button type="button" className={s.pill} onClick={onClick}>
          <Icon icon={ArrowDown} size="sm" />
          {words}
        </button>
      )}
    </div>
  );
}
