package domain_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The helpers of a fork (domain/fork.go) that the stores call: the shape of
// a fork command, the write ends, the re-keying of ids, the copy rule for
// agents and bindings, and the places of a forest. The plan itself is
// tested in fork_plan_test.go.

func forkDetailCodes(err error) map[string]string {
	out := map[string]string{}
	for _, d := range domain.As(err).Details {
		out[d.Field] = d.Code
	}
	return out
}

func TestAForkCommandNamesWhatItIsMissing(t *testing.T) {
	ok := domain.ForkCmd{From: "s1", At: 1, NewID: "s2", By: "op"}
	require.NoError(t, ok.Validate(), "a position of one is a position")

	for name, tc := range map[string]struct {
		mutate func(c *domain.ForkCmd)
		field  string
		code   string
	}{
		"from":  {func(c *domain.ForkCmd) { c.From = "" }, "from", "required"},
		"at":    {func(c *domain.ForkCmd) { c.At = 0 }, "at", "range.min"},
		"neg":   {func(c *domain.ForkCmd) { c.At = -3 }, "at", "range.min"},
		"newid": {func(c *domain.ForkCmd) { c.NewID = "" }, "new_id", "required"},
		"by":    {func(c *domain.ForkCmd) { c.By = "" }, "by", "required"},
		"kind":  {func(c *domain.ForkCmd) { c.Kind = "sideways" }, "kind", "enum"},
	} {
		t.Run(name, func(t *testing.T) {
			c := ok
			tc.mutate(&c)
			err := c.Validate()
			require.Error(t, err)
			assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
			assert.Equal(t, map[string]string{tc.field: tc.code}, forkDetailCodes(err), "only the field that is wrong")
		})
	}

	all := domain.ForkCmd{}
	assert.Equal(t, map[string]string{"from": "required", "at": "range.min", "new_id": "required", "by": "required"}, forkDetailCodes(all.Validate()))
}

func TestTheNearestWriteEndsOfAPositionThatIsOne(t *testing.T) {
	ends := []int64{3, 7, 12}
	// at a write end: the one before it and the one after it, never itself
	for at, want := range map[int64][2]int64{3: {0, 7}, 7: {3, 12}, 12: {7, 0}} {
		before, after := domain.NearestForkPoints(ends, at)
		assert.Equal(t, want, [2]int64{before, after}, "at %d", at)
	}
	assert.False(t, domain.IsForkPoint(nil, 1))
	assert.False(t, domain.IsForkPoint(ends, 13), "past the last")
}

func TestAForkPositionRefusalNamesOnlyTheSidesThatExist(t *testing.T) {
	for _, tc := range []struct {
		before, after int64
		codes         []string
	}{
		{0, 0, nil},
		{1, 0, []string{domain.DetailForkPointBefore}},
		{0, 1, []string{domain.DetailForkPointAfter}},
		{1, 1, []string{domain.DetailForkPointBefore, domain.DetailForkPointAfter}},
	} {
		err := domain.ErrForkPosition("s", 5, tc.before, tc.after)
		var got []string
		for _, d := range domain.As(err).Details[1:] {
			got = append(got, d.Code)
		}
		assert.Equal(t, tc.codes, got, "%d/%d", tc.before, tc.after)
		b, a := domain.ForkPointsOf(err)
		assert.Equal(t, [2]int64{tc.before, tc.after}, [2]int64{b, a})
	}
}

func TestForkPointsAreReadAtTheirFullWidthAndAMalformedOneIsSkipped(t *testing.T) {
	const big = int64(1) << 62 // needs 63 bits and a sign
	b, a := domain.ForkPointsOf(domain.ErrForkPosition("s", 5, big, big+1))
	assert.Equal(t, [2]int64{big, big + 1}, [2]int64{b, a}, "an int64 position is read whole")

	// a detail of the right code whose message is no position is skipped: it
	// does not overwrite the one before it with zero
	err := domain.Invalid("x",
		domain.FieldDetail("at", domain.DetailForkPointBefore, "4"),
		domain.FieldDetail("at", domain.DetailForkPointBefore, "soon"),
		domain.FieldDetail("at", domain.DetailForkPointAfter, "9"),
		domain.FieldDetail("at", domain.DetailForkPointAfter, "later"),
	)
	b, a = domain.ForkPointsOf(err)
	assert.Equal(t, [2]int64{4, 9}, [2]int64{b, a})
}

