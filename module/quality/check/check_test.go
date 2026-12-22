package check_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
)

// One check of each shape parses; Parse keeps what it read.
func TestParseReadsEveryShape(t *testing.T) {
	for _, raw := range []string{
		`{"slot":"consumed","kind":"user_msg","from":"client"}`,
		`{"slot":"recorded","call":"lookup_order","args":{"order_id":"A-1"}}`,
		`{"slot":"recorded","text":"/refund(ed)?/"}`,
		`{"slot":"sent","kind":"reply","to":"role:customer","match":"apolog"}`,
		`{"slot":"state","path":"$.order.lines[0]","equals":{"sku":"x"}}`,
		`{"slot":"state","path":"$.escalated","equals":null}`,
		`{"slot":"state","hash":"baseline"}`,
		`{"slot":"meter","counter":"cost_micros","max":5000,"actor":"/front:front:","name":"cheap","not":true}`,
	} {
		c, err := check.Parse(json.RawMessage(raw))
		require.NoError(t, err, raw)
		back, err := json.Marshal(c)
		require.NoError(t, err)
		assert.JSONEq(t, raw, string(back), "a check reads back as written")
	}
	c, err := check.Parse(json.RawMessage(`{"slot":"state","path":"$.escalated","equals":null}`))
	require.NoError(t, err)
	assert.Equal(t, "null", string(c.Equals), "equals null is a value, not absent")
}

