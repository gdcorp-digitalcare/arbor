package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// rpgManifest is the route-modes fixture (model.md §4 "Route modes"): a
// shared table (singleton, both roles), each player's private whisper
// (per participant, tapping the table), the players' huddle (per role), a
// scene per label value, a scribe following every whisper, and an
// overseer tapping the whole forest.
const rpgManifest = `{
  "app": "rpg",
  "session": {"roles": {"dm": {"max": 1, "principal": true}, "player": {"max": 4}}, "exposed": ["table", "whisper", "huddle", "scene", "scribe", "overseer"]},
  "roots": ["table", "whisper", "huddle", "scene", "scribe", "overseer"],
  "labels": {"scene": {"type": "string", "mutable": true}},
  "agents": {
    "table": {"modules": {}, "participants": ["player", "dm"]},
    "whisper": {"modules": {"wiretap": {"source": "table"}}, "participants": ["player"], "instance": "participant"},
    "huddle": {"modules": {}, "participants": ["player"], "instance": "role"},
    "scene": {"modules": {}, "participants": ["player", "dm"], "instance": "label:scene"},
    "scribe": {"modules": {"wiretap": {"source": "whisper"}}, "participants": ["dm"]},
    "overseer": {"modules": {"wiretap": {"source": "*"}}, "participants": ["dm"]}
  }
}`

func rpgSettings() domain.AppSettings {
	return domain.AppSettings{
		App: "rpg",
		Roles: map[string][]domain.Admit{
			"dm":     {domain.AdmitAudience(domain.AudienceEmployee)},
			"player": {domain.AdmitAudience(domain.AudienceCustomer)},
		},
	}
}

type rpgEnv struct {
	*env
	roots usecase.Roots
	join  usecase.JoinParticipant
	sid   string
	res   usecase.CreateSessionResult
}

// newRPG creates an rpg session with the employee as dm (p1) and the two
// customers as players (p2, p3).
func newRPG(t *testing.T) *rpgEnv {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, rpgManifest)
	_, err := e.putSettings.Do(as(service), envDoc(rpgSettings()))
	require.NoError(t, err)
	e.revise(t, "rpg")
	r := &rpgEnv{env: e,
		roots: usecase.Roots{Coord: e.coord, Clock: e.clock, IDs: e.ids},
		join:  usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids},
	}
	r.res, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	r.sid = r.res.Session.ID
	for _, who := range []domain.Identity{customer, stranger} {
		_, err := call(as(who), r.join.Coord, r.sid, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player"})
		require.NoError(t, err)
	}
	return r
}

func (r *rpgEnv) open(t *testing.T, who domain.Identity, name string) usecase.RootTarget {
	t.Helper()
	got, err := callOpen(as(who), r.roots.Coord, r.sid, "", name, domain.ActionPost, r.roots.OpenRoot)
	require.NoError(t, err)
	require.NotNil(t, got.Agent)
	return got
}

// sources is what the bindings targeting subscriber watch (but the
// session's facts): "actor:<id>", "forest" or "definition:<name>".
func (r *rpgEnv) sources(t *testing.T, subscriber string) []string {
	t.Helper()
	var out []string
	for _, b := range bindingsTo(t, r.coord, r.sid, subscriber) {
		switch b.Source.Kind {
		case domain.BindActor:
			out = append(out, "actor:"+b.Source.Actor)
		case domain.BindDefinition:
			out = append(out, "definition:"+b.Source.Definition)
		default:
			out = append(out, string(b.Source.Kind))
		}
	}
	sort.Strings(out)
	return out
}

func sorted(ids ...string) []string {
	sort.Strings(ids)
	return ids
}

