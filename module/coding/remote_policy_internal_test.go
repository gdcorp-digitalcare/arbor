package coding

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/module/coding/control"
)

// A host is opened only when its daemon says the owner's policy is in force:
// counts of what was added by the spec, at least one where entries were sent
// and never more than were sent; a daemon that says nothing is not opened
// while paths are hidden or protected (Arbor protects two names always).
func TestAHostThatDoesNotHoldThePolicySentIsNotOpened(t *testing.T) {
	sent := control.SetupSpec{DenyRead: []string{"secrets/**", "*.pem", "*.pem", "logs/"}, Protect: protectedList()}
	// the daemon reads logs/ as logs, and counts the entries of the spec it took: three here
	held := &control.Policy{DenyRead: control.Count{Spec: 3}, Protect: control.Count{Spec: len(protectedList())}}
	assert.Empty(t, policyUnfit(sent, held))
	assert.NotEmpty(t, policyUnfit(sent, nil), "a daemon that does not say")
	assert.Contains(t, policyUnfit(sent, &control.Policy{DenyRead: control.Count{Spec: 0}, Protect: held.Protect}), "deny_read")
	assert.Contains(t, policyUnfit(sent, &control.Policy{DenyRead: control.Count{Spec: 2}, Protect: held.Protect}), "deny_read", "fewer than were sent")
	assert.Contains(t, policyUnfit(sent, &control.Policy{DenyRead: held.DenyRead, Protect: control.Count{Spec: 1}}), "protect", "fewer protected names")
	assert.Contains(t, policyUnfit(sent, &control.Policy{DenyRead: control.Count{Spec: 4}, Protect: held.Protect}), "deny_read", "more than were sent")
	assert.Empty(t, policyUnfit(control.SetupSpec{}, &control.Policy{}), "none sent, none held")
}

// What is sent is in the daemon's own form, so its count is exactly the length of what was sent: composed, no trailing
// slash, a leading one dropped where another slash anchors the pattern, sorted, each once.
func TestThePolicyIsSentInTheFormTheDaemonTakesIt(t *testing.T) {
	assert.Equal(t, []string{"a/b", "logs", "x"}, policyList([]string{"x", "/a/b/", "logs/", "logs", "x"}, true))
	assert.Equal(t, []string{"/x"}, policyList([]string{"/x"}, true), "a leading slash anchors a pattern with no other slash")
	assert.Equal(t, []string{"caf\u00e9"}, policyList([]string{"cafe\u0301", "caf\u00e9"}, true), "composed")
	assert.Equal(t, []string{".arbor", "arbor.yaml"}, protectedList())
}
