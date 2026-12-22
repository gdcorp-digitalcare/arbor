# Scheduled work

What runs on a timer in loaapp/arbor, what it costs, what it has caught, and how to see what tonight would run.
Decided by the owner on 2026-11-14, after an audit of that day that read the runs' own job records. A figure
marked "estimate" says it was made by scaling a measured one.

## In short

- **Scheduled work costs no dollars.** The nightly Stress workflow and the Sunday mutation sweep run on the hyperv
  host, which is the owner's hardware: about 16,900 job-minutes a month (282 hours) before this change, nothing
  beyond power. loaapp/workspace and loaapp/loa-edge-services have no scheduled workflow. The dollars are
  pull-request CI (the AWS runners), which cutting scheduled work does not touch.
- **Only two kinds of scheduled run earn a timer:** the stress seeds, numbered by the day so that every night reads
  new ground on unchanged code, and the shuffle order, new each run. Everything else asked a settled question of
  the same tree again.
- **What the schedule has caught that a pull request did not**, in forty nights: one product defect (a terminate to
  a closing child left its live descendants open; the nightly Postgres stress, seed 2076800113, 11 November), the
  two-nodes lease race that showed in the nightly runtime stress in October, and a list of test flakes of order and
  timing. The mutation sweep found a P1 and a P2 on 13 November, in a run started by hand; its five scheduled runs
  all failed for tool or runner reasons. Nothing scheduled has found a thing that only time changes (a date, an
  expiring credential, an outside service): none of these jobs touches anything outside the repository.
- **Applied, the scheduled minutes fall from about 16,900 a month to about 8,000** at the pace of change of the
  week of the audit, and to about 4,200 in a month when the kernel does not change. The busiest moment falls from
  four jobs at once to three for seven minutes and then two.
- **The scheduled work's peak is one machine of 16 cores and 16 GB**, the host it already runs on.

## What runs when

One cron, in `stress.yml` (the nightly, 03:17 UTC). `mutation.yml` has none: a Stress run ending starts it, and its
plan goes on only after a Sunday's scheduled nightly, or by hand, and never while a Stress run is queued or in
progress (`scripts/sweep-gate.sh`; since 2026-11-16). "Weekly" means
the scheduled run of `stress.yml` that starts on a Sunday in UTC. GitHub starts that schedule hours late (08:11 to
11:40 UTC has been seen for a 03:17 cron), which is still the same UTC day, so the plan job reads the day when it
starts. A second cron for the weekly legs would start a second run at the same minute.

**Since 2026-12-12** (conductor, the owner's go): the hyperv host is retired and every stress leg, the survey, the
kept plans and the sweep run on the AWS pool (`loa-ci`), each on an instance of its own. So there is no start window
any more (the 2026-11-29 rule that a scheduled run from 06:00 UTC stopped at its plan, and that `stress-branch.yml`
dispatched nothing from 06:00 to 18:00, is gone), and the sweep no longer waits for a Stress run to end. The leg
timeouts are set from their first AWS runs.

**Two nights (conductor, 2026-12-15).** `store-fixes` is the release branch (the owner, 2026-12-15): stability fixes
land there and merge forward into main, features land on main only. EventBridge rules in the Loa CI account start
both nights, since GitHub's crons started hours late or not at all (main's Sunday 03:17 cron ran no run from
2026-11-29 to 2026-12-15, and is gone). At 03:00 UTC `loa-ci-nightly-schedule` dispatches `stress-branch.yml`, which
dispatches `stress.yml` on the release branch's head once a night whenever the branch exists (it no longer asks
whether the branch has commits main lacks: after a forward merge it has none). At 04:20 UTC
`loa-ci-main-nightly-schedule` dispatches `stress.yml` on main. Both take `nightly=true`, with the weekly legs on
Sundays (UTC). The Sunday mutation sweep follows main's night only, since a run started by another run's end
sweeps main's head (`scripts/sweep-gate.sh`); the release branch's sweep is the dispatch at the end of its count. Each night has its own spend line in `stress.yml`'s guard: main's stops at $120 of the month and the
release branch's at $140, so once the month passes $120 main's night goes quiet first and says so, a failed spend
guard, never a skipped run. The owner raises the AWS cap rather than change the lines (conductor, 2026-12-15). A dispatched run always runs the plan
survey, so the branch's night is the three stress legs, the survey and the kept plans: about 2 h 15 to 3 h, as main's
weekday night. A red run there is backend's to read first.

