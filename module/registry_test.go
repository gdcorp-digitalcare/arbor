package module_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/moduletest"
)

// A session's reference carries its kind, live when the session names none.
func TestRefOfCarriesTheKind(t *testing.T) {
	s := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Partition: "p", Revision: 2}, Kind: domain.SessionReplay}
	assert.Equal(t, module.SessionRef{ID: "s1", App: "care", Partition: "p", Revision: 2, Kind: domain.SessionReplay}, module.RefOf(s))
	assert.Equal(t, domain.SessionLive, module.RefOf(domain.Session{ID: "s2"}).Kind)
}

// named is a counter under another name, to register two of a kind.
type named struct {
	*moduletest.Counter
	name string
}

func (n named) Name() string { return n.name }

func TestRegistryRefusesTwoModulesOfOneName(t *testing.T) {
	_, err := module.NewRegistry(moduletest.NewCounter(), moduletest.NewCounter())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, err.(*domain.Error).Details[0].Message, `"counter"`)
}

// "ledger" is the kernel's grant namespace (ledger.read): no module takes it.
func TestRegistryRefusesTheKernelsGrantNamespace(t *testing.T) {
	_, err := module.NewRegistry(named{moduletest.NewCounter(), "ledger"})
	require.Error(t, err)
	assert.Equal(t, "reserved", err.(*domain.Error).Details[0].Code)
}

func TestRegistryRefusesActionsOutsideTheModuleName(t *testing.T) {
	// the counter's actions are counter.*; under the name "tally" they are not its own
	_, err := module.NewRegistry(named{moduletest.NewCounter(), "tally"})
	require.Error(t, err)
	assert.Equal(t, "format.action", err.(*domain.Error).Details[0].Code)
}

func TestAcceptChecksEveryDeclaration(t *testing.T) {
	reg, err := module.NewRegistry(moduletest.NewCounter())
	require.NoError(t, err)

	got, err := reg.Accept(map[string]json.RawMessage{"counter": json.RawMessage(`{"start":4}`)})
	require.NoError(t, err)
	assert.JSONEq(t, `{"start":4}`, string(got["counter"]))

	got, err = reg.Accept(map[string]json.RawMessage{"counter": nil})
	require.NoError(t, err)
	assert.JSONEq(t, `{"start":0}`, string(got["counter"]), "no declaration is null, which the module pins as it likes")

	_, err = reg.Accept(map[string]json.RawMessage{"memory": json.RawMessage(`{}`), "counter": json.RawMessage(`{"start":-1}`)})
	require.Error(t, err)
	d := err.(*domain.Error).Details
	require.Len(t, d, 2)
	assert.Equal(t, "uses.counter.start", d[0].Field, "the module's own detail, placed under uses.<module>")
	assert.Equal(t, "uses.memory", d[1].Field)
	assert.Equal(t, "unknown_module", d[1].Code)
}

func TestMatchAndServe(t *testing.T) {
	c := moduletest.NewCounter()
	rt, vals, ok := module.Match(c, http.MethodGet, "/items")
	require.True(t, ok)
	assert.Equal(t, moduletest.CounterRead, rt.Action)
	assert.Empty(t, vals)
	_, _, ok = module.Match(c, http.MethodDelete, "/items")
	assert.False(t, ok)
	assert.Equal(t, []string{http.MethodGet}, module.MethodsAt(c, "/items"))

	// a granted participant reaches the handler; the wildcard grants every action of the module
	participant := domain.Participant{ID: "p1", Role: "player", Subject: "alice"}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/items", nil)
	err := module.Serve(w, r, rt, vals, module.Request{Scope: domain.ModuleScope{App: "a"},
		Caller: domain.Caller{Identity: domain.Identity{Subject: "alice"}, Kind: domain.CallerParticipant, Participant: &participant, Grants: []string{"counter.*"}}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"items":[]}`, w.Body.String())

	// a capability's methods write idempotently on the call id
	k := c.For(module.ActorScope{Session: module.SessionRef{ID: "s1", App: "a"}}, json.RawMessage(`{"start":0}`))
	for range 2 {
		_, err := k.Methods()["add"](context.Background(), module.CallInfo{CallID: "c1"}, json.RawMessage(`{"by":2}`))
		require.NoError(t, err)
	}
	v, _ := c.Value("s1")
	assert.Equal(t, int64(2), v)
}

// knob is a section a test module declares.
type knob struct {
	Level int    `json:"level,omitempty" arbor:"scope=env|actor"`
	Name  string `json:"name,omitempty" arbor:""`
}

// configured is a counter with a section of the configuration.
type configured struct {
	*moduletest.Counter
	name string
}

func (c configured) Name() string             { return c.name }
func (c configured) Actions() []module.Action { return nil }
func (c configured) Routes() []module.Route   { return nil }

func (c configured) Settings() *module.Settings {
	return &module.Settings{Section: c.name, Zero: &knob{}, Docs: map[string]module.Doc{
		c.name: {Description: "the knob"}, c.name + ".level": {Description: "how far"}, c.name + ".name": {Description: "what it is called"},
	}}
}

// The registry collects the modules' sections by the modules' names, leaving
// out a module with none; a module reads its own resolved for an actor: the
// actor's override of a key tagged actor over the configuration's, never of
// one that is not.
func TestRegistryCollectsTheSettingsFacesAndSettingsOfResolves(t *testing.T) {
	reg, err := module.NewRegistry(configured{moduletest.NewCounter(), "zknob"}, moduletest.NewCounter(), configured{moduletest.NewCounter(), "aknob"})
	require.NoError(t, err)
	faces := reg.Settings()
	require.Len(t, faces, 2)
	assert.Equal(t, "aknob", faces[0].Section)
	assert.Equal(t, "zknob", faces[1].Section)

	face := configured{moduletest.NewCounter(), "aknob"}.Settings()
	cfg := &domain.AppSettings{Sections: map[string]json.RawMessage{"aknob": json.RawMessage(`{"level":1,"name":"app"}`)},
		Actors: map[string]domain.ActorTuning{"front": {Sections: map[string]json.RawMessage{"aknob": json.RawMessage(`{"level":7,"name":"actor"}`)}}}}
	got, err := module.SettingsOf[knob](cfg, face, "", nil)
	require.NoError(t, err)
	assert.Equal(t, knob{Level: 1, Name: "app"}, got)
	got, err = module.SettingsOf[knob](cfg, face, "front", nil)
	require.NoError(t, err)
	assert.Equal(t, knob{Level: 7, Name: "app"}, got, "name is not tagged actor: the actor's value is never read")
	got, err = module.SettingsOf[knob](&domain.AppSettings{}, face, "front", nil)
	require.NoError(t, err)
	assert.Equal(t, knob{}, got)
}
