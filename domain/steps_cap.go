package domain

// The steps cap (docs/model.md §2.7 "The steps cap"): a session-wide limit
// on the kernel's own counter (CounterSteps, one per committed step), so a
// long-lived session (a partition's one running session, a game, a
// conversation that never ends) is told to end, and continue as its
// successor, before it grows without bound. It is a policy over the meter,
// like the budget: the settings (AppSettings.Steps) or the open give the
// cap, and the session pins it as one session cap on steps with two lines:
// at the cap a tell (the entry root is sent cap_reached and goes on: told,
// not refused), at the cap plus the grace a stop (every actor that commits
// past it is parked with reason cap_reached, so the session stops until an
// operator raises the cap, PUT /v1/apps/{app}/sessions/{id}/caps, or ends it).

// StepsConfig is the steps cap: Cap steps (0: none, the default), then
// Grace more before the stop (0: DefaultStepsGrace of the cap).
type StepsConfig struct {
	Cap   int64 `json:"cap,omitempty" arbor:""`
	Grace int64 `json:"grace,omitempty" arbor:""`
}

// The default grace: a tenth of the cap, and at least MinStepsGrace steps
// (a root needs a few steps to save what its successor reads and end).
const MinStepsGrace = 10

// Validate checks the shape: neither is negative.
func (c StepsConfig) Validate() error {
	var details []Detail
	if c.Cap < 0 {
		details = append(details, FieldDetail("steps.cap", "range", "a number of steps, 0 (none) or more"))
	}
	if c.Grace < 0 {
		details = append(details, FieldDetail("steps.grace", "range", "a number of steps, 0 (the default) or more"))
	}
	if len(details) > 0 {
		return Invalid("invalid steps cap", details...)
	}
	return nil
}

// GraceOrDefault is the grace: the configured one, else a tenth of the cap
// and at least MinStepsGrace.
func (c StepsConfig) GraceOrDefault() int64 {
	if c.Grace > 0 {
		return c.Grace
	}
	return max(c.Cap/10, MinStepsGrace)
}

// Over is c with o's non-zero fields over it: an open's steps over the
// settings'.
func (c StepsConfig) Over(o StepsConfig) StepsConfig {
	if o.Cap != 0 {
		c.Cap = o.Cap
	}
	if o.Grace != 0 {
		c.Grace = o.Grace
	}
	return c
}

// Caps is the cap as the session's cap: none without one; else a tell at
// Cap and a stop at Cap plus the grace, on CounterSteps at session scope.
func (c StepsConfig) Caps() []Cap {
	if c.Cap <= 0 {
		return nil
	}
	return []Cap{{Counter: CounterSteps, Scope: CapSession, Thresholds: []Threshold{
		{At: c.Cap, Action: CapTell}, {At: c.Cap + c.GraceOrDefault(), Action: CapStop}}}}
}

// StepsOf is the steps cap a session pinned, read back from its caps (the
// session cap on CounterSteps with a tell line, and its stop): zero when
// it has none.
func StepsOf(s Session) StepsConfig {
	for _, c := range CapsOf(s.Caps, CapSession) {
		if c.Counter != CounterSteps {
			continue
		}
		var out StepsConfig
		for _, t := range c.Thresholds {
			if t.Action == CapTell && out.Cap == 0 {
				out.Cap = t.At
			}
		}
		if out.Cap == 0 {
			continue
		}
		for _, t := range c.Thresholds {
			if t.Action == CapStop && t.At > out.Cap {
				out.Grace = t.At - out.Cap
				break
			}
		}
		return out
	}
	return StepsConfig{}
}
