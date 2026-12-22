# gobreaker (vendored copy)

Source: https://github.com/sony/gobreaker, module `github.com/sony/gobreaker/v2`, version v2.4.0.
License: MIT, Copyright 2015 Sony Corporation. See `LICENSE`.

Copied into the repository rather than imported because the project's rule
is that clocks are injected and tests never sleep, and upstream reads
`time.Now` directly.

## Files

| File | Status |
|---|---|
| `gobreaker.go` | modified: `Settings.Now` (injected clock) and `Settings.OpenTimeout` (open duration by number of consecutive opens) |
| `counter.go` | unchanged |
| `twostep_gobreaker.go` | unchanged |
| `counter_test.go` | unchanged |

Not copied: `distributed_gobreaker.go` (Arbor shares breaker state through
its own `EphemeralStore`) and the upstream tests that sleep. The behavior
Arbor relies on, including both modifications, is tested through the seam
in `model/breaker` with a fake clock.

Use it only through `model/breaker`. To update, diff upstream against this
copy and re-apply the two modifications marked `(Arbor)`.
