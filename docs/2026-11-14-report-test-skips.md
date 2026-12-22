# The tests that skip, read on 2026-11-14

**Report · stands · written by the owner with Claude sessions.**

Changed 2026-11-14 (branch `required-tools`): every skip of category (a) goes through one helper,
`tooltest` (`ARBOR_REQUIRE_TOOLS`), the two silent `return`s among them now a visible skip or a
failure; `ARBOR_REQUIRE_SANDBOX` takes a comma-separated list; category (b)'s Seatbelt rows are
made concrete for the owner below.

A reading of every test in the repository that can pass without running, made on 2026-11-14 on
branch `required-sandbox` (stacked on `push-refuses-protected`, which contains `main` of that
day). It is a reading on that date: tests added later are not in it.

How it was produced: `git grep -n -E "t\.Skip|Skipf|SkipNow|\.Skip\("` over every Go test file and
contract suite, then `git grep` for the conditions a test branches on without skipping
(`exec.LookPath`, `os.Getenv`, `runtime.GOOS`, `testing.Short()`, the race build tag, an early
`return` after a `t.Log`). Each hit was read in place. What CI provides was read from
`.github/workflows/ci.yml` and `.github/actions/must-sandbox` (read only). The counts of tests gated
on git were measured on this Mac by running the packages with `PATH=/bin` (no git) and counting the
tests `go test -json` reported as skipped.

The sandbox's skips are not in the lists below: they are owned by one helper now,
`module/coding/sandboxtest`, which turns a skip into a failure where `ARBOR_REQUIRE_SANDBOX` names
the missing strategy. The variable is a comma-separated list of strategy names (spaces trimmed,
empty items ignored): a strategy in the list that is missing or refused fails, saying what its
probe answered; a strategy not in it skips as before; a name in it that no probe answers for fails
every test that consults the helper. CI sets `bubblewrap` after its `must-sandbox` step; a nightly
run on a Mac will set `seatbelt`. On this Mac, with the variable set to `bubblewrap`, six tests
fail that would otherwise skip or omit bubblewrap:
`TestShellRunsOneCommandInTheWorkspace`, `TestGitInAConfinedShellOnlyReads`,
`TestTheBrowserRunsInTheWorkspace`, `TestAWorkflowACommandCreatedUnderBubblewrapIsNotPushed`
(`module/coding`), `TestTheNodeReportsItsSandboxes` (the root package) and
`TestRunSetsTheLocalWorkspace` (`cli`). With `seatbelt` they all pass (the Seatbelt subtests run);
with `seatbelt,bubblewrap` the Seatbelt subtests run and pass and the same six fail by name for
bubblewrap. The strategies are whatever the machine's probes name, so there is no file of known
strategy names.

## (a) CI is supposed to have it, and a skip would be silent

All of these go through `tooltest` now (2026-11-14). `ARBOR_REQUIRE_TOOLS` unset: a test whose
tool is absent skips, as before. Set to a comma-separated list of names, each one of
`tooltest.Names()` (`bash`, `git`, `node`, `python3`, `sdk-types`, `tsc`; the same names, one per
line, in `tooltest/names.txt` for the workflow's step to read), a named tool's absence fails the
test, saying the variable, the tool and what the probe answered; a name the helper does not know
fails every test that consults it. An executable is probed by running it for its version, found
the way its test finds it: `git`, `node`, `bash` and `python3` on the PATH (`exec.LookPath`); `tsc`
by each test's own finder (`findTSC` in `script/build`, which walks up from the app and the SDK,
and `findTSC` in `script/tsgen`'s tests, `sdk/`, `web/` and the root's `node_modules/.bin` then the
PATH), whose result the helper runs. `sdk-types` is the caller's fact (`lib.SDKEmbedded`). Only a
tool not found is absent: one found that does not run (its version fails) fails the test whether
or not the variable names it.

