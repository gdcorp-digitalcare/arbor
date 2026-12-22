// Package storetest is the artifacts module's Store contract: one suite,
// run against the in-memory store and the SQLite and Postgres ones. A
// behavior difference between them is a bug in the contract.
package storetest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
)

// T0 is the scenarios' clock.
var T0 = time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)

// Run runs every scenario on a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) artifacts.Store) {
	for name, fn := range map[string]func(*testing.T, artifacts.Store){
		"Versions":          testVersions,
		"Delete":            testDelete,
		"List":              testList,
		"ConcurrentWriters": testConcurrentWriters,
		"Cancelled":         testCancelled,
		"CallID":            testCallID,
		"IdenticalContent":  testIdenticalContent,
		"DeleteSession":     testDeleteSession,
		"SessionSweep":      testSessionSweep,
		"DeleteScope":       testDeleteScope,
		"CopySession":       testCopySession,

		"InstantsReadBackToTheMicrosecond": testInstantsReadBackToTheMicrosecond,
		"BoundsAreCutLikeStoredTimes":      testBoundsAreCutLikeStoredTimes,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

func artID(scope, kind, name string) artifacts.ID {
	return artifacts.ID{App: "rpg", Scope: scope, Kind: kind, Name: name}
}

func artVersion(id artifacts.ID, ref, owner, by string, at time.Time) artifacts.Version {
	return artifacts.Version{ID: id, Ref: ref, Bytes: int64(len(ref)), Mime: "application/json", Owner: owner, CreatedBy: by, CreatedAt: at}
}

func ptr(i int) *int { return &i }

func put(t *testing.T, s artifacts.Store, v artifacts.Version, ifVersion *int) artifacts.Version {
	t.Helper()
	got, stored, err := s.Put(context.Background(), v, ifVersion)
	require.NoError(t, err)
	require.True(t, stored)
	return got
}

func testVersions(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	id := artID("partition:vale", "sheet", "ana")
	_, err := s.Get(ctx, id, 0)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	_, err = s.Versions(ctx, id)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)

	v1, stored, err := s.Put(ctx, artVersion(id, "art_1", "player-ana", "p2", T0), ptr(0))
	require.NoError(t, err, "if_version 0: the name must be new, and is")
	assert.True(t, stored)
	assert.Equal(t, 1, v1.Version)
	assert.Equal(t, "player-ana", v1.Owner)
	assert.Equal(t, T0, v1.CreatedAt)

	_, _, err = s.Put(ctx, artVersion(id, "art_x", "", "a1", T0), ptr(0))
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "the name exists now: %v", err)
	posted := artVersion(id, "art_2", "someone-else", "p2", T0.Add(time.Second))
	posted.PostedBy = "svc-1" // a service wrote for p2
	posted.BySubject, posted.ByRole, posted.SessionID = "player-ana", "player", "ses-9"
	posted.Patch = []byte(`{"hp":7}`)
	posted.CallID = "call-2"
	v2 := put(t, s, posted, ptr(1))
	assert.Equal(t, 2, v2.Version)
	assert.Equal(t, "svc-1", v2.PostedBy, "posted_by is stored")
	assert.Equal(t, "player-ana", v2.BySubject, "the writer's subject is stored")
	assert.Equal(t, "player", v2.ByRole)
	assert.Equal(t, "ses-9", v2.SessionID, "the session written through is stored")
	assert.Equal(t, "call-2", v2.CallID, "the call is stored")
	assert.JSONEq(t, `{"hp":7}`, string(v2.Patch), "the patch is stored")
	assert.Equal(t, "player-ana", v2.Owner, "the owner is set at version 1 and carried")
	_, _, err = s.Put(ctx, artVersion(id, "art_stale", "", "p2", T0.Add(2*time.Second)), ptr(1))
	require.True(t, domain.HasCode(err, artifacts.CodeVersion), "a stale if_version: %v", err)
	assert.False(t, domain.As(err).Retryable, "re-read, then decide")
	v3 := put(t, s, artVersion(id, "art_3", "", "a1", T0.Add(3*time.Second)), nil)
	assert.Equal(t, 3, v3.Version, "no if_version: last writer wins a new version")

	latest, err := s.Get(ctx, id, 0)
	require.NoError(t, err)
	assert.Equal(t, v3, latest)
	first, err := s.Get(ctx, id, 1)
	require.NoError(t, err)
	assert.Equal(t, v1, first)
	assert.Empty(t, first.PostedBy)
	second, err := s.Get(ctx, id, 2)
	require.NoError(t, err)
	assert.JSONEq(t, string(v2.Patch), string(second.Patch))
	second.Patch, v2.Patch = nil, nil // compared as JSON above
	assert.Equal(t, v2, second, "posted_by, the writer, the session and the call round-trip")
	assert.Empty(t, first.Patch, "a version no patch made has none")
	assert.Empty(t, first.SessionID)
	_, err = s.Get(ctx, id, 9)
	assert.True(t, domain.HasCode(err, "not_found.artifact"))
	all, err := s.Versions(ctx, id)
	require.NoError(t, err)
	require.Len(t, all, 3, "the stale write stored nothing")
	assert.Equal(t, []string{"art_1", "art_2", "art_3"}, []string{all[0].Ref, all[1].Ref, all[2].Ref})

	// another app, scope or kind is another instance
	other := put(t, s, artVersion(artID("partition:moor", "sheet", "ana"), "art_m", "", "a9", T0), nil)
	assert.Equal(t, 1, other.Version)
}

