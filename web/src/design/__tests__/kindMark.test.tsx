// KindMark: a glyph a kind, named by its words; instanced draws the same glyph
// twice (the dim copy behind the inked one), plain draws it once.
import { describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { KindMark, kindWords, TOOLTIP_DELAY_MS, TOOLTIP_WARM_MS, type ActorKind } from '..';

const KINDS: ActorKind[] = ['actor', 'agent', 'relay', 'a2a'];

describe('KindMark', () => {
  it('the eight combinations, the asterisk by default: each named by its words, the plain ones one glyph and no treatment', () => {
    render(<>{KINDS.flatMap((k) => [false, true].map((i) => <KindMark key={`${k}${i}`} kind={k} instanced={i} />))}</>);
    for (const kind of KINDS) {
      const plain = screen.getByRole('img', { name: kindWords(kind) });
      const instanced = screen.getByRole('img', { name: kindWords(kind, true) });
      expect(plain.querySelectorAll('svg')).toHaveLength(1);
      expect(plain.hasAttribute('data-instanced')).toBe(false);
      expect(instanced.getAttribute('data-instanced')).toBe('asterisk');
    }
    // four kinds, four different glyphs
    const glyphs = KINDS.map((k) => screen.getByRole('img', { name: kindWords(k) }).querySelector('svg')!.innerHTML);
    expect(new Set(glyphs).size).toBe(4);
  });

  it('its name shows in a tooltip on hover, the same as its accessible name, for each of the eight', () => {
    vi.useFakeTimers();
    try {
      for (const kind of KINDS) for (const instanced of [false, true]) {
        const words = kindWords(kind, instanced);
        const { unmount } = render(<KindMark kind={kind} instanced={instanced} />);
        const mark = screen.getByRole('img', { name: words });
        fireEvent.pointerEnter(mark.parentElement!);
        act(() => { vi.advanceTimersByTime(TOOLTIP_DELAY_MS + TOOLTIP_WARM_MS); });
        expect(screen.getByRole('tooltip').textContent).toBe(words);
        fireEvent.pointerLeave(mark.parentElement!);
        unmount();
        act(() => { vi.advanceTimersByTime(TOOLTIP_WARM_MS + 1); });
      }
    } finally { vi.useRealTimers(); }
  });

  it('the three treatments: the asterisk, the tray and the dots under the one glyph', () => {
    const mark = (treatment: 'asterisk' | 'tray' | 'dots') => {
      const { unmount } = render(<KindMark kind="agent" instanced treatment={treatment} />);
      const m = screen.getByRole('img', { name: 'instanced agent' });
      const out = { m, svgs: Array.from(m.querySelectorAll('svg')), last: m.lastElementChild! };
      return { ...out, unmount };
    };
    const tray = mark('tray');
    expect(tray.m.getAttribute('data-instanced')).toBe('tray');
    expect(tray.svgs).toHaveLength(1);
    expect(tray.last.tagName).toBe('SPAN');
    tray.unmount();
    const dots = mark('dots');
    expect(dots.svgs).toHaveLength(1);
    expect(dots.last.children).toHaveLength(3);
    dots.unmount();
    const asterisk = mark('asterisk');
    expect(asterisk.svgs).toHaveLength(2);
    expect(asterisk.last.tagName.toLowerCase()).toBe('svg');
    expect(asterisk.last.querySelector('path')!.getAttribute('d')!.match(/M/g)).toHaveLength(3);
    asterisk.unmount();
  });

  it('the words', () => {
    expect(kindWords('agent', true)).toBe('instanced agent');
    expect(kindWords('a2a')).toBe('A2A actor');
  });
});
