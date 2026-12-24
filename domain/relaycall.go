package domain

// RelayModule is the specifier of the host module a parent's code answers
// its child's held call through (docs/2026-12-19-design-child-holds.md). Its
// import is its grant: what it can do is bounded by the call itself (only a
// hold addressed to the answerer as the holder's parent), not by a policy,
// and `capability.arbor:relay: false` refuses it.
const RelayModule = HostModulePrefix + "relay"

// CounterRelayCalls is what a call of the relay adds to the meter: one call.
const CounterRelayCalls = "relay_calls"

// RelayMeter is what one call of the relay adds.
func RelayMeter() Meter { return Meter{CounterRelayCalls: 1} }
