import type { ReactNode } from 'react';
import { useState } from 'react';
import { AgentPrompt } from './AgentPrompt';
import { Button } from './Button';
import { Command } from './Command';
import { Drawer, DrawerBody, DrawerHead, DrawerSection } from './Drawer';
import { Text } from './Text';
import s from './ChangeGuide.module.css';

export interface ChangeStep {
  /** The step, in a sentence: what it does, and where there is no CLI command yet, that plainly. */
  what: ReactNode;
  /** The line to copy (a command, a flag, a route with its body); a step may be words alone. */
  command?: string;
  /**
   * A prompt for a coding agent (the kit's AgentPrompt): where a person would
   * hand the step to their agent, the prompt is shown first and the command,
   * if any, disclosed under it as what it will run.
   */
  prompt?: string;
}

export interface ChangeGuideProps {
  /** The drawer's title: what is changed (`Change the model providers`). */
  title: string;
  /** One sentence: how this thing is changed (with the CLI, a flag and a restart, a route). */
  how: ReactNode;
  steps: readonly ChangeStep[];
  /** The button's words; "How do I change this?" by default. */
  label?: string;
  /** Open, where the page keeps it in its URL (`?peek=`); left out, the guide keeps its own. */
  open?: boolean;
  onOpen?: () => void;
  onClose?: () => void;
}

/**
 * How a read-only thing is changed (docs/2026-11-07-design-console-pages.md §2, owner review
 * 2026-11-10): a secondary button, *How do I change this?*, that opens the
 * kit's drawer with one sentence saying how it is changed, then the steps,
 * each a sentence and its command to copy, or a prompt for a coding agent
 * with the command under it. The drawer is the kit's: focus moves into it,
 * Escape closes it, focus returns to the button.
 */
export function ChangeGuide({ title, how, steps, label = 'How do I change this?', open, onOpen, onClose }: ChangeGuideProps) {
  const [own, setOwn] = useState(false);
  const shown = open ?? own;
  return (
    <>
      <Button size="sm" variant="secondary" aria-haspopup="dialog" onClick={() => (onOpen ? onOpen() : setOwn(true))}>{label}</Button>
      <Drawer open={shown} onClose={() => (onClose ? onClose() : setOwn(false))}>
        <DrawerHead kind="How to change it" title={title} />
        <DrawerBody>
          <DrawerSection><Text as="p">{how}</Text></DrawerSection>
          <DrawerSection title="Steps">
            <ol className={s.steps}>
              {steps.map((step, i) => (
                <li key={i} className={s.step}>
                  <Text as="p" size="sm" tone="secondary">{step.what}</Text>
                  {step.prompt
                    ? <AgentPrompt prompt={step.prompt} {...(step.command ? { command: step.command } : {})} />
                    : step.command && <Command text={step.command} wrap />}
                </li>
              ))}
            </ol>
          </DrawerSection>
        </DrawerBody>
      </Drawer>
    </>
  );
}
