// Resource modules (docs/2026-10-04-design-resource.md): a resource is a module compiled into the node; a bundle
// declares which ones its app uses (`bundle({ uses })`), grants the actions they add to its roles
// (`participants: { player: { may: ['memory.read'] } }`), and reaches one from an actor's receive or an
// agent's hooks and tools with `ctx.use('<module>').call('<method>', args)`. An agent also gets the
// module's tools and its context text, with nothing to write.

import type { Json, JsonResult } from '../types';

/** A module as a bundle's code reaches it: `ctx.use('counter')`. */
export interface ModuleHandle {
  readonly name: string;
  /**
   * Call one of the module's methods. Every write a method makes is idempotent on the call's id, so a
   * retried step is safe: by default the id of the tool call the handler runs in, else of the recorded
   * call (`ctx.call`) it runs in, else of the turn, with the call's number under it. Give `opts.id` to
   * name it yourself. A module the app does not declare in `bundle({ uses })` is refused.
   */
  call<T extends Json = Json>(method: string, args?: JsonResult, opts?: { id?: string }): Promise<T>;
}

/** A module name (domain.ValidModuleName): a lower-case letter, then up to 31 of a-z, 0-9 and _. */
export const moduleNamePattern = /^[a-z][a-z0-9_]{0,31}$/;

/**
 * An action, an action narrowed to one item, or a module's wildcard (domain.ValidModuleGrant):
 * `memory.read`, `artifacts.write:sheet`, `memory.*`.
 */
export const moduleGrantPattern = /^[a-z][a-z0-9_]{0,31}\.(\*|[a-z][a-z0-9_]{0,31}(:[a-z][a-z0-9_-]{0,31})?)$/;

type HostCall = (op: 'module.call', args: JsonResult) => Promise<Json>;

/**
 * `ctx.use` over a host: `label()` says which recorded call the code runs in now (`<name>#<n>`, or ''),
 * and the calls are numbered under it (in `counts`, which accessors for the same label share), so a retried
 * turn that runs the same code names the same ids.
 */
export function moduleUse(call: HostCall, label: () => string, counts: Map<string, number> = new Map()): (name: string) => ModuleHandle {
  return (name: string): ModuleHandle => {
    if (typeof name !== 'string' || !moduleNamePattern.test(name)) {
      throw new Error(`use(${JSON.stringify(name)}): a module name is a lower-case letter, then up to 31 of a-z, 0-9 or _`);
    }
    return Object.freeze({
      name,
      async call<T extends Json = Json>(method: string, args?: JsonResult, opts?: { id?: string }): Promise<T> {
        if (typeof method !== 'string' || method === '') throw new Error(`use(${JSON.stringify(name)}).call(method): name the method`);
        if (opts?.id !== undefined && (typeof opts.id !== 'string' || opts.id === '')) throw new Error('call(method, args, { id }): id is a non-empty string');
        const l = label();
        const n = (counts.get(l) ?? 0) + 1;
        counts.set(l, n);
        const payload: { [k: string]: JsonResult } = { module: name, method, args: args === undefined ? null : args, label: l, n };
        if (opts?.id !== undefined) payload['id'] = opts.id;
        return (await call('module.call', payload)) as T;
      },
    });
  };
}

/** Check the bundle's `uses`: module names and JSON declarations. Returns them in wire form. */
export function normalizeUses(app: string, uses: Record<string, Json> | undefined): Record<string, Json> | undefined {
  if (uses === undefined) return undefined;
  if (uses === null || typeof uses !== 'object' || Array.isArray(uses)) throw new Error(`bundle ${app}: uses is { <module>: <declaration> }`);
  const out: Record<string, Json> = {};
  for (const [name, decl] of Object.entries(uses)) {
    if (!moduleNamePattern.test(name)) throw new Error(`bundle ${app}: uses: ${JSON.stringify(name)} is not a module name (a lower-case letter, then up to 31 of a-z, 0-9 or _)`);
    const wire = JSON.stringify(decl === undefined ? null : decl);
    if (wire === undefined) throw new Error(`bundle ${app}: uses.${name} is not JSON`);
    out[name] = JSON.parse(wire) as Json;
  }
  return Object.keys(out).length ? out : undefined;
}
