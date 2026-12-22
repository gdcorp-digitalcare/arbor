// Package storetest is the memory module's store contract: one suite every
// Store implementation runs (the in-memory one, SQLite, Postgres). A
// behavior difference between them is a bug in the contract.
package storetest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	mem "github.com/loaapp/arbor/module/memory"
)

// T0 is the suite's clock start (microsecond precision, as every store
// keeps it).
var T0 = time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)

// Run runs the contract against fresh stores from open.
func Run(t *testing.T, open func(t *testing.T) mem.Store) {
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) { sc.run(t, open(t)) })
	}
}

var scenarios = []struct {
	name string
	run  func(t *testing.T, s mem.Store)
}{
	{"a put creates, every new call versions", putVersions},
	{"a call applied once is never applied again", callIdempotent},
	{"calls are told apart by app, session and writer", callsDistinct},
	{"a call keeps its request digest and a repeat hands it back", callDigest},
	{"delete removes; a repeated delete returns its first result", deleteNotes},
	{"a delete names one note: the same key elsewhere stays, and a miss says so", deleteNamesOne},
	{"one key lives in many places at once", places},
	{"list filters by session, partition, app and key, widest first", listFilter},
	{"deleting a session removes its notes only", deleteSession},
	{"deleting a partition removes its notes only", deletePartition},
	{"copying a session copies its notes as they stand, once", copySession},
	{"copying a session as of a time copies each note as it stood then", copySessionAsOf},
	{"deleting a session removes its notes' history too", deleteSessionHistory},
	{"a done context is refused as unavailable", doneContext},
	{"text keeps its bytes", textBytes},
	{"a recall after a remember in one turn finds the note", rememberThenRecall},
	{"a remember and a forget resumed after a crash answer their first results and store nothing", resumedToolCalls},
	{"the checker reads the sessions that hold notes, past a cursor, and what one session holds", sessionSweep},
	{"an instant is read back to the microsecond", instantReadsBackToTheMicrosecond},
	{"a fork as of an instant holds a note written at it", forkAsOfAnInstant},
}

type suiteClock struct{ t time.Time }

func (c suiteClock) Now() time.Time { return c.t }

// rememberThenRecall: the module's tools over the store, as one turn's
// steps call them: remember writes at the call, so a recall after it (a
// later step, or a later call of the same response, which the loop runs
// after the write) finds the note before any step commits.
func rememberThenRecall(t *testing.T, s mem.Store) {
	m := mem.New(s, suiteClock{T0})
	d, err := m.Declare(json.RawMessage(`{}`))
	require.NoError(t, err)
	k := m.For(module.ActorScope{Session: module.SessionRef{ID: "s1", App: "app", Revision: 1}, Actor: "a1", Definition: "desk", Kind: domain.DefinitionAgent}, d)
	tool := func(name, id string, args string) string {
		for _, tl := range k.Tools() {
			if tl.Name == name {
				out, err := tl.Call(context.Background(), module.CallInfo{CallID: id}, json.RawMessage(args))
				require.NoError(t, err)
				return string(out)
			}
		}
		t.Fatalf("no tool %s", name)
		return ""
	}
	assert.Contains(t, tool("remember", "c1", `{"key":"pet","text":"a cat called Mog"}`), `"remembered":true`)
	assert.Contains(t, tool("recall", "c2", `{"key":"pet"}`), "Mog", "the note is readable at once")
}

// resumedToolCalls: a turn that crashed after its remember and its forget
// ran is resumed on another node (a module of its own over the same store),
// and the loop sends each call again under its call id with the same
// arguments: each answers its first result, byte for byte, and stores
// nothing (the note keeps its first version and stamp; no version is added).
// The digest a keyed call keeps (callDigest) is the same for the same
// request, so a resume is never refused.
func resumedToolCalls(t *testing.T, s mem.Store) {
	ctx := context.Background()
	at := module.ActorScope{Session: module.SessionRef{ID: "s1", App: "app", Revision: 1}, Actor: "a1", Definition: "desk", Kind: domain.DefinitionAgent}
	node := func() func(name, id, args string) string {
		m := mem.New(s, suiteClock{T0})
		d, err := m.Declare(json.RawMessage(`{}`))
		require.NoError(t, err)
		k := m.For(at, d)
		return func(name, id, args string) string {
			for _, tl := range k.Tools() {
				if tl.Name == name {
					out, err := tl.Call(ctx, module.CallInfo{CallID: id}, json.RawMessage(args))
					require.NoError(t, err, "%s %s", name, id)
					return string(out)
				}
			}
			t.Fatalf("no tool %s", name)
			return ""
		}
	}
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "pet"}
	first := node()
	remembered := first("remember", "c1", `{"key":"pet","text":"a cat called Mog","description":"the pet"}`)
	n, ok := get(t, s, ref)
	require.True(t, ok)
	require.EqualValues(t, 1, n.Version)
	first("remember", "c2", `{"key":"toy","text":"a ball"}`)
	forgot := first("forget", "c3", `{"key":"toy"}`)

	resumed := node()
	assert.Equal(t, remembered, resumed("remember", "c1", `{"key":"pet","text":"a cat called Mog","description":"the pet"}`), "the resumed remember answers its first result")
	assert.Equal(t, forgot, resumed("forget", "c3", `{"key":"toy"}`), "the resumed forget answers its first result")
	n, ok = get(t, s, ref)
	require.True(t, ok)
	assert.EqualValues(t, 1, n.Version, "no version added")
	assert.Equal(t, "c1", n.CallID, "the stamp is the first write's")
	_, ok = get(t, s, mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "toy"})
	assert.False(t, ok, "the forgotten note stays forgotten")
}