func testDelete(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	id := artID("session:s1", "handout", "map")
	by := func(createdBy, postedBy string, at time.Time) artifacts.Version {
		return artifacts.Version{ID: id, CreatedBy: createdBy, PostedBy: postedBy, CreatedAt: at}
	}
	_, _, err := s.Delete(ctx, by("a1", "", T0), nil)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	put(t, s, artVersion(id, "art_1", "player-bo", "p3", T0), nil)
	_, _, err = s.Delete(ctx, by("a1", "", T0.Add(time.Second)), ptr(5))
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "%v", err)
	gone := by("p3", "svc-1", T0.Add(time.Second))
	gone.BySubject, gone.ByRole, gone.SessionID = "player-bo", "player", "s1"
	gone.Ref, gone.Bytes, gone.Patch = "ignored", 9, []byte(`{"ignored":true}`)
	tomb, stored, err := s.Delete(ctx, gone, ptr(1))
	require.NoError(t, err)
	assert.True(t, stored)
	assert.Equal(t, 2, tomb.Version)
	assert.Equal(t, "p3", tomb.CreatedBy)
	assert.Equal(t, "svc-1", tomb.PostedBy, "a tombstone records who deleted for the participant")
	assert.Equal(t, "player-bo", tomb.BySubject, "and the writer's subject, role and session")
	assert.Equal(t, "player", tomb.ByRole)
	assert.Equal(t, "s1", tomb.SessionID)
	assert.True(t, tomb.Deleted)
	assert.Empty(t, tomb.Ref)
	assert.Zero(t, tomb.Bytes)
	assert.Empty(t, tomb.Patch)
	assert.Equal(t, "player-bo", tomb.Owner)

	_, err = s.Get(ctx, id, 0)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "the latest is a tombstone: %v", err)
	got, err := s.Get(ctx, id, 2)
	require.NoError(t, err)
	assert.True(t, got.Deleted)
	assert.Equal(t, tomb, got)
	got, err = s.Get(ctx, id, 1)
	require.NoError(t, err, "history stays readable")
	assert.Equal(t, "art_1", got.Ref)
	list, err := s.List(ctx, artifacts.Filter{App: "rpg"})
	require.NoError(t, err)
	assert.Empty(t, list, "a tombstoned name is not listed")
	_, _, err = s.Delete(ctx, by("a1", "", T0), nil)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "deleted already")

	// a write that revives the name creates the instance again: it takes
	// the owner it is given (the new creator), not the deleted one's, and a
	// later write keeps it (artifact ownership, 2026-11-05)
	back := put(t, s, artVersion(id, "art_4", "player-cy", "p4", T0.Add(2*time.Second)), ptr(2))
	assert.Equal(t, 3, back.Version, "a write revives the name at the next version")
	assert.Equal(t, "player-cy", back.Owner, "the revival's owner, not the deleted instance's")
	assert.False(t, back.Deleted)
	later := put(t, s, artVersion(id, "art_5", "player-bo", "p3", T0.Add(3*time.Second)), ptr(3))
	assert.Equal(t, "player-cy", later.Owner, "a later write keeps the live instance's owner")
	again := put(t, s, artVersion(id, "art_6", "", "a1", T0.Add(4*time.Second)), nil)
	assert.Equal(t, "player-cy", again.Owner)
}

