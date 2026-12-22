# 2026-12-17: a reference reads a process variable only when the node lists it (`env_ref`)

`${NAME}` in a configuration value, and a `secret:NAME` that no secret record answers, no longer read the node's process environment freely. The node lists the variables an app may name (`--env-refs`, env `ARBOR_ENV_REFS`; a `--dev` node lists the names its `.env` files define) and never the ones it keeps for itself (`ARBOR_*`, the `--master-key-ref` variable, `AWS_*`, `GOOGLE_*`, `GCP_*`, `AZURE_*`). The secret plane is the home of a credential.

| Where | Change |
|---|---|
| any write of a configuration: `PUT …/settings/{kind}`, the draft (put, patch, publish), an ingress's outbound target through the draft, `PUT /v1/admin/recipes/{name}`, `PUT /v1/admin/providers/{name}` | a value naming a variable the node does not list is refused: `req.invalid` with one detail per variable, `field` the key where it was written (`app.model.api_key`, `http.<name>.credential`, `ingresses.<name>.outbound.credential`, `client_secret`, a provider's `base_url`, `api_key`, `headers.<name>`), `code` `env_ref`, `message` naming the variable and the flag `--env-refs`, never a value |
| use of such a reference (a model call, an endpoint call, a webhook, a workspace's env, a recipe's exchange) | `req.invalid` with detail `field` `env_refs`, `code` `env_ref`; the process is not asked |
| the capability sheet and the requirements read (`env` missing names) | a variable the node does not list or reserves is reported missing, as one the process lacks: the answer says nothing of the process's environment |
| boot | a `--env-refs` list that names or covers a reserved variable refuses the boot (`req.invalid`, detail `field` `env_refs`, code `reserved`) |

What the console must honour:
- Show the `env_ref` detail at its field and say the fix: list the variable on the node, or put the value in the secret plane (`arbor admin secret set env/<name>`) and write `secret:<name>`.
- A settings form that offers `${NAME}` should say it reads only what the node lists.
- No new route and no new field on a served shape.
