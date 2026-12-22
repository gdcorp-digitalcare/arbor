package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Schedules (docs/2026-10-04-design-resource.md §6, docs/model.md §2.1 "Schedules"):
// the bundle declares each by name (Manifest.Schedules: what it posts and
// where), the environment arms it (AppSettings.Schedules: the spec, the
// partition when the declaration leaves it, the overlap rule, paused). A
// schedule belongs to the app and its environment, never to a session: the
// schedules module fires it as a post to the partition (or, for an app with
// no partition, to the app) against the app's routing as it stands, the way
// a client's post to a partition is made. The spec is evaluated in UTC.

// SchedulesModule is the schedules module's name.
const SchedulesModule = "schedules"

// Overlap rules (ScheduleSettings.Overlap): skip, the default, drops a
// firing while the partition has a running session; allow posts anyway
// (under one the post lands in the running session; under many it opens
// another).
const (
	ScheduleOverlapSkip  = "skip"
	ScheduleOverlapAllow = "allow"
)

// The outcomes of a firing.
const (
	ScheduleFired   = "fired"
	ScheduleSkipped = "skipped"
	ScheduleFailed  = "failed"
)

// Where an armed schedule's partition comes from (Schedule.PartitionSource).
const (
	SchedulePartitionFromBundle   = "bundle"
	SchedulePartitionFromSettings = "settings"
)

// Codes of a schedule's details.
const (
	CodeScheduleName   = "format.schedule_name"
	CodeScheduleSpec   = "format.schedule"
	CodeScheduleFixed  = "fixed"
	CodeUnpartitioned  = "unpartitioned"
	CodeScheduleNoSpec = "not_armed"
)

// ScheduleNamePattern is a schedule's name.
const ScheduleNamePattern = `^[a-z][a-z0-9_-]{0,31}$`

var scheduleNameRE = regexp.MustCompile(ScheduleNamePattern)

// ValidScheduleName reports whether name is a well-formed schedule name.
func ValidScheduleName(name string) bool { return scheduleNameRE.MatchString(name) }

