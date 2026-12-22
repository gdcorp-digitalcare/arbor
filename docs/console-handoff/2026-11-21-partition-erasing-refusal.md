# 2026-11-21: an open into an erasing partition is refused

A new error code on every open: `conflict.partition_erasing` (HTTP 409, `retryable: true`). It answers `POST
/v1/apps/{app}/sessions`, a post to a partition, a schedule's firing and a successor's open while an operator's
partition erase (`DELETE`/erase of `/v1/admin/apps/{app}/partitions/{key}`) is running over that partition.

```json
{ "code": "conflict.partition_erasing", "retryable": true,
  "reason": "partition \"acme\" of app \"care\" is being erased until 2026-11-21T10:05:00Z: open again once the erase is done",
  "details": [{ "field": "partition", "code": "erasing", "value": "acme", "message": "the partition being erased" }] }
```

- Nothing is written when it answers; the same open lands once the erase is over. Show it as "this partition is being
  erased, try again shortly", not as a failure of the open.
- The refusal ends with the erase. If the node that was erasing crashed, it ends at the time the reason names (five
  minutes after the erase's last step at most); a later erase of the partition finishes what the crashed one left.
- `conflict.partition_opening` of the erase (sessions kept coming) is rarer now and unchanged.
