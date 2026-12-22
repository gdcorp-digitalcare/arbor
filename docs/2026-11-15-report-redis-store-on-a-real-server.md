# The Redis store on a real Valkey server and a cluster: step 1, measured

**Report · stands · written by `backend`.**

Step 1 of `docs/2026-11-15-plan-redis-store-on-a-real-server.md` (ST-16; the rows K-1 and K-49 of `docs/tasks.md`).
Test code only, on a throwaway branch (`redis-real-step1`, not merged); no product file changed. The engine is
**provisional**: Valkey 7.2.15, built from the project's release source (sha256
`a7750933605a272f732ccc32846411283472cdfca95391d41accd0aa73383d2b`, checked against the project's `valkey-hashes`
list here and again by `devops` on the runner), without TLS. The owner has not chosen the engine; the harness
carries over if he chooses another. AWS's live engine-versions page has not been read: a version is fixed
nowhere by this report.

## What ran, and that it passed

One real server and a three-primary cluster on loopback, started and ended by the tests' harness
(`store/integtest/valkey.go`): ports picked free, data under the test's own directory, each server ended by its
pid, the cluster made from Go (`CLUSTER ADDSLOTSRANGE`, `CLUSTER MEET`) and waited for by reading the servers'
own answers. A machine without `ARBOR_VALKEY_SERVER` skips every new test with the reason; with `ARBOR_REQUIRE_VALKEY=1` (for a runner known to have a server) a missing one fails them instead, saying what it found.

| Suite | Cases | Unchanged on a real server | Through a bridge | Cannot run |
|---|---|---|---|---|
| `ephemeraltest.Run` | 13 | 8 | 5 | 0 |
| `ephemeraltest.RunFaults` | 1 | with the server stopped and started (all three nodes on the cluster) | | 0 |
| `telemetrytest.RunTraces` | 13 | 13 | 0 | 0 |
| `telemetrytest.RunSeries` | 9 | 9 | 0 | 0 |

The same on the single server and on the cluster. No case of any suite was edited. The bridge is the harness's:
where a case moves the synthetic clock past a key's expiry, the bridge has the SERVER expire it (`PEXPIREAT` in
the past, or `PEXPIRE` of what is left), with no wait; where a case compares an expiry, it is the server's own
`PTTL`; where the suite needs to know a blocking read is parked (`Waiting`), the bridge answers from the server's
`blocked_clients`. The five: `StreamTTL`, `Hash`, `KV` (expiry), `StreamExpiry` (the server's `PTTL`),
`BlockingReadAcrossKeys` (the ordering hook). Two of the eight "unchanged" pass without the bridge only because
the suite accepts either order of the read and the append; with the bridge they are ordered.

**No case failed on the real server for a reason other than the clock, the ordering hook or the fault switch**:
no answer, error or order differed from miniredis in what ran.

## The hash write's script (pull request 280) on a real server

Works: on a new server (no script cached: `EVALSHA`, then `EVAL`); after `SCRIPT FLUSH`; after the server is
killed and started again, on the same client; on the cluster for keys in three slots, each routed to its own
node, on nodes that had never seen the script. A ttl of 0 leaves the key's own expiry; a ttl under a millisecond
is one millisecond.

What a real server can be made to refuse at the first command of the write, with no timing, and what the
connection is afterwards (one connection, no retry): `READONLY` (the node made a replica: a failover's demoted
primary) and `OOM`, both from inside the script; a connection cut after the server received the call; `CLIENT
PAUSE` with the caller leaving; `MOVED` and `ASK` on the cluster (a slot moved between two commands). **Every one
left the connection clean**: the next commands read their own replies. Not forced: `-LOADING` (it needs a dataset
that takes real time to load) and `CLUSTERDOWN` (it needs the node timeout to pass). The old transactional form
cannot be run against a real server any more: the store has no such form and its guard forbids one. A restart or
a `CLIENT KILL` does not reproduce the old stale reply: the client replaces a dead idle connection before using it.

## Findings (none fixed; each is a row in `docs/tasks.md`)

1. **A read that spans two sessions fails on a cluster, and is called retryable.** `ReadStreams` over keys of two
   sessions answers `CROSSSLOT`, which the store reports as `unavailable`, retryable. Who makes such a call, read
   in the code and not run: the outbound module's wait (`module/outbound/deliver.go`: one blocking read over the
   cursors of every session). On a cluster that wait fails whenever two cursors are in different sessions and
   falls back to its poll interval. A session's own reads (`usecase/tail.go`, `httpapi/outbox.go`) name one
   session's keys and are fine.
