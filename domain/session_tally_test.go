package domain_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

var tallyNow = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

func agentAt(id, parent string, st domain.AgentStatus, mod func(*domain.Agent)) domain.Agent {
	a := domain.Agent{ID: id, ParentID: parent, Status: st}
	if mod != nil {
		mod(&a)
	}
	return a
}

func leaseUntil(t time.Time, epoch, final int64) func(*domain.Agent) {
	return func(a *domain.Agent) {
		a.LeaseHolder, a.LeaseExpiresAt, a.Epoch, a.FinalEpoch = "node", &t, epoch, final
	}
}

func holding(a *domain.Agent) {
	a.Projection = []byte(`{"held":[{"call_id":"c1","tool":"ask"}]}`)
}

func TestSessionStateOf(t *testing.T) {
	open := domain.Session{Status: domain.SessionRunning}
	live := leaseUntil(tallyNow.Add(time.Minute), 2, 1)
	for name, c := range map[string]struct {
		s      domain.Session
		agents []domain.Agent
		now    time.Time
		state  string
		chip   string
		needs  bool
	}{
		"no agents":        {open, nil, tallyNow, "idle", "idle", false},
		"a turn open":      {open, []domain.Agent{agentAt("a", "", domain.AgentRunning, live)}, tallyNow, "running", "running", false},
		"lease lapsed":     {open, []domain.Agent{agentAt("a", "", domain.AgentRunning, live)}, tallyNow.Add(time.Minute), "idle", "idle", false},
		"a resident idles": {open, []domain.Agent{agentAt("a", "", domain.AgentRunning, leaseUntil(tallyNow.Add(time.Minute), 2, 2))}, tallyNow, "idle", "idle", false},
		"a held call":      {open, []domain.Agent{agentAt("a", "", domain.AgentRunning, holding)}, tallyNow, "waiting", "waiting", true},
		"a held call and a turn": {open, []domain.Agent{agentAt("a", "", domain.AgentRunning, holding), agentAt("b", "a", domain.AgentRunning, live)},
			tallyNow, "running", "running", true},
		"a parked root": {open, []domain.Agent{agentAt("a", "", domain.AgentParked, nil), agentAt("b", "a", domain.AgentRunning, live)}, tallyNow, "parked", "parked", true},
		"a parked child": {open, []domain.Agent{agentAt("a", "", domain.AgentRunning, nil), agentAt("b", "a", domain.AgentParked, nil)},
			tallyNow, "idle", "idle", true},
		"closing":  {domain.Session{Status: domain.SessionClosing}, []domain.Agent{agentAt("a", "", domain.AgentParked, nil)}, tallyNow, "closing", "idle", true},
		"closed":   {domain.Session{Status: domain.SessionClosed}, []domain.Agent{agentAt("a", "", domain.AgentParked, holding)}, tallyNow, "closed", "closed", false},
		"archived": {domain.Session{Status: domain.SessionArchived}, nil, tallyNow, "archived", "archived", false},
		"an empty holder is no lease": {open, []domain.Agent{agentAt("a", "", domain.AgentRunning, func(a *domain.Agent) {
			e := tallyNow.Add(time.Minute)
			a.LeaseExpiresAt, a.Epoch = &e, 2
		})}, tallyNow, "idle", "idle", false},
	} {
		t.Run(name, func(t *testing.T) {
			got := domain.SessionStateOf(c.s, c.agents, c.now)
			assert.Equal(t, c.state, got)
			assert.Equal(t, c.chip, domain.SessionChip(got))
			assert.Equal(t, c.needs, domain.SessionNeedsMe(c.s, c.agents))
		})
	}
	for _, chip := range domain.SessionChips() {
		assert.Equal(t, chip, domain.SessionChip(chip), "a chip is its own chip")
	}
}

