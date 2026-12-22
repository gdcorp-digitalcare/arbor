// Status: motion means exception (owner review, 2026-11-10). A steady state is
// a steady dot and its word; only a Status asked to pulse pulses.
import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { Status } from '../Status';

describe('Status', () => {
  it('is steady by default, whatever its tone: no pulse', () => {
    render(<><Status tone="ok">Up</Status><Status tone="live">Serving</Status></>);
    for (const w of ['Up', 'Serving']) {
      const st = screen.getByText(w);
      expect(st.hasAttribute('data-pulse')).toBe(false);
      expect(st.className).not.toMatch(/pulse/);
    }
  });

  it('pulses only when asked: something changing now', () => {
    render(<Status tone="live" pulse>Running</Status>);
    const st = screen.getByText('Running');
    expect(st.getAttribute('data-pulse')).toBe('true');
    expect(st.className).toMatch(/pulse/);
  });
});