func TestCreateSessionMakesOnlyTheSingletonRoots(t *testing.T) {
	r := newRPG(t)
	assert.Equal(t, []string{"overseer", "scribe", "table"}, keys(r.res.Roots))
	assert.Equal(t, map[string][]usecase.InstanceRef{"whisper": {}, "huddle": {}, "scene": {}}, r.res.Instances, "every instanced root is listed, with no rows yet")
	agents, err := r.coord.ListAgents(context.Background(), r.sid)
	require.NoError(t, err)
	assert.Len(t, agents, 3)
	assert.Equal(t, r.res.Roots["table"], r.res.Session.EntryAgent)

	// The forest binding covers every other root, instances to come
	// included; the scribe's covers every whisper, by definition.
	assert.Equal(t, []string{"forest"}, r.sources(t, r.res.Roots["overseer"]))
	assert.Equal(t, []string{"definition:whisper"}, r.sources(t, r.res.Roots["scribe"]))
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The owner's case: each participant reaches its own instance by the
// root's name; the row is made once, on demand, with its key and name,
// booted, and wired into the wiretaps that name its definition.
func TestOpenRootMakesTheCallersOwnInstance(t *testing.T) {
	r := newRPG(t)
	ctx := context.Background()
	mine := r.open(t, customer, "whisper")
	assert.True(t, mine.Created)
	assert.Equal(t, domain.InstanceParticipant, mine.Mode)
	assert.Equal(t, "p2", mine.Key)
	a := *mine.Agent
	assert.Equal(t, "whisper[p2]", a.Name)
	assert.Equal(t, "p2", a.InstanceKey)
	assert.Equal(t, "", a.ParentID)
	assert.Equal(t, "rpg:whisper:0.1.0-dev.1", a.DefinitionURN)
	assert.Equal(t, T0.Add(domain.DefaultLifetime().Max.D()), a.MaxLifetimeAt, "lifetime from the definition, as a singleton's")
	due := r.dueFor(t, a.ID)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindBoot, due[0].Kind)

	again := r.open(t, customer, "whisper")
	assert.False(t, again.Created)
	assert.Equal(t, a.ID, again.Agent.ID, "the same key finds the same row")
	theirs := r.open(t, stranger, "whisper")
	assert.True(t, theirs.Created)
	assert.Equal(t, "whisper[p3]", theirs.Agent.Name)

	// The instance's own wiretap is over the table; the scribe's (source
	// whisper) and the overseer's (forest) bindings match it as it emits.
	assert.Equal(t, []string{"actor:" + r.res.Roots["table"]}, r.sources(t, a.ID))
	c, ok, err := r.coord.ClaimAgent(ctx, a.ID, "n", time.Minute, T0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, r.coord, c.Due, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: []int64{c.Due[0].Seq}, Done: true,
		Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`{"text":"psst"}`)}}}}, T0))
	for _, watcher := range []string{r.res.Roots["scribe"], r.res.Roots["overseer"]} {
		var from []string
		for _, m := range r.dueFor(t, watcher) {
			if m.Via != nil && m.FromAgent != "" { // not a session fact
				from = append(from, m.FromAgent)
			}
		}
		assert.Equal(t, []string{a.ID}, from, "the instance's reply reached %s", watcher)
	}

	rows, err := r.coord.LedgerEvents(ctx, r.sid, []string{domain.LedgerEventInstanceOpened}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	var p domain.InstanceOpenedPayload
	require.NoError(t, json.Unmarshal(rows[0].Payload, &p))
	assert.Equal(t, domain.InstanceOpenedPayload{AgentID: a.ID, Definition: "whisper", Key: "p2"}, p)

	// A singleton by name is its one row, never made here.
	table := r.open(t, customer, "table")
	assert.Equal(t, r.res.Roots["table"], table.Agent.ID)
	assert.False(t, table.Created)
	_, err = callOpen(as(customer), r.roots.Coord, r.sid, "", "nope", domain.ActionPost, r.roots.OpenRoot)
	assert.True(t, domain.HasCode(err, "not_found"), "got %v", err)
}

func TestInstanceGrantsAreTheParticipantsOwn(t *testing.T) {
	r := newRPG(t)
	mine := r.open(t, customer, "whisper").Agent
	theirs := r.open(t, stranger, "whisper").Agent

	post := func(who domain.Identity, agentID string) error {
		_, err := call(as(who), r.post.Coord, r.sid, "", r.post.Do, usecase.PostMessageCmd{AgentID: agentID, Payload: json.RawMessage(`{"text":"psst"}`)})
		return err
	}
	require.NoError(t, post(customer, mine.ID), "a player posts to its own instance by id")
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(post(customer, theirs.ID)), "never to another player's")
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(post(employee, mine.ID)), "the dm's role holds nothing on whisper")
	msgs := r.dueFor(t, mine.ID)
	require.NotNil(t, msgs[len(msgs)-1].Speaker)
	assert.Equal(t, domain.Speaker{Participant: "p2", Role: "player"}, *msgs[len(msgs)-1].Speaker)

	_, err := callOpen(as(employee), r.roots.Coord, r.sid, "", "whisper", domain.ActionPost, r.roots.OpenRoot)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "the dm (p1) may not open a whisper of its own")
	outsider := domain.Identity{Subject: "cust-9", Audience: domain.AudienceCustomer}
	_, err = callOpen(as(outsider), r.roots.Coord, r.sid, "", "whisper", domain.ActionPost, r.roots.OpenRoot)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "no participant, no instance")
}

func TestRoleAndLabelKeyedInstances(t *testing.T) {
	r := newRPG(t)
	a := r.open(t, customer, "huddle")
	b := r.open(t, stranger, "huddle")
	assert.Equal(t, "huddle[player]", a.Agent.Name)
	assert.Equal(t, a.Agent.ID, b.Agent.ID, "a role-keyed instance is the role's")
	_, err := callOpen(as(employee), r.roots.Coord, r.sid, "", "huddle", domain.ActionPost, r.roots.OpenRoot)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "the dm's key is dm, and huddle admits players only")

	_, err = callOpen(as(customer), r.roots.Coord, r.sid, "", "scene", domain.ActionPost, r.roots.OpenRoot)
	assert.True(t, domain.HasCode(err, domain.CodeInstanceKey), "the label is unset; got %v", err)
	require.NoError(t, coordtest.CommitStamped(context.Background(), r.coord, nil, labelCommit(t, r, "intro"), r.clock.Now()))
	s1 := r.open(t, customer, "scene")
	s2 := r.open(t, employee, "scene")
	assert.Equal(t, "scene[intro]", s1.Agent.Name)
	assert.Equal(t, s1.Agent.ID, s2.Agent.ID, "a label-keyed instance is everyone's the root admits")
}

