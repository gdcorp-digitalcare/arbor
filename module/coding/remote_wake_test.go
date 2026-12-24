package coding

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
)

// A daemon that holds no workspace says so two ways, and the node reads both: the MCP route's 503 (the details tools/mcp
// reads from its body) and a control route's refusal in the daemon's words.
func TestAnUnplacedDaemonIsRecognisedHoweverItSaysSo(t *testing.T) {
	mcp := domain.New(provision.CodeUnavailable, "the workspace host is not ready (503)").WithRetryable(true).
		WithDetails(domain.Detail{Field: "status", Value: "503"}, domain.Detail{Field: "state", Value: "unplaced"})
	assert.True(t, daemonUnplaced(mcp))
	assert.True(t, callNeverRan(mcp))
	ctl := domain.New("unavailable.workspace_not_ready", "this workspace is not ready: it is unplaced").WithRetryable(true)
	assert.True(t, daemonUnplaced(ctl))
	for name, err := range map[string]error{
		"a daemon placing": domain.New("unavailable.workspace_not_ready", "this workspace is not ready: it is placing"),
		"a 503 placing":    domain.New(provision.CodeUnavailable, "x").WithDetails(domain.Detail{Field: "status", Value: "503"}, domain.Detail{Field: "state", Value: "placing"}),
		"a 502 unplaced":   domain.New(provision.CodeUnavailable, "x").WithDetails(domain.Detail{Field: "status", Value: "502"}, domain.Detail{Field: "state", Value: "unplaced"}),
		"another code":     domain.New("internal.workspace_host", "it is unplaced"),
		"no error":         nil,
		"a plain error":    assert.AnError,
	} {
		assert.False(t, daemonUnplaced(err), name)
	}
}

// What a send of a changing call came to, by what the daemon answered: a refusal before it did anything is a refusal,
// an unplaced daemon is one, an answer with another error is an answer (the call may have run), no answer is none.
func TestWhatASendCameToByWhatTheDaemonAnswered(t *testing.T) {
	unplaced := domain.New(provision.CodeUnavailable, "the workspace host is not ready (503)").WithRetryable(true).
		WithDetails(domain.Detail{Field: "status", Value: "503"}, domain.Detail{Field: "state", Value: "unplaced"})
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"no error":                       {nil, CallAnswered},
		"an unplaced daemon (MCP)":       {unplaced, CallRefused},
		"an unplaced daemon (control)":   {domain.New("unavailable.workspace_not_ready", "this workspace is not ready: it is unplaced"), CallRefused},
		"arguments that do not fit":      {domain.New("req.invalid.params", "x"), CallRefused},
		"the token refused":              {domain.New(control.CodeHostToken, "x"), CallRefused},
		"the front door refused":         {domain.New("auth.forbidden.workspace_host", "x"), CallRefused},
		"a policy's refusal":             {domain.New("auth.forbidden.write", "x"), CallRefused},
		"a command held for approval":    {domain.New("needs.approval", "x"), CallRefused},
		"a push with no credential":      {domain.New("needs.credential", "x"), CallRefused},
		"a command killed for output":    {domain.New("conflict.output_flood", "x"), CallAnswered},
		"a conflict found while working": {domain.New("conflict.git", "x"), CallAnswered},
		"a stale read":                   {domain.New("conflict.stale_read", "x"), CallAnswered},
		"a daemon placing":               {domain.New("unavailable.workspace_not_ready", "it is placing"), ""},
		"a host that did not answer":     {domain.New(provision.CodeUnavailable, "x"), ""},
		"a reply that was cut":           {domain.New("internal.workspace_host", "x"), ""},
		"a done context":                 {context.Canceled, ""},
		"a plain error":                  {assert.AnError, ""},
	} {
		assert.Equal(t, c.want, outcomeOf(c.err), name)
	}
}
