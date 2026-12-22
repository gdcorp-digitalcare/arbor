package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func spec(t *testing.T, s string) domain.ScheduleSpec {
	t.Helper()
	sp, err := domain.ParseScheduleSpec(s)
	require.NoError(t, err, s)
	return sp
}

// A five-field cron expression, evaluated in UTC: the next time strictly
// after the one given, to the minute.
func TestScheduleSpec_CronNext(t *testing.T) {
	cases := []struct{ spec, after, want string }{
		{"* * * * *", "2026-10-11T09:00:00Z", "2026-10-11T09:01:00Z"},
		{"* * * * *", "2026-10-11T09:00:30Z", "2026-10-11T09:01:00Z"},
		{"*/15 * * * *", "2026-10-11T09:07:00Z", "2026-10-11T09:15:00Z"},
		{"*/15 * * * *", "2026-10-11T09:45:00Z", "2026-10-11T10:00:00Z"},
		{"0 9 * * *", "2026-10-11T09:00:00Z", "2026-10-12T09:00:00Z"},
		{"0 9 * * *", "2026-10-11T08:59:59Z", "2026-10-11T09:00:00Z"},
		{"30 7 * * 1-5", "2026-10-10T08:00:00Z", "2026-10-12T07:30:00Z"}, // Saturday → Monday
		{"0 0 1 * *", "2026-10-11T00:00:00Z", "2026-11-01T00:00:00Z"},
		{"0 0 1 jan *", "2026-10-11T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"0 12 * * sun", "2026-10-11T12:00:00Z", "2026-10-18T12:00:00Z"}, // 2026-10-11 is a Sunday
		{"0 12 * * 7", "2026-10-11T11:00:00Z", "2026-10-11T12:00:00Z"},   // 7 is Sunday too
		{"5,10 1-2 * * *", "2026-10-11T01:10:00Z", "2026-10-11T02:05:00Z"},
		{"0 0 13 * 5", "2026-10-11T00:00:00Z", "2026-10-13T00:00:00Z"}, // day of month OR day of week: the 13th (a Tuesday)
		{"0 0 13 * 5", "2026-10-13T00:00:00Z", "2026-10-16T00:00:00Z"}, // then the Friday
		{"0 0 29 2 *", "2026-03-01T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"10-30/10 * * * *", "2026-10-11T09:10:00Z", "2026-10-11T09:20:00Z"},
		{"@daily", "2026-10-11T09:00:00Z", "2026-10-12T00:00:00Z"},
		{"@hourly", "2026-10-11T09:00:00Z", "2026-10-11T10:00:00Z"},
	}
	for _, c := range cases {
		got := spec(t, c.spec).Next(utc(c.after))
		assert.Equal(t, utc(c.want), got, "%s after %s", c.spec, c.after)
	}
	// another zone's time is read in UTC
	paris := time.FixedZone("CEST", 2*3600)
	assert.Equal(t, utc("2026-10-12T09:00:00Z"), spec(t, "0 9 * * *").Next(time.Date(2026, 10, 11, 11, 0, 0, 0, paris)))
}

// every <duration>: aligned to multiples of the duration since the Unix
// epoch, so every node computes the same ticks.
func TestScheduleSpec_EveryNext(t *testing.T) {
	sp := spec(t, "every 15m")
	assert.Equal(t, utc("2026-10-11T09:15:00Z"), sp.Next(utc("2026-10-11T09:00:00Z")))
	assert.Equal(t, utc("2026-10-11T09:15:00Z"), sp.Next(utc("2026-10-11T09:14:59Z")))
	assert.Equal(t, utc("2026-10-11T12:00:00Z"), spec(t, "every 6h").Next(utc("2026-10-11T09:00:00Z")))
	assert.Equal(t, "every 15m0s", sp.String())
	assert.Equal(t, "0 9 * * *", spec(t, "  0  9 * * * ").String(), "the spec as written, its spaces collapsed")
}

func TestScheduleSpec_Refused(t *testing.T) {
	for _, s := range []string{"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *",
		"* * * 13 *", "* * * * 8", "*/0 * * * *", "5-1 * * * *", "a * * * *", "@sometimes", "every", "every 10s", "every 90s",
		"every -5m", "every banana", "0 0 30 2 *", "1,,2 * * * *"} {
		_, err := domain.ParseScheduleSpec(s)
		assert.Error(t, err, "%q", s)
	}
}

func scheduledManifest(partition string, decls map[string]domain.ScheduleDecl) domain.Manifest {
	m := domain.Manifest{App: "brief", Roots: []string{"front", "web"}, Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}},
		Agents: map[string]domain.AgentDef{"front": {}, "web": {}}, Schedules: decls}
	if partition != "" {
		m.Session.Partition = &domain.PartitionDecl{By: partition}
		m.Inputs = map[string]domain.LabelSpec{partition: {Type: domain.LabelString}}
	}
	return m
}

func parseManifest(t *testing.T, m domain.Manifest) error {
	t.Helper()
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	_, err = domain.ParseManifest(raw)
	return err
}

