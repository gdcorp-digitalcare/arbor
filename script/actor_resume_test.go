package script_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// countingLedger counts the backward reads made of it: UnfinishedTurn's, and
// the one a resumed turn makes to read back the messages its steps consumed.
type countingLedger struct {
	sliceLedger
	backs int
}

func (l *countingLedger) Back(ctx context.Context, from int64) domain.LedgerIterator {
	l.backs++
	return l.sliceLedger.Back(ctx, from)
}

// recapStep is one step of a "recap" turn, and the ledger rows it leaves: the
// step records a call's result and consumes the message the call was made over.
// message the call was made over.
func recapStep(epoch int64, seq int64, result string) (domain.TurnStep, []domain.ActorEntry) {
	body := []byte(`[{"role":"call","name":"summarize","result":"` + result + `"}]`)
	step := domain.TurnStep{AgentID: "counter-1", Epoch: epoch, Step: 1, Entries: body, Processed: []int64{seq}}
	recap := say(seq, "recap")
	return step, []domain.ActorEntry{
		{Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: seq, Body: recap.Payload, At: t0, Epoch: epoch, Step: 1},
		{Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: body, At: t0, Epoch: epoch, Step: 1},
	}
}

func indexed(es ...[]domain.ActorEntry) []domain.ActorEntry {
	var out []domain.ActorEntry
	for _, group := range es {
		out = append(out, group...)
	}
	for i := range out {
		out[i].Index = int64(i + 1)
	}
	return out
}

// A behavior handed the claim's Resume (Activation.Resume, ResumeGiven)
// replays the recorded calls of the turn it resumes exactly once: a call
// with an outside effect (the model call the actor's ctx.call wraps, counted)
// is made once across a crash and its resume, and once more for the call the
// resume itself made across a second crash, never again for a call its
// ledger holds. The turn is not read from the ledger a second time: the one
// backward read left is the one that gives back the messages the steps consumed.
func TestAResumeHandedByTheClaimReplaysItsRecordedCallsExactlyOnce(t *testing.T) {
	f := newActorFixture(t, nil)
	first, e1 := recapStep(1, 7, "the party crossed the ice")
	var checkpoints []domain.Step
	crash1 := domain.Activation{Agent: f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`), Batch: []domain.Message{say(7, "recap")},
		Checkpoint: func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
			checkpoints = append(checkpoints, s)
			return nil
		}}
	_, err := f.run(t, crash1) // epoch 1: the call is made and recorded; the final step never commits
	require.NoError(t, err)
	require.Equal(t, 1, f.llmCalls())
	require.Len(t, checkpoints, 1)

	// epoch 2: the claim resumes epoch 1's step; the call is replayed, and
	// the second message's call is the only one made
	ledger := &countingLedger{sliceLedger: sliceLedger{entries: indexed(e1)}}
	row := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	row.Epoch = 2
	checkpoints = nil
	crash2 := domain.Activation{Agent: row, Batch: []domain.Message{say(8, "recap")}, Ledger: ledger,
		Resume: []domain.TurnStep{first}, ResumeGiven: true,
		Checkpoint: func(_ context.Context, s domain.Step, _ ...domain.CheckpointOpts) error {
			checkpoints = append(checkpoints, s)
			return nil
		}}
	_, err = f.run(t, crash2) // ... and crashes before its final step
	require.NoError(t, err)
	assert.Equal(t, 2, f.llmCalls(), "epoch 1's call was replayed, epoch 2's own was made once")
	assert.Equal(t, 1, ledger.backs, "only the read of the consumed messages: the turn came from the claim")
	require.Len(t, checkpoints, 1, "the replayed call records nothing again")

	// epoch 3: both epochs' steps resumed, both calls replayed, none made
	second, e2 := recapStep(2, 8, "the party crossed the ice")
	ledger = &countingLedger{sliceLedger: sliceLedger{entries: indexed(e1, e2)}}
	row = f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	row.Epoch = 3
	out, err := f.run(t, domain.Activation{Agent: row, Ledger: ledger, Resume: []domain.TurnStep{first, second}, ResumeGiven: true})
	require.NoError(t, err)
	assert.Equal(t, 2, f.llmCalls(), "no call made again across two crashes")
	assert.Equal(t, 1, ledger.backs)
	assert.JSONEq(t, `{"n":2,"seen":["user_msg","user_msg"]}`, string(out.State), "receive ran over both messages")
	recaps := 0
	for _, s := range sendsOf(out, domain.ToOutside) {
		if s.Type == "recap" {
			recaps++
			assert.JSONEq(t, `{"text":"the party crossed the ice"}`, string(s.Body))
		}
	}
	assert.Equal(t, 2, recaps)
}

// The same turn without a Resume (a caller that is not the runtime) reads it
// from the ledger, and the answer is the same: that read is the one the
// claim's Resume saves.
func TestTheLedgerFallbackResumesTheSameTurnAsTheClaimsResume(t *testing.T) {
	f := newActorFixture(t, nil)
	_, e1 := recapStep(1, 7, "the party crossed the ice")
	row := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	row.Epoch = 2
	ledger := &countingLedger{sliceLedger: sliceLedger{entries: indexed(e1)}}
	out, err := f.run(t, domain.Activation{Agent: row, Ledger: ledger})
	require.NoError(t, err)
	assert.Equal(t, 0, f.llmCalls(), "the recorded call was replayed")
	assert.Equal(t, 2, ledger.backs, "the turn's read, and the consumed messages'")
	assert.JSONEq(t, `{"n":1,"seen":["user_msg"]}`, string(out.State))
}

// A claim with no unfinished turn is not read from the ledger again: the
// runtime's nil Resume says so (ResumeGiven), though the ledger a test hands
// holds an unfinished turn that, read, would be resumed.
func TestAGivenNilResumeIsNotReadFromTheLedgerAgain(t *testing.T) {
	f := newActorFixture(t, nil)
	_, e1 := recapStep(1, 7, "the party crossed the ice")
	row := f.counter(domain.AgentRunning, `{"n":0,"seen":[]}`)
	row.Epoch = 2
	ledger := &countingLedger{sliceLedger: sliceLedger{entries: indexed(e1)}}
	out, err := f.run(t, domain.Activation{Agent: row, Ledger: ledger, Batch: []domain.Message{say(9, "recap")}, ResumeGiven: true})
	require.NoError(t, err)
	assert.Equal(t, 0, ledger.backs, "no read of the ledger")
	assert.Equal(t, 1, f.llmCalls(), "the call is made: there was nothing to replay")
	assert.JSONEq(t, `{"n":1,"seen":["user_msg"]}`, string(out.State))
}