| File | Test | Condition | Needs | Routed through `tooltest` |
|---|---|---|---|---|
| `module/coding/workspace_test.go:63` (`gitBin`) | 67 tests of `module/coding` and 6 subtests (73 after `main` of 2026-11-14 merged: every git fixture) | git not on the PATH | git | Yes: `Path(t, Git)`. With git required and hidden, 73 fail by name |
| `coding_e2e_test.go:30` (`codingGitBin`), `coding_home_lock_test.go:25`, `coding_runtime_test.go:26` | the root package's git tests (`TestCodingToolRoundTrip`, `TestCodingRecordsEveryOperation`, `TestCodingCLIVerbs`, `TestANodeIsRefusedACodingHomeAnotherHolds`, `TestTheNodesRuntimeDirectoryLeavesSocketsRoom`, …) | as above | git | Yes |
| `cli/run_coding_test.go:37, 90, 130` | `TestRunSetsTheLocalWorkspace`, `TestRunLeavesNoRuntimeRoot`, `TestRunsDoNotRefuseEachOther` | as above | git | Yes |
| `arbortest/runtime_test.go:20, 50` | `TestAHarnessNodeLeavesNoRuntimeRoot`, `TestTwoHarnessNodesHoldTheirOwnCodingHomes` | as above | git | Yes |
| `tests/scenarios/scenario_coding_test.go:48` (`seedCodingGit`) | `SeedCoding`, `ReplayWorkspaceCallsAndAnApproval`, on every store | as above | git | Yes |
| `tests/scenarios/scenario_coding_test.go:326` | `SeedCoding`'s dev-server part | python3 absent: was a `t.Log` and `return` (the test passed with its last part unrun) | python3 | Yes: a visible skip of the scenario after its earlier parts ran, or a failure where `python3` is required |
| `script/build/build_test.go:210`, `:74` | `TestBuildTypecheckDiagnostics`; the warning branch of `TestBuildExampleWithSDKOption` | `findTSC` finds no tsc | tsc | Yes: `At` for the test, `HasAt` for the branch |
| `script/tsgen/tsgen_test.go:76, 78` | `TestDeclarationsTypecheck` | tsc not found (`findTSC`), or the SDK's declarations not built (`lib.SDKEmbedded` false). On CI it skips on every run today: `tsgen_test.go:81: SDK declarations not built (make sdk-types)` | tsc and `sdk-types` | Yes: fails where `sdk-types` is declared and the declarations are not embedded |
| `script/tsgen/tsgen_test.go:59` | `TestGenerate`'s SDK half | `lib.SDKEmbedded` false: was a `t.Log` and `return` | `sdk-types` | Yes: a visible skip (after asserting only the host modules are served), or a failure |
| `script/build/buildtest/sdk_test.go:56` | `TestTheCopysTscRunsTheCheckoutsTypescriptUnderAPnpm10Shim` | node not on the PATH (the shim runs `node`) | node | Yes |
| `scripts/live/connections_check_test.go:22` (`scan`), `:71` | `TestTheBearerMarkerExemptsAReference`, `TestExplainNamesTheExemption` | bash not on the PATH | bash | Yes (the owner of `scripts/` agreed) |
| `coding_browser_test.go:108` | `TestCodingTheBrowserForReal`, after its opt-in (category c) | python3 absent | python3 | Yes |

Already treated the right way, for comparison: the client's end-to-end tests
(`TestTheClientSDKEndToEnd`, `TestTheClientListsAndConnectsAConnection`,
`TestTheClientSDKPartitionClaim`, `TestTheClientSDKPartitionAddress`,
`TestTheClientSDKReachesASuccessor`), `package_types_test.go`'s `workspaceTSC` and
`TestNpmReadsTheNodesRegistry` `require` node, tsc or npm and fail without them; they never skip.
Nothing under the tests calls `npx` or `pnpm exec`.

Searched for other "log and return" forms of a missing tool (`LookPath` or a built-ness flag
followed by a `t.Log` and `return`): only the two above. The other early `return`s after a
`t.Log` in tests (`domain/coordtest/stress/version_test.go`, the print mode;
`runtime/wakewalk_test.go`, a dump file not written; `runtime/wakestores_integration_test.go`, a
cleanup) are not about a tool.

## (b) Legitimately absent on some platform or build

CI's Go jobs run on Linux only (self-hosted x64 or arm64); no runner is macOS. A developer's
machine is a Mac.

### Seatbelt: what never runs on CI

No Seatbelt confinement runs on CI. Five places, two subtests and three branches of other tests,
run only on a Mac with `sandbox-exec`; a nightly run on a Mac with `ARBOR_REQUIRE_SANDBOX=seatbelt`
would make a missing or refused Seatbelt fail them instead of skipping:

| File | Test, subtest or branch | What it proves |
|---|---|---|
| `module/coding/shell_test.go:109` | `TestShellRunsOneCommandInTheWorkspace/seatbelt` | the shell operation under Seatbelt: one command in the clone's root, stdout and stderr merged in order, the exit code stated, a cwd inside the clone moving it and one outside refused |
| `module/coding/shell_test.go:183` | `TestGitInAConfinedShellOnlyReads/seatbelt` | under Seatbelt the repository's git directory is not writable to a command: a commit in the shell fails, and history moves only by the workspace's own operations |
| `module/coding/browser_test.go:98` | `TestTheBrowserRunsInTheWorkspace`, its `sandbox-exec` assertion | the browser's process (playwright-mcp) is launched through `sandbox-exec` when the workspace's sandbox is Seatbelt |
| `coding_sandbox_test.go:38` | `TestTheNodeReportsItsSandboxes`, its darwin branch | a node on a Mac reports Seatbelt available and resolves `auto` to Seatbelt |
| `cli/run_coding_test.go:61` | `TestRunSetsTheLocalWorkspace`, its darwin branch | `arbor run` on a Mac says it chose `sandbox: seatbelt` |

