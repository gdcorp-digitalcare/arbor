// ToolError: a tool's failure the platform reads (docs/2026-10-04-design-agent.md "Retry on a tool"). Thrown
// from a tool handler, its code, reason and retryable are the call's error: a tool that declares a
// `retry` runs again only when the error says the same call may succeed later. Any other thrown
// error is not retryable.

/** The property the host recognizes a ToolError by (script.toolErrorMark). */
const toolErrorMark = '__arborToolError';

export class ToolError extends Error {
  /** The error's code, dot-separated lower snake case (default `tool.failed`). */
  readonly code: string;
  /** What went wrong, in plain language: the model reads it. */
  readonly reason: string;
  /** Whether the same call may succeed later: a declared retry tries again only then. */
  readonly retryable: boolean;

  constructor(reason: string, opts: { code?: string; retryable?: boolean } = {}) {
    super(reason);
    this.name = 'ToolError';
    this.reason = reason;
    this.code = opts.code ?? 'tool.failed';
    this.retryable = opts.retryable === true;
    Object.defineProperty(this, toolErrorMark, { value: true, enumerable: true });
  }
}