// labelCommit sets the scene label through the table's boot turn.
func labelCommit(t *testing.T, r *rpgEnv, scene string) domain.StepCommit {
	t.Helper()
	ctx := context.Background()
	c, ok, err := r.coord.ClaimAgent(ctx, r.res.Roots["table"], "node-a", 30*time.Second, r.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	return domain.StepCommit{AgentID: c.Agent.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning, Labels: map[string]string{"scene": scene}, Done: true}}
}

func TestSessionReadShowsOnlyTheCallersInstances(t *testing.T) {
	r := newRPG(t)
	mine := r.open(t, customer, "whisper").Agent
	theirs := r.open(t, stranger, "whisper").Agent

	got, err := call0(as(customer), r.get.Coord, r.sid, r.get.Do)
	require.NoError(t, err)
	assert.Equal(t, []usecase.InstanceRef{{Key: "p2", AgentID: mine.ID, Status: domain.AgentInitializing}}, got.Instances["whisper"])
	for _, a := range got.Agents {
		assert.NotEqual(t, theirs.ID, a.ID, "another player's instance is not in the forest it reads")
	}
	// the scribe and the overseer admit the dm alone: a player's read of the
	// session lists the table, the one singleton its gate admits it to (this
	// held r.res.Roots, all three, before a gate decided what is read)
	assert.Equal(t, map[string]string{"table": r.res.Roots["table"]}, got.Roots)
	assert.Equal(t, map[string]string{"whisper": "p2", "huddle": "player"}, got.Me.Instances, "the key the caller reaches per instanced root (scene's label is unset)")

	op, err := call0(as(employee), r.get.Coord, r.sid, r.get.Do)
	require.NoError(t, err)
	assert.Len(t, op.Instances["whisper"], 2, "an operator reading any session sees every instance")
	assert.Len(t, op.Agents, 5)
}

func TestAClosedInstanceIsReplaced(t *testing.T) {
	r := newRPG(t)
	first := r.open(t, customer, "whisper").Agent
	_, err := r.coord.TerminateSubtree(context.Background(), first.ID, r.clock.Now())
	require.NoError(t, err)
	found, err := callRoot(as(customer), r.roots.Coord, r.sid, "", "whisper", r.roots.FindRoot)
	require.NoError(t, err)
	assert.Nil(t, found.Agent, "a closing instance is not the caller's any more")
	next := r.open(t, customer, "whisper")
	assert.True(t, next.Created)
	assert.NotEqual(t, first.ID, next.Agent.ID)
}

// --dev tooling: an operator delegates for a participant (the delegation
// authenticator's rule on a development node; before, ?as=), reaching its
// instance; the message is stamped with the participant as speaker and the
// operator as posted_by. Without --dev, it is refused.
func TestOperatorDelegatesForAParticipantInDev(t *testing.T) {
	r := newRPG(t)
	_, err := sessionCallerOn(as(employee), r.coord, r.sid, "p2", false)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "not in --dev")
	_, err = sessionCallerOn(as(customer), r.coord, r.sid, "p2", true)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "only an operator (or a service) delegates")
	c, err := sessionCallerOn(as(employee), r.coord, r.sid, "p2", true)
	require.NoError(t, err)
	got, err := r.roots.OpenRoot(as(employee), c, "whisper", domain.ActionPost)
	require.NoError(t, err)
	assert.Equal(t, "whisper[p2]", got.Agent.Name)

	post := usecase.PostMessage{Coord: r.coord, Clock: r.clock, IDs: r.ids}
	_, err = post.Do(as(employee), c, usecase.PostMessageCmd{AgentID: got.Agent.ID, Payload: json.RawMessage(`{"text":"as p2"}`)})
	require.NoError(t, err)
	msgs := r.dueFor(t, got.Agent.ID)
	var payload struct {
		PostedBy string `json:"posted_by"`
	}
	require.NoError(t, json.Unmarshal(msgs[len(msgs)-1].Payload, &payload))
	require.NotNil(t, msgs[len(msgs)-1].Speaker)
	assert.Equal(t, domain.Speaker{Participant: "p2", Role: "player"}, *msgs[len(msgs)-1].Speaker)
	assert.Equal(t, "emp-1", payload.PostedBy)

	_, err = call(as(customer), post.Coord, r.sid, "", post.Do, usecase.PostMessageCmd{AgentID: got.Agent.ID, Payload: json.RawMessage(`{"text":"x","posted_by":"me"}`)})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a client never names posted_by; got %v", err)
}

func TestOpenRootSurfacesAStoreFailure(t *testing.T) {
	r := newRPG(t)
	r.coord.FailNext("EnsureRootInstance", nil)
	_, err := callOpen(as(customer), r.roots.Coord, r.sid, "", "whisper", domain.ActionPost, r.roots.OpenRoot)
	assert.True(t, domain.HasCode(err, "unavailable"), "got %v", err)
	got := r.open(t, customer, "whisper")
	assert.True(t, got.Created, "nothing was written by the failed call")
}
