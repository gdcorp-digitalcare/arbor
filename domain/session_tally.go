package domain

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// The session listing's own aggregate and the state it derives. The stores
// answer both in their own query (a session's chip is an expression of its
// row and its agents' rows); the functions here are the rule they must agree
// with, and the in-memory store's implementation of it.

// The chips a session's derived state counts under (SessionChip).
const (
	SessionChipRunning  = "running"
	SessionChipIdle     = "idle"
	SessionChipWaiting  = "waiting"
	SessionChipParked   = "parked"
	SessionChipClosed   = "closed"
	SessionChipArchived = "archived"
)

// SessionChips is every chip, in the order a list shows them.
func SessionChips() []string {
	return []string{SessionChipRunning, SessionChipIdle, SessionChipWaiting, SessionChipParked, SessionChipClosed, SessionChipArchived}
}

// MaxFacetPartitions bounds SessionTally.Partitions.
const MaxFacetPartitions = 500

// SessionStateOf is a session in one word as of now: closed, archived or
// closing by its status; else parked (a root is parked), running (a turn is
// open: Receiving), waiting (a call is held on a human) or idle.
func SessionStateOf(s Session, agents []Agent, now time.Time) string {
	switch s.Status {
	case SessionClosed, SessionArchived, SessionClosing:
		return string(s.Status)
	}
	held, receiving := false, false
	for _, a := range agents {
		if a.ParentID == "" && a.Status == AgentParked {
			return "parked"
		}
		if len(Shown(a).Held) > 0 {
			held = true
		}
		if Receiving(a, now) {
			receiving = true
		}
	}
	switch {
	case receiving:
		return "running"
	case held:
		return "waiting"
	}
	return "idle"
}

// SessionChip is the chip a derived state counts under: a closing session
// is idle to the list, every other state is its own chip.
func SessionChip(state string) string {
	if state == "closing" {
		return SessionChipIdle
	}
	return state
}

// SessionNeedsMe reports whether a session waits on a human: false for one
// that ended (closed, archived), else true when an agent holds a call or is
// parked. It is true exactly when the views' sessionNeeds is not empty.
func SessionNeedsMe(s Session, agents []Agent) bool {
	switch s.Status {
	case SessionClosed, SessionArchived:
		return false
	}
	for _, a := range agents {
		if len(Shown(a).Held) > 0 || a.Status == AgentParked {
			return true
		}
	}
	return false
}

