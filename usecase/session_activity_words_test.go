package usecase

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The article a sentence writes before a variable word (a role, a kind)
// follows its sound: "an approver", "a user", "an hour", "a unit".
func TestTheArticleBeforeAWordFollowsItsSound(t *testing.T) {
	for word, want := range map[string]string{
		"approver": "an", "employee": "an", "operator": "an", "admin": "an", "intern": "an", "umpire": "an",
		"user": "a", "customer": "a", "staff": "a", "player": "a", "dm": "a", "unit": "a", "euro_desk": "a",
		"one_off": "a", "hour": "an", "": "a",
	} {
		assert.Equal(t, want, Article(word), "%q", word)
	}
}

// Every sentence that writes an article before a role goes through it.
func TestARoleIsWrittenWithItsArticle(t *testing.T) {
	n := actNames{actor: func(id string) string { return id }, person: func(id string) string { return id }}
	assert.Equal(t, "an `approver`", plainClause(Clause{Parts: addresseeParts(&domain.CallAddressee{Role: "approver"}, n)}))
	assert.Equal(t, "a `staff`", plainClause(Clause{Parts: addresseeParts(&domain.CallAddressee{Role: "staff"}, n)}))
	assert.Equal(t, "its parent", plainClause(Clause{Parts: addresseeParts(&domain.CallAddressee{Parent: true}, n)}))
	assert.True(t, needAddressee(&domain.CallAddressee{Parent: true}).Parent)
	door := &Act{Kind: ActRefused, Type: "inbox", Role: "employee"}
	assert.Equal(t, "Refused a message from an `employee` at the door", plainClause(leadOf(door, nil, n)))

	s, agents, _ := activityFixture()
	s.Participants = append(s.Participants, domain.Participant{ID: "p2", Role: "approver"}, domain.Participant{ID: "p3", Role: "user"})
	m := &assembler{r: activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)}
	assert.Equal(t, "an approver", m.namer().person("p2"))
	assert.Equal(t, "a user", m.namer().person("p3"))
}

// A rest clause of two phrases reads as one sentence: a timed-out approval
// is "Timed out: nobody answered after 1h00m"; an answer with no one named
// has no doubled space.
func TestAnApprovalsRestReadsAsOneSentence(t *testing.T) {
	n := actNames{actor: func(id string) string { return id }, person: func(id string) string { return id }}
	hour, none := int64(3_600_000), int64(0)
	for _, c := range []struct {
		act  Act
		want string
	}{
		{Act{Kind: ActAskedPerson, Answer: domain.CallSettledTimedOut, WaitedMS: &hour}, "Timed out: nobody answered after 1h00m"},
		{Act{Kind: ActAskedPerson, Answer: domain.CallSettledTimedOut}, "Timed out: nobody answered"},
		{Act{Kind: ActAskedPerson, Answer: domain.CallSettledDenied, AnsweredBy: "ops", WaitedMS: &none}, "Denied by ops after 0ms"},
		{Act{Kind: ActAskedPerson, Answer: domain.CallSettledApproved, WaitedMS: &none}, "Approved after 0ms"},
	} {
		rest := restOf(&c.act, n)
		if assert.Len(t, rest, 1) {
			assert.Equal(t, c.want, plainClause(rest[0]))
		}
	}
}

// A role is named, never made plural: "the role `customer`", "the roles
// `customer`, `staff`"; the door's count the same way.
func TestARoleIsNamedNotMadePlural(t *testing.T) {
	who := text("front")
	assert.Equal(t, "front to refuse the role `customer`: “handed to a person”",
		plainClause(Clause{Parts: inboxParts(&ActInbox{Refuse: []string{"customer"}, Reason: "handed to a person"}, who)}))
	assert.Equal(t, "front to refuse the roles `customer`, `staff`",
		plainClause(Clause{Parts: inboxParts(&ActInbox{Refuse: []string{"customer", "staff"}}, who)}))
	n := actNames{actor: func(id string) string { return id }, person: func(id string) string { return id }}
	counted := &Act{Kind: ActHeard, Type: string(domain.KindInboxRefused), Role: "staff"}
	assert.Equal(t, "Counted a message the door refused from the role `staff`", plainClause(heardWords(counted, &activityB{}, n)))
}

// A quiet run's lead is the one line that stands in for its turns, always
// shown: not mechanical.
func TestAQuietRunsLeadIsNotMechanical(t *testing.T) {
	for _, kind := range []string{"settled", "state_only"} {
		c := quietClause(QuietRun{Kind: kind, Count: 3})
		assert.False(t, c.Mechanical, kind)
		assert.Contains(t, plainClause(c), "Took 3 turns")
	}
}

// leadFrom (step 4) in place of leadOf, a change to the reference's code
// with no change to what it writes: an act told by its lesser facts alone
// takes the first as its lead and the rest as rest clauses, as leadOf
// did by shortening the act's own list; and, unlike leadOf, an act written
// again (a settle at a later head) is told the same, its facts kept.
func TestAnActToldByALesserFactIsWrittenTheSameTwice(t *testing.T) {
	n := actNames{actor: func(id string) string { return id }, person: func(id string) string { return id }}
	facts := []actExtra{{kind: extraInbox, inbox: &ActInbox{Refuse: []string{"user_msg"}}}, {kind: extraInbox, inbox: &ActInbox{Refuse: []string{"peer_msg"}}}}
	a := &Act{Kind: "step", extras: append([]actExtra(nil), facts...)}
	first, ok := facts[0].clause(n)
	assert.True(t, ok)
	first.Act = a.Kind
	second, ok := facts[1].clause(n)
	assert.True(t, ok)
	writeAct(a, nil, n)
	assert.Equal(t, first, a.Lead, "the first lesser fact leads")
	assert.Equal(t, []Clause{second}, a.Rest, "the others follow")
	lead, rest := a.Lead, a.Rest
	a.Lead, a.Rest = Clause{}, nil // settle's reset
	writeAct(a, nil, n)
	assert.Equal(t, lead, a.Lead, "written again, the same lead")
	assert.Equal(t, rest, a.Rest, "and the same rest")
	assert.Equal(t, facts, a.extras, "the act's facts untouched")
}
