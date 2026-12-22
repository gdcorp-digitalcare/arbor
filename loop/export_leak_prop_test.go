package loop

import "strings"

// StreamChunksThroughLeakFilter streams the deltas through the leaked-call
// hold-back, as a provider's stream delivers them, and returns what reached
// the client before the response ended and in all (for the property tests,
// leaked_prop_test.go, whose chunk boundaries are random).
func StreamChunksThroughLeakFilter(chunks []string, n leakNames) (before, all string) {
	f := newLeakFilter(n)
	var out strings.Builder
	for _, c := range chunks {
		out.WriteString(f.push(c))
	}
	before = out.String()
	return before, before + f.flush()
}