func scheduleCodes(err error) map[string]string {
	out := map[string]string{}
	if e := domain.As(err); e != nil {
		for _, d := range e.Details {
			out[d.Field] = d.Code
		}
	}
	return out
}

// The bundle declares its schedules by name: what each posts (a text, or
// a kind and a payload), the root it posts to (exposed or not: web is
// internal) and, when the app is partitioned, the partition (or the
// environment's).
func TestScheduleDecl_Validated(t *testing.T) {
	ok := scheduledManifest("customer", map[string]domain.ScheduleDecl{
		"morning":  {Root: "front", Text: "brief me", Description: "the morning brief"},
		"tick":     {Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"type":"tick"}`), Root: "web", Partition: "acme"},
		"no-kind_": {Root: "front", Payload: json.RawMessage(`{"text":"x"}`)},
	})
	require.NoError(t, parseManifest(t, ok))

	bad := scheduledManifest("", map[string]domain.ScheduleDecl{
		"Bad Name": {Root: "front", Text: "x"},
		"both":     {Root: "front", Text: "x", Payload: json.RawMessage(`{"a":1}`)},
		"neither":  {Root: "front"},
		"nogw":     {Text: "x"},
		"array":    {Root: "front", Payload: json.RawMessage(`[1]`)},
		"kind":     {Root: "front", Kind: "wake", Payload: json.RawMessage(`{}`)},
		"textkind": {Root: "front", Text: "x", Kind: domain.KindClientEvent},
		"gw":       {Text: "x", Root: "ghost"},
		"part":     {Root: "front", Text: "x", Partition: "acme"},
	})
	got := scheduleCodes(parseManifest(t, bad))
	assert.Equal(t, map[string]string{
		"schedules.Bad Name":       "format.schedule_name",
		"schedules.both":           "one_of",
		"schedules.neither":        "required",
		"schedules.array.payload":  "type.object",
		"schedules.kind.kind":      "enum",
		"schedules.textkind.kind":  "not_applicable",
		"schedules.gw.root":        "not_root",
		"schedules.nogw.root":      "required",
		"schedules.part.partition": "unpartitioned",
	}, got)

	malformed := scheduledManifest("customer", map[string]domain.ScheduleDecl{"m": {Root: "front", Text: "x", Partition: "no spaces"}})
	assert.Equal(t, map[string]string{"schedules.m.partition": "format.partition"}, scheduleCodes(parseManifest(t, malformed)))
}

// The message a declaration posts: a text is a user message with the text.
func TestScheduleDecl_Message(t *testing.T) {
	k, p := domain.ScheduleDecl{Text: "brief me"}.Message()
	assert.Equal(t, domain.KindUserMsg, k)
	assert.JSONEq(t, `{"text":"brief me"}`, string(p))
	k, p = domain.ScheduleDecl{Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"type":"tick"}`)}.Message()
	assert.Equal(t, domain.KindClientEvent, k)
	assert.JSONEq(t, `{"type":"tick"}`, string(p))
	k, _ = domain.ScheduleDecl{Payload: json.RawMessage(`{}`)}.Message()
	assert.Equal(t, domain.KindUserMsg, k)
}

// The environment's setting: a spec, a partition, the overlap rule and
// paused; each field checked with a detail of its own.
func TestScheduleSettings_Shape(t *testing.T) {
	s := domain.AppSettings{App: "brief", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}, Schedules: map[string]domain.ScheduleSettings{
		"morning": {Spec: "0 7 * * 1-5", Overlap: domain.ScheduleOverlapAllow, Paused: true},
		"tick":    {Spec: "every 5m"},
	}}
	require.NoError(t, domain.ValidateSettingsShape(s))

	s.Schedules = map[string]domain.ScheduleSettings{
		"morning":  {Spec: "0 7 * *"},
		"tick":     {Spec: "every 5m", Overlap: "queue"},
		"Bad Name": {Spec: "every 5m"},
		"p":        {Spec: "every 5m", Partition: "no spaces"},
	}
	assert.Equal(t, map[string]string{
		"schedule.morning.spec": "format.schedule",
		"schedule.tick.overlap": "enum",
		"schedule.Bad Name":     "format.schedule_name",
		"schedule.p.partition":  "format.partition",
	}, scheduleCodes(domain.ValidateSettingsShape(s)))
	assert.Equal(t, map[string]string{
		"schedule.morning.spec": "format.schedule",
		"schedule.tick.overlap": "enum",
		"schedule.Bad Name":     "format.schedule_name",
		"schedule.p.partition":  "format.partition",
	}, scheduleCodes(domain.ValidateSettingsDocShape(s)), "and in one document")
}

