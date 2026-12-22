package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Partitions (model.md §2 "The hierarchy"): a group of an app's sessions
// sharing a key. A session is in one partition or none (Session.Partition,
// set at creation, never changed). The session declaration names the
// declared string input that is the partition and where an open takes its
// value from (Manifest.Session.Partition: by, from). A partition has no
// row: it exists once a session or a note names it.

// partitionRE is a partition value's shape.
var partitionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ValidPartition reports whether v is a well-formed partition value.
func ValidPartition(v string) bool { return partitionRE.MatchString(v) }

// PartitionPattern is the partition value's pattern, for messages.
const PartitionPattern = `^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`

// Partition sources: where an open takes a session's partition value from
// (bundle({ session: { partition: { from } } })).
const (
	PartitionFromInput    = "input"
	PartitionFromSubject  = "identity.subject"
	PartitionFromAttrPref = "identity.attr:"
	// PartitionFromClaim takes the partition from the token's partition
	// claim (Identity.Partition): the BFF decided it when it minted the
	// token. A caller without the claim is refused, and an input naming
	// another partition is req.invalid.params on the input.
	PartitionFromClaim = "identity.partition"
)

// PartitionSource is the session declaration's partition rule
// (PartitionDecl.From): "input" | "identity.subject" |
// "identity.attr:<name>" | "identity.partition"; "" is input.
type PartitionSource string

// OrDefault is the source, input when unset.
func (p PartitionSource) OrDefault() string {
	if p == "" {
		return PartitionFromInput
	}
	return string(p)
}

// Attr is the attribute an identity.attr:<name> source reads, "" for
// another source.
func (p PartitionSource) Attr() string {
	if !strings.HasPrefix(string(p), PartitionFromAttrPref) {
		return ""
	}
	return strings.TrimPrefix(string(p), PartitionFromAttrPref)
}

// Valid reports whether the source is one of the four forms.
func (p PartitionSource) Valid() bool {
	switch from := p.OrDefault(); {
	case from == PartitionFromInput, from == PartitionFromSubject, from == PartitionFromClaim:
		return true
	case strings.HasPrefix(from, PartitionFromAttrPref):
		return len(from) > len(PartitionFromAttrPref)
	}
	return false
}

// FromIdentity reports whether the value is derived from the caller's
// identity rather than taken from the input.
func (p PartitionSource) FromIdentity() bool { return p.OrDefault() != PartitionFromInput }

// partitionDetails validates the session declaration's partition: a
// declared input of type string, a known mode, a known source.
func partitionDetails(m Manifest) []Detail {
	p := m.Session.Partition
	if p == nil {
		return nil
	}
	var details []Detail
	spec, ok := m.Inputs[p.By]
	switch {
	case p.By == "":
		details = append(details, FieldDetail("session.partition.by", "required", "a partition names the declared input whose value it is"))
	case !ok:
		details = append(details, FieldDetail("session.partition.by", "unknown_input", fmt.Sprintf("partition %q is not a declared input (bundle({ inputs }))", p.By)))
	case spec.Type != LabelString:
		details = append(details, FieldDetail("session.partition.by", "not_string", fmt.Sprintf("partition %q is a %s input; a partition is a string input", p.By, spec.Type)))
	}
	if p.Mode != "" && !p.Mode.Valid() {
		details = append(details, FieldDetail("session.partition.mode", "enum", fmt.Sprintf("partition mode %q is none of many, one, once", p.Mode)))
	}
	if !p.From.Valid() {
		details = append(details, FieldDetail("session.partition.from", "enum", `one of "input", "identity.subject", "identity.attr:<name>", "identity.partition"`))
	}
	return details
}

