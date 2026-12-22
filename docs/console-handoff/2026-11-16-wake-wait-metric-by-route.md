# 2026-11-16: a new histogram, `arbor.runtime.wake.duration_seconds`, the wait before a turn by route

A new series in the metrics component (`telemetry.SeriesReader`, the metrics read by name); nothing served today changed,
and it is not in a node's reflection, so the stats and the node pages do not carry it.

**What it is.** A float histogram in seconds, one observation per turn at its start: the time from the later of the
earliest due instant of the messages the turn consumes and the end of the actor's previous turn on this node, to the turn's
start. Bounds, in seconds: 0.001, 0.005, 0.025, 0.1, 0.3, 0.75, 1.5, 5, 20, 45, 120, 400. Its one dimension is `turn.via`
(`notice`, `poll`, `resident_asking`, `resident_woken`) beside `node.id`: no app, definition, release, session or actor.

**What a tail says** (`docs/model.md`, "The wait before a turn"): `notice` the wake path itself, the linger included;
`poll` turns no notice brought (near the poll interval, or near the idle hold plus a poll when a notice was dropped while a
resident held its lease); `resident_woken` the wake path to a held resident (notice, wake, read; from the due instant); `resident_asking` a resident's turnaround when work was already waiting at a turn's end.

**What it does not cover:** a resumed turn (a cut turn's wait), a session whose clock was advanced, a turn with nothing
due. A difference between two nodes' clocks moves every value; a negative one is recorded as zero.
