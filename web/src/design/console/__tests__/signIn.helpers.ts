// A node answered at fetch, for the sign-in and invite tests: each request's
// path (in segments: a quoted participant path in web/src is ui/ui_test.go's
// to refuse, tests included), method, Authorization header and body are kept,
// and the handler answers. Console output is captured so a test can prove the
// token never reaches it.
import { vi } from 'vitest';

export interface Seen { segments: string[]; url: string; method: string; authorization: string | null; body: unknown }

export type Handler = (req: Seen) => { status: number; body: unknown };

/** The node's envelope for a refusal. */
export const refusal = (status: number, code: string, reason: string) => ({ status, body: { code, reason, details: [], retryable: false } });

export function stubNode(handler: Handler): Seen[] {
  const seen: Seen[] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input instanceof Request ? input.url : input);
    const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
    const raw = init?.body;
    const req: Seen = {
      url,
      segments: new URL(url, 'http://node').pathname.split('/'),
      method: (init?.method ?? 'GET').toUpperCase(),
      authorization: headers.get('authorization'),
      body: typeof raw === 'string' && raw ? JSON.parse(raw) : undefined,
    };
    seen.push(req);
    const { status, body } = handler(req);
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  }));
  return seen;
}

/** The path a request names is this one, by its segments (`['v1', 'me']`). */
export const isPath = (req: Seen, ...segments: string[]) => req.segments.join('/') === ['', ...segments].join('/');

/** Everything written to the console while the test ran, as text. */
export function captureConsole(): () => string {
  const lines: string[] = [];
  for (const level of ['log', 'info', 'warn', 'error', 'debug'] as const) {
    vi.spyOn(console, level).mockImplementation((...args: unknown[]) => { lines.push(args.map((a) => (typeof a === 'string' ? a : safeJson(a))).join(' ')); });
  }
  return () => lines.join('\n');
}

function safeJson(v: unknown): string {
  try { return JSON.stringify(v) ?? String(v); } catch { return String(v); }
}
