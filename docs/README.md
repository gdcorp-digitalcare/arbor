# docs/

The index of this directory. A **reference** says how the thing is now and keeps a plain name; a **record** was true when written, is named `<YYYY-MM-DD>-<type>-<slug>.md` and carries a type and status line under its title (convention: `loa-docs/Tracking.md`, "Documents in a repository's docs/"). A pull request that adds a document adds its line here.

**Pull request and run numbers before 2026-12-23** (the swap to a fresh-history repository): the documents cite them as the old repository numbered them, and that repository is now `loaapp/arbor-archive`. "Pull request 961" and "run 50434998488" mean `arbor-archive`'s; this repository numbers its own from 1.

## Records, newest first

- [`2026-11-23-plan-store-branch-2.md`](2026-11-23-plan-store-branch-2.md): The second store branch: the rows that wait for it, an order with one schema change a store, four questions for the owner, what it inherits from `store-fixes`' checklist. Plan, proposed.
- [`2026-11-22-design-model-options.md`](2026-11-22-design-model-options.md): Model options and a provider's own tools (2026-11-22). Design, approved by the coordinator on the owner's delegation, not built.
- [`2026-11-15-proposal-store-window.md`](2026-11-15-proposal-store-window.md): One window of store changes: what it would hold, what it buys, what it costs. Proposal, draft, for the owner.
- [`2026-11-15-report-redis-store-on-a-real-server.md`](2026-11-15-report-redis-store-on-a-real-server.md): The Redis store's suites on a real Valkey server and a three-node cluster: what passed, five findings, the times on a runner. Report, stands.
- [`2026-11-15-plan-redis-store-on-a-real-server.md`](2026-11-15-plan-redis-store-on-a-real-server.md): The Redis store's contract on a real server and in cluster mode: what would run, where, and what must be decided first. Plan, draft.
- [`2026-11-15-report-typed-stream-read.md`](2026-11-15-report-typed-stream-read.md): A typed stream binding's read: measured, what carries it, how common it is. Report, stands.
- [`2026-11-15-plan-pump-page-upkeep.md`](2026-11-15-plan-pump-page-upkeep.md): The upkeep of the pump's page: when and how a node rebuilds the outbox's partial indexes. Plan, abandoned after step 1.
- [`2026-11-15-report-stress-seeds-and-races.md`](2026-11-15-report-stress-seeds-and-races.md): The nightly's failed stress seeds and its data-race reports, each traced. Report, stands.
- [`2026-11-15-report-oversized-book.md`](2026-11-15-report-oversized-book.md): An oversized session's book: measured, and the plan (2026-11-15). Report, stands.
- [`2026-11-14-report-test-skips.md`](2026-11-14-report-test-skips.md): The tests that skip, read on 2026-11-14. Report, stands.
- [`2026-11-14-report-sdk-type-rules-survey.md`](2026-11-14-report-sdk-type-rules-survey.md): The SDK's type rules and what backs them at publish. Report, stands.
- [`2026-11-14-report-claude-md-stale.md`](2026-11-14-report-claude-md-stale.md): CLAUDE.md's account of the coding module, checked against main (2026-11-14). Report, stands.
- [`2026-11-13-design-activity-assembler.md`](2026-11-13-design-activity-assembler.md): The incremental assembler (2026-11-14). Design, built through step 4 2026-11-14.
- [`2026-11-12-report-mutation-triage-runtime.md`](2026-11-12-report-mutation-triage-runtime.md): The runtime's surviving mutants, triaged. Report, stands.
- [`2026-11-15-report-mutation-triage-kernel-a.md`](2026-11-15-report-mutation-triage-kernel-a.md): The kernel's surviving mutants, triaged, part A (dispatcher, policy, agent state, meter, binding, step). Report, stands.
- [`2026-11-15-report-mutation-triage-kernel-b.md`](2026-11-15-report-mutation-triage-kernel-b.md): The kernel's surviving mutants, triaged, part B (the fork's planning, `domain/fork.go`). Report, stands.
- [`2026-11-15-report-mutation-triage-kernel-c.md`](2026-11-15-report-mutation-triage-kernel-c.md): The memory store's surviving mutants, triaged, part C (`store/memory/coordination.go`). Report, stands.
- [`2026-11-12-plan-wake-path.md`](2026-11-12-plan-wake-path.md): The wake path: a plan. Plan, stands.
- [`2026-11-12-plan-quality.md`](2026-11-12-plan-quality.md): The quality program. Plan, stands.
- [`2026-11-12-design-workspace.md`](2026-11-12-design-workspace.md): Loa Workspace. Design, built.
- [`2026-11-11-design-identity.md`](2026-11-11-design-identity.md): Identity from an outside issuer (2026-11-11, design). Design, built.
- [`2026-11-10-proposal-cli-rename.md`](2026-11-10-proposal-cli-rename.md): The command tree follows the model: the rename. Proposal, accepted, built 2026-11-10.
- [`2026-11-10-design-telemetry-read.md`](2026-11-10-design-telemetry-read.md): The telemetry read side: traces and metric series (2026-11-10, H3; H4 the purge's erase and content). Design, built.
- [`2026-11-10-design-connections.md`](2026-11-10-design-connections.md): Connections: acting for a person at a downstream service. Design, built.
- [`2026-11-10-design-activity.md`](2026-11-10-design-activity.md): The session's activity. Design, built 2026-11-11.
- [`2026-11-09-proposal-console-model.md`](2026-11-09-proposal-console-model.md): The console, from the model up. Proposal, stands.
- [`2026-11-09-design-coding-tools.md`](2026-11-09-design-coding-tools.md): The coding toolset. Design, built through W3.
- [`2026-11-08-report-refactor-review.md`](2026-11-08-report-refactor-review.md): A review of the whole refactor (2026-11-08). Report, stands.
- [`2026-11-08-plan-defects.md`](2026-11-08-plan-defects.md): The P1 pass (2026-11-08). Plan, built.
- [`2026-11-08-design-eval-v2.md`](2026-11-08-design-eval-v2.md): Evals, second design: judgements by predicate. Design, accepted.
- [`2026-11-08-design-console-views.md`](2026-11-08-design-console-views.md): The console's views: what its pages ask of the runtime. Design, built 2026-11-09.
- [`2026-11-07-plan-defects.md`](2026-11-07-plan-defects.md): The second defect pass (2026-11-07). Plan, built.
- [`2026-11-07-design-placement.md`](2026-11-07-design-placement.md): Placement: the partition as the tenant and the unit of scale. Design, built 2026-11-07.
- [`2026-11-07-design-console-pages.md`](2026-11-07-design-console-pages.md): The console, page by page. Design, stands.
- [`2026-11-07-design-a2a.md`](2026-11-07-design-a2a.md): Agent2Agent at the edge. Design, built 2026-11-08.
- [`2026-11-06-design-exposure.md`](2026-11-06-design-exposure.md): Exposure, the session declaration and the ingress's protocol (2026-11-06). Design, built 2026-11-07.
- [`2026-11-04-plan-defects.md`](2026-11-04-plan-defects.md): The defect pass (2026-11-04). Plan, built 2026-11-05.
- [`2026-10-28-report-field-test.md`](2026-10-28-report-field-test.md): The field report of 2026-10-28. Report, stands.
- [`2026-10-25-report-walkthrough-cli.md`](2026-10-25-report-walkthrough-cli.md): Walkthrough: an app from the CLI, end to end (2026-10-25). Report, stands.
- [`2026-10-25-design-agent-cli.md`](2026-10-25-design-agent-cli.md): The CLI as the agent's surface, and the drafter's retirement. Design, built 2026-10-25.
- [`2026-10-24-report-overlay-verification.md`](2026-10-24-report-overlay-verification.md): Overlays: the verification pass (2026-10-24). Report, stands.
- [`2026-10-23-report-ingress-verification.md`](2026-10-23-report-ingress-verification.md): Ingress: the verification pass (2026-10-23). Report, stands.
- [`2026-10-23-design-overlay.md`](2026-10-23-design-overlay.md): Overlays: one configuration, addressed by key. Design, built.
- [`2026-10-23-design-ingress.md`](2026-10-23-design-ingress.md): Ingress: how an app meets the outside world. Design, built.
- [`2026-10-22-report-eval-verification.md`](2026-10-22-report-eval-verification.md): Evals: the verification pass (2026-10-22). Report, stands.
- [`2026-10-21-design-eval.md`](2026-10-21-design-eval.md): Evals: cases, variants, runs and trials. Design, superseded by 2026-11-08-design-eval-v2.md.
- [`2026-10-11-design-node.md`](2026-10-11-design-node.md): `arbor:node`: Arbor's own API from actor code. Design, built.
- [`2026-10-10-design-http.md`](2026-10-10-design-http.md): `arbor:http`: recorded outbound HTTP from actor code. Design, built.
- [`2026-10-10-design-application.md`](2026-10-10-design-application.md): The application plane: a project, environments, deploy, the package. Design, built.
- [`2026-10-08-design-providers.md`](2026-10-08-design-providers.md): Model providers: the fleet's LLM endpoints, named by apps. Design, stands.
- [`2026-10-07-design-drafter.md`](2026-10-07-design-drafter.md): Configuration as a document: the capability sheet, JSON mode and the drafter. Design, superseded by 2026-10-25-design-agent-cli.md.
- [`2026-10-05-report-live-rpg-kernel-third.md`](2026-10-05-report-live-rpg-kernel-third.md): Live check, third run: the RPG flavor after the outbox, delegation, projection and loop-pipeline work, 2026-10-05. Report, stands.
- [`2026-10-05-design-rollout.md`](2026-10-05-design-rollout.md): Rollout: code releases, configuration, revisions and gateways. Design, stands.
- [`2026-10-04-report-model-comparison-artifacts.md`](2026-10-04-report-model-comparison-artifacts.md): Model comparison: driving `seed-artifacts`'s game master. Report, stands.
- [`2026-10-04-report-live-rpg.md`](2026-10-04-report-live-rpg.md): Live check: the RPG flavor (qwen vs. a Claude Haiku fallback), 2026-10-04. Report, stands.
- [`2026-10-04-report-live-rpg-kernel.md`](2026-10-04-report-live-rpg-kernel.md): Live check: the RPG flavor on the new kernel and modules, 2026-10-04. Report, stands.
- [`2026-10-04-report-live-rpg-kernel-rerun.md`](2026-10-04-report-live-rpg-kernel-rerun.md): Live check, re-run: the RPG flavor on the new kernel, 2026-10-04. Report, stands.
- [`2026-10-04-note-core-model-mapping.md`](2026-10-04-note-core-model-mapping.md): The core model against today's code. Note, stands.
- [`2026-10-04-design-resource.md`](2026-10-04-design-resource.md): Resource modules: step 2 of the refactor. Design, built.
- [`2026-10-04-design-kernel.md`](2026-10-04-design-kernel.md): Kernel design: step 1 of the refactor. Design, built.
- [`2026-10-04-design-catalog.md`](2026-10-04-design-catalog.md): The catalog and the store interfaces: step 5 of the refactor. Design, built.
- [`2026-10-04-design-archive.md`](2026-10-04-design-archive.md): Archiving closed sessions. Design, built 2026-10-05.
- [`2026-10-04-design-agent.md`](2026-10-04-design-agent.md): The agent as an implementation: step 3 of the refactor. Design, built.
- [`2026-10-04-design-access.md`](2026-10-04-design-access.md): Access: step 4 of the refactor. Design, built.
- [`2026-10-03-plan-arbor.md`](2026-10-03-plan-arbor.md): Arbor plan of action. Plan, stands.
- [`2026-10-03-note-hermes-comparison.md`](2026-10-03-note-hermes-comparison.md): Hermes Agent vs Arbor. Note, stands.
- [`2026-12-15-design-remote-workspaces.md`](2026-12-15-design-remote-workspaces.md): Remote workspaces: a pod's workspace on another machine (the Workspace daemon over `workspace/1`, a provisioner with Docker first, GitHub App tokens). Design, proposed; the Workspace daemon's side built, revised 2026-12-16.
- [`2026-12-19-design-child-holds.md`](2026-12-19-design-child-holds.md): A child's held approval answered by its parent (the `parent` addressee, `child_event` `held`, the relay a parent's code answers through) so an A2A client approves a push as the task's `input-required`. Design, approved, building.
- [`2026-12-20-design-credential-sources.md`](2026-12-20-design-credential-sources.md): Credential sources: a token the node mints (a command, its own client credentials) for a model gateway's header, `${credential:<name>}`, cached by its expiry and filled on each request. Design, approved; the AWS kind not built.

