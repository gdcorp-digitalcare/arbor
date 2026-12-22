# 2026-11-20: a node whose `--coding-sandbox` allows `none` holds no repository credential (`conflict.coding_node_unconfined`)

For `ui`. A workspace of a repository whose `coding.repo.<alias>.auth` is set, or whose `coding.env` holds a secret reference (`secret:<ref>` or `${NAME}`; resolved into a command's environment, readable by any process of the node's user), is now refused, at its open and at its push, on a
node whose `--coding-sandbox` lists `none`, whatever the workspace's own `coding.sandbox`. Mirrors are shared per remote, so another
workspace's unconfined shell could rewrite the git configuration a credentialed workspace's push reads.

**Added**
- Error code `conflict.coding_node_unconfined` (HTTP 409, not retryable), details on fields `--coding-sandbox` and
  `coding.repo.auth` and/or `coding.env.<NAME>` for each secret reference. A node whose sandboxes are unknown (none handed to the module; the root always builds one) fails closed the same way, the reason saying so. The reason says what to do: remove `none` from `--coding-sandbox` on that node, or open the repository without
  auth. At a push it reaches the agent as the guided refusal of the `push` operation.

**Unchanged.** `auth.forbidden.coding_unconfined` (the workspace's own policy pairing `none` with auth, at the open and push) and the
settings' write check (`coding.sandbox` with a repository's auth) are as before: the settings write does not know each node's flag, so
it does not carry the node rule. A node that does not allow `none`, and a repository with no auth, behave exactly as before.