func testList(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	add := func(app, scope, kind, name, ref string) {
		t.Helper()
		put(t, s, artifacts.Version{ID: artifacts.ID{App: app, Scope: scope, Kind: kind, Name: name}, Ref: ref, Bytes: 1, Mime: "text/plain", CreatedBy: "a1", CreatedAt: T0}, nil)
	}
	add("rpg", "partition:vale", "sheet", "bo", "r1")
	add("rpg", "partition:vale", "sheet", "ana", "r2")
	add("rpg", "partition:vale", "sheet", "ana", "r3")
	add("rpg", "partition:vale", "handout", "map", "r4")
	add("rpg", "partition:moor", "sheet", "cy", "r5")
	add("rpg", "session:s1", "draft", "plan", "r6")
	add("rpg", "session:s1/agent:a1", "draft", "mine", "r7")
	add("rpg", "session:s10", "draft", "other", "r8")
	add("rpg", "app", "rulebook", "core", "r9")
	add("care", "partition:vale", "sheet", "ana", "r10")
	add("rpg", "partition:vale", "sheet", "a%_", "r11") // a prefix's wildcards are literal

	refs := func(f artifacts.Filter) []string {
		t.Helper()
		got, err := s.List(ctx, f)
		require.NoError(t, err)
		out := []string{}
		for _, v := range got {
			out = append(out, v.Ref)
		}
		return out
	}
	assert.Equal(t, []string{"r4", "r11", "r3", "r1"}, refs(artifacts.Filter{App: "rpg", Scopes: []string{"partition:vale"}}), "latest versions, by kind then name")
	assert.Equal(t, []string{"r11", "r3", "r1"}, refs(artifacts.Filter{App: "rpg", Scopes: []string{"partition:vale"}, Kind: "sheet"}))
	assert.Equal(t, []string{"r11", "r3"}, refs(artifacts.Filter{App: "rpg", Scopes: []string{"partition:vale"}, Prefix: "a"}))
	assert.Equal(t, []string{"r11"}, refs(artifacts.Filter{App: "rpg", Scopes: []string{"partition:vale"}, Prefix: "a%"}), "a prefix is literal")
	assert.Equal(t, []string{"r7", "r6", "r9"}, refs(artifacts.Filter{App: "rpg", Scopes: []string{"app"}, SessionTree: "s1"}), "a session's tree, not s10's")
	assert.Equal(t, []string{"r7", "r8", "r6", "r4", "r9", "r11", "r3", "r1", "r5"}, refs(artifacts.Filter{App: "rpg"}), "every scope of the app")
	assert.Empty(t, refs(artifacts.Filter{App: "nobody"}))

	// by owner: the owner is the instance's (carried from version 1)
	owned := func(scope, name, ref, owner string) {
		t.Helper()
		put(t, s, artifacts.Version{ID: artifacts.ID{App: "rpg", Scope: scope, Kind: "deed", Name: name}, Ref: ref, Bytes: 1, Mime: "text/plain", Owner: owner, CreatedBy: "p2", CreatedAt: T0}, nil)
	}
	owned("partition:vale", "farm", "o1", "player-ana")
	owned("partition:vale", "farm", "o2", "")
	owned("partition:vale", "mill", "o3", "player-bo")
	owned("partition:moor", "inn", "o4", "player-ana")
	owned("app", "keep", "o5", "player-ana")
	assert.Equal(t, []string{"o2"}, refs(artifacts.Filter{App: "rpg", Scopes: []string{"partition:vale"}, Kind: "deed", Owner: "player-ana"}), "the latest version, owned through version 1")
	assert.Equal(t, []string{"o2", "o5"}, refs(artifacts.Filter{App: "rpg", Scopes: []string{"partition:vale", "app"}, Kind: "deed", Owner: "player-ana"}))
	assert.Equal(t, []string{"o2", "o4", "o5"}, refs(artifacts.Filter{App: "rpg", Owner: "player-ana"}))
	assert.Empty(t, refs(artifacts.Filter{App: "rpg", Owner: "player-cy"}))
	list, err := s.List(ctx, artifacts.Filter{App: "rpg", Scopes: []string{"partition:vale"}, Kind: "sheet", Prefix: "ana"})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, 2, list[0].Version)
}

