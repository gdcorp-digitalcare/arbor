import { useState } from 'react';
import { cn } from './cn';
import { Button } from './Button';
import { Check, Copy } from './icons';
import s from './Command.module.css';

export interface CommandProps {
  /** The line to copy: a CLI command, a flag, a route with its body. */
  text: string;
  /** Wrap the line instead of scrolling it (a narrow drawer); a paragraph wraps always. */
  wrap?: boolean;
  /** A paragraph to paste whole (a coding agent's instructions): prose in the code face, wrapping, selected whole. */
  prose?: boolean;
  /** The code's name for assistive tech, where the line alone does not say what it is. */
  label?: string;
}

/**
 * A command to copy: the line in the code face on the soft paper, its Copy
 * control beside it (Copied once it is on the clipboard; nothing where there
 * is no clipboard). Create app's commands and the change guide's steps.
 */
export function Command({ text, wrap, prose, label }: CommandProps) {
  return (
    <span className={cn(s.command, (wrap || prose) && s.top)}>
      <code className={cn(s.code, (wrap || prose) && s.wrap, prose && s.prose)} aria-label={label}>{text}</code>
      <CopyButton text={text} />
    </span>
  );
}

/** Copies a line; nothing where there is no clipboard. The agent prompt's copy control too. */
export function CopyButton({ text, label }: { text: string; /** What is copied, for assistive tech ("Copy the prompt"). */ label?: string }) {
  const [copied, setCopied] = useState(false);
  const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
  if (!clipboard) return null;
  const copy = () => { void clipboard.writeText(text).then(() => setCopied(true), () => {}); };
  return <Button size="sm" variant="tertiary" icon={copied ? Check : Copy} onClick={copy} aria-label={label}>{copied ? 'Copied' : 'Copy'}</Button>;
}
