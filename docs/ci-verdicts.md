# CI verdicts

A step's verdict is its test's, never a pipe's last command, a wrapper's, or a swallowed error; and a required check
is pinned to its source.

What runs on a schedule, when, and why (the shuffled suites and the SQLite stress weekly, the plan survey and the mutation sweep only when their inputs changed) is in `docs/scheduled-work.md`.

This came out of the nightly stress run of 2026-11-13. Its two test steps ran `go test … 2>&1 | tee log` in a `run:`
step with no `shell:`, and GitHub runs such a step as `bash -e {0}`, without pipefail, so the step took tee's status
and the nightly reported green over failed tests (`TestStressConcurrent` on the memory store) for an unknown time.
The same day every workflow, composite action and CI script of loaapp/arbor, loaapp/workspace,
loaapp/loa-edge-services and loaapp/loa-ci (with the runner bootstrap on its `overflow` branch) was read for the
same family of hole. This page is the rule, the checklist a workflow change is reviewed against, what was found
sound and why, and what became of each finding.

## Reviewing a workflow change

Read each step with the shell it really runs under, and ask of each of the eight families whether a failing test,
build or check could leave the step, its job or the required check that rests on it green.

1. **Pipes.** A `run:` step with no `shell:` (and no `defaults.run.shell`) is `bash -e {0}`: no pipefail, so
   `cmd | tee`, `| tail`, `| head`, `| grep`, `| jq` take the last command's status. Only an explicit `shell: bash`
   gives `bash --noprofile --norc -eo pipefail {0}`. A composite action must name its shell, and `bash` there has
   pipefail. A script has what its own `set` line says, and `bash script.sh` ignores the flags on its shebang. Make
   is `/bin/sh` without pipefail. Put `set -o pipefail` in the step that pipes a test, or `shell: bash` on it.
2. **The trap the other way.** Pipefail is not harmless everywhere: `producer | grep -q` and `producer | head` stop
   reading early, the producer dies of SIGPIPE (status 141), and under pipefail the pipeline fails though grep
   matched. Inside `if !` that flips the answer. Tested on 2026-11-13: arbor's documents-only decision, with
   `go.mod` first in a list of 4,000 paths, answered documents only under `bash -eo pipefail` (the whole suite
   skipped, `go` green), and `seq 1 2000000 | grep -q '^1$'` answers no match. So never turn pipefail on for a
   whole workflow (`defaults.run.shell: bash`) without reading every pipe in it; set it per step, and where a pipe
   decides something use a reader that reads everything (`grep … >/dev/null`, `sed -n '1,50p'`).
