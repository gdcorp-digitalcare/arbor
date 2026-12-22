package artifacts_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	artmem "github.com/loaapp/arbor/module/artifacts/store/memory"
)

// Creating takes a grant, and the creator owns what it creates (the owner,
// 2026-11-05; docs/2026-10-04-design-resource.md §4, "Amended 2026-11-05"). A
// participant's access to an instance of kind K:
//
//   - reads it: artifacts.read or artifacts.write on K, or it is the owner;
//   - creates it: artifacts.write or artifacts.create on K;
//   - writes, patches or deletes an existing one: artifacts.write on K, or
//     it is the owner and holds artifacts.create on K.
//
// Every kind's instances may carry an owner: no flag on the kind.

const ownershipDecl = `{"kinds": {
  "sheet": {"schema": {"type": "object", "properties": {"name": {"type": "string"}, "hp": {"type": "integer"}}, "required": ["name"]}, "across": "partition", "search": "lexical"},
  "lore":  {"across": "partition", "search": "lexical"}
}}`

// The rule-4 table: role grants × owner or not × create, write, patch,
// delete, read, list and search.
func TestAParticipantsAccessIsItsGrantsAndWhatItOwns(t *testing.T) {
	ctx := context.Background()
	type role struct {
		name   string
		grants []string
		// what the role may do
		creates     bool // a new sheet
		readsAll    bool // every sheet
		writesOwn   bool // a sheet it owns (whoever made it its owner)
		writesOther bool // a sheet another owns
	}
	roles := []role{
		{name: "none", grants: nil},
		{name: "reader", grants: []string{"artifacts.read:sheet"}, readsAll: true},
		{name: "creator", grants: []string{"artifacts.create:sheet"}, creates: true, writesOwn: true},
		{name: "creator_all", grants: []string{"artifacts.create"}, creates: true, writesOwn: true},
		{name: "reader_creator", grants: []string{"artifacts.read:sheet", "artifacts.create:sheet"}, creates: true, readsAll: true, writesOwn: true},
		{name: "writer", grants: []string{"artifacts.write:sheet"}, creates: true, readsAll: true, writesOwn: true, writesOther: true},
		{name: "wildcard", grants: []string{"artifacts.*"}, creates: true, readsAll: true, writesOwn: true, writesOther: true},
		{name: "create_lore", grants: []string{"artifacts.create:lore"}},
	}
	for _, r := range roles {
		t.Run(r.name, func(t *testing.T) {
			f := newFixture(t)
			d := decl(t, f.m, ownershipDecl)
			sub, pid := "sub-"+r.name, "p2"
			f.kernel.sessions["s1"] = domain.Session{ID: "s1", Definition: domain.Definition{App: "rpg", Partition: "vale"}, Status: domain.SessionRunning,
				Participants: []domain.Participant{{ID: pid, Role: r.name, Subject: sub}, {ID: "p9", Role: "player", Subject: "zed"}}}
			s1 := domain.ModuleScope{App: "rpg", Session: "s1"}
			me := participant(sub, pid, r.name, r.grants...)
			table := agentCaller("a1", "table", []string{"sheet"}, []string{"sheet"})
			// an actor's writes name the owners: one of this participant's,
			// one of another's
			for name, owner := range map[string]string{"given": pid, "theirs": "p9"} {
				w, err := f.m.Write(ctx, at(d, table, s1), artifacts.Write{Kind: "sheet", Name: name, Content: []byte(`{"name":"` + name + `"}`), Owner: owner})
				require.NoError(t, err, name)
				require.NotEmpty(t, w.Version.Owner, name)
			}
			allowed := func(err error, want bool, what string) {
				t.Helper()
				if want {
					assert.NoError(t, err, what)
					return
				}
				assert.Error(t, err, what)
			}
			forbidden := func(err error, want bool, what string) {
				t.Helper()
				if want {
					assert.NoError(t, err, what)
					return
				}
				assert.True(t, domain.HasCode(err, "auth.forbidden"), "%s: %v", what, err)
			}
			write := func(name string, w artifacts.Write) error {
				w.Kind, w.Name = "sheet", name
				_, err := f.m.Write(ctx, at(d, me, vale), w)
				return err
			}

			// create
			w, err := f.m.Write(ctx, at(d, me, vale), artifacts.Write{Kind: "sheet", Name: "mine", Content: []byte(`{"name":"Mine"}`)})
			forbidden(err, r.creates, "create")
			if r.creates {
				assert.Equal(t, sub, w.Version.Owner, "the creator owns it")
			}
			// read
			_, _, err = f.m.Get(ctx, at(d, me, vale), artifacts.Path{Kind: "sheet", Name: "given"}, "", false)
			assert.NoError(t, err, "an owner reads its own, whatever its role holds")
			_, _, err = f.m.Get(ctx, at(d, me, vale), artifacts.Path{Kind: "sheet", Name: "theirs"}, "", false)
			allowed(err, r.readsAll, "read another's")
			_, err = f.m.Versions(ctx, at(d, me, vale), "sheet", "theirs", "")
			allowed(err, r.readsAll, "versions of another's")
			// list and search
			list, err := f.m.List(ctx, at(d, me, vale), artifacts.ListQuery{Kind: "sheet"})
			require.NoError(t, err)
			var names []string
			for _, v := range list {
				names = append(names, v.Name)
			}
			want := []string{"given"}
			if r.creates {
				want = append(want, "mine")
			}
			if r.readsAll {
				want = append(want, "theirs")
			}
			assert.ElementsMatch(t, want, names, "list")
			hits, err := f.m.Search(ctx, at(d, me, vale), "given theirs mine", nil, 10)
			require.NoError(t, err)
			var refs []string
			for _, h := range hits {
				refs = append(refs, h.Ref)
			}
			var wantRefs []string
			for _, n := range want {
				wantRefs = append(wantRefs, "sheet/"+n+"@1")
			}
			assert.ElementsMatch(t, wantRefs, refs, "search shows what the list does")

			// write, patch, delete: its own the actor gave it, another's
			forbidden(write("given", artifacts.Write{Content: []byte(`{"name":"Given","hp":1}`)}), r.writesOwn, "write its own")
			forbidden(write("given", artifacts.Write{Patch: json.RawMessage(`{"hp":2}`)}), r.writesOwn, "patch its own")
			forbidden(write("theirs", artifacts.Write{Content: []byte(`{"name":"Theirs","hp":1}`)}), r.writesOther, "write another's")
			forbidden(write("theirs", artifacts.Write{Patch: json.RawMessage(`{"hp":2}`)}), r.writesOther, "patch another's")
			forbidden(write("theirs", artifacts.Write{Delete: true}), r.writesOther, "delete another's")
			forbidden(write("given", artifacts.Write{Delete: true}), r.writesOwn, "delete its own")
			if r.creates {
				require.NoError(t, write("mine", artifacts.Write{Patch: json.RawMessage(`{"hp":3}`)}), "patch what it created")
				require.NoError(t, write("mine", artifacts.Write{Delete: true}), "delete what it created")
			}
			// the actor's given sheet stays its owner's
			v, _, err := f.m.Get(ctx, at(d, operator, vale), artifacts.Path{Kind: "sheet", Name: "theirs"}, "", false)
			if !r.writesOther {
				require.NoError(t, err)
				assert.Equal(t, "zed", v.Owner)
				assert.Equal(t, 1, v.Version, "nothing of another's was written")
			}
		})
	}
}

