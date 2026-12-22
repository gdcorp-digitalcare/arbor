package arbor_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The node's trace link (--trace-url-template): an http(s) URL holding
// {trace_id}, else refused; empty names none.
func TestConfigTraceURL(t *testing.T) {
	for tpl, ok := range map[string]bool{
		"":                                      true,
		"https://traces.example.com/{trace_id}": true,
		"http://localhost:16686/trace/{trace_id}?x=1": true,
		"https://traces.example.com/":                 false,
		"ftp://traces.example.com/{trace_id}":         false,
		"/trace/{trace_id}":                           false,
	} {
		got, err := arbor.Config{TraceURLTemplate: tpl}.TraceURL()
		if ok {
			require.NoError(t, err, tpl)
			assert.Equal(t, tpl, got)
		} else {
			assert.True(t, domain.HasCode(err, "req.invalid"), "%q: %v", tpl, err)
		}
	}
}

// A node with a trace link serves it on view/diagnostics as exporter, and
// each traced turn's trace_url with its id in place.
func TestTheDiagnosticsViewCarriesTheExporter(t *testing.T) {
	s := inboxNode(t, arbortest.WithConfig(func(c *arbor.Config) { c.TraceURLTemplate = "https://traces.example.com/trace/{trace_id}" }))
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)
	code, v := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/diagnostics", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var ex usecase.DiagExporter
	require.NoError(t, json.Unmarshal(v["exporter"], &ex))
	assert.Equal(t, "https://traces.example.com/trace/{trace_id}", ex.TraceURL)
	var turns []usecase.DiagTurn
	require.NoError(t, json.Unmarshal(v["turns"], &turns))
	require.NotEmpty(t, turns)
	for _, turn := range turns {
		if turn.TraceID != "" {
			assert.True(t, strings.HasSuffix(turn.TraceURL, "/trace/"+turn.TraceID), turn.TraceURL)
		}
	}
}

// The actor page lists the memory notes the actor sees, through the
// memory module's visibility rule: the narrators' secret on the table's
// page, read by an operator.
func TestTheActorPageListsTheNotesTheActorSees(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "remember") {
			return scripted.Text("noted")
		}
		return scripted.Reply{Calls: []scripted.Call{{Name: "remember", Args: map[string]any{"key": "secrets", "text": "the duke is a vampire"}}}}
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(secretsAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience(domain.AudienceEmployee)}, "player": {domain.AdmitAudience("player")}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	n.Say(sid, "table", "we enter the hall", ops)
	n.WaitAtRest(sid)

	code, v := getView(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/topology/actors/table", ops.Token)
	require.Equal(t, http.StatusOK, code)
	var mem usecase.ActorMemory
	require.NoError(t, json.Unmarshal(v["memory"], &mem))
	require.Len(t, mem.Notes, 1)
	assert.Equal(t, "secrets", mem.Notes[0].Key)
	assert.Equal(t, "the duke is a vampire", mem.Notes[0].Text)
	assert.Equal(t, "session/narrator", mem.Notes[0].Scope)
}