func TestForkGrantsRekeyOnlyWhatHasAnAgentID(t *testing.T) {
	grants := []domain.Grant{
		{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "employee"}, Actions: []domain.Action{domain.ActionRead}},
		{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "employee"}, Actions: []domain.Action{domain.ActionRead}, AgentID: "a-1"},
	}
	// a map that happens to hold an empty key does not give a grant with no
	// agent one
	got := domain.ForkGrants(grants, "op", map[string]string{"": "b-0", "a-1": "b-1"})
	assert.Equal(t, "", got[0].AgentID)
	assert.Equal(t, "b-1", got[1].AgentID)
	got[1].Actions[0] = domain.ActionPost
	assert.Equal(t, domain.ActionRead, grants[1].Actions[0], "the actions are a copy")
}

func TestARekeyReadsTheCharactersAnIDIsMadeOf(t *testing.T) {
	ids := map[string]string{"id": "NEW"}
	// every character an id is made of runs a token on: nothing is replaced
	for _, c := range []string{"0", "9", "a", "z", "A", "Z", "-", "_"} {
		assert.Equal(t, c+"id", domain.RekeyIDs(c+"id", ids), "before: %q", c)
		assert.Equal(t, "id"+c, domain.RekeyIDs("id"+c, ids), "after: %q", c)
	}
	// and the characters just outside each range end a token
	for _, c := range []string{"/", ":", "@", "[", "`", "{", " ", ".", "\""} {
		assert.Equal(t, c+"NEW", domain.RekeyIDs(c+"id", ids), "before: %q", c)
		assert.Equal(t, "NEW"+c, domain.RekeyIDs("id"+c, ids), "after: %q", c)
	}
}

func TestOfTwoIDsWhereOneEndsAtATokenTheLongerWins(t *testing.T) {
	ids := map[string]string{"x": "SHORT", "x.y": "LONG", "x.y.z": "LONGEST"}
	assert.Equal(t, "LONG", domain.RekeyIDs("x.y", ids))
	assert.Equal(t, "LONGEST LONG SHORT", domain.RekeyIDs("x.y.z x.y x", ids))
	assert.Equal(t, "SHORT.w", domain.RekeyIDs("x.w", ids))
	assert.Equal(t, "", domain.RekeyIDs("", ids))
	assert.Equal(t, "x", domain.RekeyIDs("x", nil))
	assert.Equal(t, "x", domain.RekeyIDs("x", map[string]string{"": "E"}), "an empty old id names nothing")
}

func TestASpawnedChildIsNamedOnlyByAWellFormedPayload(t *testing.T) {
	assert.Equal(t, "c-1", domain.SpawnedChild(json.RawMessage(`{"child":"c-1","x":1}`)))
	assert.Equal(t, "", domain.SpawnedChild(json.RawMessage(`{"child":`)))
	assert.Equal(t, "", domain.SpawnedChild(json.RawMessage(`{"child":5}`)))
	assert.Equal(t, "", domain.SpawnedChild(nil))
}

func TestAForkCopiesTheChildrenSpawnedAtOrBeforeIt(t *testing.T) {
	agents := []domain.Agent{{ID: "r"}, {ID: "c1", ParentID: "r"}, {ID: "c2", ParentID: "r"}, {ID: "c3", ParentID: "r"}}
	spawns := map[string]int64{"c1": 4, "c2": 9}
	assert.Equal(t, map[string]bool{"r": true, "c1": true, "c2": true}, domain.ForkCopies(agents, spawns, 9), "a spawn at the fork point is copied; a child with no spawn event is not")
	assert.Equal(t, map[string]bool{"r": true, "c1": true}, domain.ForkCopies(agents, spawns, 8))
	assert.Equal(t, map[string]bool{"r": true}, domain.ForkCopies(agents, spawns, 3))
}