// Two writers of one instance at once. With if_version (each read version
// 1) exactly one wins and every other is told the version moved; without
// it every write lands, each at its own version.
func testConcurrentWriters(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	id := artID("partition:vale", "sheet", "ana")
	put(t, s, artVersion(id, "art_0", "", "a1", T0), nil)
	const writers = 6
	run := func(round string, ifVersion *int) (won []int, stale int) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for i := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				// each writer its own content: identical content stores nothing
				v, _, err := s.Put(ctx, artVersion(id, fmt.Sprintf("art_%s%d", round, i), "", "a1", T0.Add(time.Duration(i)*time.Second)), ifVersion)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					won = append(won, v.Version)
				case domain.HasCode(err, artifacts.CodeVersion):
					stale++
				default:
					t.Errorf("writer %d: %v", i, err)
				}
			}()
		}
		wg.Wait()
		return won, stale
	}
	won, stale := run("a", ptr(1))
	assert.Equal(t, []int{2}, won, "one writer wins version 2")
	assert.Equal(t, writers-1, stale)
	won, stale = run("b", nil)
	assert.Zero(t, stale)
	assert.ElementsMatch(t, []int{3, 4, 5, 6, 7, 8}, won, "every write lands, each at its own version")
	all, err := s.Versions(ctx, id)
	require.NoError(t, err)
	assert.Len(t, all, 8)
}

// A call whose context is done changes nothing, as every write.
func testCancelled(t *testing.T, s artifacts.Store) {
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	id := artID("app", "rulebook", "core")
	_, _, err := s.Put(dead, artVersion(id, "art_1", "", "a1", T0), nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "a done context is unavailable: %v", err)
	_, err = s.Get(context.Background(), id, 0)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "nothing was stored: %v", err)
}

// A write is idempotent on its call id: a repeat (a retried step) stores
// nothing and answers the version the first stored, whatever its
// if_version says, also when the two race; the same call on another
// instance is another write.
func testCallID(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	id := artID("session:s1", "sheet", "ana")
	first := artVersion(id, "art_1", "", "a1", T0)
	first.CallID = "tool:c1"
	v1, stored, err := s.Put(ctx, first, ptr(0))
	require.NoError(t, err)
	require.True(t, stored)
	again, stored, err := s.Put(ctx, first, ptr(0))
	require.NoError(t, err, "a repeat is not a stale if_version")
	assert.False(t, stored, "a repeat stores nothing")
	assert.Equal(t, v1, again, "and answers the first version")
	all, err := s.Versions(ctx, id)
	require.NoError(t, err)
	assert.Len(t, all, 1, "one version")

	next := artVersion(id, "art_2", "", "a1", T0.Add(time.Second))
	next.CallID = "tool:c2"
	v2 := put(t, s, next, nil)
	assert.Equal(t, 2, v2.Version, "a new call id writes")
	other := artVersion(artID("session:s1", "sheet", "bo"), "art_b", "", "a1", T0)
	other.CallID = "tool:c1"
	ob := put(t, s, other, nil)
	assert.Equal(t, 1, ob.Version, "one call id on another instance is another write")

	// a delete is idempotent on its call too
	del := artifacts.Version{ID: id, CreatedBy: "a1", CallID: "tool:c3", CreatedAt: T0.Add(2 * time.Second)}
	tomb, stored, err := s.Delete(ctx, del, nil)
	require.NoError(t, err)
	assert.True(t, stored)
	tomb2, stored, err := s.Delete(ctx, del, nil)
	require.NoError(t, err, "a repeated delete is not not_found")
	assert.False(t, stored)
	assert.Equal(t, tomb, tomb2)

	// concurrent repeats of one call: one version
	race := artVersion(artID("session:s1", "sheet", "cy"), "art_c", "", "a1", T0)
	race.CallID = "tool:c4"
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := s.Put(ctx, race, nil)
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	all, err = s.Versions(ctx, race.ID)
	require.NoError(t, err)
	assert.Len(t, all, 1, "concurrent repeats of one call store one version")
}

