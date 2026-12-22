import { Text, type TextSize, type TextTone } from './Text';
import s from './CodeList.module.css';

export interface CodeListProps {
  /** The values, in order: scopes, kinds, features, attributes. */
  items: readonly string[];
  /** What the list is ("Scopes"); it names the list for assistive tech. */
  label: string;
  size?: Extract<TextSize, 'xs' | 'sm'>;
  tone?: Extract<TextTone, 'primary' | 'secondary' | 'tertiary'>;
}

/**
 * A list of values (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10: a
 * badge is for a single state or kind, never for a list of values): each in
 * the code face, spaced, no boxes, wrapping cleanly between values, and a
 * value too long for the line (a URL scope) breaking anywhere rather than
 * overflowing.
 */
export function CodeList({ items, label, size = 'sm', tone = 'secondary' }: CodeListProps) {
  return (
    <ul className={s.list} aria-label={label}>
      {items.map((x) => <li key={x} className={s.item}><Text size={size} tone={tone} mono>{x}</Text></li>)}
    </ul>
  );
}