func TestAForkCopiesAnInstancedRootOnlyOnceOpened(t *testing.T) {
	agents := []domain.Agent{{ID: "r"}, {ID: "i1", InstanceKey: "k1"}, {ID: "i2", InstanceKey: "k2"}, {ID: "i3", InstanceKey: "k3"}}
	opened := map[string]int64{"i1": 4, "i2": 9}
	assert.Equal(t, map[string]bool{"r": true, "i1": true, "i2": true, "i3": true}, domain.ForkCopies(agents, opened, 9), "an instance with no event is copied as a root is")
	assert.Equal(t, map[string]bool{"r": true, "i1": true, "i3": true}, domain.ForkCopies(agents, opened, 8), "an instance opened after the point is not")
	assert.Equal(t, "i1", domain.CreatedAgent(domain.LedgerEventInstanceOpened, json.RawMessage(`{"agent_id":"i1","key":"k1"}`)))
	assert.Equal(t, "c", domain.CreatedAgent(domain.LedgerEventSpawn, json.RawMessage(`{"child":"c"}`)))
	assert.Equal(t, "", domain.CreatedAgent("park", json.RawMessage(`{"child":"c","agent_id":"x"}`)))
}

func TestForkStepCountStopsAtTheForksOwnFirstStep(t *testing.T) {
	step := func(origin int64) domain.LedgerEntry {
		return domain.LedgerEntry{Entry: domain.EntryStep, OriginPos: origin}
	}
	forked := domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventForked}
	rows := []domain.LedgerEntry{forked, step(3), {Entry: "processed", OriginPos: 0}, step(5), step(9), step(0), step(4)}

	n, done := domain.ForkStepCount(rows, 5)
	assert.Equal(t, 2, n, "the copied steps up to the fork point, the fork point's own among them")
	assert.True(t, done, "the fork's own step ends the copy; a row that is no step does not")

	n, done = domain.ForkStepCount(rows[:4], 5)
	assert.Equal(t, 2, n)
	assert.False(t, done, "no step of the fork's own yet")

	n, done = domain.ForkStepCount(rows[:5], 4)
	assert.Equal(t, 1, n, "a step past the fork point is not counted")
	assert.False(t, done)

	n, done = domain.ForkStepCount(rows[:2], 3)
	assert.Equal(t, 1, n, "a step at the fork point is counted")
	assert.False(t, done)
	n, done = domain.ForkStepCount(nil, 3)
	assert.Zero(t, n)
	assert.False(t, done)
}

func TestWhichBindingsAForkCopies(t *testing.T) {
	copied := map[string]bool{"a": true, "b": true}
	for name, tc := range map[string]struct {
		b    domain.Binding
		want bool
	}{
		"actor to actor, both copied":     {domain.Binding{Source: domain.BindingSource{Kind: domain.BindActor, Actor: "a"}, Target: domain.BindingTarget{Actor: "b"}}, true},
		"actor, its source not copied":    {domain.Binding{Source: domain.BindingSource{Kind: domain.BindActor, Actor: "x"}, Target: domain.BindingTarget{Actor: "b"}}, false},
		"forest, its actor not copied":    {domain.Binding{Source: domain.BindingSource{Kind: domain.BindForest, Actor: "x"}, Target: domain.BindingTarget{Actor: "b"}}, false},
		"forest, its actor copied":        {domain.Binding{Source: domain.BindingSource{Kind: domain.BindForest, Actor: "a"}, Target: domain.BindingTarget{Actor: "b"}}, true},
		"actor, the target not copied":    {domain.Binding{Source: domain.BindingSource{Kind: domain.BindActor, Actor: "a"}, Target: domain.BindingTarget{Actor: "x"}}, false},
		"a stream of a copied root":       {domain.Binding{Source: domain.BindingSource{Kind: domain.BindActor, Actor: "a"}, Target: domain.BindingTarget{Stream: "b"}}, true},
		"a stream of a root not copied":   {domain.Binding{Source: domain.BindingSource{Kind: domain.BindActor, Actor: "a"}, Target: domain.BindingTarget{Stream: "x"}}, false},
		"a session source needs no actor": {domain.Binding{Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "b"}}, true},
		"a session source, target not":    {domain.Binding{Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "x"}}, false},
		"a definition source":             {domain.Binding{Source: domain.BindingSource{Kind: domain.BindDefinition, Definition: "d", Actor: "x"}, Target: domain.BindingTarget{Actor: "b"}}, true},
		"made at the fork point":          {domain.Binding{Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "b"}, Created: 10}, true},
		"made after the fork point":       {domain.Binding{Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "b"}, Created: 11}, false},
	} {
		assert.Equal(t, tc.want, domain.ForkBindingCopied(tc.b, copied, 10), name)
	}
}

