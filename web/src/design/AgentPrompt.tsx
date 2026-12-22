import { useId } from 'react';
import { Command, CopyButton } from './Command';
import { Text } from './Text';
import s from './AgentPrompt.module.css';

export interface AgentPromptProps {
  /** The instruction to give a coding agent, in plain English: it names the app, the thing and the goal, and tells the agent to use the Arbor CLI and `arbor docs`. */
  prompt: string;
  /** The command it comes down to, for whoever wants to see it: shown on request under "What it will run". */
  command?: string;
  /** The line over the prompt; "Ask your coding agent" by default. */
  lead?: string;
}

/**
 * A prompt for a coding agent (docs/2026-11-07-design-console-pages.md §2, owner review
 * 2026-11-10: the console is for people, and the CLI is mostly driven by the
 * person's coding agent, so guidance offers the prompt first and the command
 * second). The prompt is prose in the sentence's face on the soft paper, with
 * its Copy control; the command it comes down to is disclosed under it, a
 * native disclosure (`What it will run`), as the kit's Command.
 */
export function AgentPrompt({ prompt, command, lead = 'Ask your coding agent' }: AgentPromptProps) {
  const id = useId();
  return (
    <div className={s.prompt} role="group" aria-labelledby={id}>
      <span className={s.head}>
        <Text size="xs" tone="tertiary" id={id}>{lead}</Text>
        <CopyButton text={prompt} label="Copy the prompt" />
      </span>
      <p className={s.text}>{prompt}</p>
      {command && (
        <details className={s.run}>
          <summary className={s.summary}><Text size="xs" tone="tertiary">What it will run</Text></summary>
          <Command text={command} wrap />
        </details>
      )}
    </div>
  );
}
