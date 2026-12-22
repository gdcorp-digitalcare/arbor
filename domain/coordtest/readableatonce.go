package coordtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A message inserted is readable at its seq at once (docs/tasks.md K-2). The
// door reads an answer back through LedgerSince(seq-1, 1) the moment the
// insert returns (usecase.PostMessage's storedAnswer), which leans on two
// things the contract says here in its own words: a message's seq is its
// position on the session's ledger, and the arrival row is visible before any
// claim or step.
var readableAtOnceScenarios = map[string]func(*testing.T, InboxStore){
	"AnInsertedMessageIsReadableAtItsSeqAtOnce": testAnInsertedMessageIsReadableAtItsSeqAtOnce,
}

func testAnInsertedMessageIsReadableAtItsSeqAtOnce(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	// no claim, no step: the creation's boots are the only rows before them

	var msgs []domain.Message
	var seqs []int64
	insert := func(to domain.Agent, text string) {
		m := userMsg(f, to, text, T0())
		m.ID = id("m-" + text)
		seq, _, err := s.InsertMessage(ctx, m, T0())
		require.NoError(t, err)
		msgs, seqs = append(msgs, m), append(seqs, seq)
		// at once: the very next read, before anything else is done
		rows, err := s.LedgerSince(ctx, s1ID, seq-1, 1)
		require.NoError(t, err)
		require.Len(t, rows, 1, "the row at the seq is readable the moment the insert returns")
		assert.Equal(t, "message", rows[0].Entry)
		assert.Equal(t, seq, rows[0].Seq, "a message's seq is its ledger position")
		assert.Equal(t, seq, rows[0].Pos)
		assert.Equal(t, string(domain.KindUserMsg), rows[0].Kind)
		assert.Equal(t, to.ID, rows[0].ToAgent)
		assert.JSONEq(t, string(m.Payload), string(rows[0].Payload))
	}
	insert(f.one, "first")
	insert(f.one, "second to the same actor")
	insert(f.two, "third to another actor")

	require.Less(t, seqs[0], seqs[1])
	require.Less(t, seqs[1], seqs[2])
	// each seq still names its own message once all three are in
	for i, seq := range seqs {
		rows, err := s.LedgerSince(ctx, s1ID, seq-1, 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, seq, rows[0].Seq, "message %d", i)
		assert.Equal(t, msgs[i].ToAgent, rows[0].ToAgent, "message %d", i)
		assert.JSONEq(t, string(msgs[i].Payload), string(rows[0].Payload), "message %d", i)
	}
}
