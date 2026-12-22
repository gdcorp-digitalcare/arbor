//go:build load

package load_test

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/telemetry"
)

// The memory trace store keeps the newest 10,000 spans for the whole node
// (docs/bugs.md, the P3 gap of 2026-11-23): this measures what a turn of
// three app shapes writes into it (spans, by name; log records), and the
// bytes a span and a record are held in, from which the bugs row computes
// what a retention by time or per session would hold. It asserts nothing
// but that it ran: it is a measure.
//
//	go test -tags load -run TestMeasureTraceMemory ./tests/load/ -v
const traceShapesApp = `import { agent, bundle } from '@arbor/sdk';

const reporter = agent('reporter', { instructions: 'REPORTER: you report one line.' });
const chat = agent('chat', { instructions: 'CHAT: one line.' }).wake({ debounce: '0ms', debounceInitial: '0ms', debounceAfterTurns: 0, mergeMidTurn: true, maxSteps: 25 });
const tools = agent('tools', { instructions: 'TOOLS: look it up.' })
  .wake({ debounce: '0ms', debounceInitial: '0ms', debounceAfterTurns: 0, mergeMidTurn: true, maxSteps: 25 })
  .tool({ name: 'lookup', description: 'Looks an order up.', params: { type: 'object' }, handler: () => ({ status: 'shipped' }) });
const boss = agent('boss', { instructions: 'BOSS: delegate.' })
  .wake({ debounce: '0ms', debounceInitial: '0ms', debounceAfterTurns: 0, mergeMidTurn: true, maxSteps: 25 })
  .subagents(reporter);

export default bundle({ app: 'trace-shapes', roots: [chat, tools, boss], session: { exposed: [chat, tools, boss] } });
`

func traceShapesResponder(req model.Request) scripted.Reply {
	if strings.HasPrefix(req.Instructions, "REPORTER") {
		return scripted.Text("report: done")
	}
	switch {
	case strings.HasPrefix(req.Instructions, "TOOLS"):
		if scripted.CalledSinceUser(req, "lookup") {
			return scripted.Text("It is " + scripted.LastOutput(req))
		}
		return scripted.Calls(scripted.Call{Name: "lookup", Args: map[string]any{}})
	case strings.HasPrefix(req.Instructions, "BOSS"):
		if scripted.CalledSinceUser(req, "join") {
			return scripted.Text("joined")
		}
		n := 0
		for _, it := range req.Items {
			if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
				n++
			}
		}
		kid := fmt.Sprintf("kid%d", n)
		return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "reporter", "name": kid, "task": "go"}},
			scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{kid}, "timeout_seconds": 600}})
	}
	return scripted.Text("noted: " + scripted.LastUserText(req))
}

// estimateSpan is the bytes of a Span as the store holds it, from its
// struct: the struct itself, its strings' bytes and its map (an entry's key
// and value headers and bytes, the map's per-entry slot overhead and
// header). The measured figure beside it is the heap.
func estimateSpan(s telemetry.Span) int {
	n := 152 + len(s.TraceID) + len(s.SpanID) + len(s.ParentID) + len(s.Name) + len(s.Status) + len(s.StatusMessage)
	return n + estimateAttrs(s.Attributes)
}

func estimateAttrs(m map[attribute.Key]string) int {
	n := 48 // the map's header
	for k, v := range m {
		n += 32 + 8 + len(k) + len(v) // two string headers, a slot's tophash and growth slack, the bytes
	}
	return n
}

func estimateLog(l telemetry.Log) int {
	return 160 + len(l.TraceID) + len(l.SpanID) + len(l.Severity) + len(l.Body) + estimateAttrs(l.Attributes)
}

func cloneAttrs(m map[attribute.Key]string) map[attribute.Key]string {
	out := make(map[attribute.Key]string, len(m))
	for k, v := range m {
		out[attribute.Key(strings.Clone(string(k)))] = strings.Clone(v)
	}
	return out
}