func call(id, by string, at time.Time) mem.Call {
	return mem.Call{App: "app", Session: "s1", By: by, ID: id, At: at}
}

func sessionRef(key string) mem.Ref {
	return mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: key}
}

func put(t *testing.T, s mem.Store, ref mem.Ref, text string, c mem.Call) mem.Result {
	t.Helper()
	r, err := s.Put(context.Background(), mem.Write{Ref: ref, Description: "d:" + text, Text: text, Call: c})
	require.NoError(t, err)
	return r
}

func get(t *testing.T, s mem.Store, ref mem.Ref) (mem.Note, bool) {
	t.Helper()
	n, ok, err := s.Get(context.Background(), ref)
	require.NoError(t, err)
	return n, ok
}

func putVersions(t *testing.T, s mem.Store) {
	ref := sessionRef("pet")
	r := put(t, s, ref, "a cat", call("c1", "a1", T0))
	assert.Equal(t, mem.Result{Key: "pet", Scope: "session/actor", Version: 1, Written: true}, r)
	n, ok := get(t, s, ref)
	require.True(t, ok)
	assert.Equal(t, mem.Note{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "pet", Description: "d:a cat", Text: "a cat",
		By: "a1", CallID: "c1", Version: 1, UpdatedAt: T0}, n)

	r = put(t, s, ref, "a cat", call("c2", "op", T0.Add(time.Minute)))
	assert.Equal(t, mem.Result{Key: "pet", Scope: "session/actor", Version: 1, Unchanged: true}, r, "the same text and description store nothing")
	n, _ = get(t, s, ref)
	assert.Equal(t, "a1", n.By, "nor a new stamp")
	assert.Equal(t, "c1", n.CallID)
	assert.Equal(t, T0, n.UpdatedAt)
	r = put(t, s, ref, "a cat", call("c2", "op", T0.Add(time.Hour)))
	assert.True(t, r.Unchanged, "its repeat returns its first result")

	r = put(t, s, ref, "two cats", call("c3", "operator:ann", T0.Add(2*time.Minute)))
	assert.Equal(t, int64(2), r.Version)
	n, _ = get(t, s, ref)
	assert.Equal(t, "two cats", n.Text)
	assert.Equal(t, "operator:ann", n.By)
	assert.Equal(t, "c3", n.CallID)
	assert.Equal(t, T0.Add(2*time.Minute), n.UpdatedAt)

	_, ok = get(t, s, sessionRef("nothing"))
	assert.False(t, ok, "a note never written is not found")
}

func callIdempotent(t *testing.T, s mem.Store) {
	ref := sessionRef("pet")
	first := put(t, s, ref, "a cat", call("c1", "a1", T0))
	again := put(t, s, ref, "a dog", call("c1", "a1", T0.Add(time.Minute)))
	assert.Equal(t, first, again, "the repeat returns the first result")
	n, _ := get(t, s, ref)
	assert.Equal(t, "a cat", n.Text, "and writes nothing")
	assert.Equal(t, int64(1), n.Version)

	other := sessionRef("other")
	again = put(t, s, other, "x", call("c1", "a1", T0))
	assert.Equal(t, first, again, "whatever the arguments")
	_, ok := get(t, s, other)
	assert.False(t, ok)

	r := put(t, s, ref, "a dog", mem.Call{App: "app", Session: "s1", By: "a1", At: T0.Add(time.Hour)})
	assert.Equal(t, int64(2), r.Version, "an empty call id is never deduplicated")
	r = put(t, s, ref, "a bird", mem.Call{App: "app", Session: "s1", By: "a1", At: T0.Add(time.Hour)})
	assert.Equal(t, int64(3), r.Version)

	// the call id takes precedence: a repeat returns its first result,
	// whatever the note holds now
	first = put(t, s, ref, "a bird", call("c9", "a1", T0))
	assert.True(t, first.Unchanged)
	put(t, s, ref, "a fish", call("c10", "a1", T0))
	assert.Equal(t, first, put(t, s, ref, "a bird", call("c9", "a1", T0)), "unchanged, as it was when it ran")
	n, _ = get(t, s, ref)
	assert.Equal(t, "a fish", n.Text)
}

