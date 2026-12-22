// The Spend pages' shared parts: a change in words, the axis's top, the direct
// labels kept apart, a bucket's words, the strip's card.
import { describe, expect, it } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { WindowCard, alarming, bucketWords, changeWords, endLabels, niceMax } from '../SpendParts';

describe('the Spend parts', () => {
  it('a change in words, and when it is alarming', () => {
    expect(changeWords(112, 100)).toBe('+12.0%');
    expect(changeWords(96, 100)).toBe('−4.0%');
    expect(changeWords(100, 100)).toBe('no change');
    expect(changeWords(5, 0)).toBe('new');
    expect(changeWords(0, 0)).toBe('no change');
    expect(alarming(151, 100)).toBe(true);
    expect(alarming(150, 100)).toBe(false);
    expect(alarming(5, 0)).toBe(false);
  });

  it('the money axis tops at a round number at or over the peak', () => {
    expect(niceMax(0)).toBe(1);
    expect(niceMax(1003)).toBe(1200);
    expect(niceMax(95_000)).toBe(100_000);
    expect(niceMax(21_000)).toBe(25_000);
    expect(niceMax(100_000)).toBe(100_000);
  });

  it('the direct labels: top to bottom, at least 16 apart, none under the foot', () => {
    const out = endLabels([{ key: 'a', at: 100 }, { key: 'b', at: 95 }, { key: 'c', at: 190 }], 200);
    expect(out.map((l) => l.key)).toEqual(['b', 'a', 'c']);
    expect(out.map((l) => l.at)).toEqual([95, 111, 190]);
    const low = endLabels([{ key: 'a', at: 198 }, { key: 'b', at: 199 }], 200);
    expect(low.map((l) => l.at)).toEqual([184, 200]);
  });

  it('a bucket in words: a day\'s its date, an hour\'s its time, midnight its date; the readout both', () => {
    const t = new Date(2026, 10, 7, 14).getTime();
    expect(bucketWords(t, 86_400_000)).toBe('Nov 7');
    expect(bucketWords(t, 3_600_000)).toBe('14:00');
    expect(bucketWords(new Date(2026, 10, 7).getTime(), 6 * 3_600_000)).toBe('Nov 7');
    expect(bucketWords(t, 3_600_000, true)).toBe('Nov 7 14:00');
  });

  it('a window\'s card: its words, its money, its change on the prior; the chosen marked', () => {
    render(<WindowCard total={{ window: '72h', spent: 120_000, prior: 100_000 }} chosen />);
    expect(screen.getByText('72 h')).toBeTruthy();
    expect(screen.getByText('$0.1200')).toBeTruthy();
    expect(screen.getByText('+20.0%')).toBeTruthy();
    expect(screen.getByText('on $0.1000')).toBeTruthy();
    expect(screen.getByText('72 h').closest('[aria-current]')).not.toBeNull();
    // without a choice it is no button
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('a window\'s card as the window\'s choice: a button, pressed when chosen, asking for its window', () => {
    const asked: string[] = [];
    const { rerender } = render(<WindowCard total={{ window: '72h', spent: 120_000, prior: 100_000 }} chosen={false} onChoose={(w) => asked.push(w)} />);
    const b = screen.getByRole('button', { name: /^72 h: \$0\.1200, show it below$/ });
    expect(b.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(b);
    expect(asked).toEqual(['72h']);
    rerender(<WindowCard total={{ window: '72h', spent: 120_000, prior: 100_000 }} chosen onChoose={(w) => asked.push(w)} />);
    expect(screen.getByRole('button', { name: /shown below$/ }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByText('shown below')).toBeTruthy();
  });
});
