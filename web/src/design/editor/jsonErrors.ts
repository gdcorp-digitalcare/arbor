// What is wrong with a JSON document, in one shape whichever editor found it:
// Monaco's markers (its JSON worker: syntax and the schema), or JSON.parse in
// the plain fallback (syntax only). JsonInput reports these through onValidate
// so a form can hold its submit while the document is invalid.

export interface JsonError {
  /** 1-based, as an editor counts */
  line: number;
  column: number;
  message: string;
}

/** The part of a Monaco marker this reads (monaco.editor.IMarker), so the mapping is testable without Monaco. */
export interface MarkerLike {
  severity: number;
  message: string;
  startLineNumber: number;
  startColumn: number;
}

/** Monaco's MarkerSeverity.Error; warnings and hints do not make a document invalid. */
export const MARKER_ERROR = 8;

/** Monaco's markers on the model as errors: errors only, in reading order. */
export function markersToErrors(markers: readonly MarkerLike[]): JsonError[] {
  return markers
    .filter((m) => m.severity >= MARKER_ERROR)
    .map((m) => ({ line: m.startLineNumber, column: m.startColumn, message: m.message }))
    .sort((a, b) => a.line - b.line || a.column - b.column);
}

/** The plain fallback's check: the text parses as JSON, or one error where it stopped. Empty text is not a document. */
export function parseErrors(text: string): JsonError[] {
  if (text.trim() === '') return [{ line: 1, column: 1, message: 'Empty: a JSON value is expected.' }];
  try {
    JSON.parse(text);
    return [];
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e);
    // the engine's own line and column when it gives them (V8: "(line 3 column 7)"; Firefox: "at line 3 column 7"), else its position, else the start
    const lc = /line (\d+) column (\d+)/.exec(message);
    if (lc) return [{ line: Number(lc[1]), column: Number(lc[2]), message }];
    const at = /position (\d+)/.exec(message);
    const pos = at ? Number(at[1]) : 0;
    const before = text.slice(0, pos).split('\n');
    return [{ line: before.length, column: (before.at(-1)?.length ?? 0) + 1, message }];
  }
}

/** One line for a field's error slot: the first error, and how many more. */
export function summarize(errors: readonly JsonError[]): string | undefined {
  if (errors.length === 0) return undefined;
  const [first] = errors;
  const more = errors.length > 1 ? ` (and ${errors.length - 1} more)` : '';
  return `Line ${first!.line}: ${first!.message}${more}`;
}