// callDigest: the store keeps the digest beside the result and hands it back
// on the first call and on every repeat, whatever the repeat's own digest;
// the module compares it, the store never refuses.
func callDigest(t *testing.T, s mem.Store) {
	ctx := context.Background()
	ref := sessionRef("pet")
	c := call("c1", "a1", T0)
	c.Digest = "digest-a"
	first := put(t, s, ref, "a cat", c)
	assert.Equal(t, "digest-a", first.Digest, "the first call answers with its own digest")

	c2 := call("c1", "a1", T0.Add(time.Minute))
	c2.Digest = "digest-b"
	again := put(t, s, ref, "a dog", c2)
	assert.Equal(t, "digest-a", again.Digest, "a repeat under another digest is told apart by the first one's")
	assert.Equal(t, first, again)
	n, _ := get(t, s, ref)
	assert.Equal(t, "a cat", n.Text, "and writes nothing")

	same := put(t, s, ref, "a cat", c)
	assert.Equal(t, first, same)

	// an unchanged write and a delete record theirs too
	u := call("c2", "a1", T0)
	u.Digest = "digest-u"
	assert.Equal(t, "digest-u", put(t, s, ref, "a cat", u).Digest)
	u2 := u
	u2.Digest = "other"
	assert.Equal(t, "digest-u", put(t, s, ref, "a cat", u2).Digest)

	d := call("d1", "a1", T0)
	d.Digest = "digest-d"
	r, err := s.Delete(ctx, ref, d)
	require.NoError(t, err)
	assert.Equal(t, "digest-d", r.Digest)
	d.Digest = "digest-e"
	r, err = s.Delete(ctx, ref, d)
	require.NoError(t, err)
	assert.Equal(t, "digest-d", r.Digest, "a repeated delete hands back the first digest")
	assert.True(t, r.Deleted)
}

func callsDistinct(t *testing.T, s mem.Store) {
	ref := sessionRef("pet")
	put(t, s, ref, "one", call("c1", "a1", T0))
	put(t, s, ref, "two", mem.Call{App: "app", Session: "s1", By: "a2", ID: "c1", At: T0})
	put(t, s, ref, "three", mem.Call{App: "app", Session: "s2", By: "a1", ID: "c1", At: T0})
	r := put(t, s, ref, "four", mem.Call{App: "other", Session: "s1", By: "a1", ID: "c1", At: T0})
	assert.Equal(t, int64(4), r.Version, "another writer, session or app is another call")
}

func deleteNotes(t *testing.T, s mem.Store) {
	ctx := context.Background()
	ref := sessionRef("pet")
	put(t, s, ref, "a cat", call("c1", "a1", T0))
	r, err := s.Delete(ctx, ref, call("d1", "a1", T0))
	require.NoError(t, err)
	assert.Equal(t, mem.Result{Key: "pet", Scope: "session/actor", Deleted: true}, r)
	_, ok := get(t, s, ref)
	assert.False(t, ok)

	r, err = s.Delete(ctx, ref, call("d1", "a1", T0))
	require.NoError(t, err)
	assert.True(t, r.Deleted, "the repeat returns the first result")
	r, err = s.Delete(ctx, ref, call("d2", "a1", T0))
	require.NoError(t, err)
	assert.False(t, r.Deleted, "a note not there is not deleted, and that is no error")

	put(t, s, ref, "back", call("c2", "a1", T0))
	n, _ := get(t, s, ref)
	assert.Equal(t, int64(1), n.Version, "a note written after its delete starts over")
}

// deleteNamesOne: a note's identity is its place, among, owner and key
// (live RPG rerun N4: a delete without the scope and owner answered
// deleted: true and removed nothing). A delete of the same key at another
// scope or owner removes nothing and says so.
func deleteNamesOne(t *testing.T, s mem.Store) {
	ctx := context.Background()
	narrators := mem.Ref{App: "app", Partition: "p1", Among: "narrator", Owner: "narrator", Key: "secrets"}
	put(t, s, narrators, "the mayor is a ghost", call("c1", "a1", T0))
	for _, miss := range []mem.Ref{
		{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "secrets"},
		{App: "app", Partition: "p1", Among: "narrator", Owner: "other", Key: "secrets"},
		{App: "app", Partition: "p2", Among: "narrator", Owner: "narrator", Key: "secrets"},
		{App: "app", Among: "narrator", Owner: "narrator", Key: "secrets"},
	} {
		r, err := s.Delete(ctx, miss, call("d-"+string(miss.Among)+miss.Owner+miss.Partition, "a1", T0))
		require.NoError(t, err)
		assert.Equal(t, mem.Result{Key: "secrets", Scope: mem.ScopeOfRef(miss).String(), Deleted: false}, r, "%+v", miss)
	}
	n, ok := get(t, s, narrators)
	require.True(t, ok, "the narrators' note is still there")
	assert.Equal(t, "the mayor is a ghost", n.Text)
	r, err := s.Delete(ctx, narrators, call("d-hit", "a1", T0))
	require.NoError(t, err)
	assert.Equal(t, mem.Result{Key: "secrets", Scope: "partition/narrator", Deleted: true}, r)
}