func TestFoldASCIIAndLikeEscape(t *testing.T) {
	assert.Equal(t, "abc xyz-9", domain.FoldASCII("ABC XyZ-9"))
	assert.Equal(t, "Éclair", domain.FoldASCII("ÉCLAIR"), "a letter outside ASCII is left as it is")
	assert.Equal(t, "éclair", domain.FoldASCII("éclair"))
	assert.Equal(t, "", domain.FoldASCII(""))
	assert.Equal(t, `100\% done\_ok a\\b`, domain.LikeEscape(`100% done_ok a\b`))
	assert.Equal(t, "plain", domain.LikeEscape("plain"))
}

func TestMatchesText(t *testing.T) {
	s := domain.Session{ID: "p1.Abc-9", ExternalID: "Ticket-77", Labels: map[string]string{"name": "Alpha_Run", "Z": "q"}}
	for text, want := range map[string]bool{
		"":          true,
		"P1.ABC":    true,
		"abc":       false, // within the id, not at its start
		"ticket":    true,
		"KET-7":     true,
		"alpha_":    true,
		"ALPHA_RUN": true,
		"name":      false, // a key is no value
		"q":         true,
		"z":         false,
		"%":         false,
		"alpha%":    false,
	} {
		assert.Equal(t, want, domain.SessionFilter{Text: text}.MatchesText(s), "text %q", text)
	}
	accent := domain.Session{ID: "x", ExternalID: "ÉCLAIR"}
	assert.True(t, domain.SessionFilter{Text: "Éclair"}.MatchesText(accent))
	assert.False(t, domain.SessionFilter{Text: "éclair"}.MatchesText(accent), "é is not É")
}

func TestSessionFilterCheck(t *testing.T) {
	assert.NoError(t, domain.SessionFilter{App: "a"}.Check())
	assert.NoError(t, domain.SessionFilter{States: []string{"idle", "closed"}, NeedsMe: true, Now: tallyNow}.Check())
	for name, f := range map[string]domain.SessionFilter{"states": {States: []string{"idle"}}, "needs me": {NeedsMe: true}} {
		err := f.Check()
		require.True(t, domain.HasCode(err, "req.invalid"), name)
		assert.Equal(t, "now", domain.As(err).Details[0].Field, name)
	}
	err := domain.SessionFilter{States: []string{"closing"}, Now: tallyNow}.Check()
	assert.Equal(t, "states", domain.As(err).Details[0].Field, "closing is no chip")
	assert.True(t, domain.SessionFilter{Status: domain.SessionStatusAll}.MatchesStatus(domain.Session{Status: domain.SessionArchived}))
	assert.False(t, domain.SessionFilter{}.MatchesStatus(domain.Session{Status: domain.SessionArchived}))
}

func TestTallyQueryCheck(t *testing.T) {
	f := domain.SessionFilter{Now: tallyNow}
	assert.NoError(t, domain.TallyQuery{Counts: true}.Check(f))
	assert.NoError(t, domain.TallyQuery{Facets: true, ByRevision: true}.Check(domain.SessionFilter{}))
	assert.NoError(t, domain.TallyQuery{}.Check(domain.SessionFilter{}))
	assert.Equal(t, "now", domain.As(domain.TallyQuery{Counts: true}.Check(domain.SessionFilter{})).Details[0].Field)
	assert.Equal(t, "now", domain.As(domain.TallyQuery{From: tallyNow, Step: time.Hour}.Check(domain.SessionFilter{})).Details[0].Field)
	assert.Equal(t, "from", domain.As(domain.TallyQuery{Step: time.Hour}.Check(f)).Details[0].Field)
	assert.Equal(t, "step", domain.As(domain.TallyQuery{From: tallyNow, Step: time.Nanosecond}.Check(f)).Details[0].Field)
	assert.Error(t, domain.TallyQuery{From: tallyNow, Step: -time.Hour}.Check(f))
}

