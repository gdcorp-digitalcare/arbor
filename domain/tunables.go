package domain

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Tunable is one setting a node runs with that an operator may want to see
// and, where the fleet's settings store is writable, change: how long an
// idle resident holds its lease, how many leases a node holds, how long a
// turn may run. The registry (TunableKeys) is the closed set; values travel
// as strings and are validated and canonicalized by Type.
type Tunable struct {
	Key         string
	Type        string // TunableDuration | TunableInt | TunableBool | TunableString | TunableEnum
	Default     string // canonical: what a node runs with when neither its flags nor the fleet say otherwise
	Description string
	Enum        []string // the closed set, Type TunableEnum only
	// Live is true when a node applies a fleet value while it runs; a
	// boot-only knob (false) is read once at start, so a fleet value for
	// it shows as drift until the node restarts with it.
	Live bool
}

// Tunable types.
const (
	TunableDuration = "duration" // a Go duration ("90s", "5m"), positive
	TunableInt      = "int"      // a positive integer
	TunableBool     = "bool"
	TunableString   = "string"
	TunableEnum     = "enum"
)

// The registered keys. Adding a knob is one constant and one line in
// TunableKeys, plus the line where its owner reads it.
const (
	TunableIdleHibernate   = "runtime.idle_hibernate"
	TunableMaxResidents    = "runtime.max_residents"
	TunableStallTimeout    = "runtime.stall_timeout"
	TunableMaxTurnDuration = "runtime.max_turn_duration"
	TunablePollInterval    = "runtime.poll_interval"
	TunableLeaseTTL        = "runtime.lease_ttl"
	TunableReflectInterval = "runtime.reflect_interval"
	TunableStoreWait       = "runtime.store_wait"
	TunableMaxParallelTool = "loop.max_parallel_tools"
	TunableMaxCalls        = "loop.max_calls"
	TunableNodeEvents      = "node.events"
	TunableExchanges       = "exchanges"
)

// TunableKeys is the registry of every knob, in display order. Defaults are
// the runtime's and the loop's own (a test in the composition root holds
// them equal).
func TunableKeys() TunableRegistry {
	return NewTunableRegistry(
		Tunable{Key: TunableIdleHibernate, Type: TunableDuration, Default: "5m0s", Live: true,
			Description: "how long a resident holds its lease idle after a turn before hibernating; scaled down as the node fills"},
		Tunable{Key: TunableMaxResidents, Type: TunableInt, Default: "256", Live: true,
			Description: "the most leases one node holds at once"},
		Tunable{Key: TunableStallTimeout, Type: TunableDuration, Default: "2m0s", Live: true,
			Description: "how long a turn may go without activity before the watchdog cancels it (a running turn's watchdog picks a change up at its next check)"},
		Tunable{Key: TunableMaxTurnDuration, Type: TunableDuration, Default: "15m0s", Live: true,
			Description: "the absolute budget of one turn (a running turn's watchdog picks a change up at its next check)"},
		Tunable{Key: TunablePollInterval, Type: TunableDuration, Default: "1s",
			Description: "the ClaimDue fallback tick"},
		Tunable{Key: TunableLeaseTTL, Type: TunableDuration, Default: "30s",
			Description: "an agent lease's time to live; renewed every third of it"},
		Tunable{Key: TunableReflectInterval, Type: TunableDuration, Default: "2s",
			Description: "how often the node writes its reflection and reads the fleet's settings"},
		Tunable{Key: TunableStoreWait, Type: TunableDuration, Default: "250ms", Live: true,
			Description: "how long a call to a SQLite coordination store must wait for the store's lock to be a store_wait node event (read at each reflect tick)"},
		Tunable{Key: TunableMaxParallelTool, Type: TunableInt, Default: "8", Live: true,
			Description: "how many of one model response's tool calls run at once"},
		Tunable{Key: TunableMaxCalls, Type: TunableInt, Default: "25", Live: true,
			Description: "the most model calls one turn makes"},
		Tunable{Key: TunableNodeEvents, Type: TunableEnum, Enum: []string{"stream", "off"}, Default: "stream", Live: true,
			Description: "the node's rolling event window (the node page's activity)"},
		Tunable{Key: TunableExchanges, Type: TunableEnum, Enum: []string{"artifacts", "off"}, Default: "artifacts", Live: true,
			Description: "record every model call's request and response as a session artifact"},
	)
}

// TunableRegistry is an ordered, closed set of knobs.
type TunableRegistry struct {
	list  []Tunable
	byKey map[string]int
}