// DeleteSession removes a session's tree, never another session's, a
// partition's or the app's.
func testDeleteSession(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	put(t, s, artVersion(artID("session:s1", "draft", "plan"), "r1", "", "a1", T0), nil)
	put(t, s, artVersion(artID("session:s1", "draft", "plan"), "r2", "", "a1", T0), nil)
	put(t, s, artVersion(artID("session:s1/agent:a1", "draft", "mine"), "r3", "", "a1", T0), nil)
	put(t, s, artVersion(artID("session:s10", "draft", "plan"), "r4", "", "a1", T0), nil)
	put(t, s, artVersion(artID("partition:vale", "sheet", "ana"), "r5", "", "a1", T0), nil)
	put(t, s, artVersion(artifacts.ID{App: "care", Scope: "session:s1", Kind: "draft", Name: "plan"}, "r6", "", "a1", T0), nil)
	n, err := s.DeleteSession(ctx, "rpg", "s1")
	require.NoError(t, err)
	assert.Equal(t, 2, n, "two instances")
	n, err = s.DeleteSession(ctx, "rpg", "s1")
	require.NoError(t, err, "idempotent")
	assert.Zero(t, n)
	_, err = s.Versions(ctx, artID("session:s1", "draft", "plan"))
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "every version went: %v", err)
	list, err := s.List(ctx, artifacts.Filter{App: "rpg"})
	require.NoError(t, err)
	var refs []string
	for _, v := range list {
		refs = append(refs, v.Ref)
	}
	assert.ElementsMatch(t, []string{"r4", "r5"}, refs)
	list, err = s.List(ctx, artifacts.Filter{App: "care"})
	require.NoError(t, err)
	assert.Len(t, list, 1, "another app's session of the same id stays")
}

// DeleteScope removes one key exactly.
func testDeleteScope(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	put(t, s, artVersion(artID("partition:vale", "sheet", "ana"), "r1", "", "a1", T0), nil)
	put(t, s, artVersion(artID("partition:vale", "lore", "mill"), "r2", "", "a1", T0), nil)
	put(t, s, artVersion(artID("partition:vale2", "sheet", "ana"), "r3", "", "a1", T0), nil)
	put(t, s, artVersion(artID("app", "rulebook", "core"), "r4", "", "a1", T0), nil)
	n, err := s.DeleteScope(ctx, "rpg", "partition:vale")
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	list, err := s.List(ctx, artifacts.Filter{App: "rpg"})
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "r4", list[0].Ref)
	assert.Equal(t, "r3", list[1].Ref)
	n, err = s.DeleteScope(ctx, "rpg", "app")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

