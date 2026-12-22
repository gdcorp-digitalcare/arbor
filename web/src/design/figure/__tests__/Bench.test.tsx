// The Bench on a page: the drawing mounts into the box it owns, says nothing
// in words (the page says the numbers: no read-out in the document), takes one
// of the kit's figure heights, is a link only when given one, a new state
// retargets the mounted drawing rather than remounting it, and the station
// under the hand is told to onStation, the newest onStation.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/react';
import { Bench, VIEW } from '../Bench';
import { HL } from '../hairline/hl';
import { IN, benchCamera } from '../benchFigure';

beforeEach(() => {
  vi.stubGlobal('IntersectionObserver', class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
});
afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); });

const slips = (el: Element, part: string) => el.querySelector(`svg [data-part="${part}"]`)!.childElementCount;

describe('Bench', () => {
  it('draws the stations from the state and renders no read-out', () => {
    const { container, getByRole } = render(<Bench waiting={3} working sent={5} step={12} label="The actor" />);
    const img = getByRole('img', { name: 'The actor' });
    expect([slips(img, 'inbox'), slips(img, 'block'), slips(img, 'outbox')]).toEqual([3, 1, 5]);
    expect(container.textContent).toBe('');
    expect(container.querySelectorAll('span')).toHaveLength(0);
    expect(container.querySelectorAll('text')).toHaveLength(0);
  });

  it('a new state retargets the drawing it has, never a new one', () => {
    const { container, rerender } = render(<Bench waiting={3} working={false} sent={5} step={12} />);
    const outbox = container.querySelector('[data-part="outbox"]');
    rerender(<Bench waiting={2} working sent={5} step={13} />);
    expect(container.querySelector('[data-part="outbox"]')).toBe(outbox);
    expect(slips(container, 'inbox') + slips(container, 'moving')).toBe(3);
  });

  it('tells onStation the station under the hand, the newest onStation, and null on leave', () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const first = vi.fn(), second = vi.fn();
    const { getByRole, rerender } = render(<Bench waiting={3} working sent={5} step={12} onStation={first} />);
    rerender(<Bench waiting={3} working sent={5} step={12} onStation={second} />);
    const stage = getByRole('img');
    stage.getBoundingClientRect = () => ({ left: 0, top: 0, width: 400, height: 320, right: 400, bottom: 320, x: 0, y: 0, toJSON() {} }) as DOMRect;
    const [sx, sy] = HL.proj(benchCamera())(IN, 0, 2);
    const [vx, vy, vw, vh] = VIEW;
    stage.dispatchEvent(new MouseEvent('pointermove', { clientX: ((sx - vx) / vw) * 400, clientY: ((sy - vy) / vh) * 320 }));
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenLastCalledWith('inbox');
    const leave = new MouseEvent('pointerleave');
    Object.defineProperty(leave, 'pointerType', { value: 'mouse' });
    stage.dispatchEvent(leave);
    vi.advanceTimersByTime(10);
    expect(second).toHaveBeenLastCalledWith(null);
    expect(second).toHaveBeenCalledTimes(2);
  });

  it('is a link only when given one, and takes a figure height', () => {
    const plain = render(<Bench waiting={0} working={false} sent={0} step={0} size="sm" />);
    expect(plain.container.querySelector('a')).toBeNull();
    expect(plain.container.firstElementChild!.className).toMatch(/sm/);
    cleanup();
    const linked = render(<Bench waiting={0} working={false} sent={0} step={0} href="#actor" />);
    expect(linked.container.querySelector('a')!.getAttribute('href')).toBe('#actor');
  });

  it('renders the box with nothing drawn where there is no frame loop', () => {
    vi.unstubAllGlobals();
    const { container } = render(<Bench waiting={2} working sent={1} step={4} />);
    expect(container.querySelector('svg')!.childNodes).toHaveLength(0);
  });
});
