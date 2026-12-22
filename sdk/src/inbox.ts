// The inbox control (docs/model.md §2.2 "The inbox control"): an actor
// refuses the user messages of some of the app's roles while it stays
// open. The verbs and the getter are the same on an agent's ctx and an
// actor's; each is a host effect committed with the step (script/inbox.go).

import type { InboxInfo, Json, RefuseOptions } from './types';

type Effect = (kind: 'inbox', payload: Json) => Json;

function rolesWire(roles: readonly string[] | undefined, what: string): Json {
  if (roles === undefined || roles === null) return null;
  if (!Array.isArray(roles) || roles.some((r) => typeof r !== 'string' || r === '')) {
    throw new Error(`${what}(roles): roles is a list of the app's roles, or nothing for every one`);
  }
  return [...roles];
}

function frozen(v: Json): InboxInfo {
  const info = v as unknown as { refuse?: string[] };
  return Object.freeze({ ...(v as object), refuse: Object.freeze([...(info.refuse ?? [])]) }) as InboxInfo;
}

/** The verbs and the getter over a ctx's host effect. */
export function inboxOf(effect: Effect): {
  refuse(roles?: readonly string[], opts?: RefuseOptions): InboxInfo;
  accept(roles?: readonly string[]): InboxInfo;
  read(): InboxInfo;
} {
  return {
    refuse(roles, opts) {
      const payload: { [k: string]: Json } = { op: 'refuse', roles: rolesWire(roles, 'refuse') };
      if (opts !== undefined) {
        if (opts === null || typeof opts !== 'object' || Array.isArray(opts)) throw new Error('refuse(roles, opts): opts is { reason?, message? }');
        for (const k of Object.keys(opts)) {
          if (k !== 'reason' && k !== 'message') throw new Error(`refuse(roles, opts): unknown option ${JSON.stringify(k)} (reason, message)`);
        }
        if (opts.reason !== undefined) {
          if (typeof opts.reason !== 'string') throw new Error('refuse(roles, { reason }): reason is a string');
          payload['reason'] = opts.reason;
        }
        if (opts.message !== undefined) {
          if (typeof opts.message !== 'string') throw new Error('refuse(roles, { message }): message is a string');
          payload['message'] = opts.message;
        }
      }
      return frozen(effect('inbox', payload));
    },
    accept(roles) {
      return frozen(effect('inbox', { op: 'accept', roles: rolesWire(roles, 'accept') }));
    },
    read() {
      return frozen(effect('inbox', { op: 'get' }));
    },
  };
}