2. **Every server error reply is `unavailable`, retryable**, by the store's `wrap`: `READONLY`, `OOM`, a script's
   error, `CROSSSLOT`, `MOVED` and `ASK` with redirects off. A refusal that will never succeed is
   indistinguishable from a server that is down; `CLAUDE.md` defines `unavailable` as "could not be reached".
   *Cured 2026-11-16 (K-51, branch `k51-redis-errors`): `storeerr/rediserr` classifies, `store/redis` `wrap` maps; `docs/model.md` §2.11.*
3. **A down server costs about 1.5 s a call** with the client's defaults (3 retries, 5 dial attempts a
   connection): the fault case's 14 calls took 20.8 s on one server; with no retry and one dial, 0.03 s. `openRedis`
   uses the defaults.
4. **A cancelled context does not end a call the server is holding**: it returned at the client's read timeout
   (5.0 s with the defaults), even with the client's context timeout enabled.
   *Blocking reads cured 2026-11-16 (K-52's store part): a slice runs under a deadline of `BlockedReadBound`, 2.25 s, and ends there as `unavailable`; `docs/model.md` §2.11.*
5. **A call whose connection is cut after the server received it is applied and reported `unavailable`.** The hash
   write is idempotent. Inferred from the code, not run: an `AppendStream` with an automatic id, retried, would
   append twice; one with an explicit id is fenced by the id.

For the harness itself, before any of it lands: its wait for a cluster to converge is a spin on the servers'
answers (40,000 to 67,000 reads in 2 to 3 s, a core busy); a ticker is allowed by the no-sleep rule and is the
honest form. It has no guard against orphans: a test process killed before its cleanups leaves its servers
running (the Postgres harness keeps a registry for that). `tooltest` cannot name it as it is (its tools are
executables on the path), so turning the skip into a failure on CI needs a name there or a check in the harness.

## Times

| | this machine (M5, load 2.3 to 3.0) | a runner (m8g.2xlarge, one run, 43746914931) |
|---|---|---|
| One server ready | 5 to 6 ms | 3 ms |
| The cluster converged | 2.0 to 3.0 s | 2.0 s |
| All the new tests, no race | about 48 s | 51 s (`store/redis` 38.7 s, `telemetry/fleet` 11.1 s) |
| All the new tests, `-race` | about 55 s | 54 s of tests (41.8 s and 12.3 s), in a step of 138 s with the race build |
| The server binary, built in the job | | 22 s (download and `make`); nothing if baked into the image |

The longest on the runner, no race: the cluster's fault case 8.3 s, a slot moved between two commands 8.1 s, the
fleet's trace suite on the cluster 6.9 s, a read spanning two sessions 4.9 s. No test failed on Linux; no server
was left at the job's end (`devops`). So as a step inside `integration` the whole of it adds about 50 s, and 22 s
more while the binary is built per job; the single server's suites alone are about 1.5 s here.

## What this gives the plan

- The suites CAN be pointed at a real server without editing a case and without a sleep: the plan's stop
  condition on the clock is not met.
- Where each part runs is the coordinator's ruling on these times: all of it fits `integration`'s margin (about
  16 minutes) many times over; the cluster's cases are most of the 50 s.
- Step 2 (the node's cluster client, K-49) now has company: findings 2 and 3 are in the same few lines of the
  node's client and the store's error mapping. Whether they ride with it is the coordinator's.
- Not done in step 1: replicas and a failover; TLS and credentials (the binary was built without TLS);
  `-LOADING`; `CLUSTERDOWN`; the orphan registry; the `tooltest` name.