// Against the bundle: a partition the declaration fixes may not be set
// again, and an unpartitioned app's schedule takes none.
func TestScheduleSettings_AgainstManifest(t *testing.T) {
	m := scheduledManifest("customer", map[string]domain.ScheduleDecl{"fixed": {Root: "front", Text: "x", Partition: "acme"}, "open": {Root: "front", Text: "y"}})
	s := domain.AppSettings{App: "brief", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}, Schedules: map[string]domain.ScheduleSettings{
		"fixed": {Spec: "every 5m", Partition: "other"},
		"open":  {Spec: "every 5m", Partition: "acme"},
		"gone":  {Spec: "every 5m"},
	}}
	assert.Equal(t, map[string]string{"schedule.fixed.partition": "fixed"}, scheduleCodes(domain.ValidateSettings(s, m)),
		"a setting for a schedule the bundle does not declare is a warning, not an error")

	flat := scheduledManifest("", map[string]domain.ScheduleDecl{"open": {Root: "front", Text: "y"}})
	s.Schedules = map[string]domain.ScheduleSettings{"open": {Spec: "every 5m", Partition: "acme"}}
	assert.Equal(t, map[string]string{"schedule.open.partition": "unpartitioned"}, scheduleCodes(domain.ValidateSettings(s, flat)))
}

// SchedulesOf is every declared schedule against the settings: armed when
// the environment gives it a spec, for a partitioned app a partition, and
// the bundle has the root it posts to; it fires through the
// setting's ingress, latest when it names none.
func TestSchedulesOf(t *testing.T) {
	m := scheduledManifest("customer", map[string]domain.ScheduleDecl{
		"fixed":   {Text: "x", Partition: "acme", Root: "web"},
		"open":    {Root: "front", Text: "y"},
		"unarmed": {Root: "front", Text: "z"},
		"nopart":  {Root: "front", Text: "w"},
		"nogate":  {Text: "v", Partition: "acme", Root: "ghost"},
	})
	s := domain.AppSettings{App: "brief", Schedules: map[string]domain.ScheduleSettings{
		"fixed":  {Spec: "every 5m", Paused: true},
		"open":   {Spec: "0 7 * * *", Partition: "globex", Overlap: domain.ScheduleOverlapAllow, Ingress: "prod"},
		"nopart": {Spec: "every 5m"},
		"nogate": {Spec: "every 5m"},
	}}
	got := domain.SchedulesOf(m, s)
	require.Len(t, got, 5)
	byName := map[string]domain.Schedule{}
	for _, sc := range got {
		byName[sc.Name] = sc
	}
	assert.Equal(t, []string{"fixed", "nogate", "nopart", "open", "unarmed"}, []string{got[0].Name, got[1].Name, got[2].Name, got[3].Name, got[4].Name}, "by name")
	assert.False(t, byName["nogate"].Armed, "the bundle has no root ghost: it would fail at every firing")
	assert.Equal(t, "root", byName["nogate"].Missing)
	assert.Contains(t, byName["nogate"].Reason, "schedules.nogate.root")
	assert.Equal(t, domain.ScheduleIngressDefault, byName["fixed"].Ingress, "latest when the setting names none")
	assert.Equal(t, "prod", byName["open"].Ingress)

	f := byName["fixed"]
	assert.True(t, f.Armed)
	assert.Equal(t, "brief", f.App)
	assert.Equal(t, "acme", f.Partition)
	assert.Equal(t, domain.SchedulePartitionFromBundle, f.PartitionSource)
	assert.Equal(t, domain.ScheduleOverlapSkip, f.Overlap, "skip is the default")
	assert.True(t, f.Paused)
	assert.Equal(t, "web", f.Root, "an internal root: a schedule is Arbor's own")

	o := byName["open"]
	assert.True(t, o.Armed)
	assert.Equal(t, "globex", o.Partition)
	assert.Equal(t, domain.SchedulePartitionFromSettings, o.PartitionSource)
	assert.Equal(t, domain.ScheduleOverlapAllow, o.Overlap)

	assert.False(t, byName["unarmed"].Armed)
	assert.Contains(t, byName["unarmed"].Reason, "schedule.unarmed.spec")
	assert.False(t, byName["nopart"].Armed, "a partitioned app's schedule needs a partition")
	assert.Contains(t, byName["nopart"].Reason, "schedule.nopart.partition")

	// a declaration naming no root (one no publish lets through) is never
	// armed: there is no default root
	bare := domain.SchedulesOf(scheduledManifest("", map[string]domain.ScheduleDecl{"open": {Text: "y"}}),
		domain.AppSettings{App: "brief", Schedules: map[string]domain.ScheduleSettings{"open": {Spec: "every 5m"}}})
	require.Len(t, bare, 1)
	assert.False(t, bare[0].Armed)
	assert.Empty(t, bare[0].Root, "no root is filled in")
	assert.Equal(t, "root", bare[0].Missing)

	flat := scheduledManifest("", map[string]domain.ScheduleDecl{"open": {Root: "front", Text: "y"}})
	got = domain.SchedulesOf(flat, domain.AppSettings{App: "brief", Schedules: map[string]domain.ScheduleSettings{"open": {Spec: "every 5m"}}})
	require.Len(t, got, 1)
	assert.True(t, got[0].Armed, "an unpartitioned app's schedule posts to the app")
	assert.Empty(t, got[0].Partition)
}

// The identity a firing posts as: the app's own service identity.
func TestScheduleIdentity(t *testing.T) {
	id := domain.ScheduleIdentity("brief")
	assert.Equal(t, "app:brief", id.Subject)
	assert.Equal(t, domain.AudienceService, id.Audience)
}
