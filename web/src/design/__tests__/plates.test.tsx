// The head's accent (docs/2026-11-07-design-console-pages.md §2, owner review 2026-11-10): every
// routed page has its own cyanotype plate, no two pages share one, every plate
// on disk is used and its source recorded, and the plate is decorative.
import { describe, expect, it } from 'vitest';
import { render } from '@testing-library/react';
import { Cyanotype } from '../Cyanotype';
import { PLATES, PLATE_FILES, plateOf, type PageKey } from '../figure/plates';
import sources from '../assets/cyanotypes/SOURCES.md?raw';

const pages = import.meta.glob(['/src/design/pages/**/*.tsx', '!/src/design/pages/**/__tests__/**'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>;

/** Every routed page, as the console's router reaches it (console/Console.tsx). */
const ROUTED: PageKey[] = [
  'env.overview', 'env.apps', 'env.spend', 'env.nodes', 'env.settings',
  'app.sessions', 'app.deployments', 'app.revisions', 'app.revision', 'app.releases', 'app.release', 'app.spend', 'app.settings',
  'app.quality', 'app.quality.evals', 'app.quality.eval', 'app.quality.monitors', 'app.quality.monitor', 'app.quality.experiments', 'app.quality.experiment',
  'app.quality.candidates', 'app.quality.cases', 'app.quality.benchmarks', 'app.quality.benchmark', 'app.quality.probes',
  'session.overview', 'session.topology', 'session.activity', 'session.actor', 'session.ledger', 'session.turn', 'session.step', 'session.chat', 'session.quality', 'session.diagnostics',
];

/** A JSX element's attributes: the text from after its name to its tag's end, braces skipped whole. */
function propsOf(src: string, from: number): string {
  let depth = 0;
  for (let i = from; i < src.length; i++) {
    const c = src[i];
    if (c === '{') depth++;
    else if (c === '}') depth--;
    else if (depth === 0 && c === '>') return src.slice(from, i);
  }
  return src.slice(from);
}

describe('the plates', () => {
  it('every routed page has a plate, and the map names no other page', () => {
    expect(Object.keys(PLATES).sort()).toEqual([...ROUTED].sort());
  });

  it('no two pages share a plate', () => {
    const seen = new Map<string, string>();
    const shared: string[] = [];
    for (const [page, plate] of Object.entries(PLATES)) {
      if (seen.has(plate)) shared.push(`${plate}: ${seen.get(plate)} and ${page}`);
      seen.set(plate, page);
    }
    expect(shared).toEqual([]);
  });

  it('every plate is a file, every file is some page\'s plate, and its source is recorded', () => {
    const used = new Set<string>(Object.values(PLATES));
    expect(Object.values(PLATES).filter((p) => !(p in PLATE_FILES))).toEqual([]);
    expect(Object.keys(PLATE_FILES).filter((f) => !used.has(f))).toEqual([]);
    expect(Object.keys(PLATE_FILES).filter((f) => !sources.includes(`\`${f}.webp\``))).toEqual([]);
  });

  it('every page key is mounted by a head, and every head in the pages is given its plate', () => {
    const mounted = new Set<string>();
    const bare: string[] = [];
    for (const [path, src] of Object.entries(pages)) {
      for (const m of src.matchAll(/(?:plate|<Cyanotype page)="([\w.]+)"/g)) mounted.add(m[1]!);
      for (const m of src.matchAll(/<(PageHead|SessionHead|QualityHead)\b/g)) {
        if (!/\b(?:plate|banner)=/.test(propsOf(src, m.index! + m[0].length))) bare.push(`${path}: a ${m[1]} with no plate`);
      }
    }
    expect(bare).toEqual([]);
    expect([...ROUTED].filter((k) => !mounted.has(k))).toEqual([]);
  });
});

describe('Cyanotype', () => {
  it('is decorative: hidden from the accessibility tree, never a link, no image of its own; the plate is its mask', () => {
    const { container } = render(<Cyanotype page="session.topology" />);
    const plate = container.firstElementChild!;
    expect(plate.getAttribute('aria-hidden')).toBe('true');
    expect(plate.getAttribute('data-plate')).toBe(plateOf('session.topology').name);
    expect(plate.querySelector('img')).toBeNull();
    const mask = plate.firstElementChild as HTMLElement;
    expect(mask.style.getPropertyValue('--plate-src')).toBe(`url("${plateOf('session.topology').src}")`);
    expect(container.querySelector('a')).toBeNull();
  });
});
