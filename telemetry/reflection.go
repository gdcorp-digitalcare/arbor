package telemetry

// The series a node's reflection carries (domain.NodeReflection.Metrics) are
// the series some reader decodes, and no others. Every reader of the
// reflection goes through DecodeMetricSamples and then asks for series by
// name; the names it asks for are these functions' members, and the encoder
// (EncodeMetricSamples) carries exactly their union. A reader that needs a
// series takes its name from its reader's list here, so adding a name to the
// list is what makes the node carry it; a reader that wrote a literal the
// list lacks would read nothing, and usecase's guard test
// (reflection_readers_test.go) fails for it.
//
// The readers (docs/2026-11-21-report-reflection-readers.md has the table):
const (
	// ReaderNodesProcess is the Nodes view's process figures (usecase
	// EnvNodes, window 5m).
	ReaderNodesProcess = "nodes.process"
	// ReaderNodesLeases is the Nodes view's leases lost (window 1h).
	ReaderNodesLeases = "nodes.leases"
	// ReaderNodeStorage is the nodes listing's storage figures.
	ReaderNodeStorage = "node.storage"
	// ReaderFleetViews is the generic views at fleet scope (process, runtime,
	// llm, tools).
	ReaderFleetViews = "fleet.views"
	// ReaderStats is the stats by actor and by model, fleet source.
	ReaderStats = "stats"
)

// The meter's counters a reader counts: arbor.meter.<counter>. They are the
// names domain.Counter* give (telemetry cannot import domain; usecase's guard
// test counts every domain counter through the stats and fails for one a
// reader counts that the reflection does not carry).
const (
	MetricMeterSteps       = MetricMeterPrefix + "steps"
	MetricMeterCostMicros  = MetricMeterPrefix + "cost_micros"
	MetricMeterModelMicros = MetricMeterPrefix + "model_micros"
	MetricMeterToolMicros  = MetricMeterPrefix + "tool_micros"
	MetricMeterModelCalls  = MetricMeterPrefix + "model_calls"
	MetricMeterToolCalls   = MetricMeterPrefix + "tool_calls"
	MetricMeterTokensIn    = MetricMeterPrefix + "tokens_in"
	MetricMeterTokensOut   = MetricMeterPrefix + "tokens_out"
)

// ReflectionReaders are the readers' names, in the order ReflectedBy lists.
func ReflectionReaders() []string {
	return []string{ReaderNodesProcess, ReaderNodesLeases, ReaderNodeStorage, ReaderFleetViews, ReaderStats}
}

// ReflectedBy is the series one reader of the reflection decodes, by exact
// name (a fresh slice on every call); nil for a name that is not a reader.
func ReflectedBy(reader string) []string {
	switch reader {
	case ReaderNodesProcess:
		return []string{MetricProcessCPU, MetricProcessRSS, MetricProcessMaxRSS, MetricProcessHeap, MetricProcessGoroutines, MetricMeterSteps}
	case ReaderNodesLeases:
		return []string{MetricRuntimeLeaseLost}
	case ReaderNodeStorage:
		return []string{MetricNodeStorage}
	case ReaderFleetViews:
		return []string{
			MetricProcessCPU, MetricProcessGCPause, MetricProcessRSS, MetricProcessHeap, MetricProcessGoroutines, MetricProcessFDs,
			MetricRuntimeClaims, MetricRuntimeTurns, MetricRuntimeHibernates, MetricRuntimeParks, MetricRuntimeLeaseLost, MetricRuntimeResidents, MetricRuntimeTurnTime,
			MetricLLMCalls, MetricLLMCostMicros, MetricLLMUnpriced, MetricLLMTokens, MetricLLMLatency,
			MetricToolCalls, MetricToolLatency,
		}
	case ReaderStats:
		return []string{
			MetricRuntimeTurns, MetricRuntimeParks,
			MetricMeterSteps, MetricMeterCostMicros, MetricMeterModelMicros, MetricMeterToolMicros,
			MetricMeterModelCalls, MetricMeterToolCalls, MetricMeterTokensIn, MetricMeterTokensOut,
			MetricLLMCalls, MetricLLMCostMicros, MetricLLMTokens, MetricLLMLatency,
			MetricToolCalls,
		}
	}
	return nil
}

// ReflectedSeries is every series a node's reflection carries: the union of
// what the readers decode, exact names (no prefix family: the meter's
// counters are listed one by one, so one no reader counts, the unpriced
// calls, stays home).
func ReflectedSeries() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range ReflectionReaders() {
		for _, n := range ReflectedBy(r) {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// reflectedSet is ReflectedSeries as a set.
func reflectedSet() map[string]struct{} {
	set := map[string]struct{}{}
	for _, n := range ReflectedSeries() {
		set[n] = struct{}{}
	}
	return set
}

// OmittedFromReflection says whether the series named is left out of a node's
// reflection: no reader decodes it (it is in no reader's ReflectedBy). It is
// read from the metrics component and GET /v1/admin/metrics, which keep it.
func OmittedFromReflection(name string) bool {
	_, ok := reflectedSet()[name]
	return !ok
}