// Who becomes the owner: a participant who creates an instance; the
// participant an actor's write names, on any kind; nobody otherwise (an
// actor naming none, an operator). A later write never moves it; a
// re-creation after a delete makes the new creator the owner.
func TestTheCreatorOwnsWhatItCreates(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, ownershipDecl)
	f.kernel.sessions["s1"] = domain.Session{ID: "s1", Definition: domain.Definition{App: "rpg", Partition: "vale"}, Status: domain.SessionRunning,
		Participants: []domain.Participant{{ID: "p2", Role: "player", Subject: "ana"}}}
	s1 := domain.ModuleScope{App: "rpg", Session: "s1"}
	table := agentCaller("a1", "table", []string{"sheet", "lore"}, []string{"sheet", "lore"})
	ana := participant("ana", "p2", "player", "artifacts.create:sheet")
	bo := participant("bo", "p3", "player", "artifacts.create:sheet")
	gm := participant("gm-1", "p1", "gm", "artifacts.*")

	w, err := f.m.Write(ctx, at(d, operator, vale), artifacts.Write{Kind: "sheet", Name: "op", Content: []byte(`{"name":"Op"}`)})
	require.NoError(t, err)
	assert.Empty(t, w.Version.Owner, "an operator's create records no owner, its subject notwithstanding")
	w, err = f.m.Write(ctx, at(d, table, s1), artifacts.Write{Kind: "sheet", Name: "npc", Content: []byte(`{"name":"Npc"}`)})
	require.NoError(t, err)
	assert.Empty(t, w.Version.Owner, "an actor's create naming none records none")
	w, err = f.m.Write(ctx, at(d, table, s1), artifacts.Write{Kind: "lore", Name: "ana-notes", Content: []byte("hers"), Owner: "p2"})
	require.NoError(t, err, "an actor names an owner on any kind")
	assert.Equal(t, "ana", w.Version.Owner)

	w, err = f.m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "wren", Content: []byte(`{"name":"Wren"}`)})
	require.NoError(t, err)
	assert.Equal(t, "ana", w.Version.Owner)
	w, err = f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"hp":3}`)})
	require.NoError(t, err)
	assert.Equal(t, "ana", w.Version.Owner, "a later write by another never moves the owner")
	w, err = f.m.Write(ctx, at(d, operator, vale), artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"hp":4}`)})
	require.NoError(t, err)
	assert.Equal(t, "ana", w.Version.Owner, "nor an operator's")
	w, err = f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "op", Patch: json.RawMessage(`{"hp":1}`)})
	require.NoError(t, err)
	assert.Empty(t, w.Version.Owner, "a write never gives an unowned instance an owner")

	// deleted, then made again by another: the new creator owns it
	_, err = f.m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "wren", Delete: true})
	require.NoError(t, err)
	w, err = f.m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "wren", Content: []byte(`{"name":"Wren the second"}`)})
	require.NoError(t, err, "a name deleted is created again")
	assert.Equal(t, "bo", w.Version.Owner, "by its new creator, who owns it")
	_, err = f.m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"hp":1}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "the old owner writes nothing of it: %v", err)
	_, _, err = f.m.Get(ctx, at(d, ana, vale), artifacts.Path{Kind: "sheet", Name: "wren"}, "", false)
	assert.True(t, domain.HasCode(err, "not_found"), "nor reads it: %v", err)
	_, err = f.m.Versions(ctx, at(d, ana, vale), "sheet", "wren", "")
	assert.True(t, domain.HasCode(err, "not_found"), "nor its history: %v", err)
	_, err = f.m.Versions(ctx, at(d, bo, vale), "sheet", "wren", "")
	assert.NoError(t, err, "its new owner reads the history")
}