The hyperv host's heavy lane (`.github/actions/heavy-lane`) is held by a Stress run from its first leg to its last:
about 2.5 to 3 hours on a weekday night and about 5.5 with the weekly legs (the shuffled suites alone about 50
minutes, then the stress legs together, `stress (sqlite)` the longest at 4 to 4.5 hours, then the survey). Main's
06:23 and 18:23 full runs need it for the ledger's plan survey, which waits up to 6 hours for it (since 2026-11-23;
it gave up at 150 minutes behind two weekly runs back to back, issue 666). A job that still gets no turn ran nothing:
`rerun-lost-runner.yml` reruns it once, and the scheduled verdict opens no issue for it; a second lane timeout opens
the issue naming the lane, never the merges. devops starts a run with the weekly legs by hand only when it will have
ended before the next 06:23 or 18:23 full run; otherwise without them, or after that run (coordinator, 2026-11-23).

| Leg | Runs | Minutes a month before | Minutes a month after |
|---|---|---|---|
| `shuffled (integration)`: the integration suite under -race, shuffled | Sundays, once through (`-count=1`, was 3) | 1,155 | about 55 (estimate: a third of 38 minutes, 4.33 times) |
| `shuffled (unit)`: the unit suite under -race, shuffled | Sundays, once through, in the same run | 942 | about 45 (estimate) |
| `stress (memory)` | nightly, 500 seeds (was 2,000) | 4,575 | about 1,150 (estimate: a quarter) |
| `stress (sqlite)`, 200 seeds at 150 operations | Sundays | 3,937 | about 560 |
| `stress (postgres)`, 500 seeds | nightly, unchanged | 2,143 | 2,143 |
| `stress (runtime)`, two nodes, 100 seeds | nightly, unchanged | 213 | 213 |
| `plan survey` | nightly, only when its inputs changed since its last green run | about 760 (estimate) | about 650 now, none when quiet |
| `kept plans`: the planes' and modules' statements, kept plans against fresh (K-23) | nightly, after the plan survey, `ARBOR_KEPT_PLANS=full` | none (new 2026-11-17) | about 300 to 600 (estimate: 555 s a night on the M5 Pro, the host up to twice that) |
| mutation sweep | Sundays after the nightly, two shards at once, only the target files whose inputs changed since they were last swept green; by hand as before | 3,230 | up to 3,230 now, none when quiet |

Why each is where it is:

- **The shuffled suites** are the only place the integration suite runs under the race detector and in a shuffled
  order. Three passes a night found test flakes, not defects, so one pass a week is kept. They are not folded into
  the pull request's checks: a shuffled required check turns an old order-dependence in one test into a red check
  on someone else's pull request.
- **Memory stress** stays nightly because new seeds each night are the point. It shares its model, and its failing
  seeds, with the other stores (on 7 November one seed failed on all three), and it is the largest line, so its
  budget is 500 seeds. The seed count of each store is the budget (2,000 by default, or the dispatch input) divided
  by a scale: memory 4, sqlite 10, postgres 4, runtime 20. The first seed is still numbered by the day.
- **SQLite stress** adds the SQL over the memory store, and the seeds it failed on failed on memory the same
  nights, so it runs weekly.
- **Postgres stress** is the different engine (stored procedures, notify) and the job that found the P1. **Runtime
  stress** is seven minutes and samples the cross-node races a pull request cannot.