func places(t *testing.T, s mem.Store) {
	refs := []mem.Ref{
		{App: "app", Among: mem.AmongAll, Key: "k"},
		{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "k"},
		{App: "app", Partition: "p2", Among: mem.AmongAll, Key: "k"},
		{App: "app", Partition: "p1", Among: "narrator", Owner: "narrator", Key: "k"},
		{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"},
		{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "k"},
		{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a2", Key: "k"},
		{App: "app", Session: "s2", Among: mem.AmongAll, Key: "k"},
		{App: "other", Among: mem.AmongAll, Key: "k"},
	}
	for i, ref := range refs {
		put(t, s, ref, strings.Repeat("x", i+1), mem.Call{App: ref.App, By: "op", At: T0})
	}
	for i, ref := range refs {
		n, ok := get(t, s, ref)
		require.True(t, ok, "%+v", ref)
		assert.Equal(t, strings.Repeat("x", i+1), n.Text, "%+v", ref)
		assert.Equal(t, int64(1), n.Version, "%+v", ref)
	}
}

func listFilter(t *testing.T, s mem.Store) {
	ctx := context.Background()
	put(t, s, mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "b"}, "1", mem.Call{App: "app", By: "op", At: T0})
	put(t, s, mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "a"}, "2", mem.Call{App: "app", By: "op", At: T0})
	put(t, s, mem.Ref{App: "app", Session: "s2", Among: mem.AmongAll, Key: "a"}, "3", mem.Call{App: "app", By: "op", At: T0})
	put(t, s, mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "z"}, "4", mem.Call{App: "app", By: "op", At: T0})
	put(t, s, mem.Ref{App: "app", Partition: "p2", Among: mem.AmongAll, Key: "z"}, "5", mem.Call{App: "app", By: "op", At: T0})
	put(t, s, mem.Ref{App: "app", Among: mem.AmongAll, Key: "y"}, "6", mem.Call{App: "app", By: "op", At: T0})
	put(t, s, mem.Ref{App: "app", Among: "narrator", Owner: "narrator", Key: "y"}, "7", mem.Call{App: "app", By: "op", At: T0})
	put(t, s, mem.Ref{App: "other", Among: mem.AmongAll, Key: "y"}, "8", mem.Call{App: "other", By: "op", At: T0})

	texts := func(f mem.Filter) []string {
		ns, err := s.List(ctx, f)
		require.NoError(t, err)
		out := []string{}
		for _, n := range ns {
			out = append(out, n.Text)
		}
		return out
	}
	assert.Equal(t, []string{"6", "7", "4", "2", "1"}, texts(mem.Filter{App: "app", Sessions: []string{"s1"}, Partitions: []string{"p1"}, AppWide: true}),
		"app (all, then a group), partition, session (all, then actor)")
	assert.Equal(t, []string{"2", "3"}, texts(mem.Filter{App: "app", Sessions: []string{"s1", "s2"}, Key: "a"}))
	assert.Equal(t, []string{"4", "5"}, texts(mem.Filter{App: "app", Partitions: []string{"p1", "p2"}}))
	assert.Equal(t, []string{"4", "5"}, texts(mem.Filter{App: "app", AllPartitions: true}), "every partition's")
	assert.Equal(t, []string{"4", "5"}, texts(mem.Filter{App: "app", Partitions: []string{"p1"}, AllPartitions: true}))
	assert.Equal(t, []string{"8"}, texts(mem.Filter{App: "other", AppWide: true}))
	assert.Equal(t, []string{}, texts(mem.Filter{App: "app"}), "an empty filter admits nothing")
	assert.Equal(t, []string{}, texts(mem.Filter{App: "nobody", AppWide: true}), "an app with none lists none")
}