// ResolvePartition is the partition a new session of m opens in, and the
// inputs object with the partition input set to it (model.md §2): "" and
// the inputs unchanged for a bundle that declares no partition. From the
// input (the default), only an operator or a service may supply the
// value, anyone else is auth.forbidden; from the identity, the caller's
// subject or attribute is the value, and the input, if sent, is replaced
// by it. From the claim (identity.partition), the token's partition claim
// is the value; a caller without one is auth.forbidden (the detail naming
// the source), and an input naming another partition is
// req.invalid.params on the input, since the app said the claim decides.
// An absent or malformed value is req.invalid.params on the input.
// Whatever the source, a caller whose token carries a partition claim
// opens only in that partition (Identity.StandsIn): the claim narrows, it
// never widens, and an app with no partition is outside it.
func ResolvePartition(m Manifest, src PartitionSource, c Caller, inputs json.RawMessage) (string, json.RawMessage, error) {
	input := m.PartitionInput()
	if input == "" {
		if err := c.Identity.StandsIn(""); err != nil {
			return "", nil, err
		}
		return "", inputs, nil
	}
	field := "params." + input
	fields := map[string]json.RawMessage{}
	if len(inputs) > 0 && string(inputs) != "null" {
		if err := json.Unmarshal(inputs, &fields); err != nil {
			return "", nil, Invalid("inputs must be a JSON object", FieldDetail("params", "format.json", "inputs must be a JSON object"))
		}
	}
	caller := c.Identity
	var value string
	if src.OrDefault() == PartitionFromClaim {
		value = caller.Partition
		if value == "" {
			return "", nil, Forbidden("the partition comes from the token's partition claim (identity.partition), which this token does not carry").
				WithDetails(Detail{Field: "partition.from", Code: CodePartitionClaim, Message: "the session declaration's partition source", Value: PartitionFromClaim})
		}
		if raw, ok := fields[input]; ok && string(raw) != "null" {
			var given string
			if json.Unmarshal(raw, &given) != nil || given != value {
				return "", nil, Invalid(fmt.Sprintf("input %q names another partition than the token's claim; the claim decides", input),
					FieldDetail(field, CodePartitionClaim, "the partition comes from the token's claim; leave the input out"))
			}
		}
		raw, _ := json.Marshal(value)
		fields[input] = raw
	} else if src.FromIdentity() {
		if caller.IsAnonymous() {
			return "", nil, Forbidden(fmt.Sprintf("the partition comes from the caller's identity (%s); an anonymous caller has none", src.OrDefault()))
		}
		if src.OrDefault() == PartitionFromSubject {
			value = caller.Subject
		} else {
			switch vs := caller.Attributes[src.Attr()]; len(vs) {
			case 0:
			case 1:
				value = vs[0]
			default:
				return "", nil, Forbidden(fmt.Sprintf("the caller's identity carries several values of %s; a partition comes from one", src.Attr()))
			}
		}
		if value == "" {
			return "", nil, Forbidden(fmt.Sprintf("the partition comes from the caller's identity (%s), which carries none", src.OrDefault()))
		}
		raw, _ := json.Marshal(value)
		fields[input] = raw
	} else {
		raw, ok := fields[input]
		if !ok || string(raw) == "null" {
			return "", nil, Invalid(fmt.Sprintf("input %q is the partition and is required", input), FieldDetail(field, "required", "the partition is required"))
		}
		if !c.Privileged() {
			return "", nil, Forbidden(fmt.Sprintf("only an operator or a service may choose the partition (input %q)", input))
		}
		if json.Unmarshal(raw, &value) != nil {
			return "", nil, Invalid(fmt.Sprintf("input %q must be a string", input), FieldDetail(field, "format.string", "the partition is a string"))
		}
	}
	if !ValidPartition(value) {
		return "", nil, Invalid(fmt.Sprintf("partition %q is malformed", value), FieldDetail(field, "format.partition", "a partition matches "+PartitionPattern))
	}
	if err := caller.StandsIn(value); err != nil {
		return "", nil, err
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return "", nil, Internal("encode inputs", err)
	}
	return value, out, nil
}

// PartitionMode is how many of a partition's sessions may run at once, and
// whether another may open after a close (docs/model.md §2.1, declared in
// the bundle: bundle({ session: { partition: { by, mode } } })). Three and
// no more.
type PartitionMode string

