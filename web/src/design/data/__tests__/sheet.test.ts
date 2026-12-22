// The capability sheet read back into its parts (usecase.SheetMarkdown's
// shape): its line, its sections, each section's prose and its trailing rows
// with their checks and cells; the About's summary, its first paragraph.
import { describe, expect, it } from 'vitest';
import { sectionOfSheet, sheetPartsOf } from '../sheet';

const SHEET = `# Capability sheet: demo

Code release 0.1.0; configuration of revision r2.

## About

### Demo

Demo answers questions. It is short.

- a README list item
- **bold**: but prose, not a row, since prose follows

More words.

\`\`\`
## not a section
\`\`\`

- **release**: 0.1.0

## Actors

- **front**: agent · exposed root
  - kind: agent
  - place: exposed root
- **back**: actor · template

## People

- [x] **customer**: principal
- [ ] **guest**: nobody holds it
`;

describe('the capability sheet', () => {
  it('its line and its sections in order; a fenced ## is no section', () => {
    const p = sheetPartsOf(SHEET);
    expect(p.line).toBe('Code release 0.1.0; configuration of revision r2.');
    expect(p.sections.map((x) => x.title)).toEqual(['About', 'Actors', 'People']);
  });

  it('only the trailing run of rows are rows: a README\'s lists stay prose', () => {
    const about = sectionOfSheet(sheetPartsOf(SHEET), 'About')!;
    expect(about.rows).toEqual([{ label: 'release', text: '0.1.0', cells: [] }]);
    expect(about.prose).toContain('- a README list item');
    expect(about.prose).toContain('## not a section');
  });

  it('rows, their cells, their checks', () => {
    const p = sheetPartsOf(SHEET);
    expect(sectionOfSheet(p, 'Actors')!.rows).toEqual([
      { label: 'front', text: 'agent · exposed root', cells: [{ key: 'kind', value: 'agent' }, { key: 'place', value: 'exposed root' }] },
      { label: 'back', text: 'actor · template', cells: [] },
    ]);
    expect(sectionOfSheet(p, 'People')!.rows.map((r) => [r.label, r.ok])).toEqual([['customer', true], ['guest', false]]);
  });

  it('a sheet in another shape is all About', () => {
    const p = sheetPartsOf('Hello.\n\n## Roots\n\n- `front`: x');
    expect(p.sections.map((x) => x.title)).toEqual(['About', 'Roots']);
    expect(p.sections[0]!.prose).toBe('Hello.');
  });
});