func deleteSession(t *testing.T, s mem.Store) {
	ctx := context.Background()
	put(t, s, mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "k"}, "1", call("c1", "a1", T0))
	put(t, s, mem.Ref{App: "app", Session: "s2", Among: mem.AmongAll, Key: "k"}, "2", mem.Call{App: "app", Session: "s2", By: "a1", ID: "c1", At: T0})
	put(t, s, mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "k"}, "3", call("c2", "a1", T0))
	put(t, s, mem.Ref{App: "other", Session: "s1", Among: mem.AmongAll, Key: "k"}, "4", mem.Call{App: "other", Session: "s1", By: "a1", ID: "c1", At: T0})
	require.NoError(t, s.DeleteSession(ctx, "app", "s1"))
	require.NoError(t, s.DeleteSession(ctx, "app", "s1"), "idempotent")
	ns, err := s.List(ctx, mem.Filter{App: "app", Sessions: []string{"s1", "s2"}, Partitions: []string{"p1"}})
	require.NoError(t, err)
	var texts []string
	for _, n := range ns {
		texts = append(texts, n.Text)
	}
	assert.Equal(t, []string{"3", "2"}, texts, "the partition's note and another session's stay")
	ns, err = s.List(ctx, mem.Filter{App: "other", Sessions: []string{"s1"}})
	require.NoError(t, err)
	assert.Len(t, ns, 1, "another app's session of the same id stays")
}

// deletePartition: a partition's erase (usecase.ErasePartition) removes
// the notes kept across the partition, every group's, and nothing of
// another partition, the app's, a session's or another app's; "" is no
// partition and removes nothing.
func deletePartition(t *testing.T, s mem.Store) {
	ctx := context.Background()
	op := mem.Call{App: "app", By: "op", At: T0}
	put(t, s, mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "k"}, "1", op)
	put(t, s, mem.Ref{App: "app", Partition: "p1", Among: "narrator", Owner: "narrator", Key: "k"}, "2", op)
	put(t, s, mem.Ref{App: "app", Partition: "p2", Among: mem.AmongAll, Key: "k"}, "3", op)
	put(t, s, mem.Ref{App: "app", Among: mem.AmongAll, Key: "k"}, "4", op)
	put(t, s, mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"}, "5", op)
	put(t, s, mem.Ref{App: "other", Partition: "p1", Among: mem.AmongAll, Key: "k"}, "6", mem.Call{App: "other", By: "op", At: T0})
	require.NoError(t, s.DeletePartition(ctx, "app", ""), "no partition: nothing")
	require.NoError(t, s.DeletePartition(ctx, "app", "p1"))
	require.NoError(t, s.DeletePartition(ctx, "app", "p1"), "idempotent")
	texts := func(f mem.Filter) []string {
		ns, err := s.List(ctx, f)
		require.NoError(t, err)
		out := []string{}
		for _, n := range ns {
			out = append(out, n.Text)
		}
		return out
	}
	assert.Equal(t, []string{"4", "3", "5"}, texts(mem.Filter{App: "app", AppWide: true, AllPartitions: true, Sessions: []string{"s1"}}))
	assert.Equal(t, []string{"6"}, texts(mem.Filter{App: "other", AllPartitions: true}), "another app's partition of the same key stays")
}

func copySession(t *testing.T, s mem.Store) {
	ctx := context.Background()
	a := mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "pet"}
	b := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "scene"}
	put(t, s, a, "a cat", call("c1", "a1", T0))
	put(t, s, a, "two cats", call("c2", "a1", T0.Add(time.Minute)))
	put(t, s, b, "the inn", call("c3", "a1", T0))
	put(t, s, mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "world"}, "w", call("c4", "a1", T0))
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f1", nil, time.Time{}))

	fa := a
	fa.Session = "f1"
	n, ok := get(t, s, fa)
	require.True(t, ok)
	assert.Equal(t, "two cats", n.Text)
	assert.Equal(t, int64(2), n.Version, "the copy keeps the version")
	assert.Equal(t, "a1", n.By)
	ns, err := s.List(ctx, mem.Filter{App: "app", Sessions: []string{"f1"}})
	require.NoError(t, err)
	assert.Len(t, ns, 2, "session notes only; the partition's note is shared, not copied")

	put(t, s, fa, "three cats", mem.Call{App: "app", Session: "f1", By: "a1", ID: "f-c1", At: T0.Add(time.Hour)})
	put(t, s, a, "no cats", call("c5", "a1", T0.Add(time.Hour)))
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f1", nil, time.Time{}), "a repeated copy")
	n, _ = get(t, s, fa)
	assert.Equal(t, "three cats", n.Text, "leaves what the fork has alone")
	n, _ = get(t, s, a)
	assert.Equal(t, "no cats", n.Text, "and the origin is its own")

	require.NoError(t, s.CopySession(ctx, "app", "nothing", "f2", nil, time.Time{}), "copying a session with none is nothing")

	// a fork renames the actors it copies: owners follow
	g := mem.Ref{App: "app", Session: "s1", Among: mem.AmongDefinition, Owner: "front", Key: "plan"}
	put(t, s, g, "the plan", call("c6", "a1", T0))
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f3", map[string]string{"a1": "fa1", "zz": "never"}, time.Time{}))
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f3", map[string]string{"a1": "fa1", "zz": "never"}, time.Time{}), "a repeated copy")
	renamed := a
	renamed.Session, renamed.Owner = "f3", "fa1"
	n, ok = get(t, s, renamed)
	require.True(t, ok, "the actor's note is the fork's actor's")
	assert.Equal(t, "no cats", n.Text)
	assert.Equal(t, "fa1", n.Owner)
	g.Session = "f3"
	_, ok = get(t, s, g)
	assert.True(t, ok, "an owner the map does not name stays")
	ns, err = s.List(ctx, mem.Filter{App: "app", Sessions: []string{"f3"}})
	require.NoError(t, err)
	assert.Len(t, ns, 3, "nothing twice")
	ns, err = s.List(ctx, mem.Filter{App: "app", Sessions: []string{"f2"}})
	require.NoError(t, err)
	assert.Empty(t, ns)
}

