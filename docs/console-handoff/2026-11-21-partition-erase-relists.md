# 2026-11-21: the partition erase lists again until nothing is left

`DELETE` of a partition (the partition erase, `usecase.ErasePartition`) now repeats its list, refuse-if-running, purge until a listing finds no session, at most five rounds, and counts every session it purged in `sessions`. Two answers a caller may now see:

- `conflict.partition_running` on a later round, when a session opened during the erase is still running: what was purged stays purged, and the erase run again finishes the job (as for a running session before).
- `conflict.partition_opening`, new: sessions kept being opened in the partition through all five rounds; stop what opens them and erase again.

A session admitted before the erase's last listing and written after it can still survive; the cure (an `erasing` mark the open checks) waits for the store branch.
