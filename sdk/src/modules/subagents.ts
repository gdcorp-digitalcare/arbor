// `.subagents(...)`: children an agent may spawn. Config only (host module
// "subagents"): the runtime reads the template list off the agent row and
// gives the model its own spawn, send, join and close, with their
// guarantees (each spawn commits with its result, the per-turn cap, the
// duplicate guard, the recipient check, the boot's `from`, the checkup
// wake; docs/model.md §6, reserved platform tools). Hooks get
// `ctx.subagents` (and `ctx.spawn`, always).

import { agentName } from '../agent';
import type { AgentRef, Ctx, Json, Module, SpawnHandle, SpawnOptions } from '../types';

export interface SubagentTemplate {
  /** The child's definition (or its name; then it must be reachable some other way). */
  template: AgentRef | string;
  /** The template spawn (the model's, and `spawnDefault`) uses when none is named. */
  default?: boolean;
  /** Guidance for the model: when to pick this template. The runtime renders it into spawn's description. */
  when?: string;
  /** Look in on children of this template this often while they run (a rolling checkup wake; model.md §7.3a). */
  checkup?: string;
  /** Children of this template join this peer group: siblings in one group may message each other (model.md §7.3b). */
  peers?: string;
  /** The child's spend allowance in micro-dollars (model.md §10.1); the store clamps it to the parent's headroom. */
  capMicros?: number;
  /** The child closes itself right after its first report (model.md §7.3a): a one-shot template that should not linger `running`. Default false. */
  closeOnReport?: boolean;
}

/** What `.subagents()` adds to the hook ctx. */
export interface SubagentsExt {
  subagents: {
    readonly templates: readonly string[];
    /** Spawn the default template (or the only one), optionally with a name and a summary. */
    spawnDefault(args: Json, opts?: SpawnOptions): SpawnHandle;
  };
}

function isTemplate(x: AgentRef | SubagentTemplate): x is SubagentTemplate {
  return 'template' in x;
}

export function subagentsModule(items: (AgentRef | SubagentTemplate)[]): Module<SubagentsExt> {
  if (items.length === 0) throw new Error('subagents(): at least one template is required');
  const templates: SubagentTemplate[] = items.map((x) => (isTemplate(x) ? x : { template: x }));
  const names = templates.map((t) => agentName(t.template));
  if (new Set(names).size !== names.length) throw new Error(`subagents(): a template is listed twice (${names.join(', ')})`);
  const def = templates.find((t) => t.default) ?? (templates.length === 1 ? templates[0] : undefined);
  const defaultName = def ? agentName(def.template) : undefined;
  const refs = templates.map((t) => t.template).filter((t): t is AgentRef => typeof t !== 'string');

  const resolveDefault = (): string => {
    if (!defaultName) throw new Error('subagents: no template named and no default configured');
    return defaultName;
  };

  return {
    name: 'subagents',
    host: 'subagents',
    config: {
      templates: templates.map((t) => ({
        template: agentName(t.template),
        ...(t.default ? { default: true } : {}),
        ...(t.when ? { when: t.when } : {}),
        ...(t.checkup ? { checkup: t.checkup } : {}),
        ...(t.peers ? { peers: t.peers } : {}),
        ...(t.capMicros ? { cap_micros: t.capMicros } : {}),
        ...(t.closeOnReport ? { close_on_report: true } : {}),
      })),
    },
    delivers: ['child_report'],
    refs,
    extend: (ctx: Ctx): SubagentsExt => ({
      subagents: {
        templates: names,
        spawnDefault: (args, opts) => ctx.spawn(resolveDefault(), args, opts),
      },
    }),
  };
}