// copySessionAsOf: a fork as of an earlier time reads each session note
// as it stood then, from the note's history: a note rewritten after it
// reads its earlier text (with its version, writer and time then), one
// deleted after it is there, one written after it (or deleted before it)
// is absent; the owners are renamed; the copy is the fork's own and keeps
// the history up to the time, so a fork of the fork as of an earlier time
// reads the same; a repeat copies nothing new.
func copySessionAsOf(t *testing.T, s mem.Store) {
	ctx := context.Background()
	at := func(m int) time.Time { return T0.Add(time.Duration(m) * time.Minute) }
	mood := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "mood"}
	place := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "place"}
	pet := mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "pet"}
	gone := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "gone"}
	omen := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "omen"}
	world := mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "world"}

	put(t, s, mood, "calm", call("c1", "a1", at(0)))
	put(t, s, mood, "calm", call("c1b", "op", at(1))) // unchanged: no version
	put(t, s, mood, "wary", call("c2", "op", at(2)))
	put(t, s, place, "the mill", call("c3", "a1", at(3)))
	put(t, s, pet, "a cat", call("c4", "a1", at(4)))
	put(t, s, gone, "x", call("c5", "a1", at(4)))
	_, err := s.Delete(ctx, gone, call("d1", "a1", at(5)))
	require.NoError(t, err)
	put(t, s, world, "ash", call("c6", "a1", at(5)))
	// the position: minute 5
	put(t, s, mood, "afraid", call("c7", "a1", at(6)))
	_, err = s.Delete(ctx, place, call("d2", "a1", at(7)))
	require.NoError(t, err)
	put(t, s, pet, "two cats", call("c8", "a1", at(8)))
	put(t, s, omen, "smoke", call("c9", "a1", at(9)))
	put(t, s, gone, "back", call("c10", "a1", at(9)))
	put(t, s, world, "fire", call("c11", "a1", at(9)))

	notes := func(session string) map[string]mem.Note {
		t.Helper()
		ns, err := s.List(ctx, mem.Filter{App: "app", Sessions: []string{session}})
		require.NoError(t, err)
		out := map[string]mem.Note{}
		for _, n := range ns {
			out[n.Key+"@"+n.Owner] = n
		}
		return out
	}
	texts := func(session string) map[string]string {
		t.Helper()
		out := map[string]string{}
		for k, n := range notes(session) {
			out[k] = n.Text
		}
		return out
	}
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f1", map[string]string{"a1": "fa1"}, at(5)))
	assert.Equal(t, map[string]string{"mood@": "wary", "place@": "the mill", "pet@fa1": "a cat"}, texts("f1"),
		"each note as it stood: the rewritten one's earlier text, the deleted one, the actor's renamed; none written or deleted before")
	assert.Equal(t, mem.Note{App: "app", Session: "f1", Among: mem.AmongAll, Key: "mood", Description: "d:wary", Text: "wary",
		By: "op", CallID: "c2", Version: 2, UpdatedAt: at(2)}, notes("f1")["mood@"], "with its version, writer and time then")

	n, _ := get(t, s, mood)
	assert.Equal(t, "afraid", n.Text, "the origin's live note is its latest")
	assert.Equal(t, int64(3), n.Version)
	n, _ = get(t, s, world)
	assert.Equal(t, "fire", n.Text, "a partition note is shared, not copied")

	require.NoError(t, s.CopySession(ctx, "app", "s1", "f1", map[string]string{"a1": "fa1"}, at(5)), "a repeated copy")
	assert.Len(t, notes("f1"), 3, "copies nothing new")

	// the fork's own write versions on from the copy; a fork of the fork
	// as of a time before the copy reads the history it carried
	fmood := mood
	fmood.Session = "f1"
	r := put(t, s, fmood, "brave", mem.Call{App: "app", Session: "f1", By: "a1", ID: "f-c1", At: at(10)})
	assert.Equal(t, int64(3), r.Version)
	require.NoError(t, s.CopySession(ctx, "app", "f1", "f2", nil, at(1)))
	got := notes("f2")
	require.Len(t, got, 1)
	assert.Equal(t, "calm", got["mood@"].Text, "the history up to the copy's time came with it")
	assert.Equal(t, int64(1), got["mood@"].Version)

	// as of a time before anything: nothing; as of now (zero): as they
	// stand, the history with them
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f3", nil, T0.Add(-time.Minute)))
	assert.Empty(t, notes("f3"))
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f4", nil, time.Time{}))
	assert.Equal(t, map[string]string{"mood@": "afraid", "pet@a1": "two cats", "omen@": "smoke", "gone@": "back"}, texts("f4"))
	require.NoError(t, s.CopySession(ctx, "app", "f4", "f5", nil, at(3)))
	assert.Equal(t, map[string]string{"mood@": "wary", "place@": "the mill"}, texts("f5"),
		"a copy as they stand carries the history too (the deleted note's included)")
}

