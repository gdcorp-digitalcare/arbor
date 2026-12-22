// A message's, a call's or a result's content in short, for the Ledger's
// sentences: the words a reader recognises first (a message's text, a
// command, a file's path, a shell's exit and the first line of its output),
// at most PREVIEW characters on one line. Pure, so the mock and the tests
// write the same words. The node serves its own previews since K1 (S7,
// `usecase.PayloadPreview`: a text, else compact JSON); the API source reads
// a JSON one through these for its telling value (api/ledger.ts `said`).

/** The longest preview, in characters (the ask's ~160). */
export const PREVIEW = 160;

/** Whitespace folded to single spaces, cut at `max` with an ellipsis. */
export function clip(text: string, max: number = PREVIEW): string {
  const t = text.replace(/\s+/g, ' ').trim();
  return t.length <= max ? t : `${t.slice(0, max - 1).trimEnd()}…`;
}

const isObj = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === 'object' && !Array.isArray(v);
const str = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' ? v : undefined);

/** A JSON text read as its value; any other text is itself. */
function parsed(v: unknown): unknown {
  if (typeof v !== 'string') return v;
  const t = v.trim();
  if (!(t.startsWith('{') || t.startsWith('['))) return v;
  try { return JSON.parse(t) as unknown; } catch { return v; }
}

/** The keys that say what a payload is, in the order a reader wants them. */
const TELLING = ['text', 'message', 'summary', 'reason', 'error', 'output', 'tail', 'command', 'query', 'path', 'note', 'request', 'status', 'event'];

/** The keys that are plumbing, never shown: a call's address, an actor's id. */
const PLUMBING = new Set(['call', 'call_id', 'callId', 'agent', 'agent_id', 'workspace', 'subtype', 'kind', 'interim', 'from', 'from_urn', 'correlation', 'hash', 'sha256', 'before', 'after', 'cwd', 'sandbox', 'chars', 'schema_hash', 'child', 'template', 'child_id']);

/** A patch's first header line, `Update File: slug/slug.go` (Codex's grammar), or its first line. */
function patchLine(p: string): string {
  const head = p.split('\n').find((l) => /^\*\*\* (Update|Add|Delete) File: /.test(l));
  return head ? head.replace(/^\*\*\* /, '') : p.split('\n')[0] ?? p;
}

/**
 * A payload in short: a string as itself; a call's answer as its result; a
 * shell's result as `exit 1: --- FAIL: TestMake…`; else its most telling key
 * (text, message, command, path, output…); else up to three of its plain
 * values as `key: value`. Undefined when it says nothing (an empty object).
 */
export function previewOf(payload: unknown, max: number = PREVIEW): string | undefined {
  const v = parsed(payload);
  if (v === null || v === undefined) return undefined;
  if (typeof v === 'string') return str(v) ? clip(v, max) : undefined;
  if (typeof v === 'number' || typeof v === 'boolean') return String(v);
  if (Array.isArray(v)) return v.length === 0 ? undefined : clip(v.map((x) => previewOf(x, 40) ?? '').filter(Boolean).join(', '), max);
  if (!isObj(v)) return undefined;
  if (v['subtype'] === 'call_answer') return previewOf(v['result'] ?? v['error'], max);
  if (isObj(v['result']) || typeof v['result'] === 'string') return previewOf(v['result'], max);
  const exit = typeof v['exit'] === 'number' ? `exit ${v['exit']}` : undefined;
  if (str(v['patch'])) return clip(patchLine(v['patch'] as string), max);
  for (const k of TELLING) {
    const t = str(v[k]);
    if (t) return clip(exit && k !== 'command' ? `${exit}: ${t}` : t, max);
  }
  if (exit) return exit;
  const prim = (x: unknown) => typeof x === 'string' || typeof x === 'number' || typeof x === 'boolean';
  const plain = Object.entries(v)
    .filter(([k, x]) => !PLUMBING.has(k) && (prim(x) || (Array.isArray(x) && x.length > 0 && x.every(prim))))
    .map(([k, x]): [string, unknown] => [k, Array.isArray(x) ? x.join(', ') : x]);
  if (plain.length === 0) {
    const nested = Object.entries(v).find(([k, x]) => !PLUMBING.has(k) && isObj(x));
    return nested ? previewOf(nested[1], max) : undefined;
  }
  return clip(plain.slice(0, 3).map(([k, x]) => `${k}: ${String(x)}`).join(', '), max);
}

/**
 * A call's arguments in short: its one telling value alone (`go test ./...`,
 * `slug/slug.go`, `Update File: slug/slug.go`), else `key: value` pairs, the
 * plumbing (the workspace, the call's address) left out.
 */
export function argsPreviewOf(args: unknown, max: number = 80): string | undefined {
  const v = parsed(args);
  if (!isObj(v)) return previewOf(v, max);
  if (str(v['patch'])) return clip(patchLine(v['patch'] as string), max);
  const kept = Object.entries(v).filter(([k]) => !PLUMBING.has(k));
  if (kept.length === 0) return undefined;
  if (kept.length === 1 && typeof kept[0]![1] === 'string') return clip(kept[0]![1] as string, max);
  for (const k of ['command', 'path', 'query', 'text', 'message']) if (str(v[k])) return clip(v[k] as string, max);
  return clip(kept.map(([k, x]) => `${k}: ${typeof x === 'string' ? x : JSON.stringify(x)}`).join(', '), max);
}
