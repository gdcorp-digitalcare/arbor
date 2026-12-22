import { createContext, useContext, useId, useRef, type InputHTMLAttributes, type KeyboardEvent, type ReactNode } from 'react';
import { cn } from './cn';
import { Icon, type IconGlyph } from './icons';
import { Label } from './Text';
import s from './Field.module.css';

/** What a Field tells the control inside it: the id of its hint or error, and whether it is in error. */
const FieldContext = createContext<{ describedBy?: string; invalid: boolean }>({ invalid: false });

export interface FieldProps {
  label: string;
  /** Tertiary help under the control. */
  hint?: ReactNode;
  /** What is wrong; shown in place of the hint, and marks the control invalid. */
  error?: ReactNode;
  children: ReactNode;
}

/**
 * An atom: a label above a control, with a hint or an error below it. The label
 * sits closer to its control than the field sits to the next one, so it reads
 * as belonging to it (UI-Mental-Model §2.2).
 */
export function Field({ label, hint, error, children }: FieldProps) {
  const noteId = useId();
  const note = error ?? hint;
  return (
    <FieldContext.Provider value={{ describedBy: note !== undefined ? noteId : undefined, invalid: error !== undefined }}>
      <div className={s.field}>
        <label className={s['field-label']}>
          <Label>{label}</Label>
          {children}
        </label>
        {note !== undefined && <span id={noteId} className={error !== undefined ? s.error : s.hint}>{note}</span>}
      </div>
    </FieldContext.Provider>
  );
}

export interface TextInputProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'className' | 'style' | 'size'> {
  size?: 'sm' | 'md';
  invalid?: boolean;
  /** The mono family, for an id or a digest. */
  mono?: boolean;
  /** A leading icon (Search for a filter). */
  icon?: IconGlyph;
}

/** An atom: a one-line text input at a control height. Put it in a Field to give it a label. */
export function TextInput({ size = 'md', invalid, mono, icon, disabled, ...rest }: TextInputProps) {
  const field = useContext(FieldContext);
  const ref = useRef<HTMLInputElement>(null);
  const bad = invalid ?? field.invalid;
  return (
    <div className={cn(s.input, s[`input-${size}`], bad && s.invalid, mono && s.mono, disabled && s.disabled)} onMouseDown={(e) => {
      if (e.target !== ref.current) { e.preventDefault(); ref.current?.focus(); }
    }}>
      {icon && <span className={s.lead}><Icon icon={icon} size={size === 'sm' ? 'xs' : 'sm'} /></span>}
      <input aria-describedby={field.describedBy} aria-invalid={bad || undefined} {...rest} ref={ref} disabled={disabled} className={s.control} />
    </div>
  );
}

export interface SwitchProps {
  checked: boolean;
  onChange: (checked: boolean) => void;
  /** The text to its right: what is on when it is on. */
  label: ReactNode;
  disabled?: boolean;
  id?: string;
}

/** An atom: an on/off setting that takes effect at once (a view option). A choice submitted with a form is a checkbox. */
export function Switch({ checked, onChange, label, disabled, id }: SwitchProps) {
  return (
    <label className={cn(s.switch, disabled && s['switch-disabled'])}>
      <span className={s.track}>
        <input id={id} type="checkbox" role="switch" className={s.checkbox} checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
        <span className={s.thumb} aria-hidden="true" />
      </span>
      {label}
    </label>
  );
}

export interface SegmentedOption {
  value: string;
  label: string;
  /** Drawn in place of the label, which becomes its accessible name and title. */
  icon?: IconGlyph;
}

export interface SegmentedProps {
  options: SegmentedOption[];
  value: string;
  onChange: (value: string) => void;
  size?: 'sm' | 'md';
  /** What the choice is, for assistive technology (the options are its visible text). */
  label: string;
}

/**
 * An atom: a small set of exclusive views of the same thing (own or inclusive
 * cost, day or night). Two to five short options; more is a select. Arrow keys
 * move the choice.
 */
export function Segmented({ options, value, onChange, size = 'md', label }: SegmentedProps) {
  const refs = useRef<Array<HTMLButtonElement | null>>([]);
  const at = Math.max(0, options.findIndex((o) => o.value === value));
  const move = (e: KeyboardEvent) => {
    const step = e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? -1 : 0;
    if (!step || options.length === 0) return;
    e.preventDefault();
    const next = (at + step + options.length) % options.length;
    const option = options[next];
    if (!option) return;
    onChange(option.value);
    refs.current[next]?.focus();
  };
  return (
    <div role="radiogroup" aria-label={label} className={s.segmented} onKeyDown={move}>
      {options.map((o, i) => {
        const chosen = i === at;
        return (
          <button
            key={o.value}
            ref={(el) => { refs.current[i] = el; }}
            type="button"
            role="radio"
            aria-checked={chosen}
            tabIndex={chosen ? 0 : -1}
            className={cn(s.segment, s[`segment-${size}`], chosen && s.chosen)}
            onClick={() => onChange(o.value)}
            {...(o.icon ? { 'aria-label': o.label, title: o.label } : {})}
          >
            {o.icon ? <Icon icon={o.icon} size="sm" /> : o.label}
          </button>
        );
      })}
    </div>
  );
}