func TestAForkBornClosedNeedsAnAgentAndEveryOneClosed(t *testing.T) {
	closed := domain.Agent{Status: domain.AgentClosed}
	assert.False(t, domain.ForkBornClosed(nil))
	assert.True(t, domain.ForkBornClosed([]domain.Agent{closed, closed}))
	assert.False(t, domain.ForkBornClosed([]domain.Agent{closed, {Status: domain.AgentClosing}}))
}

func TestComposedForkIDsOfAnOriginThatCopiedAndAForkThatCopiesNothing(t *testing.T) {
	prior := map[string]string{"o-1": "f1-1"}
	got := domain.ComposeForkIDs(prior, nil)
	assert.Equal(t, prior, got, "the origin's own re-key stands when the fork names no id")
	got["o-2"] = "x"
	assert.NotContains(t, prior, "o-2", "a copy")
	assert.Equal(t, map[string]string{"a": "b"}, domain.ComposeForkIDs(nil, map[string]string{"a": "b"}))
}

// agentsOfAChain is n agents, a0 the root, each the child of the one before.
func agentsOfAChain(n int) []domain.Agent {
	out := make([]domain.Agent, n)
	for i := range out {
		out[i] = domain.Agent{ID: "a" + strconv.Itoa(i), DefinitionURN: "app:d:1", Name: "n" + strconv.Itoa(i), InstanceKey: "k"}
		if i > 0 {
			out[i].ParentID = out[i-1].ID
		}
	}
	return out
}

func TestAnActorsPlaceIsItsDefinitionNameAndKeyUnderItsParents(t *testing.T) {
	root := domain.Agent{ID: "r", DefinitionURN: "app:support:2", Name: "support[k1]", InstanceKey: "k1"}
	child := domain.Agent{ID: "c", ParentID: "r", DefinitionURN: "app:helper:2", Name: "helper-1"}
	grand := domain.Agent{ID: "g", ParentID: "c", DefinitionURN: "app:tool:2", Name: "tool-2", InstanceKey: "z"}
	orphan := domain.Agent{ID: "o", ParentID: "nobody", DefinitionURN: "app:x:2", Name: "x"}
	got := domain.ForestPlaces([]domain.Agent{grand, child, root, orphan})
	assert.Equal(t, map[string]string{
		"r": "/support:support[k1]:k1",
		"c": "/support:support[k1]:k1/helper:helper-1:",
		"g": "/support:support[k1]:k1/helper:helper-1:/tool:tool-2:z",
		"o": "/x:x:",
	}, got, "whatever the order the agents are listed in")
	assert.Empty(t, domain.ForestPlaces(nil))
}

func TestAPlaceClimbsAtMostSixtyFourParents(t *testing.T) {
	agents := agentsOfAChain(70)
	// listed leaf first, so the leaf's own climb is what is read
	rev := make([]domain.Agent, len(agents))
	for i, a := range agents {
		rev[len(agents)-1-i] = a
	}
	got := domain.ForestPlaces(rev)
	segment := func(i int) string { return "/d:n" + strconv.Itoa(i) + ":k" }
	var want strings.Builder
	for i := 69 - 64; i <= 69; i++ { // the leaf and 64 ancestors: a5 .. a69
		want.WriteString(segment(i))
	}
	assert.Equal(t, want.String(), got["a69"])
}

func TestAPlaceDoesNotDependOnTheOrderTheActorsAreListedIn(t *testing.T) {
	agents := agentsOfAChain(70)
	rev := make([]domain.Agent, len(agents))
	for i, a := range agents {
		rev[len(agents)-1-i] = a
	}
	rootFirst := domain.ForestPlaces(agents)
	leafFirst := domain.ForestPlaces(rev)
	assert.Equal(t, rootFirst, leafFirst)
	// at most sixty-four parents deep keeps the full place
	var want strings.Builder
	for i := 0; i <= 64; i++ {
		want.WriteString("/d:n" + strconv.Itoa(i) + ":k")
	}
	assert.Equal(t, want.String(), rootFirst["a64"])
}
