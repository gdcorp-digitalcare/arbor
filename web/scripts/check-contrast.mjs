#!/usr/bin/env node
/**
 * Reads the theme (src/design/theme.css), its day block (:root, [data-scheme])
 * and its night block ([data-scheme="dark"]), and checks every pair of colour
 * roles a component may put together against a contrast floor (WCAG 2 relative
 * luminance), for day and for night. A muted ink that cannot be read on the
 * soft paper fails here, before anyone has to see it. A role that names
 * another (--live-ink: var(--ink)) is checked as the role it names.
 *
 *   node scripts/check-contrast.mjs          prints the failures, exits 1 on any
 *   node scripts/check-contrast.mjs --all    prints every pair
 *
 * Also fails a colour outside sRGB: a role must look the same on every screen.
 */
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const file = fileURLToPath(new URL('../src/design/theme.css', import.meta.url));
const all = process.argv.includes('--all');

/** [text, ground, floor]. 4.5 is text; 3 is a mark or a control's edge. */
const PAIRS = [
  ['ink', 'paper', 10], ['ink', 'paper-soft', 9], ['ink', 'paper-deep', 8], ['ink', 'paper-float', 10],
  ['ink-soft', 'paper', 6], ['ink-soft', 'paper-soft', 5.5], ['ink-soft', 'paper-deep', 4.5], ['ink-soft', 'paper-float', 6],
  ['ink-soft', 'rule', 4.5],
  ['ink-mute', 'paper', 4.5], ['ink-mute', 'paper-soft', 4.5], ['ink-mute', 'paper-float', 4.5],
  ['accent-ink', 'paper', 4.5], ['accent-ink', 'paper-soft', 4.5], ['accent-ink', 'accent-soft', 4.5],
  ['on-accent', 'accent', 4.5], ['on-accent', 'accent-hover', 4.5],
  ['accent', 'paper', 3],
  ['ok-ink', 'paper', 4.5], ['ok-ink', 'paper-soft', 4.5], ['ok-ink', 'ok-soft', 4.5],
  ['warn-ink', 'paper', 4.5], ['warn-ink', 'paper-soft', 4.5], ['warn-ink', 'warn-soft', 4.5],
  ['bad-ink', 'paper', 4.5], ['bad-ink', 'paper-soft', 4.5], ['bad-ink', 'bad-soft', 4.5],
  ['live-ink', 'paper', 4.5], ['live-ink', 'paper-soft', 4.5], ['live-ink', 'live-soft', 4.5],
  ['rule-strong', 'paper', 2.4],
  ...[1, 2, 3, 4, 5, 6, 7, 8].map((n) => [`lane-${n}`, 'paper', 3]),
];

/** oklch -> linear sRGB (Björn Ottosson's OKLab matrices). */
function linear(l, c, h) {
  const a = c * Math.cos((h * Math.PI) / 180);
  const b = c * Math.sin((h * Math.PI) / 180);
  const l_ = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m_ = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s_ = (l - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return [
    4.0767416621 * l_ - 3.3077115913 * m_ + 0.2309699292 * s_,
    -1.2684380046 * l_ + 2.6097574011 * m_ - 0.3413193965 * s_,
    -0.0041960863 * l_ - 0.7034186147 * m_ + 1.707614701 * s_,
  ];
}
const luminance = ([r, g, b]) => 0.2126 * clamp(r) + 0.7152 * clamp(g) + 0.0722 * clamp(b);
const clamp = (x) => Math.min(1, Math.max(0, x));
const contrast = (x, y) => {
  const [hi, lo] = [luminance(x), luminance(y)].sort((p, q) => q - p);
  return (hi + 0.05) / (lo + 0.05);
};
const inGamut = (rgb) => rgb.every((x) => x > -0.002 && x < 1.002);

/** The theme's colour roles: { day: {...}, night: {...} }; night inherits day, and a var() names a role of the same block. */
function read() {
  const css = readFileSync(file, 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
  const block = (re) => re.exec(css)?.[1] ?? '';
  const parse = (src, base) => {
    const roles = { ...base };
    for (const d of src.matchAll(/--([a-z0-9-]+):\s*oklch\(\s*([\d.]+)\s+([\d.]+)\s+([\d.]+)\s*\)\s*;/g)) roles[d[1]] = linear(+d[2], +d[3], +d[4]);
    for (const d of src.matchAll(/--([a-z0-9-]+):\s*var\(\s*--([a-z0-9-]+)\s*\)\s*;/g)) if (roles[d[2]]) roles[d[1]] = roles[d[2]];
    return roles;
  };
  const day = parse(block(/:root\s*,\s*\[data-scheme\]\s*\{([^}]*)\}/), {});
  const nightSrc = block(/\[data-scheme="dark"\]\s*\{([^}]*)\}/);
  // The day block applies to a night root too, so its var() roles resolve against the night's colours.
  const dayRefs = block(/:root\s*,\s*\[data-scheme\]\s*\{([^}]*)\}/).split('\n').filter((l) => /var\(/.test(l)).join('\n');
  const night = parse(dayRefs + '\n' + nightSrc, parse(nightSrc, day));
  if (!Object.keys(day).length || !nightSrc) { console.log('FAIL theme.css: no day block (:root, [data-scheme]) or night block ([data-scheme="dark"])'); process.exit(1); }
  return { day, night };
}

let failed = 0;
{
  for (const [name, roles] of Object.entries(read())) {
    for (const [role, rgb] of Object.entries(roles)) {
      if (!inGamut(rgb)) { failed++; console.log(`FAIL ${name}: --${role} is outside sRGB`); }
    }
    for (const [text, ground, floor] of PAIRS) {
      if (!roles[text] || !roles[ground]) { failed++; console.log(`FAIL ${name}: --${text} or --${ground} is not defined`); continue; }
      const ratio = contrast(roles[text], roles[ground]);
      const ok = ratio >= floor;
      if (!ok) failed++;
      if (!ok || all) console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}: ${text} on ${ground} is ${ratio.toFixed(2)}, floor ${floor}`);
    }
  }
}
if (failed) { console.log(`${failed} failed`); process.exit(1); }
console.log('every pair clears its floor');
