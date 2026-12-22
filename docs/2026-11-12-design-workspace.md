# Loa Workspace

**Design · built · written by the owner with Claude sessions.**

The workspace engine is to leave Arbor for a project of its own, Loa Workspace
(`loaapp/workspace`, checked out beside this repository). Its design was written here on
2026-11-12 with the owner, approved by him the same day, and moved there; that copy is the
one that is kept:

- `../workspace/docs/design.md`: what the workspace is and its three users (Arbor, the
  Workspace daemon, the Sandbox of Loa Edge Services); the `workspace/1` contract over MCP;
  tools written for a model; versions, change sets and a git snapshot before a shell
  command; how a credential reaches the work; the manifest a workspace is created from.
- `../workspace/docs/extraction-plan.md`: how the engine leaves `module/coding`, step by
  step, and who does each step.
- `../loa-docs/MCP-Standard.md`: the rules for every MCP server a Loa project ships.

What it means for Arbor, in order:

1. **Step a** (`cli`): `module/coding` is split in place into an engine package and the
   module. The engine is a library's face, with a seam for tools added beside its own.
2. **Step b** (`cli`): the engine gets its own error type and hooks, and imports nothing of
   `domain`.
3. **The move**: the engine and its leaves (`files`, `gitws`, `sandbox`, `proxy`) go to
   `loaapp/workspace` with their history. Arbor imports the module at a pinned version;
   the module, the agent's `ws_` tools and the HTTP binding stay here.
4. **Later, from there**: the MCP binding replaces `workspace-protocol/1`
   (`docs/workspace-protocol.md`), which is then deleted here; the `ws_` tools remember the
   version of a file they were shown, so a model never carries a hash.

Decided with the owner the same day, and Arbor's to build: an Arbor fleet may serve one
app through the Uplink (a row in `docs/tasks.md`).
