// The CoreSample on a page: the drawing mounts into the box it owns, says
// nothing in words (the page says the numbers: no read-out in the document),
// takes one of the kit's figure heights, is a link only when given one, new
// steps retarget the mounted drawing rather than remounting it, and the step
// under the loupe is told to onPick, the newest onPick.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/react';
import { CoreSample, VIEW } from '../CoreSample';
import { HL } from '../hairline/hl';
import { R, coreCamera, type CoreStep } from '../coreSampleFigure';

beforeEach(() => {
  vi.stubGlobal('IntersectionObserver', class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
});
afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); });

const ledger = (n: number, held: number[] = []): CoreStep[] => Array.from({ length: n }, (_, i) => ({ cost: 300, held: held.includes(i) }));

describe('CoreSample', () => {
  it('draws the core and renders no read-out', () => {
    const { container, getByRole } = render(<CoreSample steps={ledger(34, [30])} label="The ledger" />);
    const img = getByRole('img', { name: 'The ledger' });
    expect(img.querySelectorAll('svg [data-part="body"]')).toHaveLength(1);
    expect(img.querySelectorAll('svg [data-part="flag"]')).toHaveLength(1);
    expect(container.textContent).toBe('');
    expect(container.querySelectorAll('span')).toHaveLength(0);
    expect(container.querySelectorAll('text')).toHaveLength(0);
  });

  it('new steps retarget the drawing it has, never a new one', () => {
    const { container, rerender } = render(<CoreSample steps={ledger(34)} />);
    const body = container.querySelector('[data-part="body"]');
    rerender(<CoreSample steps={ledger(36, [35])} />);
    expect(container.querySelector('[data-part="body"]')).toBe(body);
  });

  it('tells onPick the step under the loupe, the newest onPick, and null on leave', () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const first = vi.fn(), second = vi.fn();
    const { getByRole, rerender } = render(<CoreSample steps={ledger(34)} onPick={first} />);
    rerender(<CoreSample steps={ledger(34)} onPick={second} />);
    const stage = getByRole('img');
    stage.getBoundingClientRect = () => ({ left: 0, top: 0, width: 400, height: 320, right: 400, bottom: 320, x: 0, y: 0, toJSON() {} }) as DOMRect;
    // 34 steps of 300 µ$ (7.5 wide each) end at the cut face, x 71: the last step's middle is x 67.25
    const [sx, sy] = HL.proj(coreCamera())(71 - 7.5 / 2, 0, R);
    const [vx, vy, vw, vh] = VIEW;
    stage.dispatchEvent(new MouseEvent('pointermove', { clientX: ((sx - vx) / vw) * 400, clientY: ((sy - vy) / vh) * 320 }));
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenLastCalledWith(33);
    const leave = new MouseEvent('pointerleave');
    Object.defineProperty(leave, 'pointerType', { value: 'mouse' });
    stage.dispatchEvent(leave);
    vi.advanceTimersByTime(10);
    expect(second).toHaveBeenLastCalledWith(null);
    expect(second).toHaveBeenCalledTimes(2);
  });

  it('is a link only when given one, and takes a figure height', () => {
    const plain = render(<CoreSample steps={[]} size="sm" />);
    expect(plain.container.querySelector('a')).toBeNull();
    expect(plain.container.firstElementChild!.className).toMatch(/sm/);
    cleanup();
    const linked = render(<CoreSample steps={ledger(3)} href="#ledger" />);
    expect(linked.container.querySelector('a')!.getAttribute('href')).toBe('#ledger');
  });

  it('renders the box with nothing drawn where there is no frame loop', () => {
    vi.unstubAllGlobals();
    const { container } = render(<CoreSample steps={ledger(12)} />);
    expect(container.querySelector('svg')!.childNodes).toHaveLength(0);
  });
});
