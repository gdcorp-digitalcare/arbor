// The design system's teeth (loa-docs/UI-Mental-Model.md §3.3): cheap checks
// over src/design's sources, read as text at test time. A failure names the
// file, the line and the reason. A component that needs a value the scale
// lacks changes the scale (tokens.css or theme.css), never itself.
import { describe, expect, it } from 'vitest';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';

/** The web directory on disk, with its trailing slash (string work: Vite rewrites `new URL(…, import.meta.url)` to an asset URL). */
const WEB = decodeURIComponent(import.meta.url.replace(/^file:\/\//, '').replace(/src\/design\/__tests__\/[^/]+$/, ''));
/**
 * Vendored files, kept byte for byte as published, so the kit's rules do not
 * apply to them (they apply to our wrapper and types beside them). Listed so a
 * wider glob never starts scanning them by accident.
 */
const VENDORED = new Set(['design/figure/hairline/kernel.js']);
// Scripts are read through Vite's ?raw. Vitest stubs a CSS import even with
// ?raw, so the glob only lists the CSS files and they are read from disk.
const rawScripts = import.meta.glob(['/src/design/**/*.ts', '/src/design/**/*.tsx'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>;
const cssPaths = Object.keys(import.meta.glob('/src/design/**/*.css'));
/** src-relative path (design/...) -> source */
const files: Record<string, string> = Object.fromEntries([
  ...Object.entries(rawScripts),
  ...cssPaths.map((k) => [k, readFileSync(`${WEB}${k.slice(1)}`, 'utf8')] as const),
].map(([k, v]) => [k.replace(/^\/src\//, ''), v] as const).filter(([k]) => !VENDORED.has(k)));

/**
 * Custom properties a component defines for itself, each with why. Anything
 * else a module CSS file declares or reads must be a token or a theme role.
 */
const LOCAL_PROPERTIES: Record<string, string> = {
  '--value': "a meter's share of its whole, set inline by the specimen's Meter as data",
  '--lane': "an actor's lane colour (one of --lane-1 … --lane-8), set inline by ActorName per actor for its leading dot",
  '--figure-xl': "the xl Figure's size, stepped down by the container that holds it when it has not the room (the Overview's cost metric); tokens.css gives it --text-3xl",
  '--figure-xl-leading': "the xl Figure's line height, stepped with --figure-xl; tokens.css gives it --leading-3xl",
  '--plate-src': "the page's plate, the file's fingerprinted URL (figure/plates.ts), set inline by Cyanotype as data and read as its mask",
  '--tip-x': "a tooltip's left edge in px, measured from its trigger at open and set inline by Tooltip as data",
  '--tip-y': "a tooltip's top edge in px, measured from its trigger at open (above it, or below where there is no room)",
  '--art-size': "the engraving's drawn size in px, measured from its box so its radius reaches past the far corner, set inline by RingsGround",
  '--art-left': "the engraving's left offset in px, putting the round's centre at its box's left edge, set inline by RingsGround",
  '--art-top': "the engraving's top offset in px, putting the round's centre at its box's bottom edge, set inline by RingsGround",
  '--card-x': "a graph's hover card's left edge in px, at the pointer within its canvas, set inline by TopologyGraph as data",
  '--card-y': "a graph's hover card's top edge in px, at the pointer within its canvas (the card opens above it in the canvas's lower half)",
  '--rail-width': "the shell's rail width in px, the operator's own (dragged by the Rail's grip, remembered by useShellState), set inline by Shell and read by the Rail; --width-rail when unset",
};

/**
 * Custom properties a module declares for a vendored engine to read (the
 * engine's own stylesheet reads them; no module of ours does), each with why
 * and the one module that may declare it. The value must still be a kit role
 * or a bare number, which the rules above check like any other line.
 */
const ENGINE_PROPERTIES: Record<string, { module: string; why: string }> = {
  '--hl-plate': { module: 'design/figure/Stand.module.css', why: "the Hairline kernel's plate fill, set to the kit's paper so the drawing sits on the page" },
  '--hl-edge': { module: 'design/figure/Stand.module.css', why: "the Hairline kernel's silhouette stroke, set to the kit's soft ink, so the forest is a hairline beside the text" },
  '--hl-mid': { module: 'design/figure/Stand.module.css', why: "the Hairline kernel's plain stroke (a trunk's sides), set to the kit's muted ink, a step under the silhouettes" },
  '--hl-lo': { module: 'design/figure/Stand.module.css', why: "the Hairline kernel's dim stroke (creases, a stump's rings), set to the kit's strong rule" },
  '--hl-hi': { module: 'design/figure/Stand.module.css', why: "the Hairline kernel's one bright stroke (a held call's tag), set to the kit's accent ink" },
  '--hairline-stroke': { module: 'design/figure/Stand.module.css', why: "the Hairline kernel's stroke width, a unitless multiple of its hairline" },
};

/** Files that may pass an inline style, each with why. Only a custom property that carries data is allowed. */
const INLINE_STYLE_ALLOWED: Record<string, string> = {
  'design/values/ActorName.tsx': "an actor's lane (--lane, one of --lane-1 … --lane-8) is data, passed as a custom property for its leading dot",
  'design/Cyanotype.tsx': "the plate's file (--plate-src) is the page's own, a URL the build fingerprints, so it is data passed as a custom property",
  'design/RingsGround.tsx': "the engraving's size and offset are measured from its box (a ResizeObserver), so they are data passed as custom properties",
  'design/Tooltip.tsx': "a tooltip's place (--tip-x, --tip-y) is measured from its trigger when it opens, so it is data passed as custom properties",
  'design/graph/TopologyGraph.tsx': "the hover card's place (--card-x, --card-y) is the pointer's within the canvas, so it is data passed as custom properties",
  'design/shell/Shell.tsx':"the rail's width (--rail-width) is the operator's own, dragged and remembered, so it is data passed as a custom property",
  'design/story/specimens/Terminal.tsx':"the Terminal specimen's spend bar share (--value) is data, passed as a custom property",
};

const isTest = (p: string) => p.includes('/__tests__/');
const moduleCss = Object.keys(files).filter((p) => p.endsWith('.module.css'));
const scripts = Object.keys(files).filter((p) => /\.tsx?$/.test(p) && !isTest(p));
const THEME = 'design/theme.css';

/** Blanks out comments, keeping their newlines so line numbers still hold. */
const stripComments = (css: string) => css.replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, ' '));
const lineAt = (src: string, index: number) => src.slice(0, index).split('\n').length;

const HEX = /#[0-9a-fA-F]{3,8}\b/;
const COLOUR_FN = /\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(/i;
/** A JSX style attribute (not data-style=). */
const INLINE_STYLE = /(?<![\w-])style=[{"]/;
const LENGTH = /(?<![\w-])-?\d*\.?\d+(?:px|rem|em)\b/;

/** Every custom property a block of CSS declares. */
const declared = (css: string) => new Set(Array.from(stripComments(css).matchAll(/(?:^|[;{\s])(--[\w-]+)\s*:/g), (m) => m[1]!));

/** The theme's two blocks as text: the day block (:root, and every [data-scheme] root) and the night block ([data-scheme="dark"]). */
function themeBlockSources(css: string): { day: string; night: string } {
  const src = stripComments(css);
  const day = /:root\s*,\s*\[data-scheme\]\s*\{([^}]*)\}/.exec(src);
  const night = /\[data-scheme="dark"\]\s*\{([^}]*)\}/.exec(src);
  return { day: day?.[1] ?? '', night: night?.[1] ?? '' };
}
/** The theme's blocks: every custom property the day block and the night block declare. */
function themeBlocks(css: string): { day: Set<string>; night: Set<string> } {
  const b = themeBlockSources(css);
  return { day: declared(b.day), night: declared(b.night) };
}
/**
 * The colour roles of a block: those whose value is a colour. A role that names
 * another (--panel-edge: var(--rule)) is not one: the day block applies on every
 * [data-scheme] root, so it resolves against the night's colours there and the
 * night block need not repeat it.
 */
function colourRoles(block: string): Set<string> {
  return new Set(Array.from(block.matchAll(/(--[\w-]+)\s*:\s*oklch\(/g), (m) => m[1]!));
}

describe('the design sources are readable', () => {
  it('finds the tokens, the one theme, the atoms and the story page', () => {
    expect(Object.keys(files)).toContain('design/tokens.css');
    expect(Object.keys(files).filter((p) => /theme/.test(p) && p.endsWith('.css'))).toEqual([THEME]);
    expect(Object.keys(files)).toContain('design/Button.module.css');
    expect(Object.keys(files)).toContain('design/story/KitPage.tsx');
  });
});

describe('module CSS writes no values of its own', () => {
  it('no hex colour, colour function or px/rem/em length in a *.module.css', () => {
    const offenders: string[] = [];
    for (const p of moduleCss) {
      stripComments(files[p]!).split('\n').forEach((line, i) => {
        const t = line.trim();
        if (t.startsWith('@media') || t.startsWith('@container')) return;
        if (HEX.test(line)) offenders.push(`${p}:${i + 1}: a hex colour; use a colour role (${t})`);
        if (COLOUR_FN.test(line)) offenders.push(`${p}:${i + 1}: a colour function; use a colour role (${t})`);
        if (LENGTH.test(line)) offenders.push(`${p}:${i + 1}: a px/rem/em length; use a token from tokens.css (${t})`);
      });
    }
    expect(offenders).toEqual([]);
  });

  it('every custom property a module reads or declares is a token, a role the theme defines, or a listed local one', () => {
    const tokens = declared(files['design/tokens.css']!);
    const roles = themeBlocks(files[THEME]!).day;
    const known = (n: string) => tokens.has(n) || roles.has(n) || n in LOCAL_PROPERTIES;
    const offenders: string[] = [];
    for (const p of moduleCss) {
      const src = stripComments(files[p]!);
      for (const m of src.matchAll(/var\(\s*(--[\w-]+)/g)) {
        if (!known(m[1]!)) offenders.push(`${p}:${lineAt(src, m.index!)}: reads ${m[1]}, which no token or theme defines (a typo resolves to nothing)`);
      }
      for (const m of src.matchAll(/(?:^|[;{\s])(--[\w-]+)\s*:/g)) {
        if (m[1]! in LOCAL_PROPERTIES) continue;
        if (ENGINE_PROPERTIES[m[1]!]?.module === p) continue;
        offenders.push(`${p}:${lineAt(src, m.index! + m[0].indexOf('--'))}: declares ${m[1]}; a component defines a property only if it is listed in LOCAL_PROPERTIES (or ENGINE_PROPERTIES, for the module that themes a vendored engine)`);
      }
    }
    expect(offenders).toEqual([]);
  });

  it('each local property has a reason and is still used', () => {
    for (const [name, reason] of Object.entries(LOCAL_PROPERTIES)) {
      expect(reason.trim().length, `${name} needs a reason`).toBeGreaterThan(20);
      expect(moduleCss.some((p) => files[p]!.includes(`var(${name})`)), `${name} is no longer read by any module: drop it from LOCAL_PROPERTIES`).toBe(true);
    }
  });

  it('each engine property has a reason and is still declared by its module', () => {
    for (const [name, { module, why }] of Object.entries(ENGINE_PROPERTIES)) {
      expect(why.trim().length, `${name} needs a reason`).toBeGreaterThan(20);
      expect(files[module], `${module} does not exist`).toBeDefined();
      expect(declared(files[module] ?? '').has(name), `${module} no longer declares ${name}: drop it from ENGINE_PROPERTIES`).toBe(true);
    }
  });

  it('the vendored files are left out of every scan', () => {
    for (const p of VENDORED) expect(files[p], `${p} is vendored and must not be scanned`).toBeUndefined();
  });
});

describe('the theme defines the same roles by day and by night', () => {
  const blocks = themeBlockSources(files[THEME]!);

  it('finds both blocks', () => {
    expect(declared(blocks.day).size, `${THEME}: no day block (:root, [data-scheme]) found`).toBeGreaterThan(0);
    expect(declared(blocks.night).size, `${THEME}: no night block ([data-scheme="dark"]) found`).toBeGreaterThan(0);
  });

  it('the day block and the night block define the same colour roles; the night block may omit a role that is not a colour', () => {
    const tokens = declared(files['design/tokens.css']!);
    const day = themeBlocks(files[THEME]!).day;
    const night = themeBlocks(files[THEME]!).night;
    const dayColours = colourRoles(blocks.day);
    const nightColours = colourRoles(blocks.night);
    const problems: string[] = [];
    for (const n of day) if (tokens.has(n)) problems.push(`${THEME}: the day block re-sets the token ${n}; density is a layout's (layouts.css)`);
    for (const n of dayColours) if (!nightColours.has(n)) problems.push(`${THEME}: the night block lacks the colour role ${n}`);
    for (const n of nightColours) if (!dayColours.has(n)) problems.push(`${THEME}: the night block defines the colour role ${n}, which the day block lacks`);
    for (const n of night) if (!day.has(n)) problems.push(`${THEME}: the night block defines ${n}, which the day block lacks`);
    expect(problems).toEqual([]);
  });

  it('the colour-role scan sees a colour and not a role that names one', () => {
    expect(Array.from(colourRoles('--a: oklch(0.5 0 0); --b: var(--a); --c: var(--space-1); --d: 1px;')).sort()).toEqual(['--a']);
  });
});

describe('one theme, at the root', () => {
  it('nothing under src/design writes or reads data-style', () => {
    const offenders = Object.keys(files).filter((p) => !isTest(p) && files[p]!.includes('data-style')).map((p) => `${p}: names data-style; the theme is on :root and the scheme is data-scheme`);
    expect(offenders).toEqual([]);
  });
});

describe('the kit stands alone', () => {
  /** Every module specifier a script imports, with its line. */
  function imports(src: string): { spec: string; line: number }[] {
    const re = /\bimport\s+(?:type\s+)?(?:[^'";]*?\sfrom\s+)?['"]([^'"]+)['"]|\bexport\s+[^'";]*?\sfrom\s+['"]([^'"]+)['"]|\bimport\(\s*['"]([^'"]+)['"]\s*\)/g;
    return Array.from(src.matchAll(re), (m) => ({ spec: (m[1] ?? m[2] ?? m[3])!, line: lineAt(src, m.index!) }));
  }
  it('nothing under src/design imports Mantine, and only icons.ts imports Tabler', () => {
    const offenders: string[] = [];
    for (const p of scripts) {
      for (const { spec, line } of imports(files[p]!)) {
        if (spec.startsWith('@mantine/')) offenders.push(`${p}:${line}: imports ${spec}; the kit uses no Mantine`);
        if (spec.startsWith('@tabler/') && p !== 'design/icons.ts') offenders.push(`${p}:${line}: imports ${spec}; icons come through design/icons.ts`);
      }
    }
    expect(offenders).toEqual([]);
  });

  it('the import scan sees the forms the kit writes', () => {
    const found = imports("import s from './a.module.css';\nimport type { X } from '../b';\nexport { Y } from './c';\nimport './d.css';\nconst K = lazy(() => import('../e'));").map((i) => i.spec);
    expect(found).toEqual(['./a.module.css', '../b', './c', './d.css', '../e']);
  });
});

describe('scripts carry no values either', () => {
  it('no hex colour or colour function in a .ts/.tsx, and no inline style outside the allow-list', () => {
    const offenders: string[] = [];
    for (const p of scripts) {
      files[p]!.split('\n').forEach((line, i) => {
        if (HEX.test(line)) offenders.push(`${p}:${i + 1}: a hex colour; use a colour role in the module CSS`);
        if (COLOUR_FN.test(line)) offenders.push(`${p}:${i + 1}: a colour function; use a colour role in the module CSS`);
        if (INLINE_STYLE.test(line) && !(p in INLINE_STYLE_ALLOWED)) offenders.push(`${p}:${i + 1}: an inline style; style through the module CSS, or list the file in INLINE_STYLE_ALLOWED if it passes data as a custom property`);
      });
    }
    expect(offenders).toEqual([]);
  });

  it('the inline-style allow-list has a reason per entry and no stale entries', () => {
    for (const [p, reason] of Object.entries(INLINE_STYLE_ALLOWED)) {
      expect(files[p], `${p} does not exist`).toBeDefined();
      expect(reason.trim().length, `${p} needs a reason`).toBeGreaterThan(20);
      expect(INLINE_STYLE.test(files[p]!), `${p} no longer passes an inline style: drop it from INLINE_STYLE_ALLOWED`).toBe(true);
    }
  });

  it('an inline style in an allowed file sets only custom properties', () => {
    const offenders: string[] = [];
    for (const p of Object.keys(INLINE_STYLE_ALLOWED)) {
      const src = files[p] ?? '';
      for (const m of src.matchAll(/\(\{\s*([^}]*)\}\)\s*as CSSProperties|\{\{\s*([^}]*)\}\}/g)) {
        const body = (m[1] ?? m[2] ?? '').trim();
        for (const key of body.split(',').map((e) => e.split(':')[0]!.trim()).filter(Boolean)) {
          if (!/^'--[\w-]+'$/.test(key)) offenders.push(`${p}:${lineAt(src, m.index!)}: an inline style sets ${key}; only a custom property that carries data may be inline`);
        }
      }
    }
    expect(offenders).toEqual([]);
  });
});

describe('atoms cannot be restyled by a caller', () => {
  const atoms = scripts.filter((p) => /^design\/(?:values\/)?[^/]+\.tsx$/.test(p));

  it('finds the atoms and the values', () => {
    expect(atoms).toContain('design/Button.tsx');
    expect(atoms).toContain('design/values/Money.tsx');
  });

  it('no atom declares a className or style prop, and every native attribute set it extends omits both', () => {
    const offenders: string[] = [];
    for (const p of atoms) {
      const src = files[p]!;
      for (const m of src.matchAll(/^\s*(className|style)\??\s*:/gm)) offenders.push(`${p}:${lineAt(src, m.index!)}: declares a ${m[1]} prop; an atom exposes roles, not styling`);
      for (const m of src.matchAll(/\b\w*HTMLAttributes</g)) {
        const before = src.slice(Math.max(0, m.index! - 5), m.index!);
        const tail = src.slice(m.index!, m.index! + 200);
        const omitted = /^\w*HTMLAttributes<[^>]+>\s*,([^>]*)>/.exec(tail)?.[1] ?? '';
        if (before !== 'Omit<' || !omitted.includes("'className'") || !omitted.includes("'style'")) {
          offenders.push(`${p}:${lineAt(src, m.index!)}: extends native attributes without Omit<…, 'className' | 'style'>`);
        }
      }
    }
    expect(offenders).toEqual([]);
  });
});

describe('contrast', () => {
  it('every pair of colour roles clears its floor (scripts/check-contrast.mjs)', () => {
    const node = (globalThis as unknown as { process: { execPath: string } }).process.execPath;
    let out = '';
    let failed = false;
    try {
      out = execFileSync(node, ['scripts/check-contrast.mjs'], { cwd: WEB, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
    } catch (e) {
      failed = true;
      out = String((e as { stdout?: string }).stdout ?? e);
    }
    expect(failed, out).toBe(false);
    expect(out).toContain('every pair clears its floor');
  });
});

describe('the tooltip wraps a long label', () => {
  it('its bubble holds a short label to one line and wraps a long one (a node warning\'s reason) at the prose measure, never nowrap', () => {
    const bubble = /\.bubble\s*\{([^}]*)\}/.exec(files['design/Tooltip.module.css']!)![1]!;
    expect(bubble).toMatch(/white-space:\s*normal/);
    expect(bubble).toMatch(/max-width:/);
    expect(bubble).not.toMatch(/nowrap/);
  });
});
