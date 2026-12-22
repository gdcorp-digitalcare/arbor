package usecase_test

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// K-42.1's instance case: the partition address reaches the caller's own
// instance of an instanced root, by the root's mode, made on demand.

// instanceManifest is the cobuild project with an instanced root of each
// mode beside its shared table.
const instanceManifest = `{"app": "cob", "roots": ["table", "aide", "desk", "room", "bench"],
  "labels": {"room": {"type": "string", "mutable": true}},
  "session": {"partition": {"by": "project", "from": "identity.partition", "mode": "one"},
    "roles": {"owner": {"max": 1, "principal": true}, "member": {"max": 3}},
    "exposed": ["table", "aide", "desk", "room", "bench"]},
  "inputs": {"project": "string"},
  "agents": {
    "table": {"modules": {}, "participants": ["owner", "member"]},
    "aide": {"modules": {}, "participants": ["owner", "member"], "instance": "participant"},
    "desk": {"modules": {}, "participants": ["owner", "member"], "instance": "role"},
    "room": {"modules": {}, "participants": ["owner", "member"], "instance": "label:room"},
    "bench": {"modules": {}, "participants": ["owner", "member"], "instance": "key"}}}`

func newInstanceEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, instanceManifest)
	_, err := e.putSettings.Do(as(service), envDoc(domain.AppSettings{App: "cob", Roles: map[string][]domain.Admit{
		"owner":  {domain.AdmitAudience("lead")},
		"member": {domain.AdmitAudience("player")},
	}}))
	require.NoError(t, err)
	e.revise(t, "cob")
	return e
}

func instancePost(e *env, post usecase.PostToPartition, id domain.Identity, root, text string, labels map[string]string) (usecase.PostToPartitionResult, error) {
	return post.Do(as(id), usecase.PostToPartitionCmd{App: "cob", Root: root, Partition: "alpha", Labels: labels,
		Payload: json.RawMessage(`{"text": "` + text + `"}`)})
}

// heardBy is the user messages the agent got, by text.
func heardBy(t *testing.T, e *env, sid, agent string) []string {
	t.Helper()
	ledger, err := e.coord.LedgerSince(context.Background(), sid, 0, 0)
	require.NoError(t, err)
	var out []string
	for _, l := range ledger {
		if l.Entry == "message" && l.Kind == string(domain.KindUserMsg) && l.ToAgent == agent {
			var p struct {
				Text string `json:"text"`
			}
			require.NoError(t, json.Unmarshal(l.Payload, &p))
			out = append(out, p.Text)
		}
	}
	return out
}

func rowsOf(t *testing.T, e *env, sid, root string) []domain.Agent {
	t.Helper()
	agents, err := e.coord.ListAgents(context.Background(), sid)
	require.NoError(t, err)
	var out []domain.Agent
	for _, a := range agents {
		if a.ParentID == "" && a.Template() == root && a.InstanceKey != "" {
			out = append(out, a)
		}
	}
	return out
}

func TestPostToPartition_ReachesTheCallersOwnParticipantInstance(t *testing.T) {
	e := newInstanceEnv(t)
	post := e.partitionPost()
	lee, pat := cobuildID("lee", "lead"), cobuildID("pat", "player")

	first, err := instancePost(e, post, lee, "aide", "one", nil)
	require.NoError(t, err)
	require.True(t, first.Opened)
	require.NotNil(t, first.Instance)
	assert.True(t, first.Instance.Created)
	sid := first.Session.ID
	assert.Equal(t, []string{"one"}, heardBy(t, e, sid, first.AgentID))

	second, err := instancePost(e, post, pat, "aide", "two", nil)
	require.NoError(t, err)
	assert.False(t, second.Opened)
	require.NotNil(t, second.Joined, "joined by the address")
	require.NotNil(t, second.Instance)
	assert.True(t, second.Instance.Created)
	assert.NotEqual(t, first.AgentID, second.AgentID)
	assert.NotEqual(t, first.Instance.Key, second.Instance.Key)
	assert.Equal(t, []string{"two"}, heardBy(t, e, sid, second.AgentID))

	again, err := instancePost(e, post, lee, "aide", "three", nil)
	require.NoError(t, err)
	assert.Equal(t, first.AgentID, again.AgentID)
	require.NotNil(t, again.Instance)
	assert.False(t, again.Instance.Created)
	assert.Equal(t, []string{"one", "three"}, heardBy(t, e, sid, first.AgentID))
	assert.Len(t, rowsOf(t, e, sid, "aide"), 2)

	// a singleton root answers no instance
	tbl, err := instancePost(e, post, lee, "table", "hello", nil)
	require.NoError(t, err)
	assert.Nil(t, tbl.Instance)
}