// racing is the memory store with a hook run once before the next Put or
// Delete reaches it: another writer landing between a write's read of the
// instance and its store write.
type racing struct {
	*artmem.Store
	before func()
}

func (r *racing) fire() {
	if fn := r.before; fn != nil {
		r.before = nil
		fn()
	}
}

func (r *racing) Put(ctx context.Context, v artifacts.Version, ifVersion *int) (artifacts.Version, bool, error) {
	r.fire()
	return r.Store.Put(ctx, v, ifVersion)
}

func (r *racing) Delete(ctx context.Context, v artifacts.Version, ifVersion *int) (artifacts.Version, bool, error) {
	r.fire()
	return r.Store.Delete(ctx, v, ifVersion)
}

// A write admitted only because it creates the instance (artifacts.create
// without artifacts.write), or only because its caller owns it (the owner
// holding artifacts.create), is conditional on the version it judged: when
// another writer creates the name, or deletes it and creates it again, in
// between, the store refuses it (conflict.artifact_version) and nothing of
// the other's instance is written. A caller granted artifacts.write, an
// operator and an actor write unconditionally, as before.
func TestAWriteAdmittedByCreateOrOwnershipIsConditionalOnWhatItJudged(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := &racing{Store: f.store}
	m := artifacts.New(artifacts.Deps{Store: r, Blobs: f.blobs, Kernel: f.kernel, Clock: f.clock})
	d := decl(t, m, ownershipDecl)
	ana := participant("ana", "p2", "player", "artifacts.create:sheet")
	bo := participant("bo", "p3", "player", "artifacts.create:sheet")
	gm := participant("gm-1", "p1", "gm", "artifacts.*")
	sheet := func(name string) []byte { return []byte(`{"name":"` + name + `"}`) }
	latest := func(name string) artifacts.Version {
		t.Helper()
		v, _, err := m.Get(ctx, at(d, operator, vale), artifacts.Path{Kind: "sheet", Name: name}, "", false)
		require.NoError(t, err)
		return v
	}

	// a new name: bo creates it first
	r.before = func() {
		_, err := m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "wren", Content: sheet("Bo's")})
		require.NoError(t, err)
	}
	_, err := m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "wren", Content: sheet("Ana's")})
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "the losing creator is refused: %v", err)
	v := latest("wren")
	assert.Equal(t, 1, v.Version, "nothing of ana's landed")
	assert.Equal(t, "bo", v.Owner)

	// a deleted name: bo creates it again first
	_, err = m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "wren", Delete: true})
	require.NoError(t, err)
	r.before = func() {
		_, err := m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "wren", Content: sheet("Bo's again")})
		require.NoError(t, err)
	}
	_, err = m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "wren", Content: sheet("Ana's")})
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "over a tombstone too: %v", err)
	v = latest("wren")
	assert.Equal(t, 3, v.Version)
	assert.Equal(t, "bo", v.Owner)

	// an owner's write and delete: the gm deletes ana's sheet and bo makes
	// the name again in between
	_, err = m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "ash", Content: sheet("Ana's")})
	require.NoError(t, err)
	retake := func() {
		_, err := m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "ash", Delete: true})
		require.NoError(t, err)
		_, err = m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "ash", Content: sheet("Bo's")})
		require.NoError(t, err)
	}
	r.before = retake
	_, err = m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "ash", Content: sheet("Ana's, again")})
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "the owner's write lands on no one else's: %v", err)
	v = latest("ash")
	assert.Equal(t, 3, v.Version)
	assert.Equal(t, "bo", v.Owner)
	_, err = m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "ash", Content: sheet("Ana's")})
	require.NoError(t, err)
	_, err = m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "ash", Delete: true})
	require.NoError(t, err)
	_, err = m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "ash", Content: sheet("Ana's")})
	require.NoError(t, err)
	r.before = retake
	_, err = m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "ash", Delete: true})
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "nor deletes another's: %v", err)
	v = latest("ash")
	assert.Equal(t, "bo", v.Owner, "bo's sheet stands")
	assert.False(t, v.Deleted)

	// a caller's own if_version is kept
	n := v.Version
	r.before = func() {
		_, err := m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "ash", Patch: json.RawMessage(`{"hp":1}`)})
		require.NoError(t, err)
	}
	_, err = m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "ash", Content: sheet("Bo's, kept"), IfVersion: &n})
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "%v", err)

	// a writer granted artifacts.write writes unconditionally
	r.before = func() {
		_, err := m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "ash", Patch: json.RawMessage(`{"hp":2}`)})
		require.NoError(t, err)
	}
	w, err := m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "ash", Content: sheet("the gm's")})
	require.NoError(t, err, "a write grant's write is not conditional")
	assert.Equal(t, "bo", w.Version.Owner)
	r.before = func() {
		_, err := m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "elm", Content: sheet("Bo's")})
		require.NoError(t, err)
	}
	_, err = m.Write(ctx, at(d, operator, vale), artifacts.Write{Kind: "sheet", Name: "elm", Content: sheet("the operator's")})
	require.NoError(t, err, "nor an operator's")
}