3. **Swallowed errors.** `|| true`, `|| :`, `|| echo`, `set +e`, `; exit 0`; a command substitution nested in an
   argument (`x="$(a $(b))"` hides `b`'s failure even under `-e`: assign `b` first); `if cmd; then`, `&&`/`||`
   lists and functions called in them, where `-e` does not stop; `&` without a `wait` whose status is checked; a
   loop whose status is its last iteration's.
4. **Conditions.** `continue-on-error: true` on a step or job; a gate job with `if: always()` or `!cancelled()`
   must test each of its needs with `= success`, never `!= failure` (which lets `cancelled` and `skipped` through),
   and every need it relies on, not some.
5. **Wrappers.** A `go run scripts/x.go` wrapper must exit with the child's code on every path; a make recipe must
   not start with `-` or end in `|| true`; package.json scripts must not chain with `;`; `xargs`, `find -exec`,
   `timeout` and `nohup` each have exit rules of their own to check.
6. **Skips.** Branch protection counts a skipped required check as passed. For each required check, list every
   condition under which its job is skipped, and say which job then answers for it and how it tests the real
   result.
7. **Tests that do not run.** A `-run` pattern that matches nothing exits 0; a build tag that excludes every file
   drops a package from `./...` silently; `go test $(cat list)` on an empty list tests the current directory or
   nothing; shards must cover `go list ./...` exactly; `--passWithNoTests`, `--if-present` and filters can make an
   empty run green; a test that skips where a tool is missing passes without running (the must-sandbox action
   exists for bubblewrap).
8. **Reruns and reports.** A rerun must never turn a real failure green: arbor's `rerun-lost-runner` reruns only
   the first attempt, and only when every failed job lost its runner. A report job that runs `always()` must not be
   what anyone reads as the sweep's verdict. And a failed required check is read before it is rerun: a rerun that
   passes proves nothing about the first attempt (docs/flakes.md).

And a required check is pinned to its source: in branch protection each required context names the GitHub Actions
app (id 15368), so a commit status of the same name posted by anything else does not satisfy it.

## What was found sound, as of 2026-11-13

| Repository and file | What rests on it | Why it is sound |
|---|---|---|
| arbor `.github/workflows/ci.yml`, job `go` | the required check `go` | It always runs and tests `go-suite` or `documents` with `= success`, so a cancelled or skipped suite is red; when `changes` fails its outputs are empty and every suite runs (the jobs use `!cancelled()`, not `success()`). |
| arbor `ci.yml`, step `has a green run tested this tree` | `go` on a push to main | It needs the exact git tree hash and a pull request run `completed success`. Such a run can skip `go-suite` only on the documents-only path, which is the answer main's own run would give; every error in the step leaves `tested_by` empty and the suite whole. |
| arbor `ci.yml`, step `no package near its timeout` of job `integration`, `scripts/package-times.sh` | main's full run, a release's gate, a dispatch | Reads the log the test step writes (`tee`, under `pipefail`, so the step's status is `go test`'s) and prints the ten slowest packages on every run, fails when any package took 90% of the per-package timeout or more, and warns (`::warning`, job green) at 70% (conductor, 2026-12-14). The timeout is one number, `INTEGRATION_TIMEOUT_MINUTES` at the workflow's top, which the test step passes to `go test` and the guard reads. A log with no package time fails the guard, and it runs after a failed test step too (it names the slow packages beside the failed one) but then never fails for want of a time; the steps after it run only when both passed. Owner `devops`. |
| arbor `ci.yml`, step `plan survey, whole grid` of job `integration` | main's full run, a release's gate, a dispatch | Since 2026-11-19 integration never runs on a pull request (`docs/scheduled-work.md`), so neither does this step: it runs in main's full run and in a dispatched one (by hand, or by `release.yml` for a tag), when `store/postgres/` or `store/plantest/` (the helpers the survey shares with the plan tests) changed since main's last green full run or that is unknown (`changes`, output `survey`), only after the step before it passed. It runs the survey's whole grid and the probe of a commit's reads of the messages it names at its full size: 262 s and 1,042 s on an m8g.2xlarge (pull request 227's run), 1,305 s for the step. `scripts/plan-survey.sh` exits with `go test`'s code and fails when the test's own PASS line is absent, since `go test -run` of a renamed or skipped test exits 0. A failure is a changed plan (the test asserts a checked-in list of cells); owner `backend`. |
| arbor `ci.yml`, job `plan survey, the ledger's page` (`plan-ledger`) | main's full run, a dispatch (not `only=integration`) | `scripts/plan-survey.sh 60m ledger`: `TestAnActorLedgerPageIsReadFirstOnEveryStatisticsState` (K-76) at 10,000 and 30,000 rows on every state of the statistics (its 1,000-row cells run in `integration`'s ordinary step), always on the hyperv host's heavy lane, whatever `CI_HEAVY_RUNNERS` says (an AWS instance lives under the hour, and the test ran past 50 minutes on one); 700 s on the M5 Pro, 1,934 s on hyperv-i9-3. The script fails when the test's own PASS line is absent. Part of the scheduled verdict. A failure is an actor ledger's page that reads the ledger; owner `backend`. |
| arbor `stress.yml`, job `plan survey` | the nightly | `scripts/plan-survey.sh 100m all`: the same two tests, the survey's whole grid and the probe's full size, and the ledger's page above, after `stress` whatever its verdict, on one runner, through the same script, and only when its inputs have no green run recorded (`docs/scheduled-work.md`). A failure is a changed plan; owner `backend`. |
| arbor `ci.yml`, the shards | `go` | Since 2026-11-19 up to eight legs on AWS, each started only when the change reaches it: `root-1` and `root-2` (the root package dealt out by `scripts/goshard.go`), `tests` (the other `tests/...`), `walks` (usecase's walks), `scenarios`, `sqlite-1` and `sqlite-2` (`store/sqlite` dealt out the same way: 710 to 842 s under `-race` as one package in the `rest` leg, the leg's whole length; `go` verifies its two records as it does the root package's) and `rest`. Root package, `tests/scenarios/...`, the other `tests/...`, `usecase`, `store/sqlite` and the rest partition `go list ./...` (no package at `tests/` itself); `usecase` and `store/sqlite` leave the rest's list by their exact import paths (`grep -v -x`), so a package beside them stays; `test -s` stops an empty list; `go list` prints a broken package too, so the unguarded pipes lose none. `usecase` is cut by name: its walks (`USECASE_WALKS`, `^TestWalk`, written once at the workflow's top and pinned by `TestTheWalksAreNamedTestWalk`) as the second step of the leg `go (root-2-walks)` (a leg of their own, `go (walks)`, until 2026-11-16), the rest of it as a step of the `rest` leg, never a `-skip` that would reach every package of that leg. Two ceilings, read from the runners' logs (tsar, 2026-11-14): `usecase` without its walks under 90 s in `rest`; the walks inside five minutes, and a word to tsar when they pass three. Measured on pull request 216 (run 43582009360), the walks then a second step of `tests`: `usecase` without its walks 16.3 s (the step 38 s with its listing and build), the walks 94.8 s (the step 151 s); the legs `tests` 6 min 41 s, `root-2` and `scenarios` 6 min 14 s, `root-1` 4 min 46 s, `rest` 3 min 44 s (7 min 16 s before the split). That made `tests` the longest leg, hence the leg of its own. As a leg (run 43582861548, all on AWS runners): the walks 96.4 s, their step 190 s, the leg `go (walks)` 3 min 35 s; `usecase` without its walks 18.9 s, its step 44 s; `tests` 4 min 12 s. The longest leg that run was `rest` at 7 min 48 s on an AWS runner (it was on the faster host in the run before), which is `store/sqlite` (235 s), `loop` (141 s) and `store/memory` (131 s), not `usecase`. |
| arbor `scripts/goshard.go` | `go` | `run` (the root package's shards, by index) and `runsplit` (`usecase`'s two sides, by name) exit with `go test`'s code and fail when what ran is not what they planned; `runsplit` fails before it runs anything when either side is empty, so a pattern that matches none of the tests, or all, fails on both sides. `verify` fails unless the shards saw one list, ran the list exactly, each test once, and none ran nothing; it never asks how the names were dealt, so `go` verifies the root package's two records and `usecase`'s two the same way, each in a step of its own, and a missing record fails it. |
| arbor `Makefile` `build`, `release` | `build`, releases | No pipes; `release` loops under `set -e`. |
| arbor `sdk`, `client`, `web` package scripts | `sdk`, `client`, `web` | `vitest run` with no `passWithNoTests`: no test files is a failure. |
| arbor `.github/actions/*` | every job that uses them | Each step names `shell: bash`; must-sandbox fails a runner that cannot sandbox, and then sets `ARBOR_REQUIRE_SANDBOX=bubblewrap` for the job's later steps: the tests' sandbox helper fails where it would have skipped (the helper's half is `cli`'s, a P1 of 2026-11-14; until it reads the variable, a confinement test can still skip unseen on a runner). must-tools does the same for the tools the tests need: each job names what its setup provides (`git`, `node`, `bash`, `python3`, `tsc` at `sdk/node_modules/.bin/tsc`, `sdk-types` as the `.d.ts` files under `script/tsgen/sdkdts`), the action proves each by running it (a tool not found is missing, one that fails `--version` is broken), checks every name before failing, and then sets `ARBOR_REQUIRE_TOOLS` for the job's later steps. The names come from `tooltest/names.txt`; a name not in it fails the job, so the action and the helper cannot drift apart. A job that runs Go tests declares exactly what its setup gave it, and no more. |
| arbor `stress.yml` patterns | the nightly | `TestStress` matches the stress tests of `store/memory`, `store/sqlite` and `store/postgres`, `TestStressTwoNodes` four tests in `runtime`; a seed count of 0 falls back to the default. |
| arbor `mutation/run.sh`, `report.py` | the weekly sweep | A failed plan, a dead or refused shard, a failed baseline or a tool that broke leaves the run red; a named file that is not a target now fails the shard. |
| arbor `scripts/rerun-lost-runner.sh` | reruns of CI | First attempt only; every failed job must have run on a runner of ours, have no failed step and carry the lost-communication annotation; every error leads to no rerun; attempt 1 stays on the run. |
| arbor `release.yml` | releases | Publishes only a commit whose CI run completed `success`; no job name collides with a required check. Its smoke step fails unless the built binary reports the tag and `sdk-types: embedded` (`arbor --version`, since 2026-11-14: a release once shipped could carry no SDK declarations and nothing said so); the required `build` job makes the same check on every pull request. |
| workspace `.github/workflows/ci.yml`, `.github/scripts/go-test-report.sh` | the required check `check` | One job, no conditions; the script keeps `go test`'s status and ends with it. |
| loa-edge-services `workers/sandboxes/scripts/explore.mjs` (gather), `check-image.sh` | the explorer, the image | Both decide from data; a SIGPIPE under their pipefail could only make a false red. |
| loa-edge-services `scripts/rerun-lost-runner.sh` | reruns of CI | The same script as arbor's; its summary job, `Sandboxes explorer`, recomputes the verdict from every part's output. |
| loa-ci `runners/templates/*` (`overflow`) | every job on an AWS runner | Boot timers only power an instance off (a red job); no job hooks are configured. |

## What was found, and what became of it

- arbor `stress.yml`, both test steps: `go test … | tee` under the default shell, the nightly green over failures.
  Fixed by pull request 148 (`set -o pipefail` in each step).
- arbor `mutation/run.sh`: a manual sweep naming a file that `mutation/targets.tsv` does not list mutated nothing
  and passed. The shard now stops before its first mutant and names the file (branch `ci-audit-fixes`).
- arbor `rerun-lost-runner.yml`: the script's output went through `tee` under the default shell, so a failing
  script left the step green and a lost runner unrerun. It runs under `shell: bash` now (`ci-audit-fixes`).
- arbor `ci.yml`, the documents-only decision: correct under the default shell, wrong under pipefail (family 2), and
  a pull request's file list stops at 3,000 without saying so. It reads the whole list now, says why beside it, and
  takes 3,000 lines or more as unknown (`ci-audit-fixes`).
- arbor `ci.yml` and workspace `ci.yml`, gofmt: `gofmt -l $(git ls-files '*.go')` hid a failing `git ls-files`.
  The list is taken first (`ci-audit-fixes` in both repositories).
- arbor `Makefile` `lint`: `gofmt -l . && go vet` never failed on an unformatted file (local gate only). It does
  now (`ci-audit-fixes`).
- arbor `scripts/rerun-lost-runner.sh`: `go` is not counted as a failed job, though it also runs goshard verify;
  kept, with the reason beside it.
- loa-edge-services: `main` had no branch protection and no ruleset, so no check was required, pull requests could
  merge red and commits were pushed to `main` directly; `deploy` needed only `validate`. Being protected. Its two
  change-detection steps hold `git diff | grep -q`, sound today and wrong under pipefail (family 2).
- workspace: the required check `check` was not pinned to an app. Pinned to GitHub Actions on 2026-11-13.

## The hyperv host's runners, read on 2026-11-13

The host's runner configuration is in no repository. It was read through winbox on 2026-11-13, as `vmadmin`, with
nothing changed.

- Four runners, `/home/runner/actions-runner` (hyperv-i9-1) and `/home/runner/actions-runner-2`, `-3`, `-4`, each a
  systemd unit running `runsvc.sh` as `runner`, identical but for the directory.
- No job hooks: no `ACTIONS_RUNNER_HOOK_*` in the units, the runner directories, the host's environment files, the
  `runner` user's shell startup files or the running listeners' environments. No environment beyond `LANG` (each
  runner's `.env`) and the `PATH` in `.path`. So nothing on the host stands between a step and its verdict.
- Each unit has `OOMPolicy=continue` and `Restart=on-failure` (a drop-in of 2026-11-12): a process killed for memory
  does not take the runner offline. A test process killed that way ends its step with a failure (`signal: killed`),
  which is the job's own failed step, and the lost-runner rerun never touches a job with a failed step. Only if the
  kernel kills the runner's own worker does the job end with no failed step and the lost-communication annotation;
  that is rerun once, on a first attempt only, and attempt 1 stays on the run. The pool action's memory reading on
  every heavy job is what tells the two apart.
- `.env` and `.path` are owned by `runner` and writable by it (0664), and jobs run as `runner`, so a job could change
  the environment of later jobs on that runner. Changing the files' owner or mode would not close it: the directory
  is `runner`'s, and so are the runner's binaries, its work directory and the user's shell files. Every job on the
  host is this organization's own code from a private repository; what would close it is a runner per job, as on
  AWS, and that is not worth its cost here. Recorded so it is known, not fixed.

- The VM's memory was Hyper-V dynamic memory until 2026-11-13 (the owner's and winbox's finding that day): 16 GB
  were reserved, but the host took back what the guest was not using, down to about 3 GB at times, and gave it
  back on demand. A guest whose memory is being handed back under load swaps while the balloon catches up, whatever
  its own totals say. Every memory figure read inside that guest before the change is provisional: the peaks of
  the integration and unit suites, the swap beside two suites at once (the 61-minute integration run and its 876
  failed subtests), and the ceiling of two heavy jobs drawn from them. The owner asked for a fixed 16 GB; what the
  host can take is measured again after it (a steady total and no active balloon, read from a job) before any plan
  changes.

## The AWS pool's two speeds, measured on 2026-11-14

The pool's list of instance types held four of Graviton3 and 4 (c7g, c8g, m7g, m8g, all `.2xlarge`) and, as
overflow, two of Graviton2 (c6g, m6g). Spot chooses by price and capacity, so a job sometimes drew a c6g. The same
work on each (a job's type is the "Instance type:" line of its "Set up job" step):

| Work | m8g.2xlarge | c6g.2xlarge |
|---|---|---|
| `integration`, package `store/postgres` | 806 s (pull request 196) | killed by its 20-minute timeout at 1,201 s (pull request 202, attempt 1) |
| `go (rest)`, the leg | 468 s (run 43582861548) | 735 s (run 43582163828) |
| `store/sqlite` under `-race` | 235 s | 440 s |
| `loop` under `-race` | 141 s | 279 s |
| `store/memory` under `-race` | 131 s | 248 s |
| `usecase` under `-race`, whole | 128 s | 214 s |

A c6g is 1.5 to 1.9 times slower on these suites, so every time limit in CI (a package's timeout, a leg's
ceiling) was two numbers by the draw. Decided (tsar, 2026-11-14): the two Graviton2 types leave the list
(loaapp/loa-ci, `runners/variables.tf`). It costs about nothing: a c6g is a little cheaper an hour and takes much
longer. What it may cost is spot having two fewer types to choose from, so more on-demand fallbacks in a busy
hour; `devops` counts them for a day beside the day before. Every figure in this document from 14 November on
is a Graviton3 or 4 figure unless it says otherwise, and a time read from a runner is quoted with its type.

## A Go cache kept between AWS runners, measured and declined on 2026-11-17

An AWS runner is an instance per job, so every go leg compiles and tests from a cold Go cache. Kept in GitHub's
Actions cache (no AWS resource, no dollars), saved by main's scheduled runs and restored read-only by pull
requests, it would let a leg reuse what main's last scheduled run built and tested. Measured before building it:
the `go (rest)` leg (134 packages under `-race`), its cache seeded at main as it was twelve hours earlier (41
merges behind: a scheduled run's cache is up to twelve hours old), then six legs at main's head at once, three cold
and three restoring the cache first, all on m7g.2xlarge (run 44100931272):

| | Leg (s) | Mean | Packages from the cache |
|---|---|---|---|
| cold | 864, 844, 848 | 852 s | 0 of 134 |
| warm | 825, 817, 813 | 818 s | 13 of 134 |

The restore took 7 to 8 s and the cache was 284 MB compressed (1.5 GB on disk). Warm is faster by 34 s, about
26 s net of its restore: 3% of the leg, about $6 a month at the pull requests' pace. A cache twelve hours and forty
merges old is mostly stale, the heavy packages build on nearly everything a change touches, and the import-graph
selection (`scripts/affected`, `docs/scheduled-work.md`) already skips the packages a cache would. Main's warm
`go (all)` on the hyperv host agrees: 81 of its 114 packages came from its cache, but they were 10% of the suite's
test time. Declined (tsar, 2026-11-17): 3% is not worth a cache, the pruning of its twice-daily keys, and an argument
about staleness. Measure again only if a leg's compile becomes a large share of it, or the scheduled run's cache
grows much fresher than twelve hours.

## A package's time against its timeout (2026-11-14, thresholds 2026-12-14)

The integration job's timeout is per package, 1,200 s (`INTEGRATION_TIMEOUT_MINUTES`), so a package that creeps is
seen only when a slow runner kills it: `store/postgres` ran 853 to 877 s and crossed 1,200 s on a c6g (pull request
202). The step `no package near its timeout` prints the ten slowest packages on every run, warns at 840 s (70%) and
fails the job at 1,080 s (90%) (conductor, 2026-12-14; 50% and 60% when it was first written); the cure is a
cheaper or a split package, never a longer timeout. It reads the test step's output only, so the plan survey's own
`store/postgres` time later in the same job (1,507 s under its 60 m limit in run 49226568423) is not counted.

The thresholds read against main's last three green integration runs, the test step alone (the pool's types since
the Graviton2 types left it; the c7g and the m7g are the slowest of them on this suite):

| Run | Type | `store/postgres` | `store/postgres/plans` | root | Guard |
|---|---|---|---|---|---|
| 49226568423 (2026-12-14 06:23Z) | m7g.2xlarge | 883 s, 73% | 591 s, 49% | 490 s, 40% | warns |
| 49146463064 (2026-12-13 18:23Z) | c7g.2xlarge | 881 s, 73% | 588 s, 48% | 487 s, 40% | warns |
| 49076353224 (2026-12-13 06:23Z) | m8g.2xlarge | 683 s, 56% | 472 s, 39% | 406 s, 33% | passes |

So on the slowest types `store/postgres` already sits in the warning band, 200 s under the failure: the warning is
the signal to make it cheaper or split it before it reaches 1,080 s.

## A test that skipped on every run: the SDK's declarations (found 2026-11-14)

`TestDeclarationsTypecheck` (`script/tsgen`) typechecks a bundle against the declarations the node serves. It
skips when no `tsc` is found or when the declarations are not built (`make sdk-types`; they are generated and not
committed). No job built them, so it skipped on every run, unseen, since CI runs without `-v`: one verbose run on
a runner, in the go legs' environment, printed `tsgen_test.go:81: SDK declarations not built (make sdk-types)`
and `--- SKIP`. `cli` found it by reading every skip in the tests (`docs/2026-11-14-report-test-skips.md`). With the
declarations built the test passes (run on the M5 at main). Since then every job that compiles the package builds
them first (the step `build the SDK's declarations`, 1.5 s), and the tests' helper fails the test where CI has
declared them and they are absent (`ARBOR_REQUIRE_TOOLS`, `cli`'s half). The rule this document opens with had
the case in its checklist; the checklist was applied to steps and scripts, and nobody had read the tests' own
skips against what CI provides.

The tools follow the same shape as the sandbox. A job that runs Go tests names the tools its setup provides in the
step `must-tools` (after the SDK's install and `make sdk-types` where it has them), the action proves each one on
the runner by running it and fails the job by name where one is missing or broken, and the variable it then sets
makes a test that would have skipped for want of one of them fail. A skip of a tool the job did not declare is
still a skip, so a job that gains a setup step gains its name in the same change.

## What could not be read

Nothing, as of 2026-11-13.
