package postgres

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// nanos is an instant with every nanosecond digit set.
var nanos = time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)

// fillTimes sets every time.Time and *time.Time reachable from v (a pointer)
// through structs, pointers and slices to nanos, so a field added to a type
// a JSON row is built from is covered without a line of this test.
func fillTimes(v reflect.Value, depth int) {
	if depth > 6 {
		return
	}
	switch v.Kind() {
	case reflect.Ptr:
		if v.IsNil() {
			if v.Type().Elem().Kind() != reflect.Struct {
				return
			}
			v.Set(reflect.New(v.Type().Elem()))
		}
		fillTimes(v.Elem(), depth+1)
	case reflect.Slice:
		if v.Len() == 0 && v.Type().Elem().Kind() == reflect.Struct {
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		}
		for i := 0; i < v.Len(); i++ {
			fillTimes(v.Index(i), depth+1)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			v.Set(reflect.ValueOf(nanos))
			return
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				fillTimes(v.Field(i), depth+1)
			}
		}
	}
}

// atTheMicrosecond fails when doc carries an instant below the microsecond,
// and when it carries none at all (a test that finds nothing proves nothing).
func atTheMicrosecond(t *testing.T, what, doc string) {
	t.Helper()
	assert.NotContains(t, doc, ".123456789", "%s: an instant reaches Postgres at the nanosecond", what)
	assert.Contains(t, doc, ".123456", "%s: the instants are there, at the microsecond", what)
}

// TestEveryTimeInTheJSONIsAtTheMicrosecond: every time that goes to a
// procedure inside a JSON row is cut to the microsecond, as pgx cuts a
// parameter, so the two meet at one resolution (docs/read-write.md, "An
// instant at the microsecond"). Each type a row is built from is filled in
// every time field; the sends and the import's rows too.
func TestEveryTimeInTheJSONIsAtTheMicrosecond(t *testing.T) {
	var ses domain.Session
	fillTimes(reflect.ValueOf(&ses).Elem(), 0)
	atTheMicrosecond(t, "session", mustJSON(toSessionJSON(ses)))
	var ag domain.Agent
	fillTimes(reflect.ValueOf(&ag).Elem(), 0)
	atTheMicrosecond(t, "agent", mustJSON(toAgentJSON(ag)))
	var m domain.Message
	fillTimes(reflect.ValueOf(&m).Elem(), 0)
	atTheMicrosecond(t, "message", mustJSON(toMessageJSON(m)))

	var rec domain.SessionArchive
	fillTimes(reflect.ValueOf(&rec).Elem(), 0)
	atTheMicrosecond(t, "archive record", mustJSON(archiveRecord(rec)))

	var ps []domain.Participant
	fillTimes(reflect.ValueOf(&ps).Elem(), 0)
	require.Len(t, ps, 1)
	atTheMicrosecond(t, "participants", mustJSON(usecs(ps)))
	assert.Equal(t, nanos, ps[0].JoinedAt, "the caller's participants are not touched")

	sp := domain.SpawnSend(domain.Agent{ID: "c", DefinitionURN: "a:b:1", Status: domain.AgentInitializing, State: json.RawMessage(`{}`),
		MaxLifetimeAt: nanos, CreatedAt: nanos, LeaseExpiresAt: &nanos, LastTurnAt: &nanos, ClosedAt: &nanos},
		domain.Message{ID: "boot", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: nanos})
	_, args, err := commitCall(domain.StepCommit{AgentID: "p", Epoch: 1, Step: 1, Node: "n", Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true,
		Send: []domain.Send{sp, {To: "x", Type: string(domain.KindPeerMsg), Body: json.RawMessage(`{}`), At: nanos}}}}, nanos)
	require.NoError(t, err)
	atTheMicrosecond(t, "a commit's sends", args[11].(string))

	var plan domain.ForkPlan
	fillTimes(reflect.ValueOf(&plan).Elem(), 0)
	plan.Bindings = nil // bindings hold no time, and an empty one is refused
	rows, err := importRows(plan, nil)
	require.NoError(t, err)
	for what, doc := range map[string]string{"session": rows.session, "agents": rows.agents, "messages": rows.messages,
		"steps": rows.steps, "outbox": rows.outbox, "events": rows.events} {
		atTheMicrosecond(t, "import "+what, doc)
	}
	assert.False(t, strings.Contains(rows.calls, ".123456789"))
}
