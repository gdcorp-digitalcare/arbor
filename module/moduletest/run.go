package moduletest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Spec is what Run needs to know of a module beyond its interface.
type Spec struct {
	// Declaration is a declaration the module accepts (nil: null).
	Declaration json.RawMessage
	// Write is a method that changes state, with its args; Read a method
	// that reads it back. Both empty: the idempotency check is skipped (a
	// module with no writes).
	Write, Read string
	WriteArgs   json.RawMessage
	ReadArgs    json.RawMessage
	// OtherWriteArgs are the args of a second write by the same method
	// that leaves a DIFFERENT state than WriteArgs: under a new call id it
	// must change what Read returns. Nil: that check is skipped.
	OtherWriteArgs json.RawMessage
	// IdenticalIsNoop says the module stores nothing for a write that
	// would leave the state as it is (the artifacts and memory modules):
	// WriteArgs again under a new call id must then change nothing; false,
	// it must change the state (a counter's add).
	IdenticalIsNoop bool
	// Modules is the actor's definition's configuration by host module
	// (module.ActorScope.Modules) every capability is made with: what a
	// module that reads the actor's own configuration needs to write
	// (`.artifacts([...])`). Nil: none.
	Modules map[string]json.RawMessage
	// Now and Advance read and move the clock the module stamps its writes
	// with, for the check that a fork sees only what existed at its
	// position. Required with Write and Read.
	Now     func() time.Time
	Advance func(time.Duration)
	// OwnerRoutes are the routes ("GET /items") the module's own rule
	// (module.Route.Admit) opens to a signed-in participant granted
	// nothing of it, by design: the artifacts module's read routes, since
	// an owner reads its own whatever its role is granted. For them the
	// harness checks that the route's action alone refuses such a
	// participant and its Admit is what lets it in; an anonymous caller is
	// still refused. Nil: every route is closed to it.
	OwnerRoutes []string
}