// ScheduleDecl is one schedule as the bundle declares it
// (bundle({ schedules })): what it posts, a text (a user message with the
// text) or a kind (user_msg, the default, or client_event) and a payload
// (an object); the root it posts to (required: a root of the bundle,
// exposed or not, since a schedule is Arbor's own machinery,
// docs/2026-11-06-design-exposure.md D3); and the partition it posts to when the app
// is partitioned ("" leaves it to the environment's setting). Never the
// spec: when it runs is the environment's.
type ScheduleDecl struct {
	Description string          `json:"description,omitempty"`
	Text        string          `json:"text,omitempty"`
	Kind        MessageKind     `json:"kind,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Root        string          `json:"root,omitempty"`
	Partition   string          `json:"partition,omitempty"`
}

// Message is what a firing posts: the kind (user_msg unless declared) and
// the payload ({"text": …} for a text).
func (d ScheduleDecl) Message() (MessageKind, json.RawMessage) {
	if d.Text != "" {
		raw, _ := json.Marshal(map[string]string{"text": d.Text})
		return KindUserMsg, raw
	}
	kind := d.Kind
	if kind == "" {
		kind = KindUserMsg
	}
	return kind, append(json.RawMessage(nil), d.Payload...)
}

// ScheduleSettings is one schedule's setting in the environment
// (settings schedule.<name>): the spec (a five-field cron expression or
// "every <duration>"; absent: the schedule is not armed), the partition
// when the declaration leaves it, the ingress it fires through ("" is
// latest, docs/2026-10-23-design-ingress.md §3.7), the overlap rule (skip, the
// default, or allow) and paused (the next run is computed, nothing fires).
type ScheduleSettings struct {
	Spec      string `json:"spec,omitempty" arbor:""`
	Partition string `json:"partition,omitempty" arbor:""`
	Ingress   string `json:"ingress,omitempty" arbor:""`
	Overlap   string `json:"overlap,omitempty" arbor:""`
	Paused    bool   `json:"paused,omitempty" arbor:""`
}

// ScheduleIngressDefault is the ingress a schedule fires through when its
// setting names none: the system's, latest (catalog.IngressLatest).
const ScheduleIngressDefault = "latest"

// IngressOf is the ingress the schedule fires through, latest when unset.
func (s ScheduleSettings) IngressOf() string {
	if s.Ingress == "" {
		return ScheduleIngressDefault
	}
	return s.Ingress
}

// OverlapOf is the overlap rule, skip when unset.
func (s ScheduleSettings) OverlapOf() string {
	if s.Overlap == "" {
		return ScheduleOverlapSkip
	}
	return s.Overlap
}

// Schedule is one declared schedule against the environment's settings
// (SchedulesOf): what it posts, where, when, and whether it is armed (a
// spec, and a partition when the app is partitioned); Reason says what an
// unarmed one lacks.
type Schedule struct {
	App         string
	Name        string
	Description string
	Spec        string
	// Partition is where it posts ("" the app, for an app with no
	// partition); PartitionSource says whose it is (bundle, settings).
	Partition       string
	PartitionSource string
	Overlap         string
	Paused          bool
	// Root is the root it posts to (the declaration's, which is required)
	// and Ingress the ingress it fires through (the setting's, else
	// latest).
	Root    string
	Ingress string
	Kind    MessageKind
	Payload json.RawMessage
	Armed   bool
	Reason  string
	// Missing is what an unarmed schedule lacks: the setting "spec" or
	// "partition", or "root" when the bundle has no root of the name it
	// posts to ("" when armed, or when its spec does not parse).
	Missing string
}

// SchedulesOf is every schedule m declares against s, by name. A schedule
// posting to a root m does not have is never armed: it would fail at every
// firing (docs/2026-10-23-design-ingress.md §4 A9).
func SchedulesOf(m Manifest, s AppSettings) []Schedule {
	out := make([]Schedule, 0, len(m.Schedules))
	for _, name := range sortedKeys(m.Schedules) {
		d := m.Schedules[name]
		set := s.Schedules[name]
		kind, payload := d.Message()
		sc := Schedule{App: s.App, Name: name, Description: d.Description, Spec: set.Spec, Overlap: set.OverlapOf(), Paused: set.Paused,
			Root: d.Root, Ingress: set.IngressOf(), Kind: kind, Payload: payload}
		if sc.App == "" {
			sc.App = m.App
		}
		switch {
		case m.PartitionInput() == "":
		case d.Partition != "":
			sc.Partition, sc.PartitionSource = d.Partition, SchedulePartitionFromBundle
		case set.Partition != "":
			sc.Partition, sc.PartitionSource = set.Partition, SchedulePartitionFromSettings
		}
		switch {
		case set.Spec == "":
			sc.Reason, sc.Missing = fmt.Sprintf("the environment gives it no spec (schedule.%s.spec)", name), "spec"
		case m.PartitionInput() != "" && sc.Partition == "":
			sc.Missing = "partition"
			sc.Reason = fmt.Sprintf("the app is partitioned and neither the declaration nor the environment names a partition (schedule.%s.partition)", name)
		case d.Root == "":
			sc.Missing = "root"
			sc.Reason = fmt.Sprintf("it names no root, and a schedule posts to a root of the bundle (schedules.%s.root)", name)
		case !slices.Contains(m.Roots, d.Root):
			sc.Missing = "root"
			sc.Reason = fmt.Sprintf("it posts to %q, which is not a root of the bundle (schedules.%s.root)", d.Root, name)
		default:
			if _, err := ParseScheduleSpec(set.Spec); err != nil {
				sc.Reason = fmt.Sprintf("its spec does not parse (schedule.%s.spec): %s", name, As(err).Reason)
			} else {
				sc.Armed = true
			}
		}
		out = append(out, sc)
	}
	return out
}

// LedgerEventScheduleFired records, outside any step, that a schedule's
// firing posted its message to the session (usecase.FireSchedule): which
// schedule, its tick, and the message's seq (the position of its message
// row). A tick is otherwise known only by its poster, the app's own
// identity, which every schedule of the app shares; the firing's id, which
// names the schedule, is the message's id, and no ledger row carries that.
const LedgerEventScheduleFired = "schedule_fired"

// ScheduleFiredPayload is a schedule_fired event's payload.
type ScheduleFiredPayload struct {
	Schedule string    `json:"schedule"`
	Tick     time.Time `json:"tick"`
	Seq      int64     `json:"seq"`
}

// ScheduleIdentity is who a schedule of app posts as: the app's own
// service identity (subject "app:<app>", as arbor:node acts), with no
// scopes of its own: a service is privileged by its audience. A firing is
// Arbor's own machinery (Internal): it reaches an internal root, which
// arbor:node's calls, the app's code, do not.
func ScheduleIdentity(app string) Identity {
	return Identity{Subject: "app:" + app, Audience: AudienceService, Internal: true}
}

// scheduleDeclDetails checks the bundle's schedules (ParseManifest).
func scheduleDeclDetails(m Manifest) []Detail {
	var out []Detail
	for _, name := range sortedKeys(m.Schedules) {
		d := m.Schedules[name]
		f := "schedules." + name
		if !ValidScheduleName(name) {
			out = append(out, FieldDetail(f, CodeScheduleName, "a schedule's name matches "+ScheduleNamePattern))
			continue
		}
		hasPayload := len(d.Payload) > 0 && string(d.Payload) != "null"
		switch {
		case d.Text != "" && hasPayload:
			out = append(out, FieldDetail(f, "one_of", "a schedule posts a text or a payload, not both"))
		case d.Text == "" && !hasPayload:
			out = append(out, FieldDetail(f, "required", "a schedule posts something: a text, or a payload (with a kind)"))
		}
		if hasPayload {
			var obj map[string]json.RawMessage
			if json.Unmarshal(d.Payload, &obj) != nil {
				out = append(out, FieldDetail(f+".payload", "type.object", "a schedule's payload is a JSON object"))
			}
		}
		switch {
		case d.Kind == "":
		case d.Text != "":
			out = append(out, FieldDetail(f+".kind", "not_applicable", "a text is a user message; a kind goes with a payload"))
		case d.Kind != KindUserMsg && d.Kind != KindClientEvent:
			out = append(out, FieldDetail(f+".kind", "enum", fmt.Sprintf("kind %q: a schedule posts %s or %s", d.Kind, KindUserMsg, KindClientEvent)))
		}
		switch {
		case d.Root == "":
			out = append(out, FieldDetail(f+".root", "required", fmt.Sprintf("schedule %s names no root; a schedule posts to a root of the bundle", name)))
		case !slices.Contains(m.Roots, d.Root):
			out = append(out, FieldDetail(f+".root", "not_root", fmt.Sprintf("schedule %s posts to %q, which is not a root of the bundle", name, d.Root)))
		}
		switch {
		case d.Partition == "":
		case m.PartitionInput() == "":
			out = append(out, FieldDetail(f+".partition", CodeUnpartitioned, "the app declares no partition: its schedules post to the app"))
		case !ValidPartition(d.Partition):
			out = append(out, FieldDetail(f+".partition", "format.partition", "a partition matches "+PartitionPattern))
		}
	}
	return out
}

// scheduleSettingsDetails checks the settings' schedules as a shape.
func scheduleSettingsDetails(set map[string]ScheduleSettings) []Detail {
	var out []Detail
	for _, name := range sortedKeys(set) {
		s := set[name]
		f := "schedule." + name
		if !ValidScheduleName(name) {
			out = append(out, FieldDetail(f, CodeScheduleName, "a schedule's name matches "+ScheduleNamePattern))
			continue
		}
		if s.Spec != "" {
			if _, err := ParseScheduleSpec(s.Spec); err != nil {
				out = append(out, FieldDetail(f+".spec", CodeScheduleSpec, As(err).Reason))
			}
		}
		if s.Partition != "" && !ValidPartition(s.Partition) {
			out = append(out, FieldDetail(f+".partition", "format.partition", "a partition matches "+PartitionPattern))
		}
		if s.Ingress != "" && !ingressNamePattern.MatchString(s.Ingress) {
			out = append(out, FieldDetail(f+".ingress", "pattern", fmt.Sprintf("%q: an ingress's name is 1 to 32 of [a-z0-9_-]", s.Ingress)))
		}
		switch s.Overlap {
		case "", ScheduleOverlapSkip, ScheduleOverlapAllow:
		default:
			out = append(out, FieldDetail(f+".overlap", "enum", fmt.Sprintf("overlap %q: skip or allow", s.Overlap)))
		}
	}
	return out
}

// scheduleManifestDetails checks the settings' schedules against the
// bundle (ValidateSettings): a partition the declaration fixes is not set
// again, and an unpartitioned app's schedule takes none. A setting for a
// schedule the bundle does not declare is a warning (catalog), not this.
func scheduleManifestDetails(s AppSettings, m Manifest) []Detail {
	var out []Detail
	for _, name := range sortedKeys(s.Schedules) {
		set := s.Schedules[name]
		d, ok := m.Schedules[name]
		if !ok || set.Partition == "" {
			continue
		}
		f := "schedule." + name + ".partition"
		switch {
		case m.PartitionInput() == "":
			out = append(out, FieldDetail(f, CodeUnpartitioned, "the app declares no partition: its schedules post to the app"))
		case d.Partition != "":
			out = append(out, FieldDetail(f, CodeScheduleFixed, fmt.Sprintf("the bundle fixes this schedule's partition (%q)", d.Partition)))
		}
	}
	return out
}

// ---- the spec ---------------------------------------------------------------------------------

// ScheduleSpec is a parsed spec: a five-field cron expression (minute,
// hour, day of month, month, day of week; lists, ranges, steps, month and
// day names, 7 for Sunday too; a restricted day of month and day of week
// match either, as cron has it; @hourly, @daily, @midnight, @weekly,
// @monthly, @yearly, @annually) or "every <duration>" (whole minutes, at
// least one, aligned to multiples of the duration since the Unix epoch so
// every node computes the same ticks). Evaluated in UTC.
type ScheduleSpec struct {
	text  string
	every time.Duration
	cron  *cronSpec
}

type cronSpec struct {
	minute, hour, dom, month, dow uint64 // bit sets
	domStar, dowStar              bool
}

var cronMacros = map[string]string{
	"@hourly": "0 * * * *", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@weekly": "0 0 * * 0",
	"@monthly": "0 0 1 * *", "@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *",
}

var monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var dayNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// ParseScheduleSpec parses a spec; req.invalid.params with the reason when
// it is not one, or never fires.
func ParseScheduleSpec(s string) (ScheduleSpec, error) {
	text := strings.Join(strings.Fields(s), " ")
	bad := func(why string) (ScheduleSpec, error) {
		return ScheduleSpec{}, Invalid(fmt.Sprintf("spec %q: %s", text, why))
	}
	if text == "" {
		return bad("a spec is a five-field cron expression (\"0 7 * * 1-5\") or \"every <duration>\" (\"every 15m\")")
	}
	if rest, ok := strings.CutPrefix(text, "every"); ok && (rest == "" || rest[0] == ' ') {
		d, err := time.ParseDuration(strings.TrimSpace(rest))
		if err != nil {
			return bad("every takes a duration (\"every 15m\", \"every 6h\")")
		}
		if d < time.Minute || d%time.Minute != 0 {
			return bad("every takes whole minutes, at least one")
		}
		return ScheduleSpec{text: "every " + d.String(), every: d}, nil
	}
	expr := text
	if strings.HasPrefix(text, "@") {
		m, ok := cronMacros[text]
		if !ok {
			return bad("unknown macro; one of @hourly, @daily, @midnight, @weekly, @monthly, @yearly, @annually")
		}
		expr = m
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return bad(fmt.Sprintf("a cron expression has five fields (minute hour day-of-month month day-of-week), not %d", len(fields)))
	}
	c := &cronSpec{}
	var err error
	if c.minute, _, err = cronField(fields[0], 0, 59, nil); err != nil {
		return bad("minute: " + err.Error())
	}
	if c.hour, _, err = cronField(fields[1], 0, 23, nil); err != nil {
		return bad("hour: " + err.Error())
	}
	if c.dom, c.domStar, err = cronField(fields[2], 1, 31, nil); err != nil {
		return bad("day of month: " + err.Error())
	}
	if c.month, _, err = cronField(fields[3], 1, 12, monthNames); err != nil {
		return bad("month: " + err.Error())
	}
	if c.dow, c.dowStar, err = cronField(fields[4], 0, 7, dayNames); err != nil {
		return bad("day of week: " + err.Error())
	}
	if c.dow&(1<<7) != 0 { // 7 is Sunday
		c.dow |= 1
	}
	sp := ScheduleSpec{text: text, cron: c}
	if sp.Next(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)).IsZero() {
		return bad("it never fires")
	}
	return sp, nil
}

// cronField parses one field into a bit set over [lo, hi]; star says it
// was "*" (or "*/1"), which day matching needs.
func cronField(f string, lo, hi int, names map[string]int) (uint64, bool, error) {
	var bits uint64
	star := false
	for _, part := range strings.Split(f, ",") {
		if part == "" {
			return 0, false, fmt.Errorf("an empty list item")
		}
		rng, stepText, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, false, fmt.Errorf("step %q is not a whole number of at least 1", stepText)
			}
			step = n
		}
		from, to := lo, hi
		switch {
		case rng == "*":
			if step == 1 {
				star = true
			}
		default:
			a, b, isRange := strings.Cut(rng, "-")
			x, err := cronValue(a, lo, hi, names)
			if err != nil {
				return 0, false, err
			}
			from, to = x, x
			if isRange {
				y, err := cronValue(b, lo, hi, names)
				if err != nil {
					return 0, false, err
				}
				if y < x {
					return 0, false, fmt.Errorf("range %q runs backwards", rng)
				}
				to = y
			} else if hasStep {
				to = hi
			}
		}
		for v := from; v <= to; v += step {
			bits |= 1 << uint(v)
		}
	}
	return bits, star, nil
}

func cronValue(s string, lo, hi int, names map[string]int) (int, error) {
	if v, ok := names[strings.ToLower(s)]; ok {
		return v, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	if v < lo || v > hi {
		return 0, fmt.Errorf("%d is outside %d-%d", v, lo, hi)
	}
	return v, nil
}

// String is the spec as written (its spaces collapsed; every's duration in
// Go's form).
func (s ScheduleSpec) String() string { return s.text }

// Next is the first time the spec fires strictly after after, in UTC; the
// zero time when it never does (within eight years, for a cron spec).
func (s ScheduleSpec) Next(after time.Time) time.Time {
	after = after.UTC()
	if s.every > 0 {
		n := after.Unix() / int64(s.every/time.Second)
		return time.Unix((n+1)*int64(s.every/time.Second), 0).UTC()
	}
	if s.cron == nil {
		return time.Time{}
	}
	c := s.cron
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(8, 0, 0)
	for t.Before(limit) {
		if c.month&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !c.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if c.hour&(1<<uint(t.Hour())) == 0 {
			t = t.Truncate(time.Hour).Add(time.Hour)
			continue
		}
		if c.minute&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

// dayMatches is cron's day rule: with both the day of month and the day of
// week restricted, either matches; with one "*", the other decides.
func (c *cronSpec) dayMatches(t time.Time) bool {
	dom := c.dom&(1<<uint(t.Day())) != 0
	dow := c.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case c.domStar && c.dowStar:
		return true
	case c.domStar:
		return dow
	case c.dowStar:
		return dom
	}
	return dom || dow
}
