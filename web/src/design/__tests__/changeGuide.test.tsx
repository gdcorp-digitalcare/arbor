// How a read-only thing is changed: a secondary button opens the kit's drawer
// with the one sentence, then the steps, each a sentence and its command to
// copy (a step may be words alone); focus moves in, Escape closes it, focus
// returns to the button. Uncontrolled it keeps its own state; controlled, the
// page's (its URL).
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { ChangeGuide } from '../ChangeGuide';

const STEPS = [
  { what: 'Read the sheet into a file.', command: 'arbor admin price get > prices.yaml' },
  { what: 'Edit the file.' },
  { what: 'There is no CLI command for this yet, so send it to the route.', command: 'PUT /v1/admin/config/k {"value": "1"}' },
];

describe('ChangeGuide', () => {
  it('the button opens the drawer: the sentence, then each step and its command; focus in, Escape out, focus back', () => {
    render(<ChangeGuide title="Change the prices" how="The price sheet is put with the CLI." steps={STEPS} />);
    const button = screen.getByRole('button', { name: 'How do I change this?' });
    expect(button.getAttribute('aria-haspopup')).toBe('dialog');
    expect(screen.queryByRole('dialog')).toBeNull();
    button.focus();
    fireEvent.click(button);
    const dialog = screen.getByRole('dialog', { name: 'Change the prices' });
    expect(dialog.contains(document.activeElement)).toBe(true);
    expect(within(dialog).getByText('The price sheet is put with the CLI.')).toBeTruthy();
    const steps = within(dialog).getAllByRole('listitem');
    expect(steps.map((li) => li.querySelector('p')!.textContent)).toEqual(STEPS.map((x) => x.what));
    expect(steps.map((li) => li.querySelector('code')?.textContent)).toEqual([STEPS[0]!.command, undefined, STEPS[2]!.command]);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(document.activeElement).toBe(button);
  });

  it('controlled: open is the page\'s, the button and Escape ask it', () => {
    const onOpen = vi.fn();
    const onClose = vi.fn();
    const { rerender } = render(<ChangeGuide title="T" how="H" steps={STEPS} open={false} onOpen={onOpen} onClose={onClose} />);
    fireEvent.click(screen.getByRole('button', { name: 'How do I change this?' }));
    expect(onOpen).toHaveBeenCalledOnce();
    expect(screen.queryByRole('dialog')).toBeNull();
    rerender(<ChangeGuide title="T" how="H" steps={STEPS} open onOpen={onOpen} onClose={onClose} />);
    expect(screen.getByRole('dialog', { name: 'T' })).toBeTruthy();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledOnce();
  });
});