func TestBucketIndex(t *testing.T) {
	from := tallyNow
	for d, want := range map[time.Duration]int64{
		0:                          0,
		time.Hour - 1:              0,
		time.Hour:                  1,
		3*time.Hour + 5:            3,
		-1:                         -1,
		-time.Hour:                 -1,
		-time.Hour - 1:             -2,
		-5*time.Hour + time.Second: -5,
	} {
		assert.Equal(t, want, domain.BucketIndex(from.Add(d), from, time.Hour), "%v", d)
	}
}

func TestTallyOfAndMerge(t *testing.T) {
	mk := func(id, app, part string, rev int, status domain.SessionStatus, h int, out string) domain.Session {
		s := domain.Session{ID: id, Definition: domain.Definition{App: app, Partition: part, Revision: rev}, Status: status, CreatedAt: tallyNow.Add(time.Duration(h) * time.Hour)}
		if out != "" {
			s.Outcome = &domain.Outcome{Status: out}
		}
		return s
	}
	all := []domain.Session{
		mk("p1.a", "x", "", 1, domain.SessionRunning, 0, ""),
		mk("p1.b", "x", "east", 1, domain.SessionRunning, 1, ""),
		mk("p2.c", "x", "west", 2, domain.SessionClosed, 2, "succeeded"),
		mk("p2.d", "x", "west", 2, domain.SessionArchived, 3, "failed"),
		mk("p3.e", "y", "north", 1, domain.SessionRunning, 4, ""),
	}
	held := map[string][]domain.Agent{"p1.b": {agentAt("a", "", domain.AgentRunning, holding)}}
	agents := func(s domain.Session) []domain.Agent { return held[s.ID] }
	f := domain.SessionFilter{App: "x", Status: domain.SessionStatusAll, Now: tallyNow}
	q := domain.TallyQuery{Counts: true, From: tallyNow.Add(time.Hour), Step: 2 * time.Hour, Facets: true, ByRevision: true}
	got, err := domain.TallyOf(all, agents, f, q)
	require.NoError(t, err)
	assert.Equal(t, 4, got.Total)
	assert.Equal(t, tallyNow, *got.Oldest)
	assert.Equal(t, []domain.SessionTallyGroup{
		{State: "archived", Outcome: "failed", Count: 1},
		{State: "closed", Outcome: "succeeded", Count: 1},
		{State: "idle", Count: 1},
		{State: "waiting", NeedsMe: true, Count: 1},
	}, got.Groups)
	assert.Equal(t, 1, got.Older)
	assert.Equal(t, []domain.SessionTallyBucket{
		{At: tallyNow.Add(time.Hour), State: "closed", Outcome: "succeeded", Count: 1},
		{At: tallyNow.Add(time.Hour), State: "waiting", Count: 1},
		{At: tallyNow.Add(3 * time.Hour), State: "archived", Outcome: "failed", Count: 1},
	}, got.Buckets)
	assert.Equal(t, []string{"east", "west"}, got.Partitions)
	assert.Equal(t, 2, got.Placements, "p1 and p2 of app x")
	assert.Equal(t, tallyNow, *got.Since)
	assert.Equal(t, []domain.SessionTallyRevision{
		{Revision: 1, Status: domain.SessionRunning, Count: 2},
		{Revision: 2, Status: domain.SessionArchived, Count: 1},
		{Revision: 2, Status: domain.SessionClosed, Count: 1},
	}, got.Revisions)

	// two halves, merged, are the whole
	a, err := domain.TallyOf(all[:2], agents, f, q)
	require.NoError(t, err)
	b, err := domain.TallyOf(all[2:], agents, f, q)
	require.NoError(t, err)
	merged := domain.MergeTallies([]domain.SessionTally{a, b}, q)
	assert.Equal(t, got.Groups, merged.Groups)
	assert.Equal(t, got.Buckets, merged.Buckets)
	assert.Equal(t, got.Revisions, merged.Revisions)
	assert.Equal(t, got.Total, merged.Total)
	assert.Equal(t, got.Older, merged.Older)
	assert.Equal(t, got.Oldest, merged.Oldest)
	assert.Equal(t, got.Since, merged.Since)
	assert.Equal(t, got.Partitions, merged.Partitions)
	assert.Equal(t, got.Placements, merged.Placements)

	// nothing asked for, nothing computed
	none, err := domain.TallyOf(all, agents, domain.SessionFilter{}, domain.TallyQuery{})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionTally{}, none)
	_, err = domain.TallyOf(all, agents, domain.SessionFilter{}, domain.TallyQuery{Counts: true})
	assert.Equal(t, "now", domain.As(err).Details[0].Field)
}