func TestPostToPartition_RoleInstanceIsSharedByTheRole(t *testing.T) {
	e := newInstanceEnv(t)
	post := e.partitionPost()
	lee := cobuildID("lee", "lead")
	first, err := instancePost(e, post, lee, "desk", "x", nil)
	require.NoError(t, err)
	// two members of one role
	a, err := instancePost(e, post, cobuildID("pat", "player"), "desk", "a", nil)
	require.NoError(t, err)
	b, err := instancePost(e, post, cobuildID("sue", "player"), "desk", "b", nil)
	require.NoError(t, err)
	assert.Equal(t, a.AgentID, b.AgentID, "one row per role")
	assert.NotEqual(t, first.AgentID, a.AgentID)
	assert.True(t, a.Instance.Created)
	assert.False(t, b.Instance.Created)
	assert.Equal(t, "member", a.Instance.Key)
	assert.Len(t, rowsOf(t, e, first.Session.ID, "desk"), 2)
}

func TestPostToPartition_LabelInstanceNeedsItsLabel(t *testing.T) {
	e := newInstanceEnv(t)
	post := e.partitionPost()
	lee := cobuildID("lee", "lead")

	_, err := instancePost(e, post, lee, "room", "x", nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInstanceKey), "%v", err)
}

func TestPostToPartition_LabelInstanceReachedWhenTheSessionCarriesIt(t *testing.T) {
	e := newInstanceEnv(t)
	post := e.partitionPost()
	res, err := instancePost(e, post, cobuildID("lee", "lead"), "room", "x", map[string]string{"room": "attic"})
	require.NoError(t, err)
	require.NotNil(t, res.Instance)
	assert.Equal(t, "attic", res.Instance.Key)
	assert.True(t, res.Instance.Created)
	// the same room, reached by a member
	other, err := instancePost(e, post, cobuildID("pat", "player"), "room", "y", nil)
	require.NoError(t, err)
	assert.Equal(t, res.AgentID, other.AgentID)
	assert.False(t, other.Instance.Created)
}

func TestPostToPartition_KeyedInstanceIsRefused(t *testing.T) {
	e := newInstanceEnv(t)
	post := e.partitionPost()
	lee := cobuildID("lee", "lead")
	_, err := instancePost(e, post, lee, "bench", "x", nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInstanceKey), "%v", err)
	// nobody is seated by the refusal of a stranger either
	first, err := instancePost(e, post, lee, "table", "hi", nil)
	require.NoError(t, err)
	_, err = instancePost(e, post, cobuildID("pat", "player"), "bench", "x", nil)
	assert.True(t, domain.HasCode(err, domain.CodeInstanceKey), "%v", err)
	assert.Equal(t, map[string]string{"lee": "owner"}, presentIn(t, e, first.Session.ID))
}

func TestPostToPartition_ARootTheRunningRevisionLacksIsPartitionRoot(t *testing.T) {
	e := newInstanceEnv(t)
	post := e.partitionPost()
	_, err := instancePost(e, post, cobuildID("lee", "lead"), "table", "hi", nil)
	require.NoError(t, err)
	_, err = instancePost(e, post, cobuildID("lee", "lead"), "nothere", "x", nil)
	assert.True(t, domain.HasCode(err, usecase.CodePartitionRoot), "%v", err)
}

func TestPostToPartition_InstanceRefusesACallerWithNoSeatTheRuleDoesNotAdmit(t *testing.T) {
	e := newInstanceEnv(t)
	post := e.partitionPost()
	first, err := instancePost(e, post, cobuildID("lee", "lead"), "table", "hi", nil)
	require.NoError(t, err)
	_, err = instancePost(e, post, cobuildID("sam", "stranger"), "aide", "x", nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.Empty(t, rowsOf(t, e, first.Session.ID, "aide"))
}

func TestPostToPartition_ConcurrentCallersEachGetOneInstance(t *testing.T) {
	e := newInstanceEnv(t)
	post := e.partitionPost()
	lee, pat := cobuildID("lee", "lead"), cobuildID("pat", "player")
	first, err := instancePost(e, post, lee, "table", "hi", nil)
	require.NoError(t, err)
	_, err = instancePost(e, post, pat, "table", "hi", nil)
	require.NoError(t, err)
	sid := first.Session.ID

	var wg sync.WaitGroup
	var mu sync.Mutex
	ids := map[string]map[string]bool{"lee": {}, "pat": {}}
	errs := make(chan error, 8)
	for i := 0; i < 4; i++ {
		for _, who := range []domain.Identity{lee, pat} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := instancePost(e, post, who, "aide", "race", nil)
				if err != nil {
					errs <- err
					return
				}
				mu.Lock()
				ids[who.Subject][res.AgentID] = true
				mu.Unlock()
			}()
		}
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the racing posts hung")
	}
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Len(t, ids["lee"], 1)
	assert.Len(t, ids["pat"], 1)
	rows := rowsOf(t, e, sid, "aide")
	var keys []string
	for _, a := range rows {
		keys = append(keys, a.InstanceKey)
	}
	sort.Strings(keys)
	require.Len(t, rows, 2, "one row per participant: %v", keys)
	assert.NotEqual(t, rows[0].InstanceKey, rows[1].InstanceKey)
}