// A caller who sees an instance only as its owner is shown the versions of
// the instance it owns: those after the last delete before it, never the
// versions of an earlier instance of the name another owned. A get of an
// earlier version is refused the same way. A reader of the kind sees every
// version.
func TestAnOwnerSeesOnlyTheVersionsOfTheInstanceItOwns(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, ownershipDecl)
	ana := participant("ana", "p2", "player", "artifacts.create:sheet")
	bo := participant("bo", "p3", "player", "artifacts.create:sheet")
	reader := participant("cy", "p4", "gm", "artifacts.read:sheet")
	write := func(c artifacts.Caller, w artifacts.Write) {
		t.Helper()
		w.Kind, w.Name = "sheet", "wren"
		_, err := f.m.Write(ctx, at(d, c, vale), w)
		require.NoError(t, err)
	}
	numbers := func(vs []artifacts.Version) []int {
		var out []int
		for _, v := range vs {
			out = append(out, v.Version)
		}
		return out
	}
	write(ana, artifacts.Write{Content: []byte(`{"name":"Ana's"}`)})
	write(ana, artifacts.Write{Patch: json.RawMessage(`{"hp":1}`)})
	write(ana, artifacts.Write{Patch: json.RawMessage(`{"hp":2}`)})
	write(ana, artifacts.Write{Delete: true}) // version 4

	all, err := f.m.Versions(ctx, at(d, ana, vale), "sheet", "wren", "")
	require.NoError(t, err, "its own deleted instance")
	assert.Equal(t, []int{1, 2, 3, 4}, numbers(all))

	write(bo, artifacts.Write{Content: []byte(`{"name":"Bo's"}`)}) // version 5
	write(bo, artifacts.Write{Patch: json.RawMessage(`{"hp":9}`)}) // version 6

	all, err = f.m.Versions(ctx, at(d, bo, vale), "sheet", "wren", "")
	require.NoError(t, err)
	assert.Equal(t, []int{5, 6}, numbers(all), "only the versions of the instance bo owns")
	_, _, err = f.m.Get(ctx, at(d, bo, vale), artifacts.Path{Kind: "sheet", Name: "wren", Version: 1}, "", true)
	assert.True(t, domain.HasCode(err, "not_found"), "nor ana's by number: %v", err)
	_, _, err = f.m.Get(ctx, at(d, bo, vale), artifacts.Path{Kind: "sheet", Name: "wren", Version: 4}, "", false)
	assert.True(t, domain.HasCode(err, "not_found"), "nor ana's tombstone: %v", err)
	_, _, err = f.m.Get(ctx, at(d, bo, vale), artifacts.Path{Kind: "sheet", Name: "wren", Version: 5}, "", true)
	assert.NoError(t, err, "its own by number")

	_, err = f.m.Versions(ctx, at(d, ana, vale), "sheet", "wren", "")
	assert.True(t, domain.HasCode(err, "not_found"), "ana sees nothing of bo's: %v", err)
	_, _, err = f.m.Get(ctx, at(d, ana, vale), artifacts.Path{Kind: "sheet", Name: "wren", Version: 5}, "", true)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	_, _, err = f.m.Get(ctx, at(d, ana, vale), artifacts.Path{Kind: "sheet", Name: "wren"}, "", true)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)

	all, err = f.m.Versions(ctx, at(d, reader, vale), "sheet", "wren", "")
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 3, 4, 5, 6}, numbers(all), "a reader of the kind sees every version")
	all, err = f.m.Versions(ctx, at(d, operator, vale), "sheet", "wren", "")
	require.NoError(t, err)
	assert.Len(t, all, 6, "an operator too")
}