// NewTunableRegistry builds a registry; a duplicate key or an invalid
// default is a wiring bug and panics.
func NewTunableRegistry(ts ...Tunable) TunableRegistry {
	r := TunableRegistry{list: append([]Tunable(nil), ts...), byKey: make(map[string]int, len(ts))}
	for i, t := range ts {
		if _, dup := r.byKey[t.Key]; dup {
			panic("domain: duplicate tunable " + t.Key)
		}
		if c, err := t.Canonical(t.Default); err != nil || c != t.Default {
			panic("domain: tunable " + t.Key + " default " + t.Default + " is not canonical")
		}
		r.byKey[t.Key] = i
	}
	return r
}

// All lists the knobs in registry order.
func (r TunableRegistry) All() []Tunable { return append([]Tunable(nil), r.list...) }

// Lookup finds a knob by key.
func (r TunableRegistry) Lookup(key string) (Tunable, bool) {
	i, ok := r.byKey[key]
	if !ok {
		return Tunable{}, false
	}
	return r.list[i], true
}

// Canonical validates value for key and returns its canonical spelling
// ("3m" -> "3m0s"): not_found.tunable for an unknown key, req.invalid with
// field "value" for a bad value.
func (r TunableRegistry) Canonical(key, value string) (string, error) {
	t, ok := r.Lookup(key)
	if !ok {
		return "", NotFound("tunable", key)
	}
	return t.Canonical(value)
}

// Canonical validates value by the knob's type and returns its canonical
// spelling, so equal settings compare equal however they were written.
func (t Tunable) Canonical(value string) (string, error) {
	v := strings.TrimSpace(value)
	bad := func(rule, msg string) (string, error) {
		return "", Invalid("invalid value for "+t.Key, FieldDetail("value", rule, msg))
	}
	switch t.Type {
	case TunableDuration:
		d, err := time.ParseDuration(v)
		if err != nil {
			return bad("duration", "a duration such as 90s or 5m")
		}
		if d <= 0 {
			return bad("positive", "must be greater than zero")
		}
		return d.String(), nil
	case TunableInt:
		n, err := strconv.Atoi(v)
		if err != nil {
			return bad("int", "a whole number")
		}
		if n <= 0 {
			return bad("positive", "must be greater than zero")
		}
		return strconv.Itoa(n), nil
	case TunableBool:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return bad("bool", "true or false")
		}
		return strconv.FormatBool(b), nil
	case TunableEnum:
		if !slices.Contains(t.Enum, v) {
			return bad("enum", "one of "+strings.Join(t.Enum, ", "))
		}
		return v, nil
	case TunableString:
		return value, nil
	}
	return bad("type", "unknown tunable type "+t.Type)
}

// TunableValue is one fleet-set value with who set it and when.
type TunableValue struct {
	Value     string    `json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
	By        string    `json:"by,omitempty"` // the identity subject that set it
}

// Tunables is the fleet's settings store: values an operator set for every
// node, over each node's boot configuration. Writable is the capability
// hint: a static store (set at boot, unchangeable) answers false and
// refuses Set and Unset with CodeReadOnly. The store keeps whatever it is
// given; validating against the registry is the caller's job.
type Tunables interface {
	Writable() bool
	Get(ctx context.Context, key string) (TunableValue, bool, error)
	All(ctx context.Context) (map[string]TunableValue, error) // every set value by key
	Set(ctx context.Context, key string, v TunableValue) error
	Unset(ctx context.Context, key string) error // unsetting a key that is not set is not an error
}

// CodeReadOnly is the code of a write to a store that does not take writes.
const CodeReadOnly = "conflict.read_only"

// ErrTunablesReadOnly is what a static Tunables answers Set and Unset with.
func ErrTunablesReadOnly() *Error {
	return New(CodeReadOnly, "this tunables store is static: set at boot, unchangeable")
}

// StaticTunables is the read-only store: the values it was built with,
// for the process's life. A node over it runs its boot configuration.
type StaticTunables struct {
	values map[string]TunableValue
}

// NewStaticTunables builds a static store holding values (nil = none).
func NewStaticTunables(values map[string]string) *StaticTunables {
	s := &StaticTunables{values: make(map[string]TunableValue, len(values))}
	for k, v := range values {
		s.values[k] = TunableValue{Value: v}
	}
	return s
}

func (s *StaticTunables) Writable() bool { return false }

func (s *StaticTunables) Get(_ context.Context, key string) (TunableValue, bool, error) {
	v, ok := s.values[key]
	return v, ok, nil
}

func (s *StaticTunables) All(context.Context) (map[string]TunableValue, error) {
	out := make(map[string]TunableValue, len(s.values))
	for k, v := range s.values {
		out[k] = v
	}
	return out, nil
}

func (s *StaticTunables) Set(context.Context, string, TunableValue) error {
	return ErrTunablesReadOnly()
}

func (s *StaticTunables) Unset(context.Context, string) error { return ErrTunablesReadOnly() }