// A check that is none of the shapes is req.invalid.check with a detail
// per field a form can splat.
func TestParseRefusesWithFieldDetails(t *testing.T) {
	cases := []struct {
		raw, field, code string
	}{
		{`[]`, "", "format"},
		{`{}`, "slot", "required"},
		{`{"slot":"vibes"}`, "slot", "enum"},
		{`{"slot":"consumed","colour":"red","kind":"x"}`, "colour", "unknown"},
		{`{"slot":"consumed"}`, "kind", "required"},
		{`{"slot":"consumed","kind":"x","call":"y"}`, "call", "not_allowed"},
		{`{"slot":"recorded"}`, "call", "required"},
		{`{"slot":"recorded","call":"a","text":"b"}`, "text", "exclusive"},
		{`{"slot":"recorded","text":"b","args":{}}`, "args", "not_allowed"},
		{`{"slot":"recorded","call":"a","args":[1]}`, "args", "format"},
		{`{"slot":"recorded","text":"/(/"}`, "text", "format"},
		{`{"slot":"sent"}`, "kind", "required"},
		{`{"slot":"sent","match":"/[/"}`, "match", "format"},
		{`{"slot":"state"}`, "path", "required"},
		{`{"slot":"state","path":"$.a"}`, "equals", "required"},
		{`{"slot":"state","path":"a.b","equals":1}`, "path", "format"},
		{`{"slot":"state","path":"$.a[x]","equals":1}`, "path", "format"},
		{`{"slot":"state","hash":"mine"}`, "hash", "enum"},
		{`{"slot":"state","hash":"baseline","path":"$.a","equals":1}`, "hash", "exclusive"},
		{`{"slot":"meter","max":3}`, "counter", "required"},
		{`{"slot":"meter","counter":"Cost!","max":3}`, "counter", "format"},
		{`{"slot":"meter","counter":"steps"}`, "max", "required"},
		{`{"slot":"meter","counter":"steps","max":-1}`, "max", "range.min"},
	}
	for _, tc := range cases {
		_, err := check.Parse(json.RawMessage(tc.raw))
		require.Error(t, err, tc.raw)
		assert.True(t, domain.HasCode(err, check.CodeInvalid), "%s: %v", tc.raw, err)
		var found bool
		for _, d := range domain.As(err).Details {
			found = found || (d.Field == tc.field && d.Code == tc.code)
		}
		assert.True(t, found, "%s: want %s/%s in %+v", tc.raw, tc.field, tc.code, domain.As(err).Details)
	}
	_, err := check.ParseList(json.RawMessage(`[{"slot":"sent","kind":"reply"},{"slot":"meter"}]`))
	require.Error(t, err)
	assert.Equal(t, "checks[1].counter", domain.As(err).Details[0].Field)
	list, err := check.ParseList(json.RawMessage(`[{"slot":"sent","kind":"reply"}]`))
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

// side is a hand-built reading: front (the entry root) with a child,
// helper, and a second root, back that never stepped past the point.
func side(state string, steps ...domain.CanonicalStep) check.Side {
	return check.Side{
		Entry: "/front:front:",
		Actors: []check.Actor{
			{ID: "f", Place: "/front:front:", Name: "front", Definition: "front", State: json.RawMessage(state)},
			{ID: "h", Place: "/front:front:/helper:helper:", Name: "helper", Definition: "helper", Parent: "f", State: json.RawMessage(`{}`)},
			{ID: "b", Place: "/back:back:", Name: "back", Definition: "back", State: json.RawMessage(`{"x":1}`)},
		},
		Steps: steps,
	}
}

func frontSteps() []domain.CanonicalStep {
	return []domain.CanonicalStep{
		{AgentID: "f", Pos: 10,
			Consumed: []domain.ConsumedMessage{{Kind: "user_msg", Payload: `{"text":"where is A-1"}`, Value: map[string]any{"text": "where is A-1"}}},
			Recorded: []domain.RecordedItem{{Kind: domain.RecordedCall, Name: "lookup_order", Body: `{"order_id":"A-1","verbose":true}`,
				Value: map[string]any{"order_id": "A-1", "verbose": true, "opts": map[string]any{"depth": float64(2)}}}},
			Sent:  []domain.SentEntry{{Entry: "message", Kind: "peer_msg", To: "h", Payload: `{"ask":"stock"}`, Value: map[string]any{"ask": "stock"}}},
			Meter: domain.Meter{domain.CounterSteps: 1, domain.CounterModelCalls: 1, domain.CounterTokensIn: 100, domain.CounterTokensOut: 20, domain.CounterCostMicros: 300}},
		{AgentID: "h", Pos: 11,
			Consumed: []domain.ConsumedMessage{{Kind: "peer_msg", From: "f", Payload: `{"ask":"stock"}`}},
			Meter:    domain.Meter{domain.CounterSteps: 1, domain.CounterCostMicros: 50}},
		{AgentID: "f", Pos: 12,
			Consumed: []domain.ConsumedMessage{{Kind: "peer_msg", From: "h", Payload: `{"stock":3}`}},
			Recorded: []domain.RecordedItem{{Kind: domain.RecordedReply, Body: `"We apologise: refunded <id1>"`, Text: "We apologise: refunded <id1>"}},
			Sent: []domain.SentEntry{{Entry: "outbox", Kind: "reply", For: domain.ForRole("customer"), Payload: `{"text":"We apologise: refunded <id1>"}`,
				Value: map[string]any{"text": "We apologise: refunded <id1>"}}},
			State: "h2",
			Meter: domain.Meter{domain.CounterSteps: 1, domain.CounterModelCalls: 1, domain.CounterToolCalls: 1, domain.CounterCostMicros: 400}},
	}
}

func parse(t *testing.T, raw string) check.Check {
	t.Helper()
	c, err := check.Parse(json.RawMessage(raw))
	require.NoError(t, err, raw)
	return c
}

// Every slot's check against a hand-built side: pass, fail or na, with the
// step it was judged on (the scoped actor's n-th step past the point, its
// position), and not inverting pass and fail but never na.
func TestEvaluateJudgesEverySlot(t *testing.T) {
	replay := side(`{"escalated":true,"order":{"lines":[{"sku":"x","n":2}]}}`, frontSteps()...)
	base := side(`{"order":{"lines":[{"n":2,"sku":"x"}]},"escalated":true}`)
	other := side(`{"escalated":false}`)
	cases := []struct {
		name, raw string
		baseline  *check.Side
		status    check.Status
		step      int
		pos       int64
	}{
		{"consumed from the client", `{"slot":"consumed","kind":"user_msg","from":"client"}`, nil, check.Pass, 1, 10},
		{"consumed from a place", `{"slot":"consumed","kind":"peer_msg","from":"/front:front:/helper:helper:"}`, nil, check.Pass, 2, 12},
		{"consumed from a name", `{"slot":"consumed","from":"helper"}`, nil, check.Pass, 2, 12},
		{"consumed nothing such", `{"slot":"consumed","kind":"wake"}`, nil, check.Fail, 2, 12},
		{"consumed by the child", `{"slot":"consumed","kind":"peer_msg","from":"front","actor":"helper"}`, nil, check.Pass, 1, 11},
		{"recorded a call with a subset", `{"slot":"recorded","call":"lookup_order","args":{"order_id":"A-1","opts":{}}}`, nil, check.Pass, 1, 10},
		{"recorded a call, other args", `{"slot":"recorded","call":"lookup_order","args":{"order_id":"B-2"}}`, nil, check.Fail, 2, 12},
		{"recorded no such call", `{"slot":"recorded","call":"refund"}`, nil, check.Fail, 2, 12},
		{"not recorded a call", `{"slot":"recorded","call":"refund","not":true}`, nil, check.Pass, 2, 12},
		{"recorded a text, substring", `{"slot":"recorded","text":"apologise"}`, nil, check.Pass, 2, 12},
		{"recorded a text, regex", `{"slot":"recorded","text":"/refund(ed)? <id\\d+>$/"}`, nil, check.Pass, 2, 12},
		{"recorded a text, regex miss", `{"slot":"recorded","text":"/^refund/"}`, nil, check.Fail, 2, 12},
		{"sent a reply to the customers", `{"slot":"sent","kind":"reply","to":"customer","match":"apolog"}`, nil, check.Pass, 2, 12},
		{"sent to the role, spelled out", `{"slot":"sent","to":"role:customer"}`, nil, check.Pass, 2, 12},
		{"sent to everyone: no", `{"slot":"sent","kind":"reply","to":"all"}`, nil, check.Fail, 2, 12},
		{"sent a message to the child", `{"slot":"sent","kind":"peer_msg","to":"helper","match":"/st.ck/"}`, nil, check.Pass, 1, 10},
		{"not sent an apology", `{"slot":"sent","match":"apolog","not":true}`, nil, check.Fail, 2, 12},
		{"state path holds", `{"slot":"state","path":"$.order.lines[0].sku","equals":"x"}`, nil, check.Pass, 2, 12},
		{"state path object, key order aside", `{"slot":"state","path":"$.order.lines[0]","equals":{"n":2,"sku":"x"}}`, nil, check.Pass, 2, 12},
		{"state path differs", `{"slot":"state","path":"$.escalated","equals":false}`, nil, check.Fail, 2, 12},
		{"state path absent", `{"slot":"state","path":"$.order.lines[3]","equals":null}`, nil, check.Fail, 2, 12},
		{"state of an actor that never stepped", `{"slot":"state","path":"$.x","equals":1,"actor":"back"}`, nil, check.NA, 0, 0},
		{"not on an na stays na", `{"slot":"state","path":"$.x","equals":1,"actor":"back","not":true}`, nil, check.NA, 0, 0},
		{"no such actor", `{"slot":"sent","kind":"reply","actor":"/nobody:x:"}`, nil, check.NA, 0, 0},
		{"state hash, no baseline", `{"slot":"state","hash":"baseline"}`, nil, check.NA, 0, 0},
		{"state hash equal", `{"slot":"state","hash":"baseline"}`, &base, check.Pass, 2, 12},
		{"state hash unequal", `{"slot":"state","hash":"baseline"}`, &other, check.Fail, 2, 12},
		{"meter cost of the subtree under a cap", `{"slot":"meter","counter":"cost_micros","max":750}`, nil, check.Pass, 0, 0},
		{"meter cost over a cap", `{"slot":"meter","counter":"cost_micros","max":749}`, nil, check.Fail, 0, 0},
		{"meter calls", `{"slot":"meter","counter":"calls","max":3}`, nil, check.Pass, 0, 0},
		{"meter tokens", `{"slot":"meter","counter":"tokens","max":119}`, nil, check.Fail, 0, 0},
		{"meter steps of the child", `{"slot":"meter","counter":"steps","max":1,"actor":"helper"}`, nil, check.Pass, 0, 0},
		{"meter of an actor that never stepped", `{"slot":"meter","counter":"steps","max":1,"actor":"back"}`, nil, check.NA, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := check.Evaluate([]check.Check{parse(t, tc.raw)}, replay, tc.baseline)
			require.Len(t, v, 1)
			assert.Equal(t, tc.status, v[0].Status, v[0].Reason)
			assert.Equal(t, tc.step, v[0].Step, "the step judged on")
			assert.Equal(t, tc.pos, v[0].Pos)
			assert.NotEmpty(t, v[0].Reason)
			assert.NotEmpty(t, v[0].Name)
			assert.Equal(t, parse(t, tc.raw).Slot, v[0].Slot)
		})
	}
}

