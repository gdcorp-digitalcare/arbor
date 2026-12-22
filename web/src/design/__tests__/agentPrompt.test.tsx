// A prompt for a coding agent: the prompt as prose to copy, named by its lead;
// the command it comes down to disclosed under it. The change guide takes a
// prompt step as well as a command step.
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { AgentPrompt } from '../AgentPrompt';
import { ChangeGuide } from '../ChangeGuide';

describe('AgentPrompt', () => {
  it('the prompt, its copy control, the command disclosed under "What it will run"', async () => {
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    render(<AgentPrompt prompt="In the Arbor app support, do the thing." command="arbor do --env local" />);
    const group = screen.getByRole('group', { name: 'Ask your coding agent' });
    expect(group.querySelector('p')!.textContent).toBe('In the Arbor app support, do the thing.');
    // the prompt is prose, not code; the command is code, inside a disclosure
    expect(group.querySelector('p code')).toBeNull();
    const details = group.querySelector('details')!;
    expect(details.open).toBe(false);
    expect(within(details).getByText('What it will run')).toBeTruthy();
    expect(details.querySelector('code')!.textContent).toBe('arbor do --env local');
    fireEvent.click(within(group).getByRole('button', { name: 'Copy the prompt' }));
    expect(writeText).toHaveBeenCalledWith('In the Arbor app support, do the thing.');
    expect(await within(group).findByText('Copied')).toBeTruthy();
    Reflect.deleteProperty(navigator, 'clipboard');
  });

  it('no command: no disclosure; a lead of its own', () => {
    render(<AgentPrompt prompt="P" lead="Paste this" />);
    const group = screen.getByRole('group', { name: 'Paste this' });
    expect(group.querySelector('details')).toBeNull();
  });

  it('a change guide\'s step takes a prompt, its command under it; a step with a command alone stays a command', () => {
    render(<ChangeGuide title="T" how="H" label="What can I do?" steps={[{ what: 'Ask it.', prompt: 'Do it.', command: 'arbor x' }, { what: 'Run it.', command: 'arbor y' }]} />);
    fireEvent.click(screen.getByRole('button', { name: 'What can I do?' }));
    const dialog = screen.getByRole('dialog', { name: 'T' });
    const prompt = within(dialog).getByRole('group', { name: 'Ask your coding agent' });
    expect(prompt.querySelector('p')!.textContent).toBe('Do it.');
    expect(prompt.querySelector('details code')!.textContent).toBe('arbor x');
    expect(Array.from(dialog.querySelectorAll('code'), (c) => c.textContent)).toEqual(['arbor x', 'arbor y']);
  });
});
