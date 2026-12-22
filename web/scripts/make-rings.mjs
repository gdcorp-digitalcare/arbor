// A tree's cross-section as a ground texture: concentric rings, each a slightly
// irregular closed curve, growing from a centre off the page's corner so the
// rings sweep across the ground as arcs. Deterministic. The wobble is the kit's
// (src/design/values/grain.ts, the same one a Ring draws), so the two never drift.
import { writeFileSync } from 'node:fs';
import { AMPLITUDES, wobble } from '../src/design/values/grain.ts';
let seed = 7; const rnd = () => { seed = (seed * 1103515245 + 12345) & 0x7fffffff; return seed / 0x7fffffff; };
const W = 1600, H = 1000, cx = -120, cy = -80;
const N = 64, steps = 180;
// per-ring wobble phases so the irregularity is coherent ring to ring (like real wood)
const phases = Array.from({ length: 5 }, () => rnd() * Math.PI * 2);
const harmonics = { phases, amps: AMPLITUDES };
let paths = '';
let r = 40;
for (let i = 0; i < N; i++) {
  // ring spacing varies like growth years: wide, then narrow runs
  r += 14 + (rnd() < 0.3 ? 10 : 0) + rnd() * 6;
  const w = i % 9 === 0 ? 1.1 : 0.6; // a latewood band every so often
  let d = '';
  for (let s = 0; s <= steps; s++) {
    const t = (s / steps) * Math.PI * 2;
    const k = wobble(harmonics, t, i);
    const x = cx + Math.cos(t) * r * k * 1.08, y = cy + Math.sin(t) * r * k;
    d += (s ? 'L' : 'M') + x.toFixed(1) + ' ' + y.toFixed(1);
  }
  paths += `<path d="${d}Z" stroke-width="${w}"/>`;
}
const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${W}" height="${H}" viewBox="0 0 ${W} ${H}"><g fill="none" stroke="currentColor" stroke-linejoin="round">${paths}</g></svg>`;
writeFileSync('rings.svg', svg);
for (const [name, bg, ink, op] of [['day', 'oklch(0.965 0.004 100)', 'oklch(0.18 0.005 100)', 0.07], ['night', 'oklch(0.21 0.006 250)', 'oklch(0.92 0.005 100)', 0.06]]) {
  writeFileSync(`${name}.html`, `<!doctype html><meta charset="utf-8"><style>
html,body{margin:0;height:100%}
body{background:${bg};color:${ink};font:14px/20px system-ui;position:relative;overflow:hidden}
.tex{position:absolute;inset:0;color:${ink};opacity:${op};pointer-events:none}
.tex svg{width:100%;height:100%}
.panel{position:absolute;left:280px;top:120px;width:720px;height:360px;background:${bg};border:1px solid color-mix(in oklch, ${ink} 18%, ${bg});padding:16px}
.row{border-bottom:1px solid color-mix(in oklch, ${ink} 12%, ${bg});padding:6px 0}
h1{position:absolute;left:40px;top:40px;margin:0;font:600 20px/28px Georgia,serif}
</style><body><div class="tex">${svg}</div><h1>seed-team · Running</h1><div class="panel"><div class="row">front · Running · $0.0012</div><div class="row">moby-dick-length · Done · $0.0007</div><div class="row">war-peace-year · Waiting on approval · $0.0003</div><div class="row">middlemarch-author · Failed · $0.0001</div></div></body>`);
}
