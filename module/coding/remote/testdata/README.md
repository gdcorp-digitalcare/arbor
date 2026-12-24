# Recorded shapes of a workspace host's answers

Each entry of `files.json`, `commands.json`, `git.json` and `refusals.json` is
one answer of a Workspace daemon to one tool of workspace/1: its `tool`, the
`source` (the daemon's file or document it is read from: the tool's definition
in `contract/`, its handler in `toolset/`, the contract `docs/workspace-1.md`),
and the answer as the daemon sends it:

- `structured`: the structured content (the text beside it is the same JSON);
- `text`: a text-form tool's whole answer (header, a line of `---`, the text),
  the only part it sends (read, shell, git_diff, grep in content mode);
- `is_error`: a refusal, its six fields in `structured` (or its text alone).

Daemon version: the Workspace module's tag v0.12.0.

These are not captures from a running daemon. They were written from that
version's definitions and, when written, every answer that is not a deliberate
fault was checked against the version's own result schema for its tool
(`contract.Def(tool).Output`), each text-form answer parsed by its
`tool.TextForm.ParseText`, and each refusal by `tool.Refusal.Check`. The two
refusals of `refusals.json` that fail that check (`unwellformed_code`,
`refusal_text_only`) are the faults the tests ask for. A shape that moves in
the contract (workspace-1.md is edited in place until its first release) is a
fixture to change here, with the test that reads it. The daemon's own
conformance checker, run once against a real endpoint, is what proves the
fixtures against the daemon itself.
