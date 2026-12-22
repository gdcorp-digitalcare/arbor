// CardGrid: a named grid of cards, each declaring its span in the grid's
// increments; the stylesheet turns the declarations into spans, packs dense,
// and clamps spans to the columns there are (jsdom has no container queries,
// so the clamps are checked as written; the shots show them).
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { render, screen } from '@testing-library/react';
import { Card, CardGrid } from '..';

// read from disk (Vitest stubs a CSS import, and rewrites new URL(…, import.meta.url)), as design.test.ts does
const DESIGN = decodeURIComponent(import.meta.url.replace(/^file:\/\//, '').replace(/__tests__\/[^/]+$/, ''));
const CSS = readFileSync(`${DESIGN}CardGrid.module.css`, 'utf8');

describe('CardGrid', () => {
  it('is a named region of cards, each declaring its columns and rows (1 × 1 by default)', () => {
    render(
      <CardGrid label="Metrics">
        <Card cols={2} rows={2}><p>a</p></Card>
        <Card><p>b</p></Card>
        <Card cols={3}><p>c</p></Card>
      </CardGrid>,
    );
    const grid = screen.getByRole('region', { name: 'Metrics' });
    const cards = Array.from(grid.children);
    expect(cards.map((c) => [c.getAttribute('data-cols'), c.getAttribute('data-rows')])).toEqual([['2', '2'], ['1', '1'], ['3', '1']]);
  });

  it('the stylesheet spans, packs dense, and clamps under two and three columns', () => {
    expect(CSS).toMatch(/grid-template-columns:\s*repeat\(auto-fill, minmax\(var\(--card-col\), 1fr\)\)/);
    expect(CSS).toMatch(/grid-auto-rows:\s*var\(--card-row\)/);
    expect(CSS).toMatch(/grid-auto-flow:\s*dense/);
    expect(CSS).toMatch(/\[data-cols="2"\]\s*\{\s*grid-column:\s*span 2/);
    expect(CSS).toMatch(/\[data-rows="2"\]\s*\{\s*grid-row:\s*span 2/);
    // under 2 × 150 + a 16 gap every card is one column; under 3 × 150 + two gaps, a three-column card is two
    expect(CSS).toMatch(/@container cards \(max-width: 315px\)\s*\{[^}]*\[data-cols="2"\][^}]*span 1/);
    expect(CSS).toMatch(/@container cards \(max-width: 481px\)\s*\{[^}]*\[data-cols="3"\][^}]*span 2/);
  });
});
