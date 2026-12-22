// A stand-in for the node's arbor:prompt (script/prompt.go) in vitest: the
// same contract over a pinned snapshot the test sets. The sandbox's own
// behavior is tested on the Go side (script/prompt_test.go).

interface Pin {
  version: number;
  source: string;
  text: string;
  declared?: string;
  override?: string;
}

let pinned: Record<string, Pin> = {};

/** Set the session's pinned prompts (session.params.prompts, keyed "<source>:<id>"). */
export function setPinned(p: Record<string, Pin>): void {
  pinned = p;
}

/** By declared id (the override's pin first); with a source, by "<source>:<id>" then the override. */
export function loadPrompt(id: string, opts?: { source?: string; ref?: string }): string {
  const declaredAs = (k: string, p: Pin) => p.declared ?? k.slice(k.indexOf(':') + 1);
  const override = Object.entries(pinned).find(([k, p]) => p.override && declaredAs(k, p) === id)?.[1];
  if (!opts?.source) {
    if (override) return override.text;
    const hits = Object.entries(pinned).filter(([k, p]) => declaredAs(k, p) === id);
    if (hits.length > 1) throw new Error(`prompt "${id}" is pinned from more than one source; say which: loadPrompt('${id}', { source: 'file' })`);
    if (!hits.length) throw new Error(`prompt "${id}" is not pinned for this session: declare it with .prompts('${id}')`);
    return hits[0]![1].text;
  }
  const key = `${opts.source}:${id}`;
  const pin = pinned[key] ?? override;
  if (!pin) throw new Error(`prompt ${key} is not pinned for this session: declare it with .prompts('${key}')`);
  return pin.text;
}