// deleteSessionHistory: a session's delete takes its notes' history with
// it: a copy as of any time finds nothing.
func deleteSessionHistory(t *testing.T, s mem.Store) {
	ctx := context.Background()
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "mood"}
	put(t, s, ref, "calm", call("c1", "a1", T0))
	put(t, s, ref, "afraid", call("c2", "a1", T0.Add(time.Minute)))
	require.NoError(t, s.DeleteSession(ctx, "app", "s1"))
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f1", nil, T0))
	ns, err := s.List(ctx, mem.Filter{App: "app", Sessions: []string{"f1"}})
	require.NoError(t, err)
	assert.Empty(t, ns, "no history left to copy from")
	r := put(t, s, ref, "new", call("c3", "a1", T0.Add(time.Hour)))
	assert.Equal(t, int64(1), r.Version, "a note written after starts over")
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f2", nil, T0.Add(time.Minute)))
	ns, err = s.List(ctx, mem.Filter{App: "app", Sessions: []string{"f2"}})
	require.NoError(t, err)
	assert.Empty(t, ns, "and the old history is not read back")
}

func doneContext(t *testing.T, s mem.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ref := sessionRef("pet")
	unavailable := func(err error, op string) {
		t.Helper()
		require.Error(t, err, op)
		assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
	}
	_, err := s.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: call("c1", "a1", T0)})
	unavailable(err, "put")
	_, err = s.Delete(ctx, ref, call("c2", "a1", T0))
	unavailable(err, "delete")
	_, _, err = s.Get(ctx, ref)
	unavailable(err, "get")
	_, err = s.List(ctx, mem.Filter{App: "app", AppWide: true})
	unavailable(err, "list")
	unavailable(s.DeleteSession(ctx, "app", "s1"), "delete session")
	unavailable(s.DeletePartition(ctx, "app", "p1"), "delete partition")
	unavailable(s.CopySession(ctx, "app", "s1", "s2", nil, time.Time{}), "copy session")
	_, ok := get(t, s, ref)
	assert.False(t, ok, "the refused put wrote nothing")
	r := put(t, s, ref, "y", call("c1", "a1", T0))
	assert.Equal(t, int64(1), r.Version, "and recorded no call")
}

func textBytes(t *testing.T, s mem.Store) {
	ref := sessionRef("long")
	text := strings.Repeat("ünïcødé ✓ \"quoted\" 'single' \\ ", 1000)
	put(t, s, ref, text, call("c1", "a1", T0))
	n, _ := get(t, s, ref)
	assert.Equal(t, text, n.Text)
	assert.Equal(t, "d:"+text, n.Description)
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s mem.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		ref := sessionRef("pet")
		put(t, s, ref, "kept", call("c1", "a1", T0))
		down()
		unavailable := func(op string, err error) {
			t.Helper()
			assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
		}
		_, err := s.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: call("c2", "a1", T0)})
		unavailable("Put", err)
		_, err = s.Delete(ctx, ref, call("c3", "a1", T0))
		unavailable("Delete", err)
		_, _, err = s.Get(ctx, ref)
		unavailable("Get", err)
		_, err = s.List(ctx, mem.Filter{App: "app", AppWide: true})
		unavailable("List", err)
		unavailable("DeleteSession", s.DeleteSession(ctx, "app", "s1"))
		unavailable("DeletePartition", s.DeletePartition(ctx, "app", "p1"))
		unavailable("CopySession", s.CopySession(ctx, "app", "s1", "s2", nil, time.Time{}))
		_, err = s.SessionsAfter(ctx, mem.SessionKey{}, 10)
		unavailable("SessionsAfter", err)
		_, err = s.SessionRows(ctx, "app", "s1")
		unavailable("SessionRows", err)
	})
}