func heapNow() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func TestMeasureTraceMemory(t *testing.T) {
	const turns = 20
	shapes := []struct{ name, root string }{
		{"chat (one model call)", "chat"},
		{"tool calls (one tool call, two model calls)", "tools"},
		{"subagent (spawn, join, child turn)", "boss"},
	}
	var table strings.Builder
	table.WriteString("| shape | spans/turn | logs/turn | est. B/span | heap B/span | est. B/log | heap B/log | turns in 10,000 spans |\n|---|---|---|---|---|---|---|---|\n")
	for _, sh := range shapes {
		ctx := context.Background()
		tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "measure", InMemory: true, StoreMax: 5_000_000})
		require.NoError(t, err)
		n := arbortest.New(t, arbortest.WithResponder(traceShapesResponder), arbortest.WithArborOptions(arbor.WithTelemetry(tel)))
		app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(traceShapesApp)}})
		n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}})
		st := tel.Store()
		ses := n.Open(app, nil)
		sid := ses.Session.ID
		var afterFirst, logsFirst int
		for i := 1; i <= turns; i++ {
			n.Say(sid, sh.root, loadTurns[i%len(loadTurns)], arbortest.ServiceCaller)
			n.WaitQuiet(sid)
			require.NoError(t, tel.ForceFlush(ctx))
			if i == 1 {
				afterFirst, logsFirst = len(st.Spans(telemetry.Query{})), len(st.Logs(telemetry.Query{}))
			}
		}
		spans, logs := st.Spans(telemetry.Query{}), st.Logs(telemetry.Query{})
		perTurn := float64(len(spans)-afterFirst) / float64(turns-1)
		logsPerTurn := float64(len(logs)-logsFirst) / float64(turns-1)
		// the first turn's extra (open, the app's first build) is left out of
		// the steady figure and reported beside it
		byName := map[string]int{}
		var estSpan, estLog int
		for _, sp := range spans {
			byName[sp.Name]++
			estSpan += estimateSpan(sp)
		}
		for _, l := range logs {
			estLog += estimateLog(l)
		}
		// the heap a deep copy holds, with its own strings and maps (an upper
		// bound: the store shares strings its spans have in common)
		base := heapNow()
		cs := make([]telemetry.Span, len(spans))
		for i, sp := range spans {
			sp.TraceID, sp.SpanID, sp.ParentID, sp.Name = strings.Clone(sp.TraceID), strings.Clone(sp.SpanID), strings.Clone(sp.ParentID), strings.Clone(sp.Name)
			sp.Attributes = cloneAttrs(sp.Attributes)
			cs[i] = sp
		}
		spanHeap := heapNow() - base
		base = heapNow()
		cl := make([]telemetry.Log, len(logs))
		for i, l := range logs {
			l.TraceID, l.SpanID, l.Body = strings.Clone(l.TraceID), strings.Clone(l.SpanID), strings.Clone(l.Body)
			l.Attributes = cloneAttrs(l.Attributes)
			cl[i] = l
		}
		logHeap := heapNow() - base
		runtime.KeepAlive(cs)
		runtime.KeepAlive(cl)
		fmt.Fprintf(&table, "| %s | %.1f | %.1f | %d | %d | %d | %d | %.0f |\n", sh.name, perTurn, logsPerTurn,
			estSpan/len(spans), spanHeap/uint64(len(spans)), estLog/max(len(logs), 1), logHeap/uint64(max(len(logs), 1)), 10000/perTurn)
		type kv struct {
			k string
			v int
		}
		var groups []kv
		for k, v := range byName {
			groups = append(groups, kv{k, v})
		}
		sort.Slice(groups, func(i, j int) bool { return groups[i].v > groups[j].v })
		var g strings.Builder
		for i, e := range groups {
			if i == 12 {
				break
			}
			fmt.Fprintf(&g, "  %-30s %5d  %4.1f%%  %.2f a turn\n", e.k, e.v, 100*float64(e.v)/float64(len(spans)), float64(e.v)/turns)
		}
		t.Logf("MEASURE trace-memory %s: %d spans and %d logs in %d turns (first turn: %d spans, %d logs); spans by group:\n%s", sh.name, len(spans), len(logs), turns, afterFirst, logsFirst, g.String())
		require.NotZero(t, len(spans))
	}
	t.Logf("MEASURE trace-memory (memory stores, scripted model, %d turns of one session a shape):\n%s", turns, table.String())
}

// TestMeasureTraceMemoryReadBack is the soak's complaint as a measure: 50
// sessions of the tool-call shape share one node and its trace store, 20
// turns each, interleaved; what each reads back from the store at the end,
// by `arbor.turn` spans (one a turn), under the node's cap before the
// per-session retention (10,000 spans for the whole node: StoreMax 10000,
// which still holds a session to its own cap) and at the defaults.
//
//	go test -tags load -run TestMeasureTraceMemoryReadBack ./tests/load/ -v
func TestMeasureTraceMemoryReadBack(t *testing.T) {
	const sessions, turns = 50, 20
	for _, c := range []struct {
		name string
		max  int
	}{{"the old node-wide cap of 10,000 spans", 10_000}, {"the defaults", 0}} {
		ctx := context.Background()
		tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "measure", InMemory: true, StoreMax: c.max})
		require.NoError(t, err)
		n := arbortest.New(t, arbortest.WithResponder(traceShapesResponder), arbortest.WithArborOptions(arbor.WithTelemetry(tel)))
		app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(traceShapesApp)}})
		n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}})
		ids := make([]string, sessions)
		for i := range ids {
			ids[i] = n.Open(app, nil).Session.ID
		}
		for turn := 1; turn <= turns; turn++ {
			for _, sid := range ids {
				n.Say(sid, "tools", loadTurns[turn%len(loadTurns)], arbortest.ServiceCaller)
				n.WaitQuiet(sid)
			}
		}
		require.NoError(t, tel.ForceFlush(ctx))
		whole, least, most := 0, turns, 0
		for _, sid := range ids {
			spans, err := tel.Store().TraceSpans(ctx, telemetry.TraceQuery{SessionID: sid})
			require.NoError(t, err)
			got := 0
			for _, sp := range spans {
				if sp.Name == "arbor.turn" {
					got++
				}
			}
			if got >= turns {
				whole++
			}
			least, most = min(least, got), max(most, got)
		}
		held, logs := tel.Store().Held()
		t.Logf("MEASURE trace-memory read-back, %s: %d sessions x %d turns; sessions that read back all %d turns: %d; fewest turns read back by a session: %d, most: %d; the store holds %d spans and %d records",
			c.name, sessions, turns, turns, whole, least, most, held, logs)
	}
}