// CopySession copies the session-wide key's versions to the fork, rows as
// they are; a repeat adds nothing; the fork then writes on its own.
func testCopySession(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	src := artID("session:s1", "draft", "plan")
	put(t, s, artVersion(src, "r1", "", "a1", T0), nil)
	v2 := artVersion(src, "r2", "", "a1", T0.Add(time.Second))
	v2.CallID, v2.Patch, v2.SessionID = "tool:c2", []byte(`{"x":1}`), "s1"
	put(t, s, v2, nil)
	put(t, s, artVersion(artID("session:s1/agent:a1", "draft", "mine"), "r3", "", "a1", T0), nil)
	put(t, s, artVersion(artID("session:s1", "draft", "gone"), "r4", "", "a1", T0), nil)
	_, _, err := s.Delete(ctx, artifacts.Version{ID: artID("session:s1", "draft", "gone"), CreatedBy: "a1", CreatedAt: T0}, nil)
	require.NoError(t, err)

	require.NoError(t, s.CopySession(ctx, "rpg", "s1", "s2", time.Time{}))
	require.NoError(t, s.CopySession(ctx, "rpg", "s1", "s2", time.Time{}), "a repeat")
	dst := artID("session:s2", "draft", "plan")
	all, err := s.Versions(ctx, dst)
	require.NoError(t, err)
	require.Len(t, all, 2, "every version, once")
	assert.Equal(t, "r2", all[1].Ref)
	assert.Equal(t, "tool:c2", all[1].CallID)
	assert.JSONEq(t, `{"x":1}`, string(all[1].Patch))
	assert.Equal(t, T0.Add(time.Second), all[1].CreatedAt)
	gone, err := s.Versions(ctx, artID("session:s2", "draft", "gone"))
	require.NoError(t, err, "a deleted instance's history is copied too")
	assert.True(t, gone[len(gone)-1].Deleted)
	_, err = s.Versions(ctx, artID("session:s2/agent:a1", "draft", "mine"))
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "agent-private keys are not copied: %v", err)

	v3 := put(t, s, artVersion(dst, "r5", "", "b1", T0.Add(2*time.Second)), nil)
	assert.Equal(t, 3, v3.Version, "the fork writes on")
	orig, err := s.Get(ctx, src, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, orig.Version, "the origin does not see it")
	require.NoError(t, s.CopySession(ctx, "rpg", "s1", "s2", time.Time{}))
	latest, err := s.Get(ctx, dst, 0)
	require.NoError(t, err)
	assert.Equal(t, "r5", latest.Ref, "a late repeat changes nothing the fork wrote")

	// as of a fork's position: each name's versions written at or before
	// it, so its latest then is the fork's latest; a name created after is
	// absent; one deleted after is live in the fork
	o := artID("session:s7", "draft", "plan")
	put(t, s, artVersion(o, "p1", "", "a1", T0), nil)
	put(t, s, artVersion(o, "p2", "", "a1", T0.Add(2*time.Second)), nil)
	put(t, s, artVersion(artID("session:s7", "draft", "later"), "l1", "", "a1", T0.Add(2*time.Second)), nil)
	put(t, s, artVersion(artID("session:s7", "draft", "doomed"), "d1", "", "a1", T0), nil)
	_, _, err = s.Delete(ctx, artifacts.Version{ID: artID("session:s7", "draft", "doomed"), CreatedBy: "a1", CreatedAt: T0.Add(2 * time.Second)}, nil)
	require.NoError(t, err)
	require.NoError(t, s.CopySession(ctx, "rpg", "s7", "s8", T0.Add(time.Second)))
	require.NoError(t, s.CopySession(ctx, "rpg", "s7", "s8", T0.Add(time.Second)), "a repeat")
	got, err := s.Versions(ctx, artID("session:s8", "draft", "plan"))
	require.NoError(t, err)
	require.Len(t, got, 1, "the versions written at or before the position")
	assert.Equal(t, "p1", got[0].Ref)
	_, err = s.Versions(ctx, artID("session:s8", "draft", "later"))
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "a name created after the position is absent: %v", err)
	doomed, err := s.Get(ctx, artID("session:s8", "draft", "doomed"), 0)
	require.NoError(t, err, "deleted after the position: live in the fork")
	assert.Equal(t, "d1", doomed.Ref)
	require.NoError(t, s.CopySession(ctx, "rpg", "s7", "s9", T0), "at or before: inclusive")
	got, err = s.Versions(ctx, artID("session:s9", "draft", "plan"))
	require.NoError(t, err)
	assert.Len(t, got, 1, "a version written at the position's instant is copied")

	// Tombstoned lists a name whose latest is a tombstone too
	ls, err := s.List(ctx, artifacts.Filter{App: "rpg", Scopes: []string{"session:s7"}})
	require.NoError(t, err)
	assert.Len(t, ls, 2, "plan and later; doomed is deleted")
	ls, err = s.List(ctx, artifacts.Filter{App: "rpg", Scopes: []string{"session:s7"}, Tombstoned: true})
	require.NoError(t, err)
	assert.Len(t, ls, 3, "and doomed's tombstone")
}

