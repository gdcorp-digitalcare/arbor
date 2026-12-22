import type { ButtonHTMLAttributes, ReactNode } from 'react';
import { cn } from './cn';
import { Icon, type IconGlyph } from './icons';
import s from './Button.module.css';

type NativeButton = Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'className' | 'style' | 'type' | 'children'>;

interface ButtonBase extends NativeButton {
  size?: 'sm' | 'md';
  /** An icon shown before the text. */
  icon?: IconGlyph;
  type?: 'button' | 'submit' | 'reset';
  children?: ReactNode;
}

/**
 * A danger button is secondary or tertiary, never filled: a destructive action
 * is quiet until its confirmation (web/AGENTS.md §1), so `danger` is not
 * accepted on a primary.
 */
export type ButtonProps = ButtonBase &
  ({ variant: 'primary'; danger?: never } | { variant?: 'secondary' | 'tertiary'; danger?: boolean });

/**
 * An atom: an action, named by tier. `primary` is filled, for the one thing the
 * reader most likely came to do (one per page, chosen by likelihood);
 * `secondary` (the default) is quiet, for the other actions; `tertiary` reads
 * as text until hovered, for unlikely and destructive actions.
 */
export function Button({ variant = 'secondary', size = 'md', danger, icon, type = 'button', children, ...rest }: ButtonProps) {
  return (
    <button {...rest} type={type} className={cn(s.button, s[size], s[variant], danger && s.danger)}>
      {icon && <Icon icon={icon} size="sm" />}
      {children}
    </button>
  );
}

export interface IconButtonProps extends Omit<NativeButton, 'aria-label' | 'title'> {
  icon: IconGlyph;
  /** What the button does; it is the accessible name and the hover title. */
  label: string;
  size?: 'sm' | 'md';
  type?: 'button' | 'submit' | 'reset';
}

/** An atom: a square tertiary button with an icon alone (copy, more, close). Its label is required. */
export function IconButton({ icon, label, size = 'md', type = 'button', ...rest }: IconButtonProps) {
  return (
    <button {...rest} type={type} aria-label={label} title={label} className={cn(s.button, s.square, s[size], s.tertiary)}>
      <Icon icon={icon} size={size === 'sm' ? 'sm' : 'md'} />
    </button>
  );
}
