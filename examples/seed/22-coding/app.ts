// Seed 22, coding (docs/2026-11-09-design-coding-tools.md): an agent that fixes a
// failing test in a repository. Told a test fails, it spawns a workspace on
// the environment's repository alias, finds the function with ws_grep, looks
// at the file's outline (ws_outline), reads it, fixes it and its comment in
// one multi-edit (ws_edit with edits), commits on the workspace's own branch
// and pushes the branch for a person to review, then reports. Asked to start
// the app, it runs the dev server in the background (ws_shell), waits until it
// listens (ws_process), and reads its page in the workspace's browser
// (ws_browser_navigate, ws_browser_snapshot). A second agent, the extender,
// changes the code with a patch (ws_patch, Codex's grammar): an agent on a
// GPT model gets ws_patch in place of ws_edit and ws_write. It builds on a
// one-agent chat and 06-team (a child the agent spawns).
import { agent, bundle, workspace } from '@arbor/sdk';

// New: the workspace, the SDK's shipped behavior over the actor. Listing it
// among the agent's subagents gives the agent the ws_ tools (ws_read,
// ws_edit, ws_outline, ws_grep, ws_shell, ws_process, ws_commit, ws_push, and
// the ws_browser_ tools where the environment turns the browser on): each
// call is a message to the workspace actor, which performs the operation on
// its clone, under the OS sandbox for a command, and answers.
const fixer = agent('fixer', {
  instructions:
    'You fix failing tests in the repository app. Open a workspace on it first (spawn, template workspace, ' +
    'task app, name repo). Find the function with ws_grep, look at the file with ws_outline and ws_read, change it ' +
    'with ws_edit (several changes to one file in one call: edits), commit with a message saying what you fixed ' +
    'and why, push the branch with ws_push, and report the branch.',
})
  .wake('chat')
  .subagents(workspace);

// New in W3: the extender adds code with ws_patch. On a GPT model (OpenAI's
// responses or chat API with a gpt-, o-series or codex id) it gets ws_patch in
// place of ws_edit and ws_write without a setting; settings.yaml turns it on
// for this agent whatever its model (actor.extender.coding.tool.patch.enabled).
const extender = agent('extender', {
  instructions:
    'You add small features to the repository app. Open a workspace on it (spawn, template workspace, task app, ' +
    'name ext), look at the code with ws_outline, change it with one ws_patch, commit, and report what you added.',
})
  .wake('chat')
  .subagents(workspace);

export default bundle({
  app: 'seed-coding',
  roots: [fixer, extender],
  session: { exposed: [fixer, extender] },
  // New: the coding module. What a workspace may clone is the environment's
  // (settings.yaml, coding.repo), never the bundle's.
  uses: { coding: {} },
});