- **The plan survey** is deterministic: a plan does not change on an unchanged tree. It cannot move to the pull
  request, since its full size took 17 minutes on a runner, so the nightly runs it only when something it reads
  has changed.
- **The mutation sweep** changes only with the code or its tests; a rerun of unchanged files re-answers the same
  question for four hours of four runners.

## Main's whole suite, twice a day (since 2026-11-17)

Main's full run is a workflow dispatch of `ci.yml`, started at 06:23 and 18:23 UTC by an EventBridge rule in the loa-ci
account (loaapp/loa-ci, `runners/ci-full.tf` and its README's "Main's full CI run": the nights' connection, the
owner's fine-grained token for loaapp/arbor with Actions: read and write only, kept in the account's connection,
never in the repository). Until 2026-12-18 a systemd timer on the hyperv host made the call. GitHub's own cron, `23 6,18 * * *`, starts
seven to nine hours late in this organization (the 18:23 of 2026-11-17 had not started six and a half hours on), so
it is the fallback only: a scheduled run skips its suites when a dispatched run on main started in the eleven hours
before it, and `go` names that run. A call GitHub refuses is retried for two hours, and its alarm says so. By hand:
`gh workflow run ci.yml --ref main`. The run is main's whole go suite and
integration, on the AWS runners, with the plan survey's whole grid when `store/postgres/` or `store/plantest/`
changed since the last green scheduled run. A merge to main no longer runs either suite; its run keeps the light jobs
(sdk, client, web, build), and `go` says the suites are scheduled. The owner's decision of 2026-11-17, to keep
November's AWS spend within $150. While the rule is off or its call fails, main's full run is the fallback cron alone:
it still runs twice a day, four to nine hours late.

## Integration is a nightly and a release gate, not a merge gate (since 2026-11-19)

The owner's decision of 2026-11-19: a pull request's required checks finish within 15 minutes of its push, queue
included, at p90. So integration (every package under `-tags integration`) and the plan survey never run on a pull
request; the job `integration` is skipped there, and a skipped required check counts as passed. They run:

- in main's full run, twice a day (above), whose red verdict opens or updates the `ci-scheduled` issue;
- as a release gate: `release.yml` builds nothing for a tag until the integration job has passed on the tagged
  commit. With no such run, its job `integration on the tagged commit` dispatches one (`ci.yml` with
  `only=integration` on the tag) and fails, naming the run to wait for; that run's green completion starts the
  release again;
- by dispatch, on any branch: `gh workflow run ci.yml -R loaapp/arbor --ref <branch> -f only=integration`, the run
  listed at `https://github.com/loaapp/arbor/actions/workflows/ci.yml?query=branch%3A<branch>+event%3Aworkflow_dispatch`.
  tsar asks for one on a pull request that touches a store, a schema or a procedure before giving the merge word: a
  review step, not a required check. The plan survey runs in it when the stores changed since main's last green
  full run.

