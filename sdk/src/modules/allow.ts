import type { Module } from '../types';

/**
 * The module allow-list (docs/model.md §8 "What a module may carry"): what a module attached to an
 * agent may carry, and so what it may stage. The host holds the same list (script/allow.go,
 * pinned by TestTheSDKsAllowListIsTheHosts) and checks it again whenever a bundle loads; this
 * is the check at attach (`.use()`, `.tool()` and every agent method that attaches a module). A
 * module stages effects only through `ctx`, whose effects are a positive list too
 * (runtime.ts `EffectKind`): nothing reaches the journal or the model's items.
 */
export const moduleAllowList = {
  keys: ['name', 'config', 'host', 'tools', 'extend', 'hooks', 'delivers', 'refs'],
  hosts: ['wake', 'wiretap', 'subagents', 'clientEvents', 'labels', 'context', 'supervisor', 'docs', 'artifacts', 'heard', 'run'],
  hooks: ['boot', 'beforeTurn', 'afterTurn', 'turn', 'report', 'terminate', 'onModelFailure'],
  toolKeys: ['name', 'description', 'params', 'output', 'before', 'needsApproval', 'annotations', 'runsOn', 'to', 'timeout', 'retry', 'handler', 'after'],
} as const;

/** Throws naming the module, the kind and the value of the first thing it carries outside the list. */
export function checkModuleAllowList(m: Module<any>, where: string): void {
  const l = moduleAllowList as { [k in keyof typeof moduleAllowList]: readonly string[] };
  const refuse = (kind: string, value: string, allowed: readonly string[]): never => {
    throw new Error(`${where}: module ${JSON.stringify(m.name)} carries ${kind} ${JSON.stringify(value)}, outside the allow-list (${allowed.join(', ')})`);
  };
  for (const k of Object.keys(m)) if (!l.keys.includes(k)) refuse('key', k, l.keys);
  if (m.host !== undefined && !l.hosts.includes(m.host)) refuse('host', String(m.host), l.hosts);
  if (m.extend !== undefined && typeof m.extend !== 'function') refuse('key', 'extend', l.keys);
  if (m.hooks !== undefined) {
    if (!m.hooks || typeof m.hooks !== 'object') refuse('key', 'hooks', l.keys);
    for (const [h, fn] of Object.entries(m.hooks as object)) {
      if (!l.hooks.includes(h) || (fn !== undefined && typeof fn !== 'function')) refuse('hook', h, l.hooks);
    }
  }
  for (const t of m.tools ?? []) {
    if (!t || typeof t !== 'object') refuse('tool key', typeof t, l.toolKeys);
    for (const k of Object.keys(t)) if (!l.toolKeys.includes(k)) refuse('tool key', k, l.toolKeys);
  }
}
