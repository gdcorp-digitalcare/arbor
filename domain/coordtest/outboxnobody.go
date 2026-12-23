package coordtest

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An outbox row sent with no body (a nil Send.Body) is the same on every
// store (docs/bugs.md, the four places where the stores differ, (c)): no
// body, which a ledger read hands back as none; a body that is the JSON
// literal null is a body, and is read back as null.
var outboxNoBodyScenarios = map[string]func(*testing.T, StepsStore){
	"AnOutboxRowWithNoBodyHasNoBody": testAnOutboxRowWithNoBodyHasNoBody,
}

func testAnOutboxRowWithNoBodyHasNoBody(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`{}`), Status: domain.AgentRunning, Done: true, Send: []domain.Send{
			{To: domain.ToOutside, Type: "nobody"},
			{To: domain.ToOutside, Type: "emptybody", Body: json.RawMessage{}},
			{To: domain.ToOutside, Type: "nullbody", Body: raw(`null`)},
			{To: domain.ToOutside, Type: "plainbody", Body: raw(`{"a":1}`)},
		}}}, T0()))

	rows, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	got := map[string]string{}
	for _, r := range rows {
		if r.Entry == "outbox" {
			var b bytes.Buffer
			if len(r.Payload) > 0 {
				require.NoError(t, json.Compact(&b, r.Payload))
			}
			got[r.Kind] = b.String() // as compact JSON: Postgres's jsonb spaces its text
		}
	}
	assert.Equal(t, map[string]string{"nobody": "", "emptybody": "", "nullbody": "null", "plainbody": `{"a":1}`}, got)
}

// OutboxNoBodyBlobs holds a store to what it keeps for an outbox row sent
// with no body: no ledger blob (blobs counts the store's ledger_blob rows),
// where a body of JSON null and a body of an object each keep theirs. Run
// it on a fresh store: the step's own entries, "[]", are the one blob it
// adds besides.
func OutboxNoBodyBlobs(t *testing.T, s StepsStore, blobs func() int) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	before := blobs()
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`{}`), Status: domain.AgentRunning, Send: []domain.Send{
			{To: domain.ToOutside, Type: "nobody"},
			{To: domain.ToOutside, Type: "emptybody", Body: json.RawMessage{}},
		}}}, T0()))
	assert.Equal(t, before+1, blobs(), "two rows with no body: the step's entries are the only blob")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{}]`), State: raw(`{}`), Done: true, Send: []domain.Send{
			{To: domain.ToOutside, Type: "nullbody", Body: raw(`null`)},
			{To: domain.ToOutside, Type: "plainbody", Body: raw(`{"a":1}`)},
		}}}, T0()))
	assert.Equal(t, before+4, blobs(), "a null body and an object body each keep a blob, beside the step's entries")
}

// emptyBodyReads is what a read of a ledger's rows says of the rows the
// scenario sends: an outbox row's payload by kind, and the payload of the
// message an actor sent with no body, each as compact JSON.
func emptyBodyReads(t *testing.T, rows []domain.LedgerEntry) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, r := range rows {
		if (r.Entry == "outbox" && (r.Kind == "nobody" || r.Kind == "nullbody")) || (r.Entry == "message" && r.Kind == string(domain.KindPeerMsg)) {
			var b bytes.Buffer
			if len(r.Payload) > 0 {
				require.NoError(t, json.Compact(&b, r.Payload))
			}
			got[r.Entry+":"+r.Kind] = b.String()
		}
	}
	return got
}

// An outbox row with no body, and a message an actor sent with none, read
// the same on every store, in the session and in what is copied from it: its
// ledger (none for the outbox row, null for the body of JSON null and for
// the actor's message, which the domain makes null), the archive's entries
// and outside rows, a fork's ledger and an import's. Postgres's page reads
// the payload the row names; a row whose blob is gone (a purged one) can not
// be made through the store's calls, so the reads above are what the case
// pins.

func testAnEmptyBodyReadsTheSameThroughArchiveForkAndImport(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := bootAgent(t, s, kin(t, s, f, one, T0().Add(time.Second)), T0().Add(time.Second))
	at := T0().Add(2 * time.Second)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), State: raw(`{}`), Done: true, Send: []domain.Send{
			{To: domain.ToOutside, Type: "nobody"},
			{To: domain.ToOutside, Type: "nullbody", Body: raw(`null`)},
			{To: domain.Address(child.ID), Type: string(domain.KindPeerMsg)},
		}}}, at))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	want := map[string]string{"outbox:nobody": "", "outbox:nullbody": "null", "message:peer_msg": "null"}

	ledger := func(session string) map[string]string {
		rows, err := s.LedgerSince(ctx, session, 0, 0)
		require.NoError(t, err)
		return emptyBodyReads(t, rows)
	}
	assert.Equal(t, want, ledger(s1ID), "the session's ledger")

	arch := archiveFrom(t, s, s1ID)
	assert.Equal(t, want, emptyBodyReads(t, arch.Entries), "the archive's entries")
	outside := map[string]string{}
	for _, o := range arch.Outside {
		if o.Kind == "nobody" || o.Kind == "nullbody" {
			var b bytes.Buffer
			if len(o.Payload) > 0 {
				require.NoError(t, json.Compact(&b, o.Payload))
			}
			outside[o.Kind] = b.String()
		}
	}
	assert.Equal(t, map[string]string{"nobody": "", "nullbody": "null"}, outside, "the archive's outside rows")

	f1 := beside(s1ID, id("fork"))
	ids := map[string]string{one.ID: prefixed(one.ID, "fk1-"), f.two.ID: prefixed(f.two.ID, "fk1-"), child.ID: prefixed(child.ID, "fk1-")}
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids,
		BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, want, ledger(f1), "a fork's ledger")

	cmd := importCmd(arch)
	_, err = s.ImportSession(ctx, cmd, T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, want, ledger(cmd.NewID), "an import's ledger")
}
