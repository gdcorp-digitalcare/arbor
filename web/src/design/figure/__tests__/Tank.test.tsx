// The Tank on a page: the drawing mounts into the box it owns, says nothing in
// words (the page says the numbers: no read-out in the document), takes one of
// the kit's figure heights, is a link only when given one, and a new spend
// retargets the mounted drawing rather than remounting it.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/react';
import { Tank } from '../Tank';

beforeEach(() => {
  vi.stubGlobal('IntersectionObserver', class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

describe('Tank', () => {
  it('draws the tank and renders no read-out', () => {
    const { container, getByRole } = render(<Tank spent={1_060_000} cap={1_000_000} label="Spend today" />);
    const img = getByRole('img', { name: 'Spend today' });
    expect(img.querySelector('svg [data-part="water"]')).not.toBeNull();
    expect(img.querySelector('svg [data-part="puddle"]')!.getAttribute('d')).not.toBe('');
    expect(container.textContent).toBe('');
    expect(container.querySelectorAll('span')).toHaveLength(0);
  });

  it('a new spend retargets the drawing it has, never a new one', () => {
    const { container, rerender } = render(<Tank spent={350_000} cap={1_000_000} />);
    const water = container.querySelector('[data-part="water"]');
    expect(container.querySelector('[data-part="budget"]')!.getAttribute('d')).not.toBe('');
    rerender(<Tank spent={350_000} cap={null} />);
    expect(container.querySelector('[data-part="water"]')).toBe(water);
    expect(container.querySelector('[data-part="budget"]')!.getAttribute('d')).toBe('');
  });

  it('is a link only when given one, and takes a figure height', () => {
    const plain = render(<Tank spent={0} cap={null} size="sm" />);
    expect(plain.container.querySelector('a')).toBeNull();
    expect(plain.container.firstElementChild!.className).toMatch(/sm/);
    cleanup();
    const linked = render(<Tank spent={0} cap={null} href="#spend" />);
    expect(linked.container.querySelector('a')!.getAttribute('href')).toBe('#spend');
  });

  it('renders the box with nothing drawn where there is no frame loop', () => {
    vi.unstubAllGlobals();
    const { container } = render(<Tank spent={1} cap={2} />);
    expect(container.querySelector('svg')!.childNodes).toHaveLength(0);
  });
});
