// The lexicon's glyphs: each is shaped like a Tabler icon, so the Icon atom and
// a Button take it as they take one (an svg on the 24-unit grid, at the given
// size, hidden from assistive technology), and the IdTag cuts an id as Id does.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { createElement } from 'react';
import { Icon } from '../icons';
import { Button } from '../Button';
import { Archive, Stop } from '../icons';
import { COPIED_MS, HazardTag, IdTag } from '../marks';

const entries = Object.entries({ HazardTag });

describe('the glyphs render as Tabler icons do', () => {
  it('there is one', () => {
    expect(entries.map(([n]) => n)).toEqual(['HazardTag']);
  });

  it('Stop and Archive come from the icon set', () => {
    expect(Stop).toBeDefined();
    expect(Archive).toBeDefined();
  });

  it.each(entries)('%s through the Icon atom: an svg, aria-hidden, at the token size, on the 24 grid, at the hairline', (_, glyph) => {
    for (const [size, px] of [['md', '16'], ['lg', '20']] as const) {
      const { container, unmount } = render(createElement(Icon, { icon: glyph, size }));
      const svg = container.querySelector('svg')!;
      expect(svg).not.toBeNull();
      expect(svg.getAttribute('aria-hidden')).toBe('true');
      expect(svg.getAttribute('focusable')).toBe('false');
      expect(svg.getAttribute('width')).toBe(px);
      expect(svg.getAttribute('height')).toBe(px);
      expect(svg.getAttribute('viewBox')).toBe('0 0 24 24');
      expect(svg.getAttribute('stroke-width')).toBe('1.5');
      expect(svg.getAttribute('stroke')).toBe('currentColor');
      expect(svg.children.length).toBeGreaterThan(0);
      unmount();
    }
  });

  it.each(entries)('%s takes a size and a stroke directly, and drops a className and a style', (_, glyph) => {
    const { container } = render(createElement(glyph, { size: 13, stroke: 2, className: 'x', style: { color: 'red' }, 'aria-label': 'm' }));
    const svg = container.querySelector('svg')!;
    expect(svg.getAttribute('width')).toBe('13');
    expect(svg.getAttribute('stroke-width')).toBe('2');
    expect(svg.getAttribute('aria-label')).toBe('m');
    expect(svg.classList.contains('x')).toBe(false);
    expect(svg.getAttribute('style')).toBeNull();
  });

  it('a Button takes a glyph as its icon', () => {
    const { container } = render(createElement(Button, { icon: HazardTag }, 'Held'));
    const svg = container.querySelector('button svg')!;
    expect(svg.getAttribute('width')).toBe('14');
    expect(svg.getAttribute('aria-hidden')).toBe('true');
  });
});

describe('IdTag', () => {
  it('cuts the id to 8 and keeps the whole in its tooltip (on focus at once)', () => {
    const { container } = render(createElement(IdTag, { id: '0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00' }));
    const tag = container.firstElementChild!;
    expect(tag.textContent).toBe('0ee431f0');
    expect(tag.querySelector('[aria-hidden="true"]')).not.toBeNull();
    fireEvent.focus(tag.firstElementChild!);
    expect(screen.getByRole('tooltip').textContent).toBe('0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00');
  });

  it('shows the whole id when full, and nothing without one', () => {
    expect(render(createElement(IdTag, { id: '0ee431f0-8d2a', full: true })).container.textContent).toBe('0ee431f0-8d2a');
    expect(render(createElement(IdTag, { id: undefined })).container.innerHTML).toBe('');
  });

  describe('as a copy control', () => {
    const ID = '0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00';
    let writeText: ReturnType<typeof vi.fn>;
    beforeEach(() => {
      writeText = vi.fn(() => Promise.resolve());
      vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } });
      vi.useFakeTimers();
    });
    afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

    it('a click copies the whole id, the copy glyph turns to a check, then back', async () => {
      render(createElement(IdTag, { id: ID, size: 'md' }));
      const tag = screen.getByRole('button', { name: `Copy ${ID}` });
      await act(async () => { fireEvent.click(tag); });
      expect(writeText).toHaveBeenCalledWith(ID);
      expect(screen.getByRole('button', { name: `Copied ${ID}` }).hasAttribute('data-copied')).toBe(true);
      act(() => { vi.advanceTimersByTime(COPIED_MS); });
      expect(screen.getByRole('button', { name: `Copy ${ID}` }).hasAttribute('data-copied')).toBe(false);
    });

    it('copy false keeps the tag static', () => {
      render(createElement(IdTag, { id: ID, copy: false }));
      expect(screen.queryByRole('button')).toBeNull();
      expect(screen.getByText('0ee431f0')).toBeTruthy();
    });
  });
});