## References

- [`agent.md`](agent.md): Working on an Arbor app: the coding agent's page.
- [`agentcore-workspaces.md`](agentcore-workspaces.md): Workspaces on Amazon Bedrock AgentCore: running the backend (the runtime, the flags, what is and is not kept, the node's role and who must not hold it).
- [`ci-verdicts.md`](ci-verdicts.md): CI verdicts.
- [`configuration-model.md`](configuration-model.md): The configuration model: scopes, the tag, components, secrets.
- [`console-asks.md`](console-asks.md): The console: what it asks of the runtime.
- [`console-handoff.md`](console-handoff.md): The console: what the runtime changed under it.
- [`core-model.md`](core-model.md): Arbor: the core model.
- [`docker-workspaces.md`](docker-workspaces.md): Workspaces in Docker: running the backend (the image, the flags and settings, what is on disk, the confinement).
- [`flakes.md`](flakes.md): Flake log.
- [`getting-started.md`](getting-started.md): Getting started: from nothing to an agent answering in your terminal (install, a project, a local node, an agent on a model, roles and participants).
- [`held-calls.md`](held-calls.md): A call that waits for an answer.
- [`history.md`](history.md): How the model got here.
- [`model.md`](model.md): Arbor: the model.
- [`quality-report.md`](quality-report.md): The quality report.
- [`read-write.md`](read-write.md): Reading while writing.
- [`scheduled-work.md`](scheduled-work.md): Scheduled work.
- [`scripting.md`](scripting.md): Writing Arbor bundles.
- [`sessions.md`](sessions.md): The sessions that work on Arbor.
- [`soak.md`](soak.md): `arbor soak`.
- [`tasks.md`](tasks.md): Arbor backlog.
- [`turn-lifecycle.md`](turn-lifecycle.md): The turn lifecycle, as state machines.
- [`uplink-protocol.md`](uplink-protocol.md): The Uplink protocol, `uplink/1`.
- [`wake-path.md`](wake-path.md): The wake path.
- [`why.md`](why.md): Why Arbor is built the way it is.

Not indexed here: `scenarios/`, `console-handoff/`, `activity/`, `live/`, `load/`, `research/`, `site/` (each its own directory, kept under its old names).
