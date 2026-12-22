package stress

// knownViolations are the violations the stress test has found and that are
// not fixed yet: each names the illegal class (illegalClasses) or the
// operation the generator leaves out because of it, and why. This is the
// one place a violation is set aside; the report and docs/tasks.md list
// each. An entry here is a known bug, not a passing test.
//
// Empty. The last two, settled on 2026-10-04: "fork-resurrects-closed" (a
// fork read a closed agent as alive when a row in its name followed its
// close; a close now takes a position, domain.Agent.ClosedPos, and a fork
// reads it by that alone) and "fork-index-gap" (a fork inside a commit that
// sent to a child before spawning it left a gap in the sender's own
// ledger; such a commit is now refused, domain.CheckSpawnOrder, the
// illegal class "send-before-spawn").
var knownViolations = map[string]string{}

func skipped() map[string]bool {
	out := map[string]bool{}
	for k := range knownViolations {
		out[k] = true
	}
	return out
}
