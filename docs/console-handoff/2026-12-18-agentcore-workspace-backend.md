# 2026-12-18: the AgentCore backend for workspaces on a host

A second backend for a workspace's host, a session of an Amazon Bedrock AgentCore Runtime (`docs/agentcore-workspaces.md`). Nothing a client served before changes; one value is new.

| Where | Old | New |
|---|---|---|
| settings schema, `coding.workspace.provisioner` | enum `local` (default), `docker` | enum `local` (default), `docker`, `agentcore`; the description of the key names the new value |
| a workspace row's `host.backend` | `docker` | also `agentcore`; `host.id` is the session id (`ac-<scope>-<size>-<32 hex>`) |
| a refusal, `unavailable.workspace_remote` | names the Docker flags | the reason names `--coding-agentcore-*` when the node has no AgentCore backend |

A host on this backend keeps no disk, so the workspace is saved before the host is ended and built again from its branch: the console shows the rebuilt host as it shows one built again after a loss (`host.state` `lost` then `provisioning`, the notice with `rebuilt: true`). A host the service ended while the workspace was open is a lost host with the reason "the host's machine ended while the workspace was open and came back empty". No route, field or code is new.
