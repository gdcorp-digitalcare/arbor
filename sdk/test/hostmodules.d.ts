// The host modules the SDK tests import, typed as script/tsgen renders them
// for the editor. Vitest resolves them to fakes (vitest.config.ts).
declare module 'arbor:prompt' {
  export type PromptSource = 'store' | 'file';
  export function loadPrompt(id: string, opts?: { source?: PromptSource; ref?: string }): string;
}