The workspace module's own tests of the Seatbelt strategy (its profile, its helper) are in that
repository and were not read here.

### The rest

| File | Test | Condition | Runs on CI | Runs on a Mac |
|---|---|---|---|---|
| the bubblewrap side of the six tests named at the top | | bubblewrap probed available | Yes, and required there | Never (they skip) |
| `module/coding/runtimedir_test.go:264` | `TestTheRuntimeGuardKeepsWhatIsNotItsOwn/another user's` | an unconditional `t.Skip`: it would prove the runtime guard leaves a directory owned by another user alone (the owner check reads `Stat_t.Uid` against `os.Getuid`), and needs `chown`, a privilege the test does not take | Never | Never: it runs nowhere |
| `console_fixes_test.go:476`, `telemetry/instruments_test.go:121` | Linux-only assertions | `runtime.GOOS == "linux"` | Yes | Never |
| `usecase/session_activity_long_test.go` | `TestTheRetainedSizeOfABook`, `TestTheBookEstimate` | the race detector is on (a figure, slowed by the race detector's own work); 100,000 rows only outside `-short` | Yes, in the `integration` job, which runs without `-race` | Without `-race` |

## (c) Opt-in by design

Nine, each run only when what opts in is given:

| File | Test | Gate |
|---|---|---|
| `coding_browser_test.go` | `TestCodingTheBrowserForReal` (and its python3 skip) | `ARBOR_TEST_CODING_BROWSER` names an installed playwright-mcp; `ARBOR_TEST_CODING_SANDBOX`, `ARBOR_TEST_CODING_HELPER` choose its sandbox and helper |
| `usecase/session_activity_fold_walks_test.go`, `usecase/session_ledger_fold_test.go` | `TestWalkTheWalkFoldOnManyGeneratedSessions`, `TestWalkTheFoldOnManyGeneratedSessions` | `ARBOR_FOLD_SEEDS=200` |
| `store/postgres/commit_ceiling_test.go` | `TestCommitCeiling` | `ARBOR_COMMIT_CEILING=1` (a measurement) |
| `store/integtest/orphans_integration_test.go` | `TestOrphanChild` | `ARBOR_TEST_PG_ORPHAN_CHILD=1`: the child process of `TestAnOrphanedServerIsReaped`, never a test alone |
| `storeerr/pgerr/pgerr_integration_test.go` | `TestServerStopped` | skips where `ARBOR_TEST_POSTGRES_URL` names a server that is not the test's to stop; CI does not set it, so it runs |
| `domain/coordtest/stress/cover.go` | the `coverage` subtest of the stress suites | skips where the budget is not the per-push default (the nightly's `ARBOR_STRESS_SEEDS`): coverage is checked at the default |
| `auth/authtest/suite.go`, `tokens/tokenstest/suite.go` | a contract scenario | the harness declares it not applicable, with its reason (required non-empty) |
| `model/modeltest/suite.go` | `Reasoning` | the provider reports no reasoning capability |
| `uplink/uplinktest` (`suite.go`, `checks_conn.go`, `checks_rest.go`, `checks_stream.go`) | seven checks or halves | only against an edge by URL (no `Control`: `arbor uplink-edge conformance`) or a flag it was not given; the in-process suite against the reference edge has `Control` and runs them |

Variables that parameterize a run without skipping anything (`ARBOR_STRESS_*`, `ARBOR_PROPS_*`,
`MEASURE_*`, `YOUNG_PLAN_*`, `ARBOR_PLAN_SURVEY`, `LOAD_OUT`) and the fixture writers
(`ARBOR_WRITE_FIXTURES`, `ARBOR_WRITE_GOLDEN`, `ARBOR_WRITE_ACTIVITY`, `ARBOR_WRITE_LEDGERS`,
`ARBOR_E2E_LOG`, `ARBOR_E2E_DUMP`, `ARBOR_FLOORS_MATRIX_DUMP`) are not skips and are not listed.

Searched for and not found: a skip on a git version, Docker, a model endpoint (Ollama), network
access, root privileges other than the subtest above, and anything skipped inside an
integration-tagged test on Postgres, embedded Postgres or miniredis being absent (the integration
harness starts its own and fails when it cannot).
