# 2026-11-20: the partition post's open takes a steps cap (`steps` in its body; `usecase.PostToPartitionCmd.Steps`, K-77)

For `ui`. `POST /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages` took the settings' steps cap for a session it
opened, with no way to give the open's own. It now takes the same `steps` a session open's body does.

**Added**
- `steps` (object `{cap?, grace?}`, optional) in the partition post's request body: the open's steps cap over the settings' (model.md
  §2.7), validated as the session open validates it (a negative `cap` or `grace` is `req.invalid.params` with the field in the details).
  `@arbor/client` 0.2.2: `partitions.send(..., { steps })`.

**Unchanged.** A post that reaches the partition's running session ignores `steps`: that session's caps were set at its open. The
answer's shape is unchanged; the session's steps cap reads back where it always did (`steps` on the session read).

**Console.** Nothing to change unless a form posts to a partition and wants to offer the cap.
