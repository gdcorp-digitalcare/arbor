// The rings ground fills its parent: rings run past the viewBox's diagonal at
// uneven gaps, and the svg is sliced from the bottom-left corner.
import { describe, expect, it } from 'vitest';
import { render } from '@testing-library/react';
import { RingsGround, engravingPlace, ringRadii } from '../RingsGround';
import { RINGS_ART_BOX, RINGS_ART_CENTRE, RINGS_ART_RADIUS } from '../shell/ringsArt';

describe('RingsGround', () => {
  it('the rings reach past the far corner of the box, at uneven gaps', () => {
    const radii = ringRadii(100, 400);
    expect(radii[radii.length - 1]!).toBeGreaterThan(Math.hypot(100, 400));
    expect(radii[radii.length - 2]!).toBeLessThanOrEqual(Math.hypot(100, 400));
    const gaps = radii.slice(1).map((r, i) => r - radii[i]!);
    expect(new Set(gaps.map((g) => g.toFixed(2))).size).toBeGreaterThan(5);
  });

  it('the engraving: a round 1.8 widths across (0.55 heights when squat), its centre a little below and left of the corner, at a rail and in the drawer', () => {
    for (const [w, h] of [[240, 820], [240, 1400], [338, 760], [240, 240]] as const) {
      const at = engravingPlace(w, h);
      const scale = at.size / RINGS_ART_BOX;
      const radius = RINGS_ART_RADIUS * scale;
      expect(radius).toBeCloseTo(Math.max(1.8 * w, 0.55 * h), 6);
      // the centre: 15% of the radius left of the box and below it
      expect(at.left + RINGS_ART_CENTRE.x * scale).toBeCloseTo(-0.15 * radius, 6);
      expect(at.top + RINGS_ART_CENTRE.y * scale).toBeCloseTo(h + 0.15 * radius, 6);
      // the whole quadrant, bark included, fits a rail that is taller than the round
      if (h > radius) expect(radius * 0.85).toBeLessThan(h);
    }
  });

  it('the engraving source draws nothing until it has measured its box (no ResizeObserver here)', () => {
    const { container } = render(<RingsGround source="engraving" />);
    expect(container.querySelector('span[aria-hidden="true"]')).not.toBeNull();
    expect(container.querySelector('svg')).toBeNull();
  });

  it('is sliced from the bottom-left, a path a ring', () => {
    const { container } = render(<RingsGround />);
    const svg = container.querySelector('svg')!;
    expect(svg.getAttribute('preserveAspectRatio')).toBe('xMinYMax slice');
    expect(svg.querySelectorAll('path')).toHaveLength(ringRadii().length);
  });
});