// FoldASCII lower-cases the ASCII letters of s and leaves every other
// character as it is: the folding of SessionFilter.Text, the same on every
// store.
func FoldASCII(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// LikeEscape is s as the literal of a LIKE pattern (ESCAPE '\'): the escape
// character, % and _ each take a backslash before them.
func LikeEscape(s string) string {
	if !strings.ContainsAny(s, `\%_`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; c == '\\' || c == '%' || c == '_' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Check refuses a filter the store cannot answer: the derived fields read the
// session's agents as of a time, and the time is the caller's (Now), never
// the store's. It is req.invalid with field "now"; a state that is no chip is
// req.invalid with field "states".
func (f SessionFilter) Check() error {
	if err := f.checkStrings(); err != nil {
		return err
	}
	for _, st := range f.States {
		ok := false
		for _, c := range SessionChips() {
			ok = ok || c == st
		}
		if !ok {
			return Invalid("a session's state is one of running, idle, waiting, parked, closed, archived", FieldDetail("states", "enum", st))
		}
	}
	if (len(f.States) > 0 || f.NeedsMe) && f.Now.IsZero() {
		return Invalid("a listing by state or by what needs a person is read as of a time: now is required", FieldDetail("now", "required", "now is required"))
	}
	return nil
}

// badString says a value no store can hold in a text column: a NUL byte, or
// bytes that are not UTF-8. Postgres refuses either as an error of its own.
func badString(s string) bool { return strings.IndexByte(s, 0) >= 0 || !utf8.ValidString(s) }

// checkStrings refuses a filter whose text reaches a store's statement with a
// NUL byte or invalid UTF-8, as req.invalid naming the field (app, external_id,
// partition, participant, text, outcome, labels, after): the store never
// answers it with an error of its own.
func (f SessionFilter) checkStrings() error {
	bad := func(field, v string) error {
		if !badString(v) {
			return nil
		}
		return Invalid("a session filter's "+field+" is text: no NUL byte, valid UTF-8", FieldDetail(field, "invalid", "holds a NUL byte or is not valid UTF-8"))
	}
	for _, c := range []struct{ field, v string }{{"app", f.App}, {"external_id", f.ExternalID}, {"partition", f.Partition}, {"origin_app", f.OriginApp}, {"origin_partition", f.OriginPartition},
		{"participant", f.Participant}, {"text", f.Text}, {"outcome", f.Outcome}, {"status", string(f.Status)}, {"kind", string(f.Kind)}} {
		if err := bad(c.field, c.v); err != nil {
			return err
		}
	}
	for k, v := range f.Labels {
		if err := bad("labels", k); err != nil {
			return err
		}
		if err := bad("labels", v); err != nil {
			return err
		}
	}
	for _, st := range f.States {
		if err := bad("states", st); err != nil {
			return err
		}
	}
	if f.After != nil {
		return bad("after", f.After.ID)
	}
	return nil
}

// MatchesText reports whether s passes the filter's Text (id prefix, or
// external id or a label value contains it; ASCII-folded): the rule every
// store applies (the SQL stores in their query).
func (f SessionFilter) MatchesText(s Session) bool {
	if f.Text == "" {
		return true
	}
	t := FoldASCII(f.Text)
	if strings.HasPrefix(FoldASCII(s.ID), t) || strings.Contains(FoldASCII(s.ExternalID), t) {
		return true
	}
	for _, v := range s.Labels {
		if strings.Contains(FoldASCII(v), t) {
			return true
		}
	}
	return false
}

// MatchesOutcome reports whether s passes the filter's Outcome.
func (f SessionFilter) MatchesOutcome(s Session) bool {
	if f.Outcome == "" {
		return true
	}
	return (s.Status == SessionClosed || s.Status == SessionArchived) && s.Outcome != nil && s.Outcome.Status == f.Outcome
}

// MatchesSession reports whether s passes every field of the filter but its
// States, After and Limit: the rule a store applies to the rows it lists and
// the rows it tallies. agents reads the session's agents, called only when a
// field needs them (NeedsMe).
func (f SessionFilter) MatchesSession(s Session, agents func() []Agent) bool {
	if f.App != "" && s.App != f.App || f.ExternalID != "" && s.ExternalID != f.ExternalID || f.Partition != "" && s.Partition != f.Partition ||
		f.OriginApp != "" && s.OriginApp != f.OriginApp || f.OriginPartition != "" && s.OriginPartition != f.OriginPartition {
		return false
	}
	if _, ok := PresentParticipant(s, f.Participant); f.Participant != "" && !ok {
		return false
	}
	if !f.MatchesStatus(s) || !f.MatchesKind(s) || !f.MatchesOutcome(s) || !f.MatchesText(s) {
		return false
	}
	if f.Revision != 0 && s.Revision != f.Revision || !f.CreatedFrom.IsZero() && s.CreatedAt.Before(f.CreatedFrom) {
		return false
	}
	for k, v := range f.Labels {
		if got, ok := s.Labels[k]; !ok || got != v {
			return false
		}
	}
	return !f.NeedsMe || SessionNeedsMe(s, agents())
}

// MatchesStates reports whether s passes the filter's States as of its Now.
func (f SessionFilter) MatchesStates(s Session, agents []Agent) bool {
	if len(f.States) == 0 {
		return true
	}
	chip := SessionChip(SessionStateOf(s, agents, f.Now))
	for _, st := range f.States {
		if st == chip {
			return true
		}
	}
	return false
}

// TallyQuery says which parts of a SessionTally to compute; each is
// computed only when asked.
type TallyQuery struct {
	// Counts asks for the groups, the total and the oldest creation.
	Counts bool
	// Oldest asks for the oldest creation among the matches alone (the
	// tally's Oldest, as Counts reads it), one cheap read for a caller that
	// plans its buckets from it; with Counts it adds nothing.
	Oldest bool
	// From and Step ask for buckets when Step is positive: the matches
	// created from From on, in buckets Step wide (From must be set).
	From time.Time
	Step time.Duration
	// Facets asks for the partitions, the placements and the oldest creation
	// of the app (over the filter's App, Partition and Kind only).
	Facets bool
	// ByRevision asks for the matches counted by revision and status.
	ByRevision bool
}

// Check refuses a query a store cannot answer, with the filter it runs
// under: Counts and Buckets read the derived state as of f.Now.
func (q TallyQuery) Check(f SessionFilter) error {
	if err := f.checkStrings(); err != nil {
		return err
	}
	if q.Step < 0 || q.Step > 0 && q.From.IsZero() {
		return Invalid("buckets need a start and a positive step", FieldDetail("from", "required", "from is required with a step"))
	}
	if q.Step > 0 && q.Step < time.Microsecond {
		return Invalid("a bucket is at least a microsecond wide", FieldDetail("step", "range", "step is under a microsecond"))
	}
	if (q.Counts || q.Step > 0 || f.NeedsMe) && f.Now.IsZero() {
		return Invalid("a tally of states is read as of a time: now is required", FieldDetail("now", "required", "now is required"))
	}
	return nil
}

// Normalize is the query as every store reads it: From cut to the
// microsecond, the finest time Postgres keeps, so the stores agree on which
// sessions are older than it and where the buckets begin. A store calls it
// after Check, before it builds a statement.
func (q TallyQuery) Normalize() TallyQuery {
	q.From = q.From.Truncate(time.Microsecond)
	return q
}

// SessionTally is a listing's aggregate (Sessions.TallySessions): the parts
// the query asked for.
type SessionTally struct {
	// Counts (Counts): the matches by chip, outcome and needs-me, their
	// total and the oldest creation among them (nil for none).
	Groups []SessionTallyGroup
	Total  int
	Oldest *time.Time
	// Buckets (Step > 0): the matches created from From on, by bucket (At is
	// From + i*Step, i counted from 0 and not clamped), chip and outcome;
	// Older counts the matches created before From.
	Buckets []SessionTallyBucket
	Older   int
	// Facets (Facets), over the filter's App, Partition and Kind only: the
	// partitions (at most MaxFacetPartitions, sorted; MorePartitions says
	// there are more), how many placements the sessions are in, and the oldest
	// creation (nil for none).
	Partitions     []string
	MorePartitions bool
	Placements     int
	Since          *time.Time
	// Revisions (ByRevision): the matches by revision and status.
	Revisions []SessionTallyRevision
}

// SessionTallyGroup counts the matches of one chip, outcome and needs-me.
type SessionTallyGroup struct {
	State   string // the chip (SessionChip)
	Outcome string // the outcome's status; "" for none
	NeedsMe bool
	Count   int
}

// SessionTallyBucket counts the matches of one bucket, chip and outcome.
type SessionTallyBucket struct {
	At      time.Time
	State   string
	Outcome string
	Count   int
}

// SessionTallyRevision counts the matches of one revision and status.
type SessionTallyRevision struct {
	Revision int
	Status   SessionStatus
	Count    int
}

// OutcomeOfSession is the outcome status a tally groups a session under:
// the closed or archived session's outcome, else "".
func OutcomeOfSession(s Session) string {
	if (s.Status == SessionClosed || s.Status == SessionArchived) && s.Outcome != nil {
		return s.Outcome.Status
	}
	return ""
}

// BucketIndex is which bucket a session created at created falls in: the
// whole steps from `from`, negative (floored) for a creation before it.
func BucketIndex(created, from time.Time, step time.Duration) int64 {
	d := created.Sub(from)
	i := int64(d / step)
	if d < 0 && d%step != 0 {
		i--
	}
	return i
}

// TallyOf is TallySessions over sessions held in memory: all of them, the
// agents of one by agentsOf. It is the rule the SQL stores' statements agree
// with, and the in-memory store's implementation.
func TallyOf(all []Session, agentsOf func(Session) []Agent, f SessionFilter, q TallyQuery) (SessionTally, error) {
	if err := q.Check(f); err != nil {
		return SessionTally{}, err
	}
	q = q.Normalize()
	var out SessionTally
	type gk struct {
		state, outcome string
		needs          bool
	}
	type bk struct {
		i              int64
		state, outcome string
	}
	type rk struct {
		rev    int
		status SessionStatus
	}
	groups, buckets, revs := map[gk]int{}, map[bk]int{}, map[rk]int{}
	parts, places := map[string]bool{}, map[string]bool{}
	facet := SessionFilter{App: f.App, Partition: f.Partition, Kind: f.Kind, Status: SessionStatusAll}
	for _, s := range all {
		if q.Facets && facet.MatchesSession(s, nil) {
			if s.Partition != "" {
				parts[s.Partition] = true
			}
			places[PlacementOf(s.ID)] = true
			if out.Since == nil || s.CreatedAt.Before(*out.Since) {
				c := s.CreatedAt
				out.Since = &c
			}
		}
		var agents []Agent
		read := false
		get := func() []Agent {
			if !read {
				agents, read = agentsOf(s), true
			}
			return agents
		}
		if !f.MatchesSession(s, get) {
			continue
		}
		if q.ByRevision {
			revs[rk{s.Revision, s.Status}]++
		}
		if q.Oldest && (out.Oldest == nil || s.CreatedAt.Before(*out.Oldest)) {
			c := s.CreatedAt
			out.Oldest = &c
		}
		if !q.Counts && q.Step <= 0 {
			continue
		}
		chip := SessionChip(SessionStateOf(s, get(), f.Now))
		oc := OutcomeOfSession(s)
		if q.Counts {
			groups[gk{chip, oc, SessionNeedsMe(s, get())}]++
			out.Total++
			if out.Oldest == nil || s.CreatedAt.Before(*out.Oldest) {
				c := s.CreatedAt
				out.Oldest = &c
			}
		}
		if q.Step > 0 {
			if i := BucketIndex(s.CreatedAt, q.From, q.Step); i < 0 {
				out.Older++
			} else {
				buckets[bk{i, chip, oc}]++
			}
		}
	}
	for k, n := range groups {
		out.Groups = append(out.Groups, SessionTallyGroup{State: k.state, Outcome: k.outcome, NeedsMe: k.needs, Count: n})
	}
	for k, n := range buckets {
		out.Buckets = append(out.Buckets, SessionTallyBucket{At: q.From.Add(time.Duration(k.i) * q.Step), State: k.state, Outcome: k.outcome, Count: n})
	}
	for k, n := range revs {
		out.Revisions = append(out.Revisions, SessionTallyRevision{Revision: k.rev, Status: k.status, Count: n})
	}
	out.Sort()
	for p := range parts {
		out.Partitions = append(out.Partitions, p)
	}
	sort.Strings(out.Partitions)
	if len(out.Partitions) > MaxFacetPartitions {
		out.Partitions, out.MorePartitions = out.Partitions[:MaxFacetPartitions], true
	}
	out.Placements = len(places)
	return out, nil
}

// MergeTallies is the sum of tallies of disjoint sets of sessions (the
// handles of a routed store): groups, buckets and revisions summed by key,
// totals added, the oldest and the since the earliest, the partitions
// unioned, sorted and cut at MaxFacetPartitions, the placements added.
func MergeTallies(parts []SessionTally, q TallyQuery) SessionTally {
	var out SessionTally
	type gk struct {
		state, outcome string
		needs          bool
	}
	type bk struct {
		at             int64
		state, outcome string
	}
	type rk struct {
		rev    int
		status SessionStatus
	}
	groups, buckets, revs := map[gk]int{}, map[bk]int{}, map[rk]int{}
	ats := map[int64]time.Time{}
	seen := map[string]bool{}
	for _, p := range parts {
		for _, g := range p.Groups {
			groups[gk{g.State, g.Outcome, g.NeedsMe}] += g.Count
		}
		out.Total += p.Total
		out.Older += p.Older
		for _, b := range p.Buckets {
			buckets[bk{b.At.UnixNano(), b.State, b.Outcome}] += b.Count
			ats[b.At.UnixNano()] = b.At
		}
		for _, r := range p.Revisions {
			revs[rk{r.Revision, r.Status}] += r.Count
		}
		if p.Oldest != nil && (out.Oldest == nil || p.Oldest.Before(*out.Oldest)) {
			c := *p.Oldest
			out.Oldest = &c
		}
		if p.Since != nil && (out.Since == nil || p.Since.Before(*out.Since)) {
			c := *p.Since
			out.Since = &c
		}
		for _, name := range p.Partitions {
			seen[name] = true
		}
		out.MorePartitions = out.MorePartitions || p.MorePartitions
		out.Placements += p.Placements
	}
	for k, n := range groups {
		out.Groups = append(out.Groups, SessionTallyGroup{State: k.state, Outcome: k.outcome, NeedsMe: k.needs, Count: n})
	}
	for k, n := range buckets {
		out.Buckets = append(out.Buckets, SessionTallyBucket{At: ats[k.at], State: k.state, Outcome: k.outcome, Count: n})
	}
	for k, n := range revs {
		out.Revisions = append(out.Revisions, SessionTallyRevision{Revision: k.rev, Status: k.status, Count: n})
	}
	out.Sort()
	for p := range seen {
		out.Partitions = append(out.Partitions, p)
	}
	sort.Strings(out.Partitions)
	if len(out.Partitions) > MaxFacetPartitions {
		out.Partitions, out.MorePartitions = out.Partitions[:MaxFacetPartitions], true
	}
	return out
}

// Sort puts the tally's lists in their order: groups by chip, outcome and
// needs-me, buckets by time, chip and outcome, revisions by number and
// status. A store returns them so; the order is no part of what is counted.
func (t *SessionTally) Sort() {
	sort.Slice(t.Groups, func(i, j int) bool {
		a, b := t.Groups[i], t.Groups[j]
		if a.State != b.State {
			return a.State < b.State
		}
		if a.Outcome != b.Outcome {
			return a.Outcome < b.Outcome
		}
		return !a.NeedsMe && b.NeedsMe
	})
	sort.Slice(t.Buckets, func(i, j int) bool {
		a, b := t.Buckets[i], t.Buckets[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		if a.State != b.State {
			return a.State < b.State
		}
		return a.Outcome < b.Outcome
	})
	sort.Slice(t.Revisions, func(i, j int) bool {
		a, b := t.Revisions[i], t.Revisions[j]
		if a.Revision != b.Revision {
			return a.Revision < b.Revision
		}
		return a.Status < b.Status
	})
}