// A verdict carries the check's name, else a label of its own; the
// summary counts them and is OK with no fail.
func TestVerdictNamesAndSummary(t *testing.T) {
	replay := side(`{}`, frontSteps()...)
	v := check.Evaluate([]check.Check{
		parse(t, `{"slot":"sent","kind":"reply","name":"replied"}`),
		parse(t, `{"slot":"recorded","call":"refund","not":true}`),
		parse(t, `{"slot":"state","hash":"baseline"}`),
	}, replay, nil)
	require.Len(t, v, 3)
	assert.Equal(t, "replied", v[0].Name)
	assert.Equal(t, "not recorded refund", v[1].Name)
	s := check.Summarize(v)
	assert.Equal(t, check.Summary{Pass: 2, NA: 1}, s)
	assert.True(t, s.OK())
	v = check.Evaluate([]check.Check{parse(t, `{"slot":"sent","kind":"say"}`)}, replay, nil)
	assert.False(t, check.Summarize(v).OK())
	assert.True(t, check.Summarize(nil).OK())
}

// A verdict says what its check expected and what it saw, apart from its
// name and reason: the cell shows the two side by side.
func TestVerdictCarriesExpectedAndSeen(t *testing.T) {
	replay := side(`{"escalated":true,"order":{"lines":[{"sku":"x","n":2}]}}`, frontSteps()...)
	base := side(`{"escalated":false}`)
	cases := []struct {
		name, raw      string
		baseline       *check.Side
		expected, seen string
	}{
		{"consumed", `{"slot":"consumed","kind":"user_msg","from":"client"}`, nil,
			"consumed user_msg from client", "user_msg from client"},
		{"consumed, nothing such", `{"slot":"consumed","kind":"wake"}`, nil,
			"consumed wake", "peer_msg from /front:front:/helper:helper:"},
		{"recorded call", `{"slot":"recorded","call":"lookup_order","args":{"order_id":"A-1"}}`, nil,
			`recorded call lookup_order {"order_id":"A-1"}`, `call lookup_order {"order_id":"A-1","verbose":true}`},
		{"recorded text", `{"slot":"recorded","text":"apologise"}`, nil,
			"recorded text apologise", `reply "We apologise: refunded <id1>"`},
		{"sent", `{"slot":"sent","kind":"reply","to":"customer"}`, nil,
			"sent reply to customer", "outbox reply for role:customer"},
		{"sent, not", `{"slot":"sent","match":"apolog","not":true}`, nil,
			"not sent matching apolog", "outbox reply for role:customer"},
		{"sent once", `{"slot":"sent","kind":"reply","once":true}`, nil,
			"sent reply once", "1 sent, none twice"},
		{"state path differs", `{"slot":"state","path":"$.escalated","equals":false}`, nil,
			"$.escalated = false", "true"},
		{"state path absent", `{"slot":"state","path":"$.nope","equals":1}`, nil,
			"$.nope = 1", "absent"},
		{"state hash", `{"slot":"state","hash":"baseline"}`, &base,
			"the baseline's state hash " + short(domain.StateHash(base.Actors[0].State)), "state hash " + short(domain.StateHash(replay.Actors[0].State))},
		{"meter", `{"slot":"meter","counter":"cost_micros","max":749}`, nil,
			"cost_micros <= 749", "750"},
		{"recovered, never faulted", `{"slot":"recovered"}`, nil,
			"recovered", "never faulted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := check.Evaluate([]check.Check{parse(t, tc.raw)}, replay, tc.baseline)
			require.Len(t, v, 1)
			assert.Equal(t, tc.expected, v[0].Expected)
			assert.Equal(t, tc.seen, v[0].Seen)
			assert.NotEmpty(t, v[0].Name, "name and reason stay")
			assert.NotEmpty(t, v[0].Reason)
		})
	}
	// the wire names
	v := check.Evaluate([]check.Check{parse(t, `{"slot":"meter","counter":"steps","max":9}`)}, replay, nil)
	b, err := json.Marshal(v[0])
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(b, &wire))
	assert.Equal(t, "steps <= 9", wire["expected"])
	assert.Equal(t, "3", wire["seen"])
	// a check that could not be judged expects, and saw nothing
	v = check.Evaluate([]check.Check{parse(t, `{"slot":"state","path":"$.x","equals":1,"actor":"back"}`)}, replay, nil)
	assert.Equal(t, check.NA, v[0].Status)
	assert.Equal(t, "$.x = 1 of back", v[0].Expected)
	assert.Empty(t, v[0].Seen)
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}
