// Tooltip: on hover after its rest, on focus at once, gone on leave, blur and
// Escape; the trigger is described by it while it shows; the next opens at
// once within the warm window after one closes; and TreeBranch's columns.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { Tooltip, TOOLTIP_DELAY_MS, TOOLTIP_WARM_MS, TreeBranch } from '..';

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { act(() => { vi.advanceTimersByTime(TOOLTIP_WARM_MS * 4); }); vi.useRealTimers(); });

const two = () => render(
  <>
    <Tooltip label="first"><button type="button">a</button></Tooltip>
    <Tooltip label="second"><button type="button">b</button></Tooltip>
  </>,
);

describe('Tooltip', () => {
  it('shows on hover after its rest, and the trigger is described by it', () => {
    two();
    const a = screen.getByRole('button', { name: 'a' });
    fireEvent.pointerEnter(a.parentElement!);
    act(() => { vi.advanceTimersByTime(TOOLTIP_DELAY_MS - 10); });
    expect(screen.queryByRole('tooltip')).toBeNull();
    act(() => { vi.advanceTimersByTime(20); });
    const tip = screen.getByRole('tooltip');
    expect(tip.textContent).toBe('first');
    expect(a.getAttribute('aria-describedby')).toBe(tip.id);
    fireEvent.pointerLeave(a.parentElement!);
    expect(screen.queryByRole('tooltip')).toBeNull();
    expect(a.hasAttribute('aria-describedby')).toBe(false);
  });

  it('shows on focus at once, and goes on blur', () => {
    two();
    const a = screen.getByRole('button', { name: 'a' });
    fireEvent.focus(a);
    expect(screen.getByRole('tooltip').textContent).toBe('first');
    fireEvent.blur(a);
    expect(screen.queryByRole('tooltip')).toBeNull();
  });

  it('Escape closes it', () => {
    two();
    fireEvent.focus(screen.getByRole('button', { name: 'a' }));
    expect(screen.getByRole('tooltip')).toBeTruthy();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('tooltip')).toBeNull();
  });

  it('moving to the next trigger within the warm window opens it at once', () => {
    two();
    const a = screen.getByRole('button', { name: 'a' });
    const b = screen.getByRole('button', { name: 'b' });
    fireEvent.pointerEnter(a.parentElement!);
    act(() => { vi.advanceTimersByTime(TOOLTIP_DELAY_MS); });
    fireEvent.pointerLeave(a.parentElement!);
    fireEvent.pointerEnter(b.parentElement!);
    expect(screen.getByRole('tooltip').textContent).toBe('second');
  });
});

describe('TreeBranch', () => {
  const cols = (el: Element) => Array.from(el.querySelectorAll('svg'));
  it('a middle child runs its vertical through the row, a last child stops it at its arm', () => {
    const { container } = render(<><TreeBranch last={false} /><TreeBranch last /></>);
    const [middle, last] = Array.from(container.children);
    expect(cols(middle!)).toHaveLength(1);
    expect(cols(middle!)[0]!.querySelector('path')!.getAttribute('d')).toMatch(/V25/);
    expect(cols(last!)[0]!.hasAttribute('data-last')).toBe(true);
    expect(cols(last!)[0]!.querySelector('path')!.getAttribute('d')).toMatch(/V12/);
  });

  it('a deeper row draws a column an ancestor, its vertical continued only where a later sibling follows', () => {
    const { container } = render(<TreeBranch ancestors={[true, false]} last />);
    const [a1, a2, own] = cols(container.firstElementChild!);
    expect(a1!.hasAttribute('data-continued')).toBe(true);
    expect(a1!.querySelector('path')).not.toBeNull();
    expect(a2!.hasAttribute('data-continued')).toBe(false);
    expect(a2!.querySelector('path')).toBeNull();
    expect(own!.hasAttribute('data-last')).toBe(true);
    expect(container.firstElementChild!.getAttribute('data-depth')).toBe('3');
  });
});
