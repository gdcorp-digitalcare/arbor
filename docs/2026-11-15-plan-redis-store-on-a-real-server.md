# The Redis store's contract on a real server and in cluster mode: a plan

**Plan · draft, for the coordinator; nothing is built · written by `backend`.**

Written 2026-11-15 for ST-16 (the row K-1 of `docs/tasks.md`: "the Redis store's contract is proven only on
miniredis"). It says what would be run against what, where, and what has to be decided first. The runner facts
are `devops`'s (2026-11-15), marked where they were not verified. No time on a runner is given: none has been
measured, and step 1 measures it before anything is ruled.

## Decisions asked for

1. **The engine and its version** (the owner's, through the coordinator). Nothing is decided: the repository
   says only that the ephemeral store "targets MemoryDB in prod: cluster mode, hash-tag keys". MemoryDB runs
   Valkey or Redis OSS: its documentation lists Valkey 7.2.6 (the default for Valkey) and MemoryDB 7.3 (Valkey),
   and Redis OSS 6.2 (the default for Redis OSS) and 7.0/7.1 (AWS's engine-versions page and developer guide,
   read 2026-11-15 through a search's summary, which warned that its sources carried inconsistent dates: the
   live page is to be read before a version is fixed). The recommendation is **Valkey, 7.2**, the engine
   MemoryDB defaults to and the one whose prebuilt binaries exist for both runner pools: valkey.io's release
   pages list tarballs for arm64 and x86_64 on Ubuntu 22.04 and 24.04, each with a checksum (read the same day;
   the exact 7.2 patch release's artifacts to be confirmed in step 1); Redis publishes no plain binaries. So
   the test can run the same engine and major version the deployment would. If the owner means Redis OSS, the test needs a package baked into the runner image
   (Ubuntu 24.04 carries redis-server 7.0.x) and the hyperv host cannot have it without the owner's relay.
2. **Where it runs** (the coordinator's): inside the `integration` job, under the integration tag, in the
   packages that already run there, if it is small; the long part nightly. No new required check (`devops`: a
   path-filtered required check never reports when filtered out, and the pull request then waits for ever). See
   section 4.
3. **Whether the two findings of section 2 are built in this line or get rows of their own**: they are product
   gaps this plan found by reading, and the cluster half of the test cannot be written without the first.

## 1. What is true today (read in the code)

- Every test of the Redis store, the `integration` job's and the nightlies' included, runs miniredis 2.39
  (`store/integtest.NewEphemeralStore`): the ephemeral store's contract suite and its fault suite
  (`domain/ephemeraltest`: `Run`, 19 cases that use time; `RunFaults`), and the fleet's trace and series suites
  (`telemetry/telemetrytest`: `RunTraces`, `RunSeries`).
- The suites are written on a **synthetic clock**: the harness moves miniredis's clock to the `now` each call
  passes (`ClockBridge`), so a key's expiry is the server's own, at once, with no wait. A real server keeps real
  time. Tests never sleep (`TestTestsNeverSleep`).
- Faults are injected with miniredis's own means (`SetError`, the pre-command hook): a real server has neither.
- The hash write is one Lua script since pull request 280. It has been run on no real server by anyone.

## 2. Two product gaps found writing this plan (not test gaps)

- **A node cannot use a cluster-mode server.** `openRedis` (`external.go`) builds `goredis.NewClient`, the
  single-node client, from `--redis <addr>`. The store takes a `UniversalClient` and its keys carry the
  `{session}` hash tag, so the store is ready for a cluster; the node is not: against a cluster of more than one
  shard a single-node client is answered `MOVED` for every key not on the node it dialled. What a node needs:
  the cluster client when the address names a cluster (or a list of seeds).
- **A node cannot use a MemoryDB cluster made the usual way**: in-transit encryption (TLS) is a choice on
  MemoryDB, on in AWS's own examples, and access control gives a user and a password; a cluster made with no
  encryption gets an "open access" list instead (AWS's developer guide, as above). `openRedis` sets neither TLS
  nor credentials (read in the code), so a node reaches only an unencrypted, open cluster. What a node needs:
  TLS and credentials from the secret plane or the environment, never a flag's literal.

Both are small in code and are a deployment's first hour. They are in this plan because a cluster test that
dials through the store alone would pass while a real node could not start.

## 3. What would be run, and how each part meets the two differences (the clock, the faults)

| What | On a real single server | On a real cluster (three primaries, loopback) |
|---|---|---|
| The ephemeral contract suite (`ephemeraltest.Run`) | Yes, with the cases that need expiry changed as below | Yes: this is where hash tags and routing by key are exercised; a case with two keys of one session proves they share a slot, a case with two sessions proves they may not |
| The fault suite (`ephemeraltest.RunFaults`) | Not as written (it needs `SetError`). The faults a real server can make: the server stopped and started (connection refused, then back), `CLIENT PAUSE`, `DEBUG`-free only | The same, plus a primary stopped (the cluster answers `CLUSTERDOWN` or redirects) |
| `telemetry/fleet`'s suites (`RunTraces`, `RunSeries`) | Yes | Yes |
| The hash write's script: run, after `SCRIPT FLUSH`, and after a server restart (the script cache really empty) | Yes | Yes: `EVALSHA` on a node that never saw the script, the key in `KEYS` routed by its slot |
| The stale-reply test of pull request 280 (a refused first command leaves the connection clean) | Yes, with a real refusal: `-LOADING` cannot be forced, so the refusal is `-NOSCRIPT` followed by a failing `EVAL` (a script error), or `CLIENT KILL` mid-call; what a real server can be made to refuse is itself a finding of step 1 | Yes: a `MOVED` answer to the script call during a slot move is the cluster's own refusal |

**The clock.** A real server cannot follow a synthetic clock. Three ways, in the order I would try them, the
choice made in step 1 by what the suite's 19 time cases need:
(a) the case sets a key's expiry and then asks the SERVER to make it pass, with `PEXPIRE key 1` followed by a
read that the server answers after its own lazy expiry: no wait in the test, a real expiry; it fits the cases
that ask "is it gone after its time";
(b) the cases that ask "is it still there before its time, gone after" compare the server's own `PTTL` with the
ttl asked for, never the wall clock;
(c) what neither fits is left to miniredis, and the plan's report lists each such case by name. No sleep, no
wall-clock wait beyond a hang guard, on any path.

**The harness.** As `integtest` does for Postgres: a binary fetched once into the runner's home and run from
there, each server on a port chosen free at start (and its port + 10000 for the cluster bus), its data under
`RUNNER_TEMP`, started and stopped by the test, the processes ended by their pids, never by name (`devops`'s
conditions). The fetch and unpack happen once, in one place, before parallel packages start: the Postgres
harness has an unpack race on a fresh instance (`docs/flakes.md`, 14 and 15 November) and this must not copy it.
A machine with no binary and no network SKIPS these tests visibly, and CI sets the variable that turns that
skip into a failure, by the mechanism `tooltest` already has (`ARBOR_REQUIRE_TOOLS`): a new tool name there.

## 4. Where it runs, and what that costs

| Part | Where | Why |
|---|---|---|
| The suites on one real server, and the script and stale-reply tests | `integration`, under the integration tag, in `store/redis` and `telemetry/fleet` | Covered by the required check with no new job; affordable only if small |
| The suites on a three-node cluster | The same job if step 1 measures it small; else nightly | A cluster's creation is a few seconds of real time by itself (to measure) |
| Replicas and a failover (a primary killed, a replica promoted, the store's calls across it) | Nightly (`stress.yml`) | It needs real seconds of the cluster's own timeouts; it is where "after a failover" is finally shown |

The `integration` job has about 16 minutes of margin on a store pull request (38 min 41 s of 55 on pull request
272's run) and a runner lives an hour from boot (`devops`). **The time this adds is not known and is measured on
a runner in step 1** (`devops` runs a throwaway branch once on an m8g.2xlarge), before the coordinator rules
where each part goes. Nothing is added to `scripts/plan-survey.sh`.

On AWS each instance is new, so a fetched binary is a download per job, which is the network at job time;
baking it into the runner image removes that (one line in the image's package list, an image rebuild and a
Terraform apply: `devops`'s, needing the owner's sign-in). The plan's step 1 uses the fetch; the image is
`devops`'s to schedule if the test stays.

## 5. Steps, sizes, and what stops the builder

1. **Measure and report** (S; test code only, nothing merged that runs per push): the harness for one real
   server and for a three-node cluster on this machine and on a runner; the contract suite pointed at each,
   with the count of cases that pass unchanged, pass with (a) or (b), and are left to miniredis; the script and
   the stale-reply tests on a real server; the time of each on an m8g.2xlarge. A dated report to the
   coordinator. A case that fails on a real server and passes on miniredis is a FINDING (the store's, or
   miniredis's fidelity): reported with its case, not fixed.
2. **The node's client** (S to M, product; the two gaps of section 2), if ruled into this line: the cluster
   client and TLS with credentials, a contract case for each on the real cluster. To the coordinator before
   merge. Not a kernel store's SQL: whether it restarts criterion 3's count is the coordinator's call (it
   changes how a node reaches its ephemeral store, which the nightlies run only on miniredis).
3. **Land the per-push part** (S), sized by step 1's times and the coordinator's ruling on where each part runs.
4. **The nightly part** (M): replicas and a failover.

**The builder stops and comes back** if: no prebuilt Valkey binary exists for one of the two runner
architectures in the version ruled; the contract suite cannot be pointed at a real server without a sleep for
more than a handful of cases (then the suite's clock design is the question); a case fails on the real server;
the cluster's creation or the suite on it costs more than a few minutes on a runner; anything would have to be
added to a required check's path filter.

## 6. What this plan does not cover

MemoryDB itself (no test reaches AWS's service: its failover timing, its TLS endpoints and its ACLs are shown
only by a deployment); a transaction-mode proxy in front of the server; the Postgres half of a fleet. The
closest a test gets to MemoryDB is the same engine in cluster mode on loopback, and the plan says so wherever a
result could be read as more than that.