// instantReadsBackToTheMicrosecond: a note written at an instant with a
// sub-microsecond part is read back at the microsecond, the finest time
// Postgres keeps, by every store. The part is below half a microsecond, so
// cutting and rounding agree.
func instantReadsBackToTheMicrosecond(t *testing.T, s mem.Store) {
	ref := sessionRef("fine")
	put(t, s, ref, "a cat", call("c1", "a1", T0.Add(1234*time.Microsecond+400*time.Nanosecond)))
	n, ok := get(t, s, ref)
	require.True(t, ok)
	assert.Equal(t, T0.Add(1234*time.Microsecond), n.UpdatedAt)
}

// A time a read is bounded by is cut the way a stored time is: a note
// written at an instant X with a sub-microsecond part is in a fork as of X
// uncut.
func forkAsOfAnInstant(t *testing.T, s mem.Store) {
	ctx := context.Background()
	x := T0.Add(time.Hour + 400*time.Nanosecond)
	a := mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "pet"}
	put(t, s, a, "a cat", call("c1", "a1", x))
	require.NoError(t, s.CopySession(ctx, "app", "s1", "f1", nil, x))
	ns, err := s.List(ctx, mem.Filter{App: "app", Sessions: []string{"f1"}})
	require.NoError(t, err)
	assert.Len(t, ns, 1, "a note written at X is as of X")
}

// sessionSweep is the consistency checker's read: the (app, session) pairs
// that hold a session note, in app then session order past a cursor (a
// partition's note or the app's names no session), and what one session
// holds: its notes, their history and the calls made from it.
func sessionSweep(t *testing.T, s mem.Store) {
	ctx := context.Background()
	at := func(app, session string) mem.Call {
		return mem.Call{App: app, Session: session, By: "a1", ID: "c-" + app + session, At: T0.Add(time.Minute)}
	}
	put(t, s, mem.Ref{App: "app", Session: "s2", Among: mem.AmongAll, Key: "k"}, "1", at("app", "s2"))
	put(t, s, mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"}, "2", at("app", "s1"))
	put(t, s, mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "j"}, "3", mem.Call{App: "app", Session: "s1", By: "a1", ID: "c-j", At: T0.Add(2 * time.Minute)})
	put(t, s, mem.Ref{App: "other", Session: "s1", Among: mem.AmongAll, Key: "k"}, "4", at("other", "s1"))
	put(t, s, mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "k"}, "5", mem.Call{App: "app", By: "a1", ID: "c-p", At: T0})
	put(t, s, mem.Ref{App: "app", Among: mem.AmongAll, Key: "k"}, "6", mem.Call{App: "app", By: "a1", ID: "c-app", At: T0})

	page := func(after mem.SessionKey, n int) []mem.SessionKey {
		t.Helper()
		got, err := s.SessionsAfter(ctx, after, n)
		require.NoError(t, err)
		return got
	}
	// Rows is how many session notes a session holds: the entries the sweep read
	all := []mem.SessionKey{{App: "app", Session: "s1", Rows: 2}, {App: "app", Session: "s2", Rows: 1}, {App: "other", Session: "s1", Rows: 1}}
	assert.Equal(t, all, page(mem.SessionKey{}, 10), "a pair once, whatever its notes; no partition's, no app's")
	assert.Equal(t, all[:1], page(mem.SessionKey{}, 1))
	assert.Equal(t, all[1:], page(all[0], 10))
	assert.Equal(t, all[2:], page(all[1], 10))
	assert.Empty(t, page(all[2], 10))

	rows, err := s.SessionRows(ctx, "app", "s1")
	require.NoError(t, err)
	assert.Equal(t, 2, rows.Notes)
	assert.Equal(t, 2, rows.Revisions, "one write each")
	assert.Equal(t, 2, rows.Calls)
	assert.Equal(t, T0.Add(2*time.Minute), rows.Newest.UTC(), "when the newest note was written")
	rows, err = s.SessionRows(ctx, "app", "nobody")
	require.NoError(t, err)
	assert.Equal(t, mem.SessionRows{}, rows)

	require.NoError(t, s.DeleteSession(ctx, "app", "s1"))
	assert.Equal(t, all[1:], page(mem.SessionKey{}, 10), "a purge clears the session from the sweep")
	rows, err = s.SessionRows(ctx, "app", "s1")
	require.NoError(t, err)
	assert.Equal(t, mem.SessionRows{}, rows)
	rows, err = s.SessionRows(ctx, "other", "s1")
	require.NoError(t, err)
	assert.Equal(t, 1, rows.Notes, "another app's session of the same id stays")
}
