package runtime

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Failure mode: the commit of a step that withdraws a timer fails (Step.Withdraw,
// FailCommitWhen). The timer is still pending: the crash marker in the
// step's place withdraws nothing. The resumed turn's step withdraws it, and
// nothing comes due at its time.
func TestAFailedWithdrawalLeavesTheTimerPendingUntilTheResumeCommitsIt(t *testing.T) {
	for _, placing := range stores {
		t.Run(placing, func(t *testing.T) { failedWithdrawal(t, placing) })
	}
}

func failedWithdrawal(t *testing.T, placing string) {
	h := newHarnessOn(t, placing, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	ctx := context.Background()
	due := h.clock.Now().Add(time.Hour)
	const wid = "care.timer-1"
	withdraw := domain.Step{Recorded: json.RawMessage(`[]`), Withdraw: []string{wid}, Done: true}
	h.beh.script(f.root.ID,
		domain.Step{Recorded: json.RawMessage(`[]`), Done: true,
			Send: []domain.Send{{To: domain.Address(f.root.ID), Type: string(domain.KindWake), Body: json.RawMessage(`{"kind":"call_timeout"}`), At: due, ID: wid}}},
		withdraw, withdraw)

	h.post(f, "set it", h.clock.Now())
	recv(t, h.beh.started, "the turn that sets the timer")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "it").Outcome)
	pending := func() []domain.Message { // the timer, if it is still in the inbox
		ms, err := h.coord.PeekDue(ctx, f.root.ID, due)
		require.NoError(t, err)
		var out []domain.Message
		for _, m := range ms {
			if m.ID == wid {
				out = append(out, m)
			}
		}
		return out
	}
	require.Len(t, pending(), 1, "the timer is set")

	h.coord.FailCommitWhen(func(c domain.StepCommit) bool { return c.AgentID == f.root.ID && slices.Contains(c.Out.Withdraw, wid) }, errInjected)
	// The crash releases the lease before the test hears of the turn's end,
	// so the node may claim the resume at once: its step is held until the
	// test has read the inbox, or on a loaded machine the resume commits the
	// withdrawal first (flakes.md, 2026-12-13).
	resume := make(chan struct{})
	var stepsSeen int
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, _ domain.Activation, _ int) error {
			b.mu.Lock()
			stepsSeen++
			held := stepsSeen > 1
			b.mu.Unlock()
			if held {
				select {
				case <-resume:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		}
	})
	h.clock.Advance(time.Second)
	h.post(f, "the answer", h.clock.Now())
	first := recv(t, h.beh.started, "the turn whose withdrawal fails")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "it").Outcome)
	require.Len(t, pending(), 1, "a failed commit withdraws nothing: the timer is still pending")
	close(resume)
	committed := h.steps(f.root.ID, first.Agent.Epoch)
	require.NotEmpty(t, committed)
	assert.Equal(t, domain.TurnEndCrash, h.crashOf(committed[len(committed)-1]).Reason)

	h.clock.Advance(time.Second)
	h.node.Kick()
	recv(t, h.beh.started, "the resuming turn")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the resumed turn").Outcome)
	assert.Empty(t, pending(), "the resumed step withdrew it")
	l, err := h.coord.LedgerSince(ctx, f.session.ID, 0, 0)
	require.NoError(t, err)
	var withdrawn int
	for _, e := range l {
		if e.Entry == domain.EntryWithdrawn {
			withdrawn++
		}
	}
	assert.Equal(t, 1, withdrawn, "withdrawn once")

	ms, err := h.coord.PeekDue(ctx, f.root.ID, due.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, ms, "nothing comes due at the timer's time: the answer consumed, the timer withdrawn")
}
