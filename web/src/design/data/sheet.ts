// An app's capability sheet (usecase.SheetMarkdown, `arbor release sheet`), read
// back into its parts so the app's Overview can lay it out (its README, requirements, actors and the rest):
// the README's prose in the main column, the actors and the people beside it,
// the rest under it. The node serves the sheet only as Markdown (view/overview's
// `sheet.markdown`), in the generator's fixed shape:
//
//   # Capability sheet: <app>
//   Code release <v>; configuration of revision rN.
//   ## <section title>            About, Actors, People, A session, Prompts, Needs, Configuration
//   <the section's prose>          About's is the app's README, its headings two levels down
//   - [x] **<label>**: <text>      a row (the box only on a check), at the section's end
//     - <cell>: <value>            a row's cells, under it
//
// Only the trailing run of rows is read as rows, so a README's own lists stay
// prose. A sheet in another shape (no `## About`) is all prose: what comes
// before its first `##` is the About. Pure: no React, no fetch.

/** One row of a sheet's section: its label, its text, whether what it names is met (a check), its cells in order. */
export interface SheetRow {
  label: string;
  text: string;
  /** A check's: met or not; none: the row is no check. */
  ok?: boolean;
  cells: { key: string; value: string }[];
}

/** One section: its title as the sheet writes it, its prose (Markdown), its rows. */
export interface SheetSection {
  title: string;
  prose: string;
  rows: SheetRow[];
}

export interface SheetParts {
  /** The sheet's first line under its title (`Code release 0.1.0-dev.1; configuration of revision r2.`); none: not written. */
  line?: string;
  sections: SheetSection[];
}

const ROW = /^- (?:\[([ xX])\] )?\*\*(.+?)\*\*(?:: (.*))?$/;
const CELL = /^ {2}- ([^:]+): (.*)$/;
const FENCE = /^\s*(```|~~~)/;

/** The sheet's parts: its line, then each `##` section with its prose and its trailing rows. */
export function sheetPartsOf(markdown: string): SheetParts {
  const lines = markdown.replace(/\r\n?/g, '\n').split('\n');
  const raw: { title: string; lines: string[] }[] = [];
  let lead: string[] = [];
  let fenced = false;
  for (const l of lines) {
    if (FENCE.test(l)) fenced = !fenced;
    if (!fenced && /^## /.test(l)) { raw.push({ title: l.slice(3).trim(), lines: [] }); continue; }
    if (raw.length === 0) lead.push(l);
    else raw[raw.length - 1]!.lines.push(l);
  }
  // the lead: the `# Capability sheet` title, then its one line; anything more is prose (a sheet with no About)
  lead = lead.filter((l, i) => !(i === lead.findIndex((x) => x.trim() !== '') && /^# /.test(l)));
  const leadText = lead.join('\n').trim();
  const generated = raw.some((r) => r.title === 'About');
  const sections = raw.map((r) => sectionOf(r.title, r.lines));
  if (!generated) {
    return { sections: leadText ? [{ title: 'About', prose: leadText, rows: [] }, ...sections] : sections };
  }
  return { ...(leadText ? { line: leadText } : {}), sections };
}

function sectionOf(title: string, lines: string[]): SheetSection {
  // the trailing run of rows and cells (blank lines between them allowed), read back from the end
  let start = lines.length;
  for (let i = lines.length - 1; i >= 0; i--) {
    const l = lines[i]!;
    if (l.trim() === '' || CELL.test(l)) continue;
    if (ROW.test(l)) { start = i; continue; }
    break;
  }
  // a run that starts on a cell is no run of rows
  while (start < lines.length && !ROW.test(lines[start]!)) start++;
  const rows: SheetRow[] = [];
  for (const l of lines.slice(start)) {
    const r = ROW.exec(l);
    if (r) {
      rows.push({ label: r[2]!, text: r[3] ?? '', ...(r[1] !== undefined ? { ok: r[1] !== ' ' } : {}), cells: [] });
      continue;
    }
    const c = CELL.exec(l);
    if (c && rows.length > 0) rows[rows.length - 1]!.cells.push({ key: c[1]!.trim(), value: c[2]!.trim() });
  }
  return { title, prose: lines.slice(0, start).join('\n').trim(), rows };
}

/** A section by the sheet's title. */
export const sectionOfSheet = (parts: SheetParts, title: string) => parts.sections.find((x) => x.title === title);

