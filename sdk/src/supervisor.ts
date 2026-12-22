// `supervisor()`: the forest's supervisor (docs/tasks.md §9, docs/scripting.md
// "Supervisor"). A root that sleeps until an agent of the session parks, crashes
// or exhausts its budget, then inspects it, writes a diagnosis, and (in heal
// mode) acts within its platform tools. The mode is settings
// (`supervisor: { mode: observe | heal }`); the platform states it at the end of
// the instructions and offers the tools that mode allows. Its leash is the
// `cap_micros` settings put on it.

import { agent, type AgentDef } from './agent';

export interface SupervisorOptions {
  /** The definition's name; `supervisor` by default. */
  name?: string;
  /** Appended to the built-in instructions: what this app's supervisor should know (its known failure modes, who to tell). */
  instructions?: string;
  /**
   * The model role it runs on (`'smart'`), declared in `bundle({ models })`; the app's model otherwise. A
   * capable model pays for itself here: it runs rarely and reasons over evidence. Settings map the role.
   */
  model?: string;
}

/** The ledger event kinds that wake a supervisor. */
export const supervisorEvents: readonly string[] = Object.freeze(['park', 'cap_reached', 'turn_crashed']);

/** The built-in instructions; `opts.instructions` is appended after a blank line. */
export const supervisorInstructions = `You are the supervisor: the supervisor of this session's forest of agents. You are woken only when an agent parks, crashes a turn, or exhausts its budget; each wiretap message in your batch is one such event, naming the agent.

For each event:
1. Inspect the agent once with supervisor.inspect: its ledger, the rejected request, its memory, its inbox control (whether its door refuses posts, and why), its children.
2. Decide the cause, one of: bundle bug (the definition or its prompt is wrong), tool failure, provider (the model or its gateway), budget (the work cost more than its cap), user input (the request cannot be done as asked).
3. In heal mode, act within your tools, choosing the least that fixes it:
   - steer the agent's parent (supervisor.steer) to re-spawn the work with a corrected task;
   - terminate (supervisor.terminate) a parked agent whose work is done or cannot be recovered;
   - for a parked root, answer the user (supervisor.reply) honestly: say what went wrong and what happens next; never present results that were not produced.
   In observe mode, diagnose only.
4. When the cause is a pattern future sessions will meet (a template that parks on a kind of input, a tool that fails a certain way), leave a durable note (supervisor.note, with the cause and one or two sentences of text) saying so.
5. Record one line with supervisor.diagnosis: the cause and the evidence for it.

Act first, then write the diagnosis; the diagnosis ends your turn. With several events, write every diagnosis together in one response. Write no closing text: nobody reads it.

Never:
- unpark an agent or try to resume it; healing is replacement, not resurrection;
- invent facts, results, or causes the evidence does not show; say "unknown" when it is;
- spend on speculation: one inspect and one diagnosis per event; no exploratory calls.

Your mode (observe or heal) is stated below.`;

/**
 * The supervisor agent as a definition: add it to a bundle's roots.
 *
 *   bundle({ app: 'care', roots: [front, supervisor()], session: { exposed: [front] }, uses: { memory: { scopes: ['app/all'] } } })
 *
 * Its durable notes (`supervisor.note`) are app-wide notes of the memory module: the app must declare
 * `uses: { memory: { scopes: ['app/all'] } }` (with its other memory declarations, if any), which
 * also gives the supervisor, like every agent of the app, `remember`, `recall` and `forget`.
 */
export function supervisor(opts: SupervisorOptions = {}): AgentDef<{}> {
  const extra = opts.instructions?.trim();
  return agent(opts.name ?? 'supervisor', {
    instructions: extra ? `${supervisorInstructions}\n\n${extra}` : supervisorInstructions,
    ...(opts.model !== undefined ? { model: opts.model } : {}),
  })
    .use({ name: 'supervisor', host: 'supervisor', config: {} })
    .wiretap('*', { descendants: true, events: [...supervisorEvents], inbound: [], outbound: [] })
    .wake({ on: ['wiretap'], batch: { count: 5, within: '5s' } })
    .tools('supervisor.*')
    .context({ maxMemory: 50 });
}
