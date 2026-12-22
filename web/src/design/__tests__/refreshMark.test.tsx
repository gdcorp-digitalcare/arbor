// The refresh indicator as an operator meets it in the bar: when the page was
// last read, ticking; a turn on each read and while one is in flight; "Not
// updating" with the reason when reads fail (stopped, or trying again); a
// button that reads again now.
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { RefreshMark, agoWords } from '../RefreshMark';

const NOW = Date.parse('2026-11-10T12:00:00Z');

describe('RefreshMark', () => {
  it('says when the page was last read, in words that advance with the clock', () => {
    const { rerender } = render(<RefreshMark at={NOW - 4_000} now={NOW} onRefresh={() => {}} />);
    expect(screen.getByRole('button').textContent).toBe('Updated 4s ago');
    rerender(<RefreshMark at={NOW - 4_000} now={NOW + 3_000} onRefresh={() => {}} />);
    expect(screen.getByRole('button').textContent).toBe('Updated 7s ago');
    expect(screen.getByRole('button', { name: 'Updated 7s ago. Read again now' })).toBeTruthy();
  });

  it('turns its glyph once on each read (keyed by the read), and while a read is in flight', () => {
    const { container, rerender } = render(<RefreshMark at={NOW} now={NOW} onRefresh={() => {}} />);
    const first = container.querySelector('[aria-hidden="true"]')!;
    expect(first.className).toMatch(/turn/);
    expect(first.className).not.toMatch(/spin/);
    rerender(<RefreshMark at={NOW} now={NOW} reading onRefresh={() => {}} />);
    expect(container.querySelector('[aria-hidden="true"]')!.className).toMatch(/spin/);
    expect(screen.getByRole('button').hasAttribute('data-reading')).toBe(true);
    // a new read re-mounts the glyph, so its one turn plays again
    rerender(<RefreshMark at={NOW + 5_000} now={NOW + 5_000} onRefresh={() => {}} />);
    expect(container.querySelector('[aria-hidden="true"]')).not.toBe(first);
  });

  it('before the first read: Reading…, no turn', () => {
    const { container } = render(<RefreshMark now={NOW} reading onRefresh={() => {}} />);
    expect(screen.getByRole('button').textContent).toBe('Reading…');
    expect(container.querySelector('[aria-hidden="true"]')!.className).not.toMatch(/turn/);
  });

  it('a failed read: Not updating, the reason on its name and title; stopped (a refusal) or trying again', () => {
    const { rerender } = render(<RefreshMark at={NOW - 60_000} now={NOW} failed="no credentials" stopped onRefresh={() => {}} />);
    const b = screen.getByRole('button');
    expect(b.textContent).toBe('Not updating');
    expect(b.className).toMatch(/failed/);
    expect(b.getAttribute('aria-label')).toBe('Not updating: no credentials. Read again now');
    expect(b.getAttribute('title')).toMatch(/will not try again on its own/);
    rerender(<RefreshMark at={NOW - 60_000} now={NOW} failed="node down" onRefresh={() => {}} />);
    expect(screen.getByRole('button').getAttribute('title')).toMatch(/tries again every 30 s/);
  });

  it('is a button: a click reads again now', () => {
    const onRefresh = vi.fn();
    render(<RefreshMark at={NOW} now={NOW} onRefresh={onRefresh} />);
    fireEvent.click(screen.getByRole('button'));
    expect(onRefresh).toHaveBeenCalledOnce();
  });

  it('the words', () => {
    expect([agoWords(NOW, NOW), agoWords(NOW - 1_500, NOW), agoWords(NOW - 12_000, NOW), agoWords(NOW - 125_000, NOW), agoWords(NOW - 7_300_000, NOW)])
      .toEqual(['just now', 'just now', '12s ago', '2 min ago', '2 h ago']);
  });
});