// A write whose content (its content-addressed ref), mime and owner equal
// the live latest version's stores nothing and answers that version, under
// any call id; the call id's own replay comes first. Different content, or
// a revived tombstone, is a new version.
func testIdenticalContent(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	id := artID("partition:vale", "sheet", "ana")
	first := artVersion(id, "art_1", "player-ana", "a1", T0)
	first.CallID = "c1"
	v1 := put(t, s, first, nil)
	for i, call := range []string{"c2", "c3", ""} {
		same := artVersion(id, "art_1", "", "a1", T0.Add(time.Duration(i+1)*time.Second))
		same.CallID = call
		got, stored, err := s.Put(ctx, same, nil)
		require.NoError(t, err)
		assert.False(t, stored, "identical content under call %q stores nothing", call)
		assert.Equal(t, v1, got, "and answers the current version")
	}
	got, stored, err := s.Put(ctx, artVersion(id, "art_1", "", "a1", T0), ptr(1))
	require.NoError(t, err)
	assert.False(t, stored)
	assert.Equal(t, 1, got.Version)
	_, _, err = s.Put(ctx, artVersion(id, "art_1", "", "a1", T0), ptr(0))
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "a stale if_version is still refused: %v", err)
	other := artVersion(id, "art_1", "", "a1", T0)
	other.Mime = "text/plain"
	v2 := put(t, s, other, nil)
	assert.Equal(t, 2, v2.Version, "another mime is a change")
	v3 := put(t, s, artVersion(id, "art_2", "", "a1", T0), nil)
	assert.Equal(t, 3, v3.Version, "other content is a change")
	all, err := s.Versions(ctx, id)
	require.NoError(t, err)
	assert.Len(t, all, 3)

	_, _, err = s.Delete(ctx, artifacts.Version{ID: id, CreatedBy: "a1", CreatedAt: T0}, nil)
	require.NoError(t, err)
	back := put(t, s, artVersion(id, "art_2", "", "a1", T0), nil)
	assert.Equal(t, 5, back.Version, "the same content revives a deleted name")
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s artifacts.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		id := artID("app", "sheet", "ana")
		kept := put(t, s, artVersion(id, "art_1", "player-ana", "a1", T0), nil)
		down()
		unavailable := func(op string, err error) {
			t.Helper()
			assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
		}
		_, _, err := s.Put(ctx, artVersion(id, "art_2", "", "a1", T0), nil)
		unavailable("Put", err)
		_, _, err = s.Delete(ctx, artifacts.Version{ID: id, CreatedBy: "a1", CreatedAt: T0}, nil)
		unavailable("Delete", err)
		_, err = s.Get(ctx, id, kept.Version)
		unavailable("Get", err)
		_, err = s.List(ctx, artifacts.Filter{App: "rpg"})
		unavailable("List", err)
		_, err = s.Versions(ctx, id)
		unavailable("Versions", err)
		_, err = s.DeleteSession(ctx, "rpg", "s1")
		unavailable("DeleteSession", err)
		_, err = s.DeleteScope(ctx, "rpg", "partition:vale")
		unavailable("DeleteScope", err)
		unavailable("CopySession", s.CopySession(ctx, "rpg", "s1", "s2", T0))
		_, err = s.SessionScopesAfter(ctx, artifacts.ScopeKey{}, 10)
		unavailable("SessionScopesAfter", err)
		_, err = s.SessionRows(ctx, "rpg", "s1")
		unavailable("SessionRows", err)
	})
}

// An instant with a sub-microsecond part is read back to the microsecond,
// the finest time Postgres keeps, by every store. The part is below half a
// microsecond, so cutting and rounding agree.
func testInstantsReadBackToTheMicrosecond(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	id := artID("partition:vale", "sheet", "fine")
	put(t, s, artVersion(id, "art_1", "", "a1", T0.Add(1234*time.Microsecond+400*time.Nanosecond)), nil)
	got, err := s.Get(ctx, id, 0)
	require.NoError(t, err)
	assert.Equal(t, T0.Add(1234*time.Microsecond), got.CreatedAt, "created_at")
	all, err := s.Versions(ctx, id)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, T0.Add(1234*time.Microsecond), all[0].CreatedAt, "created_at in the versions")
}

// A time a read is bounded by is cut the way a stored time is: a value
// written at an instant X with a sub-microsecond part is found by a bound
// equal to X uncut, as the contract's inclusive or exclusive answer says.
func testBoundsAreCutLikeStoredTimes(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	x := T0.Add(time.Hour + 400*time.Nanosecond)
	put(t, s, artVersion(artID("session:s1", "draft", "plan"), "r1", "", "a1", x), nil)
	require.NoError(t, s.CopySession(ctx, "rpg", "s1", "s2", x), "a fork as of X, uncut")
	all, err := s.Versions(ctx, artID("session:s2", "draft", "plan"))
	require.NoError(t, err)
	assert.Len(t, all, 1, "a version written at X is as of X")
}

