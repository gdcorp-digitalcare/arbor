/*
 * The head's accent: one cyanotype plate per routed page (docs/2026-11-07-design-console-pages.md
 * §2, owner review 2026-11-10). The plates are Anna Atkins's (1840s; with Anne
 * Dixon for the ferns and flowering plants), public domain; where each came
 * from is assets/cyanotypes/SOURCES.md. A plate is a page's landmark, so no two
 * pages share one; swap a page's plate by its name (the contact sheet names
 * them all). A plate is decorative: never a link, never the only carrier of
 * meaning.
 *
 * The images are imported through Vite (fingerprinted with the build), named
 * by their species slug.
 */

const files = import.meta.glob('../assets/cyanotypes/*.webp', { eager: true, import: 'default' }) as Record<string, string>;

/** Every plate on disk, by its species slug. */
export const PLATE_FILES: Readonly<Record<string, string>> = Object.fromEntries(
  Object.entries(files).map(([path, url]) => [path.replace(/^.*\/([^/]+)\.webp$/, '$1'), url]),
);

/**
 * The page → its plate. The key is the page as the console routes it: the
 * level, the page, a child page after a dot. Where a plate's shape offers a
 * reading it is used (the branching Chordaria on Topology, a chain of bladders
 * on the Ledger, a single blade for one actor, seed heads on Spend); elsewhere
 * a plate is simply distinct.
 */
export const PLATES = {
  'env.overview': 'dictyota-dichotoma',
  'env.apps': 'padina-pavonia',
  'env.spend': 'carex',
  'env.nodes': 'chondrus-crispus',
  'env.settings': 'new-zealand-ferns',

  'app.sessions': 'gigartina-confervoides',
  'app.deployments': 'himanthalia-lorea',
  'app.revisions': 'fucus-vesiculosus',
  'app.revision': 'fucus-ceranoides',
  'app.releases': 'fucus-serratus',
  'app.release': 'fucus-nodosus',
  'app.spend': 'griffithsia-setacea',
  'app.settings': 'asplenium-braziliense',

  'app.quality': 'halymenia-furcellata',
  'app.quality.evals': 'chylocladia-clavellosa',
  'app.quality.eval': 'chylocladia-kaliformis',
  'app.quality.monitors': 'mesogloia-purpurea',
  'app.quality.monitor': 'polyides-rotundus',
  'app.quality.experiments': 'delesseria-sinuosa',
  'app.quality.experiment': 'delesseria-sanguinea',
  'app.quality.candidates': 'rhodomenia-palmata',
  'app.quality.cases': 'polysiphonia-fastigiata',
  'app.quality.benchmarks': 'ptilota-plumosa',
  'app.quality.benchmark': 'ptilota-sericea',
  'app.quality.probes': 'furcellaria-fastigiata',

  'session.overview': 'lygodium-volubile',
  'session.topology': 'chordaria-flagelliformis',
  'session.activity': 'alaria-esculenta',
  'session.actor': 'punctaria-plantaginea',
  'session.ledger': 'cystoseira-fibrosa',
  'session.turn': 'sargassum-plumosum',
  'session.step': 'chondrus-mamillosus',
  'session.chat': 'halymenia-ligulata',
  'session.quality': 'halyseris-polypodioides',
  'session.diagnostics': 'fucus-mackaii',
} as const;

/** A routed page, as PLATES names it. */
export type PageKey = keyof typeof PLATES;

/** A page's plate: its slug and its image's URL. */
export function plateOf(page: PageKey): { name: string; src: string } {
  const name = PLATES[page];
  return { name, src: PLATE_FILES[name] ?? '' };
}