const (
	// PartitionMany is the default: any number running, every open (and
	// every post to the partition) a new session, sessions addressed by id.
	PartitionMany PartitionMode = "many"
	// PartitionOne is at most one running session: a post to the
	// partition reaches it or opens one; a second open is refused
	// (CodePartitionRunning) naming the running one; after it closes the
	// next post or open starts the next.
	PartitionOne PartitionMode = "one"
	// PartitionOnce is one session ever: after it closes, a post or an
	// open is refused (CodePartitionClosed) naming the closed one.
	PartitionOnce PartitionMode = "once"
)

// Valid reports whether m is one of the three modes ("" is not: the
// manifest's unset mode is read through Manifest.PartitionModeOf).
func (m PartitionMode) Valid() bool {
	return m == PartitionMany || m == PartitionOne || m == PartitionOnce
}

// OrDefault is the mode, many when unset.
func (m PartitionMode) OrDefault() PartitionMode {
	if m == "" {
		return PartitionMany
	}
	return m
}

// Exclusive reports whether the mode limits the running sessions to one
// (one and once): a post to the partition reaches the running session.
func (m PartitionMode) Exclusive() bool {
	return m == PartitionOne || m == PartitionOnce
}

// PartitionModeOf is the app's partition mode: many when it declares a
// partition and no mode, "" when it declares no partition.
func (m Manifest) PartitionModeOf() PartitionMode {
	if m.Session.Partition == nil {
		return ""
	}
	return m.Session.Partition.Mode.OrDefault()
}

// The refusals of a partition's mode (PartitionRefusal): the conflicting
// session's id is the detail's value ({field: "session_id"}).
const (
	CodePartitionRunning = "conflict.partition_running"
	CodePartitionClosed  = "conflict.partition_closed"
	// CodePartitionErasing refuses an open into a partition an erase has
	// marked (Sessions.MarkPartitionErasing): retryable, since the mark
	// goes with the erase, or at its until if the erase crashed.
	CodePartitionErasing = "conflict.partition_erasing"
	// CodeInvalidPartition refuses a partition where the app has none: a
	// partition address of an app that declares no partition.
	CodeInvalidPartition = "req.invalid.partition"
)

// PartitionRunning refuses an open in a partition whose mode allows one
// running session, which sessionID is.
func PartitionRunning(app, partition, sessionID string) *Error {
	return New(CodePartitionRunning, fmt.Sprintf("partition %q of app %q has a running session, %s: post to the partition, or to the session", partition, app, sessionID)).
		WithDetails(Detail{Field: "session_id", Code: "running", Message: "the partition's running session", Value: sessionID})
}

// PartitionClosed refuses an open in a partition whose mode is once, whose
// session sessionID has ended.
func PartitionClosed(app, partition, sessionID string) *Error {
	return New(CodePartitionClosed, fmt.Sprintf("partition %q of app %q runs once, and its session %s has ended", partition, app, sessionID)).
		WithDetails(Detail{Field: "session_id", Code: "closed", Message: "the partition's one session", Value: sessionID})
}

// PartitionErasing refuses an open into a partition that is being erased,
// its mark standing until until. The detail names the partition.
func PartitionErasing(app, partition string, until time.Time) *Error {
	return Conflict(CodePartitionErasing, fmt.Sprintf("partition %q of app %q is being erased until %s: open again once the erase is done", partition, app, until.UTC().Format(time.RFC3339))).
		WithDetails(Detail{Field: "partition", Code: "erasing", Message: "the partition being erased", Value: partition})
}

// ValidPartitionMark checks the arguments of Sessions.MarkPartitionErasing:
// both names are required (req.invalid).
func ValidPartitionMark(app, partition string) error {
	var details []Detail
	if app == "" {
		details = append(details, FieldDetail("app", "required", "the app whose partition is marked"))
	}
	if partition == "" {
		details = append(details, FieldDetail("partition", "required", "the partition marked as being erased"))
	}
	if len(details) > 0 {
		return Invalid("invalid partition mark", details...)
	}
	return nil
}

