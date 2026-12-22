// The rule is "participant routes go through the client" (web/AGENTS.md,
// "Talking to the node"; docs/2026-10-10-design-application.md §9): everything a
// participant does reaches the node through @arbor/client (infra/client.ts),
// and api.ts is the operator's door alone. ui/ui_test.go checks the routes
// each /v1 literal names; this checks the imports: the files below read only
// what a participant reads (a session's views), so none of them imports
// api.ts, and nothing but infra/client.ts connects a client of its own.
import { describe, expect, it } from 'vitest';

const raw = import.meta.glob('/src/**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true }) as Record<string, string>;
/** web/src-relative path -> source */
const files: Record<string, string> = Object.fromEntries(Object.entries(raw).map(([k, v]) => [k.replace(/^\/src\//, ''), v]));

/** The console's participant calls: a session's overview, its topology, an actor's view, and the session's writes. */
const PARTICIPANT_FILES = [
  'design/data/api/session.ts',
  'design/data/api/topology.ts',
  'design/data/api/actor.ts',
  // a session's writes: post, answer a held call, join (data/sessionWrites.ts)
  'design/data/api/sessionWrites.ts',
];

/** The module specifiers a file imports (static imports and re-exports). */
const importsOf = (src: string): string[] => [...src.matchAll(/(?:^|\n)\s*(?:import|export)\b[^'"]*?from\s+['"]([^'"]+)['"]/g)].map((m) => m[1]!);

describe('participant routes go through the client', () => {
  it('reads the source tree', () => {
    for (const f of PARTICIPANT_FILES) expect(Object.keys(files), f).toContain(f);
    expect(Object.keys(files)).toContain('infra/client.ts');
  });

  it.each(PARTICIPANT_FILES)('%s does not import infra/api', (f) => {
    const api = importsOf(files[f] ?? '').filter((m) => /(^|\/)infra\/api$|^\.\/api$|^\.\.\/api$/.test(m));
    expect(api, `${f} imports ${api.join(', ')}: a participant's call goes through infra/client.ts`).toEqual([]);
  });

  it("infra/client.ts is the only file that connects a client (calls @arbor/client's connect)", () => {
    // a file that takes connect from the package, under its name or another (`connect as c`)
    const connecting = Object.entries(files)
      .filter(([f]) => f !== 'infra/client.rules.test.ts')
      .filter(([, src]) => [...src.matchAll(/import\s*\{([^}]*)\}\s*from\s*['"]@arbor\/client['"]/g)].some((m) => /(^|[\s,])connect\b/.test(m[1]!)))
      .map(([f]) => f);
    expect(connecting).toEqual(['infra/client.ts']);
    expect(files['infra/client.ts']).toMatch(/\bconnect\(/);
  });
});