// SessionScopesAfter is the consistency checker's sweep: the (app, scope)
// pairs of the session scopes ("session:<id>" and below; the app's and a
// partition's are no session's), in app then scope order past a cursor, a
// pair once whatever its versions. SessionRows is what one session's tree
// holds: its versions and when the newest was written.
func testSessionSweep(t *testing.T, s artifacts.Store) {
	ctx := context.Background()
	put(t, s, artVersion(artID("session:s2", "draft", "plan"), "r1", "", "a1", T0), nil)
	put(t, s, artVersion(artID("session:s2", "draft", "plan"), "r2", "", "a1", T0.Add(time.Minute)), nil)
	put(t, s, artVersion(artID("session:s1/agent:a1", "draft", "mine"), "r3", "", "a1", T0), nil)
	put(t, s, artVersion(artID("session:s1", "draft", "plan"), "r4", "", "a1", T0.Add(2*time.Minute)), nil)
	put(t, s, artVersion(artID("session:s1", "draft", "other"), "r5", "", "a1", T0), nil)
	put(t, s, artVersion(artID("partition:vale", "sheet", "ana"), "r6", "", "a1", T0), nil)
	put(t, s, artVersion(artID("app", "sheet", "ana"), "r7", "", "a1", T0), nil)
	put(t, s, artVersion(artifacts.ID{App: "care", Scope: "session:s1", Kind: "draft", Name: "plan"}, "r8", "", "a1", T0), nil)
	// scopes either side of the session range, and an app with none of it
	put(t, s, artVersion(artID("agent:a1", "draft", "plan"), "r9", "", "a1", T0), nil)
	put(t, s, artVersion(artID("user:u1", "draft", "plan"), "r10", "", "a1", T0), nil)
	put(t, s, artVersion(artifacts.ID{App: "zed", Scope: "partition:p", Kind: "draft", Name: "plan"}, "r11", "", "a1", T0), nil)

	page := func(after artifacts.ScopeKey, n int) []artifacts.ScopeKey {
		t.Helper()
		got, err := s.SessionScopesAfter(ctx, after, n)
		require.NoError(t, err)
		return got
	}
	// Rows is how many versions a scope holds: the entries the sweep read
	all := []artifacts.ScopeKey{{App: "care", Scope: "session:s1", Rows: 1}, {App: "rpg", Scope: "session:s1", Rows: 2}, {App: "rpg", Scope: "session:s1/agent:a1", Rows: 1}, {App: "rpg", Scope: "session:s2", Rows: 2}}
	assert.Equal(t, all, page(artifacts.ScopeKey{}, 10), "a scope once, whatever its instances and versions; no partition's, no app's")
	assert.Equal(t, all[:1], page(artifacts.ScopeKey{}, 1))
	assert.Equal(t, all[1:3], page(all[0], 2))
	assert.Equal(t, all[3:], page(all[2], 10))
	assert.Empty(t, page(all[3], 10))

	rows, err := s.SessionRows(ctx, "rpg", "s1")
	require.NoError(t, err)
	assert.Equal(t, 3, rows.Versions, "the session's scope and the agent's under it")
	assert.Equal(t, T0.Add(2*time.Minute), rows.Newest.UTC())
	rows, err = s.SessionRows(ctx, "rpg", "s")
	require.NoError(t, err)
	assert.Zero(t, rows.Versions, "a prefix of another id is not a session of its own")
	rows, err = s.SessionRows(ctx, "rpg", "nobody")
	require.NoError(t, err)
	assert.Equal(t, artifacts.SessionRows{}, rows)

	_, err = s.DeleteSession(ctx, "rpg", "s1")
	require.NoError(t, err)
	assert.Equal(t, []artifacts.ScopeKey{all[0], all[3]}, page(artifacts.ScopeKey{}, 10), "a purge clears the session from the sweep")
	rows, err = s.SessionRows(ctx, "rpg", "s1")
	require.NoError(t, err)
	assert.Equal(t, artifacts.SessionRows{}, rows)
}
