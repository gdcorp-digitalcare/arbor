package remote_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/module/coding/remote"
)

// Every operation of the translation's table declares, here, whether a call of it can change the workspace: a
// call that does is recorded before it is sent and never sent again to a host that replaced the one it went to
// (module/coding: remote_calls.go). An operation the table gains and this test does not name fails it, so
// no operation is changing or read-only by default.
func TestEveryOperationDeclaresWhetherItChanges(t *testing.T) {
	declared := map[string]bool{
		"read": false, "write": true, "edit": true, "patch": true, "list": false, "outline": false, "glob": false, "grep": false,
		"shell":   true,  // a command, a background process started included
		"process": false, // by action, below
		"status":  false, "diff": false, "log": false, "commit": true, "push": true,
		"checkout": true, // git_reset on the host
		"browser":  false,
	}
	// how the workspace module's daemon (the version the node links: toolset/change.go, commands.go,
	// git.go, gated.go) answers a repeat of a changing call's id
	dedupe := map[string]string{
		"write": remote.DedupeReceipt, "edit": remote.DedupeReceipt, "patch": remote.DedupeReceipt,
		"shell":  remote.DedupeProcess,
		"commit": remote.DedupeMemory, "push": remote.DedupeIdempotent,
		"checkout": remote.DedupeMemory,
	}
	effects := map[string]string{"write": remote.EffectsHost, "edit": remote.EffectsHost, "patch": remote.EffectsHost, "shell": remote.EffectsOutside,
		"commit": remote.EffectsHost, "push": remote.EffectsHost, "checkout": remote.EffectsHost}
	for op, d := range remote.Decisions() {
		want, ok := declared[op]
		if !assert.True(t, ok, "operation %q is in the table and not declared changing or read-only here", op) {
			continue
		}
		assert.Equal(t, want, d.Changes, "operation %q", op)
		if want {
			assert.Equal(t, dedupe[op], d.Dedupe, "operation %q: how the daemon answers a repeat of its call id is declared", op)
			assert.Equal(t, effects[op], d.Effects, "operation %q: where its effects land is declared (a command may have effects outside the host)", op)
		} else {
			assert.Empty(t, d.Dedupe, "operation %q reads, and has no repeat to answer", op)
			assert.Empty(t, d.Effects, "operation %q reads, and has no effects to place", op)
		}
	}
	for op := range declared {
		_, ok := remote.Decisions()[op]
		assert.True(t, ok, "operation %q is declared here and is not in the table", op)
	}
	actions := map[string]bool{"list": false, "output": false, "kill": true, "wait": false, "watch": false}
	for a, d := range remote.ProcessDecisions() {
		want, ok := actions[a]
		if !assert.True(t, ok, "process action %q is in the table and not declared here", a) {
			continue
		}
		assert.Equal(t, want, d.Changes, "process action %q", a)
		if want {
			assert.Equal(t, remote.DedupeMemory, d.Dedupe, "process action %q", a)
			assert.Equal(t, remote.EffectsHost, d.Effects, "process action %q", a)
		}
		args, _ := json.Marshal(map[string]string{"action": a})
		assert.Equal(t, want && d.Refused == "", remote.ChangesCall("process", args), "a call of process %q", a)
	}
	for a := range actions {
		_, ok := remote.ProcessDecisions()[a]
		assert.True(t, ok, "process action %q is declared here and is not in the table", a)
	}
	assert.False(t, remote.ChangesCall("browser", nil), "a refused operation is never sent, so never recorded")
	assert.True(t, remote.ChangesCall("checkout", json.RawMessage(`{"ref":"main"}`)), "a checkout is a changing call of the host")
	assert.True(t, remote.ChangesCall("shell", json.RawMessage(`{"command":"true"}`)))
	assert.True(t, remote.EffectsOutsideHost("shell", json.RawMessage(`{"command":"true"}`)), "a command may have done something outside the host")
	for _, op := range []string{"write", "edit", "patch", "commit", "push"} {
		assert.False(t, remote.EffectsOutsideHost(op, json.RawMessage(`{}`)), op)
	}
	assert.False(t, remote.EffectsOutsideHost("process", json.RawMessage(`{"action":"kill"}`)))
}

// What the node does with a repeat of a changing call it has no answer for: the calls the daemon answers from disk are sent again
// within a window, a push (idempotent) whenever, the rest are refused.
func TestWhatBecomesOfARepeatOfAChangingCall(t *testing.T) {
	for op, want := range map[string]remote.Repeat{"write": remote.RepeatSendWithin, "edit": remote.RepeatSendWithin, "patch": remote.RepeatSendWithin,
		"shell": remote.RepeatSendWithin, "push": remote.RepeatSend, "commit": remote.RepeatRefuse, "read": remote.RepeatRefuse} {
		assert.Equal(t, want, remote.RepeatOf(op, json.RawMessage(`{}`)), op)
	}
	assert.Equal(t, remote.RepeatRefuse, remote.RepeatOf("process", json.RawMessage(`{"action":"kill"}`)))
}