func TestTallyOfCutsThePartitionsAtFiveHundred(t *testing.T) {
	var all []domain.Session
	for i := 0; i < domain.MaxFacetPartitions+3; i++ {
		all = append(all, domain.Session{ID: fmt.Sprintf("s%d", i), Definition: domain.Definition{App: "x", Partition: fmt.Sprintf("part-%04d", i)}, Status: domain.SessionRunning, CreatedAt: tallyNow})
	}
	got, err := domain.TallyOf(all, nil, domain.SessionFilter{App: "x"}, domain.TallyQuery{Facets: true})
	require.NoError(t, err)
	require.Len(t, got.Partitions, domain.MaxFacetPartitions)
	assert.True(t, got.MorePartitions)
	assert.Equal(t, "part-0000", got.Partitions[0])
	assert.Equal(t, "part-0499", got.Partitions[len(got.Partitions)-1], "the first five hundred, sorted")

	a, _ := domain.TallyOf(all[:300], nil, domain.SessionFilter{App: "x"}, domain.TallyQuery{Facets: true})
	b, _ := domain.TallyOf(all[250:], nil, domain.SessionFilter{App: "x"}, domain.TallyQuery{Facets: true})
	merged := domain.MergeTallies([]domain.SessionTally{a, b}, domain.TallyQuery{Facets: true})
	assert.Len(t, merged.Partitions, domain.MaxFacetPartitions, "the union is cut too")
	assert.True(t, merged.MorePartitions)
}

func TestFilterRefusesUnstorableText(t *testing.T) {
	for _, v := range []string{"a\x00b", "\xff", "ok\xc3"} {
		for field, f := range map[string]domain.SessionFilter{
			"app":         {App: v},
			"external_id": {ExternalID: v},
			"partition":   {Partition: v},
			"participant": {Participant: v},
			"text":        {Text: v},
			"outcome":     {Outcome: v},
			"labels":      {Labels: map[string]string{"k": v}},
			"after":       {After: &domain.SessionCursor{ID: v}},
		} {
			err := f.Check()
			require.True(t, domain.HasCode(err, "req.invalid"), "%s %q", field, v)
			assert.Equal(t, field, domain.As(err).Details[0].Field)
			err = domain.TallyQuery{ByRevision: true}.Check(f)
			assert.Equal(t, field, domain.As(err).Details[0].Field, "a tally too: %s", field)
		}
		assert.Equal(t, "labels", domain.As(domain.SessionFilter{Labels: map[string]string{v: "x"}}.Check()).Details[0].Field, "a label's key")
	}
	assert.NoError(t, domain.SessionFilter{Text: "héllo ✓", Labels: map[string]string{"ключ": "值"}}.Check())
}

func TestTallyQueryNormalizeCutsFromToTheMicrosecond(t *testing.T) {
	from := tallyNow.Add(1500 * time.Nanosecond)
	got := domain.TallyQuery{From: from, Step: time.Hour}.Normalize()
	assert.Equal(t, tallyNow.Add(time.Microsecond), got.From)
	assert.Equal(t, time.Hour, got.Step)
	assert.True(t, domain.TallyQuery{}.Normalize().From.IsZero())
}
