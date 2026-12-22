# 2026-11-21: the partition address reaches the caller's own instance of an instanced root (`instance` on the partition post's answer; `usecase.PostToPartition`, K-42.1)

For `ui`. `POST /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages` used to refuse a root that is instanced
(`req.invalid.params`: post to an instance by id). It now reaches the caller's own instance, picked by the root's mode as the
session routes pick it (`Roots.OpenRoot`): a participant-mode root's row is the caller's participant, a role-mode root's the
caller's role, a label-mode root's the session's label value. The row is made on demand when the caller reaches it, after the
caller has been seated as before (see 2026-11-20). `POST /v1/sessions/{id}/messages` is unchanged.

**Added**
- `instance` (object, omitted for a singleton root) on the partition post's answer: `{key, created}`, the key the row was reached
  by and whether this post made it. `agent_id` is the instance's row id.

**Unchanged refusals.** A key-keyed root is refused (`req.invalid.instance_key`: open one through the ingress's `/instances`
route and post to it by id); so is a label-keyed root whose label the session does not carry (`req.invalid.instance_key`); a
caller who is no participant after the seat step is `auth.forbidden` for a participant or role root. No new code.

**Races.** Two callers posting at once each get exactly one instance of their own (one row per participant). A session that
closes during the post sends it to the partition's next session, as for a join.

**Console.** An instance row can now appear in a session's actors without anyone calling the instances route: the actors list
shows it by its key.