How long a pull request waits is read once a day (`ci-latency.yml`, 07:41 UTC, on the host's light runner): the
trailing seven days' p95 from push to last required check, reruns after a lost runner included and named, for
kernel-wide pull requests (six or more go legs) and the rest. The owner's aim, not a gate: under 20 and 15 minutes.
Over either (ten runs or more), it opens or comments on one issue labelled `ci-latency`; back under both, it closes
it. Its window starts no earlier than the eight legs' landing (pull request 466).

The go suite stays on every pull request, under `-race`, in up to eight legs on AWS (the root package in two,
`store/sqlite` in two, `tests/scenarios`, the other `tests/`, usecase's walks, and the rest), so that its longest leg
is about ten minutes at p90.

A pull request's run tests only what its change reaches: `changes` runs `scripts/affected` on the pull request's
files. A Go file or an embedded file reaches its package and every package whose test build imports it; a
`_test.go` file, or a file a test opens by path (testdata, `docs/`, `web/`, `client/`), reaches only that package's
tests. The toolchain, CI, the shared test helpers, `sdk/`, `examples/` and a Go file in no package run everything;
the list is pinned by the package's test. A leg with nothing to test does not start. Measured on the 68 pull
request runs of 2026-11-17: the selection keeps 68% of the go suite's test time and 63% of integration's on a
change of code (18 of the 68 were documents only, which ran no suite before either).

A red scheduled run opens one issue labelled `ci-scheduled`, or comments on the open one, naming the merges since
the last green full run (job `scheduled`); the first of them to have broken main fixes it first. A green one
closes it. devops's watch tells tsar.

## When the inputs are unchanged

A scheduled run whose inputs are unchanged since its last green run says so and ends in seconds. It applies to the
plan survey and the mutation sweep. It does not apply to the stress jobs, whose input is the day's seeds, nor to the
shuffled suites, whose input is a new order each run.

"Unchanged" is by content, never by history, and is computed by `scripts/scheduled-inputs.sh` from git objects at
the commit the run starts on:

- **The plan survey**: the tree hashes of `store/postgres` and `store/plantest` and the blob hashes of
  `scripts/plan-survey.sh`, `go.mod` and `go.sum` (the Go and embedded-Postgres versions), hashed together. The
  survey job saves a marker in the Actions cache, `plan-survey-green-<identity>`, as its last step and only when its
  test passed. The plan job looks that exact key up without downloading it.
- **The mutation sweep**, per target file of `mutation/targets.tsv`: the file's blob, the tree of its package
  directory (its tests live there), the tree of `mutation/`, `go.sum`'s blob and the target's test command. After a
  sweep whose report job succeeded, the report job saves one cache entry, `mutation-swept-<run>-<attempt>`, listing
  the last green identity of every target ever swept (the previous marker's rows, with this run's replacing them). A
  scheduled plan reads the newest such entry and sweeps the targets whose identity differs or is not listed, over as
  many shards as it has files, up to six. A target counts as swept green when every planned shard's record lists it
  as done (not a failed baseline, not a tool that broke) and the results hold a mutant of it. Surviving mutants do not
  stop it counting: they are the sweep's finding, not its failure.

A cache entry GitHub evicts (unused for seven days, or over the repository's allowance) is a miss, and the leg runs
again, which is safe. What the identity does not cover: the packages a test command names besides the target's own
(`./runtime/` for a `domain/` file), so a change there alone does not re-sweep it; a manual run of the file does.
A run by hand always sweeps what it is asked to and runs the survey.

## Seeing what tonight would run

Run Stress by hand with `plan_only` set (`gh workflow run stress.yml -f plan_only=true`, or Actions > Stress > Run
workflow). The `plan` job prints a line per leg, whether it runs and why, in its log and in the run's summary, and
the run stops. A run by hand otherwise does everything a Sunday does, with `weekly` set to false to leave the
weekly legs out. A scheduled mutation run prints what it selected, or that nothing changed, in its `plan` job and
summary. The same decisions can be made on a laptop: `scripts/scheduled-inputs.sh` has `survey-id`, `mutation-ids`,
`mutation-select` and `plan-stress`, and `--rev` names a commit other than HEAD.

## Where the scheduled work runs

All of it runs on the hyperv host, four runners sharing 16 cores and 16 GB. The integration suite under -race is
the largest single job, about 10 GB, which is why the shuffled suites run one at a time before the stress jobs. The
one real collision was the Sunday sweep meeting a nightly: under its own Sunday 17:43 UTC cron GitHub started the
sweep on Monday morning in three weeks of four, beside that day's nightly, and on 2026-11-15 its six shards held all
four runners for over four hours while pull requests' light jobs found none. Since 2026-11-16 the sweep is started by
Sunday's nightly ending and runs two shards at once: it begins when the runners come free, leaves two for the light
jobs, and is done before the next nightly starts. A Sunday whose nightly never runs sweeps nothing; the marker
carries those files to the next Sunday.