// Run is the checks every module's tests call (docs/2026-10-04-design-resource.md §1):
//
//   - it registers (a well-formed name, actions under its name, routes that
//     check an action it adds) and its declaration is accepted;
//   - its section of the configuration (Settings), when it has one, composes
//     beside the kernel's: every field tagged, every path described;
//   - every lifecycle call succeeds when repeated (idempotent), on a session
//     it never saw and on one it did;
//   - a fork sees only what existed at its position (asOf): one forked as
//     of before a write reads what a session that never wrote reads, one
//     forked as of the write reads it, and a write after it is not seen;
//   - a lifecycle call made twice after a crash (made, then made again
//     later, as the kernel does when a node died before acknowledging it)
//     changes nothing: a fork made again keeps what the fork wrote since,
//     and a close or a delete made again after the delete brings nothing
//     back;
//   - its export of a session is JSON, the same when asked again, its
//     empty form for a session it never saw (the same as for one it
//     deleted), and changed by a write;
//   - a write repeated with the same call id is a no-op; the same write
//     under a new id is a no-op for a module with the no-op rule
//     (IdenticalIsNoop), a change otherwise; a different write under a new
//     id is a change;
//   - every route is closed to a caller no role grants its action (a participant
//     with no grants is refused, an anonymous caller is unauthenticated)
//     and open to an operator, but for the routes the module's own rule
//     opens to a participant granted nothing (Spec.OwnerRoutes: its Admit
//     must be what admits it).
func Run(t *testing.T, m module.Module, spec Spec) {
	t.Helper()
	ctx := context.Background()
	reg, err := module.NewRegistry(m)
	require.NoError(t, err, "the module registers")
	decl := spec.Declaration
	if decl == nil {
		decl = json.RawMessage(`null`)
	}
	accepted, err := reg.Accept(map[string]json.RawMessage{m.Name(): decl})
	require.NoError(t, err, "the module accepts the declaration")
	if face := m.Settings(); face != nil {
		_, err := domain.ComposeSettings(*face)
		require.NoError(t, err, "the module's section of the configuration composes: every field tagged, every path described")
	}
	d := accepted[m.Name()]

	a := module.SessionRef{ID: "mt-a", App: "moduletest", Revision: 1}
	b := module.SessionRef{ID: "mt-b", App: "moduletest", Revision: 1}
	cap := m.For(module.ActorScope{Session: a, Actor: "mt-actor", Definition: "mt", Kind: domain.DefinitionActor, Modules: spec.Modules}, d)
	require.NotNil(t, cap, "For gives a capability")

	t.Run("lifecycle is idempotent", func(t *testing.T) {
		unseen := module.SessionRef{ID: "mt-unseen", App: "moduletest"}
		for i := 0; i < 2; i++ {
			require.NoError(t, m.SessionClosed(ctx, unseen), "SessionClosed on a session it never saw (call %d)", i+1)
			require.NoError(t, m.SessionForked(ctx, unseen, module.SessionRef{ID: "mt-unseen-fork", App: "moduletest"}, 3, time.Time{}), "SessionForked (call %d)", i+1)
			require.NoError(t, m.SessionDeleted(ctx, unseen), "SessionDeleted (call %d)", i+1)
		}
		if spec.Write != "" {
			_, err := call(ctx, cap, spec.Write, a, "mt-life", spec.WriteArgs)
			require.NoError(t, err)
		}
		for i := 0; i < 2; i++ {
			require.NoError(t, m.SessionForked(ctx, a, b, 5, time.Time{}), "SessionForked of a session it holds (call %d)", i+1)
			require.NoError(t, m.SessionClosed(ctx, a), "SessionClosed of a session it holds (call %d)", i+1)
		}
		if spec.Read != "" {
			before, err := call(ctx, m.For(module.ActorScope{Session: b, Actor: "mt-actor", Definition: "mt", Modules: spec.Modules}, d), spec.Read, b, "", spec.ReadArgs)
			require.NoError(t, err)
			require.NoError(t, m.SessionForked(ctx, a, b, 5, time.Time{}))
			after, err := call(ctx, m.For(module.ActorScope{Session: b, Actor: "mt-actor", Definition: "mt", Modules: spec.Modules}, d), spec.Read, b, "", spec.ReadArgs)
			require.NoError(t, err)
			assert.JSONEq(t, string(before), string(after), "a repeated fork changes nothing the fork reads")
		}
	})

	if spec.Write != "" && spec.Read != "" {
		t.Run("a fork sees only what existed at its position", func(t *testing.T) {
			require.NotNil(t, spec.Now, "Spec.Now is required with Write and Read")
			require.NotNil(t, spec.Advance, "Spec.Advance is required with Write and Read")
			o := module.SessionRef{ID: "mt-o", App: "moduletest", Revision: 1}
			// read is what a session reads, its own id written as <session>
			// so two sessions' reads compare
			read := func(s module.SessionRef) string {
				t.Helper()
				k := m.For(module.ActorScope{Session: s, Actor: "mt-actor", Definition: "mt", Kind: domain.DefinitionActor, Modules: spec.Modules}, d)
				out, err := call(ctx, k, spec.Read, s, "", spec.ReadArgs)
				require.NoError(t, err)
				return strings.ReplaceAll(string(out), `"`+s.ID+`"`, `"<session>"`)
			}
			write := func(callID string, args json.RawMessage) {
				t.Helper()
				k := m.For(module.ActorScope{Session: o, Actor: "mt-actor", Definition: "mt", Kind: domain.DefinitionActor, Modules: spec.Modules}, d)
				_, err := call(ctx, k, spec.Write, o, callID, args)
				require.NoError(t, err)
			}
			fork := func(id string, asOf time.Time) string {
				t.Helper()
				f := module.SessionRef{ID: id, App: "moduletest", Revision: 1}
				if af, ok := m.(module.ActorForker); ok {
					require.NoError(t, af.SessionForkedAs(ctx, o, f, 9, asOf, map[string]string{"mt-actor": "mt-actor"}))
				} else {
					require.NoError(t, m.SessionForked(ctx, o, f, 9, asOf))
				}
				return read(f)
			}
			never := read(module.SessionRef{ID: "mt-never", App: "moduletest", Revision: 1})
			before := spec.Now()
			spec.Advance(time.Minute)
			write("mt-asof-1", spec.WriteArgs)
			first := read(o)
			written := spec.Now()
			spec.Advance(time.Minute)

			assert.JSONEq(t, never, fork("mt-f1", before), "forked as of before the write: nothing of it")
			assert.JSONEq(t, first, fork("mt-f2", written), "forked as of the write: it")
			later := spec.WriteArgs
			if spec.OtherWriteArgs != nil {
				later = spec.OtherWriteArgs
			}
			write("mt-asof-2", later)
			now := read(o)
			require.NotEqual(t, first, now, "the later write changed the origin")
			assert.NotEqual(t, now, fork("mt-f3", written), "a fork as of the first write does not see the one after")
		})
	}

	// The kernel owes each lifecycle call until the module returns no error
	// (domain.LifecycleCall), so a node that dies after the module made a
	// call and before its acknowledgment makes it again, later: after the
	// fork has written on its own, after the session's rows went.
	t.Run("a lifecycle call made again after a crash changes nothing", func(t *testing.T) {
		o := module.SessionRef{ID: "mt-crash", App: "moduletest", Partition: "mt-part", Revision: 1}
		f := module.SessionRef{ID: "mt-crash-fork", App: "moduletest", Partition: "mt-part", Revision: 1}
		forkCap := m.For(module.ActorScope{Session: f, Actor: "mt-actor", Definition: "mt", Kind: domain.DefinitionActor, Modules: spec.Modules}, d)
		fork := func() {
			t.Helper()
			if af, ok := m.(module.ActorForker); ok {
				require.NoError(t, af.SessionForkedAs(ctx, o, f, 7, time.Time{}, map[string]string{"mt-actor": "mt-actor"}))
				return
			}
			require.NoError(t, m.SessionForked(ctx, o, f, 7, time.Time{}))
		}
		if spec.Write != "" {
			_, err := call(ctx, m.For(module.ActorScope{Session: o, Actor: "mt-actor", Definition: "mt", Kind: domain.DefinitionActor, Modules: spec.Modules}, d), spec.Write, o, "mt-crash-1", spec.WriteArgs)
			require.NoError(t, err)
		}
		fork()
		if spec.Write != "" && spec.Read != "" {
			own := spec.OtherWriteArgs
			if own == nil {
				own = spec.WriteArgs
			}
			_, err := call(ctx, forkCap, spec.Write, f, "mt-crash-own", own)
			require.NoError(t, err)
			before, err := call(ctx, forkCap, spec.Read, f, "", spec.ReadArgs)
			require.NoError(t, err)
			fork()
			after, err := call(ctx, forkCap, spec.Read, f, "", spec.ReadArgs)
			require.NoError(t, err)
			assert.JSONEq(t, string(before), string(after), "the fork made again keeps what the fork wrote since")
		} else {
			fork()
		}

		require.NoError(t, m.SessionClosed(ctx, o))
		empty, err := m.SessionExport(ctx, module.SessionRef{ID: "mt-crash-never", App: "moduletest", Revision: 1})
		require.NoError(t, err)
		require.NoError(t, m.SessionDeleted(ctx, o))
		gone, err := m.SessionExport(ctx, o)
		require.NoError(t, err)
		require.JSONEq(t, string(empty), string(gone))
		// the close's call, and the delete's, made again after the rows went
		require.NoError(t, m.SessionClosed(ctx, o))
		require.NoError(t, m.SessionDeleted(ctx, o))
		again, err := m.SessionExport(ctx, o)
		require.NoError(t, err)
		assert.JSONEq(t, string(empty), string(again), "a call made again after the session's rows went brings nothing back")
	})

	// A module that restores what it exported (module.SessionImporter) gives
	// a session imported from an archive what the archived session read,
	// after the archived session's rows went; made again it changes
	// nothing; an empty export restores nothing.
	if im, ok := m.(module.SessionImporter); ok {
		t.Run("an import restores the export", func(t *testing.T) {
			o := module.SessionRef{ID: "mt-imp-o", App: "moduletest", Revision: 1}
			y := module.SessionRef{ID: "mt-imp-y", App: "moduletest", Revision: 1}
			// the import renames the archived session's actor to a new id,
			// as an import gives every actor a fresh one: what the archived
			// actor read, the renamed actor reads
			renames := map[string]string{"mt-actor": "mt-actor-imported"}
			read := func(s module.SessionRef, actor string) string {
				t.Helper()
				if spec.Read == "" {
					return ""
				}
				k := m.For(module.ActorScope{Session: s, Actor: actor, Definition: "mt", Kind: domain.DefinitionActor, Modules: spec.Modules}, d)
				out, err := call(ctx, k, spec.Read, s, "", spec.ReadArgs)
				require.NoError(t, err)
				// the ids are read as one: the reader's own (an owner), and
				// the archived actor's (a record of who wrote it then, which
				// an import keeps as written)
				got := strings.ReplaceAll(string(out), `"`+s.ID+`"`, `"<session>"`)
				got = strings.ReplaceAll(got, `"`+actor+`"`, `"<actor>"`)
				return strings.ReplaceAll(got, `"mt-actor"`, `"<actor>"`)
			}
			require.NoError(t, im.SessionImported(ctx, y, o, nil, renames), "an empty export")
			require.NoError(t, im.SessionImported(ctx, y, o, json.RawMessage(`null`), renames), "a null export")
			if spec.Write != "" {
				_, err := call(ctx, m.For(module.ActorScope{Session: o, Actor: "mt-actor", Definition: "mt", Kind: domain.DefinitionActor, Modules: spec.Modules}, d), spec.Write, o, "mt-imp-1", spec.WriteArgs)
				require.NoError(t, err)
			}
			held := read(o, "mt-actor")
			stranger := read(o, "mt-stranger") // another actor of the session: what is not the actor's own
			raw, err := m.SessionExport(ctx, o)
			require.NoError(t, err)
			require.NoError(t, m.SessionDeleted(ctx, o), "the archived session's rows go")
			require.NoError(t, im.SessionImported(ctx, y, o, raw, renames))
			if spec.Read != "" {
				assert.JSONEq(t, held, read(y, renames["mt-actor"]), "the renamed actor reads what the archived actor read")
				if stranger != held {
					// what the module holds per actor came back under the new
					// id, never the old one
					assert.JSONEq(t, stranger, read(y, "mt-actor"), "the old id holds nothing of the actor's own")
				}
			}
			first, err := m.SessionExport(ctx, y)
			require.NoError(t, err)
			require.NoError(t, im.SessionImported(ctx, y, o, raw, renames), "made again")
			again, err := m.SessionExport(ctx, y)
			require.NoError(t, err)
			assert.JSONEq(t, string(first), string(again), "an import made again changes nothing")
		})
	}

	t.Run("export", func(t *testing.T) {
		s := module.SessionRef{ID: "mt-export", App: "moduletest", Revision: 1}
		export := func() string {
			t.Helper()
			raw, err := m.SessionExport(ctx, s)
			require.NoError(t, err)
			require.True(t, json.Valid(raw), "the export is JSON: %s", raw)
			return string(raw)
		}
		empty := export()
		assert.Equal(t, empty, export(), "a session it never saw exports the same twice")
		if spec.Write == "" {
			return
		}
		_, err := call(ctx, m.For(module.ActorScope{Session: s, Actor: "mt-actor", Definition: "mt", Kind: domain.DefinitionActor, Modules: spec.Modules}, d), spec.Write, s, "mt-export-1", spec.WriteArgs)
		require.NoError(t, err)
		held := export()
		assert.NotEqual(t, empty, held, "a write shows in the export")
		assert.Equal(t, held, export(), "an export reads, it never writes: the same twice")
		require.NoError(t, m.SessionDeleted(ctx, s))
		assert.Equal(t, empty, export(), "a deleted session exports as one it never saw")
	})

	if spec.Write != "" && spec.Read != "" {
		t.Run("a write repeated with the same call id is a no-op", func(t *testing.T) {
			s := module.SessionRef{ID: "mt-idem", App: "moduletest"}
			k := m.For(module.ActorScope{Session: s, Actor: "mt-actor", Definition: "mt", Modules: spec.Modules}, d)
			_, err := call(ctx, k, spec.Write, s, "call-1", spec.WriteArgs)
			require.NoError(t, err)
			once, err := call(ctx, k, spec.Read, s, "", spec.ReadArgs)
			require.NoError(t, err)
			_, err = call(ctx, k, spec.Write, s, "call-1", spec.WriteArgs)
			require.NoError(t, err)
			again, err := call(ctx, k, spec.Read, s, "", spec.ReadArgs)
			require.NoError(t, err)
			assert.JSONEq(t, string(once), string(again), "the repeat of call-1 changed nothing")
			_, err = call(ctx, k, spec.Write, s, "call-2", spec.WriteArgs)
			require.NoError(t, err)
			next, err := call(ctx, k, spec.Read, s, "", spec.ReadArgs)
			require.NoError(t, err)
			if spec.IdenticalIsNoop {
				assert.JSONEq(t, string(once), string(next), "the same write under a new call id stores nothing (the module's no-op rule)")
			} else {
				assert.NotEqual(t, string(once), string(next), "a new call id writes")
			}
			if spec.OtherWriteArgs == nil {
				return
			}
			_, err = call(ctx, k, spec.Write, s, "call-3", spec.OtherWriteArgs)
			require.NoError(t, err)
			other, err := call(ctx, k, spec.Read, s, "", spec.ReadArgs)
			require.NoError(t, err)
			assert.NotEqual(t, string(next), string(other), "a different write under a new call id changes the state")
		})
	}

	t.Run("a route with no grant is closed", func(t *testing.T) {
		participant := domain.Participant{ID: "p1", Role: "nobody", Subject: "mt-participant"}
		for _, rt := range m.Routes() {
			scope := domain.ModuleScope{App: "moduletest", Partition: "mt-part", Session: a.ID}
			path := samplePath(rt.Path)
			for _, c := range []struct {
				name   string
				caller domain.Caller
				code   string
			}{
				{"an ungranted participant", domain.Caller{Identity: domain.Identity{Subject: "mt-participant", Audience: "player"}, Kind: domain.CallerParticipant, Participant: &participant}, domain.CodeForbidden},
				{"a participant granted another action", domain.Caller{Identity: domain.Identity{Subject: "mt-participant", Audience: "player"}, Kind: domain.CallerParticipant, Participant: &participant, Grants: []string{m.Name() + ".nothing_like_this"}}, domain.CodeForbidden},
				{"anonymous", domain.Caller{Identity: domain.Anonymous(), Kind: domain.CallerOutsider}, domain.CodeUnauthenticated},
			} {
				req := module.Request{Scope: scope, Caller: c.caller, Declared: d}
				if c.caller.Participant != nil && slices.Contains(spec.OwnerRoutes, rt.Method+" "+rt.Path) {
					assert.False(t, c.caller.May(domain.Action(rt.Action)), "%s %s: %s holds the route's action", rt.Method, rt.Path, c.name)
					assert.True(t, rt.Admit != nil && rt.Admit(req), "%s %s: the module's own rule opens it to %s", rt.Method, rt.Path, c.name)
					continue
				}
				w := httptest.NewRecorder()
				r := httptest.NewRequest(rt.Method, "/x"+path, nil)
				reached := false
				guarded := rt
				inner := rt.Handler
				guarded.Handler = func(w http.ResponseWriter, r *http.Request, req module.Request) error {
					reached = true
					return inner(w, r, req)
				}
				err := module.Serve(w, r, guarded, nil, module.Request{Scope: scope, Caller: c.caller, Declared: d})
				require.Error(t, err, "%s %s for %s", rt.Method, rt.Path, c.name)
				assert.True(t, domain.HasCode(err, c.code), "%s %s for %s: %v", rt.Method, rt.Path, c.name, err)
				assert.False(t, reached, "%s %s ran its handler for %s", rt.Method, rt.Path, c.name)
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequest(rt.Method, "/x"+path, nil)
			// an operator holding the route's scopes is never refused; one
			// lacking them always is
			op := domain.Caller{Identity: domain.Identity{Subject: "mt-operator", Audience: "employee",
				Scopes: append([]string{domain.ScopeSessionsReadAll}, rt.Scopes...)}, Kind: domain.CallerOperator}
			err := module.Serve(w, r, rt, nil, module.Request{Scope: scope, Caller: op, Declared: d})
			if err != nil {
				assert.False(t, domain.HasCode(err, "auth"), "%s %s refused an operator: %v", rt.Method, rt.Path, err)
			}
			if len(rt.Scopes) > 0 {
				op.Identity.Scopes = []string{domain.ScopeSessionsReadAll}
				err := module.Serve(httptest.NewRecorder(), httptest.NewRequest(rt.Method, "/x"+path, nil), rt, nil, module.Request{Scope: scope, Caller: op, Declared: d})
				assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%s %s served an operator without its scopes %v: %v", rt.Method, rt.Path, rt.Scopes, err)
			}
		}
	})
}

// call runs a capability's method as the session's actor.
func call(ctx context.Context, k module.Capability, method string, s module.SessionRef, callID string, args json.RawMessage) (json.RawMessage, error) {
	fn, ok := k.Methods()[method]
	if !ok {
		return nil, domain.NotFound("module_method", method)
	}
	if args == nil {
		args = json.RawMessage(`null`)
	}
	return fn(ctx, module.CallInfo{CallID: callID, Session: s, Actor: "mt-actor"}, args)
}

// samplePath fills a route pattern's {name} segments.
func samplePath(p string) string {
	out := []byte{}
	for i := 0; i < len(p); i++ {
		if p[i] == '{' {
			for i < len(p) && p[i] != '}' {
				i++
			}
			out = append(out, 'x')
			continue
		}
		out = append(out, p[i])
	}
	return string(out)
}