// PartitionSessionOf is the conflicting session a partition refusal names
// (its session_id detail), "" for another error.
func PartitionSessionOf(err error) string {
	e := As(err)
	if e == nil || e.Code != CodePartitionRunning && e.Code != CodePartitionClosed && e.Code != CodePartitionContinuing {
		return ""
	}
	for _, d := range e.Details {
		if d.Field == "session_id" {
			return d.Value
		}
	}
	return ""
}

// PartitionRefusal is the partition mode's rule at creation, the one every
// store applies inside the transaction that creates s: nil when s may be
// created beside others (the sessions the store holds; those of another
// app or partition, s itself and forks are ignored). Under many (or with no
// partition) nothing is refused. Under one, a running session refuses it
// (CodePartitionRunning, naming the newest running); closing, closed and
// archived ones do not count. Under once, a running session refuses it as
// running and any other as closed (CodePartitionClosed, naming the newest).
// The mode that decides is s's (its release's): the others count whatever
// mode they were opened under. A fork is an operator's copy reached by id
// (model.md §2.12), and a replay is an experiment kept out of the live pool
// (SessionReplay): neither is ever refused, and neither counts.
//
// The successor (§2.1 "The successor"): continuing is the sessions of the
// partition that ended naming a successor not yet opened (their owed
// KernelSessionSuccessor rows). Such a session holds the partition for its
// successor: anything else is refused (CodePartitionContinuing, naming
// it); s's own predecessor (s.Predecessor) never counts, so the successor
// opens in its place. A session that handed on (Successor set) counts
// neither as running nor as ended: its successor stands for it.
func PartitionRefusal(s Session, others []Session, continuing []string) error {
	mode := s.PartitionMode.OrDefault()
	if s.Partition == "" || !mode.Exclusive() || s.ForkedFrom != nil || s.Kind == SessionReplay {
		return nil
	}
	held := make(map[string]bool, len(continuing))
	for _, id := range continuing {
		held[id] = true
	}
	var running, ended, holding *Session
	newer := func(a Session, b *Session) bool {
		return b == nil || a.CreatedAt.After(b.CreatedAt) || a.CreatedAt.Equal(b.CreatedAt) && a.ID > b.ID
	}
	for i := range others {
		o := others[i]
		if o.ID == s.ID || o.App != s.App || o.Partition != s.Partition || o.ForkedFrom != nil || o.Kind == SessionReplay {
			continue
		}
		if o.ID == s.Predecessor || o.Successor != "" {
			continue
		}
		switch {
		case o.Status == SessionRunning:
			if newer(o, running) {
				running = &others[i]
			}
		case held[o.ID]:
			if newer(o, holding) {
				holding = &others[i]
			}
		default:
			if newer(o, ended) {
				ended = &others[i]
			}
		}
	}
	switch {
	case running != nil:
		return PartitionRunning(s.App, s.Partition, running.ID)
	case holding != nil:
		return PartitionContinuing(s.App, s.Partition, holding.ID)
	case mode == PartitionOnce && ended != nil:
		return PartitionClosed(s.App, s.Partition, ended.ID)
	}
	return nil
}

// PartitionSummary is one partition of an app as an operator lists it:
// how many sessions are in it (and how many run), when one last opened or
// last took a turn, and how many durable notes it holds. A partition with
// notes and no session yet has Sessions 0.
type PartitionSummary struct {
	Partition string `json:"partition"`
	Sessions  int    `json:"sessions"`
	Running   int    `json:"running"`
	// RunningSession is the newest running session that is not a fork:
	// the one a post to the partition reaches under one or once; "" when
	// none runs.
	RunningSession string    `json:"running_session,omitempty"`
	LastActivity   time.Time `json:"last_activity"`
	Notes          int       `json:"notes"`
}
