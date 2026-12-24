package remote_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
)

const token = "ghs_SECRETTOKEN123"

func credential() *remote.Credential {
	return remote.NewCredential("https://git.example.org/o/r.git", token, time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC))
}

func TestACredentialPrintsMarshalsAndLogsWithoutItsToken(t *testing.T) {
	c := credential()
	for _, got := range []string{fmt.Sprint(c), fmt.Sprint(*c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", *c), fmt.Sprintf("%s", c), fmt.Sprintf("%q", *c)} {
		assert.NotContains(t, got, token)
		assert.Contains(t, got, "[redacted]")
	}
	j, err := json.Marshal(c)
	require.NoError(t, err)
	assert.NotContains(t, string(j), token)
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("push", "credential", c, "value", *c)
	assert.NotContains(t, buf.String(), token)
	assert.Contains(t, buf.String(), "git.example.org")
}

// The credential is sent to git_push and to no other tool, whatever the
// operation was asked with; it is in no argument of any call.
func TestTheCredentialRidesOnlyInTheMetaOfAPush(t *testing.T) {
	cases := []struct {
		op      string
		args    any
		fixture []string
	}{
		{"read", map[string]any{"path": "a"}, []string{"read_ok"}},
		{"write", map[string]any{"path": "a", "content": "x"}, []string{"write_created"}},
		{"edit", map[string]any{"path": "a", "old_string": "x", "new_string": "y"}, []string{"edit_ok"}},
		{"shell", map[string]any{"command": "ls"}, []string{"shell_exited"}},
		{"process", map[string]any{"action": "list"}, []string{"process_list_empty"}},
		{"status", nil, []string{"status_clean"}},
		{"commit", map[string]any{"message": "m"}, []string{"commit_ok"}},
		{"diff", nil, []string{"diff_empty"}},
		{"push", nil, []string{"push_ok"}},
	}
	for _, c := range cases {
		d := script(t, c.fixture...)
		_, err := doWith(t, d, remote.Request{Call: engine.Call{ID: "c1"}, Op: c.op, Args: asJSON(c.args), Credential: credential()})
		require.NoError(t, err, c.op)
		for _, call := range d.Calls {
			assert.NotContains(t, string(call.Args), token, c.op)
			_, has := call.Meta[remote.MetaCredential]
			assert.Equal(t, call.Tool == "git_push", has, c.op+" "+call.Tool)
			for k, v := range call.Meta {
				if k != remote.MetaCredential {
					assert.NotContains(t, string(v), token, c.op)
				}
			}
		}
	}
}

// A host at fault that repeats the token in its refusal is not believed to
// have kept it out: the error holds none of it.
func TestTheTokenIsScrubbedFromAHostsRefusal(t *testing.T) {
	_, err := doWith(t, script(t, "token_in_reason"), remote.Request{Call: engine.Call{ID: "c"}, Op: "push", Credential: credential()})
	e := requireCode(t, err, "needs.credential", false)
	all := e.Reason
	for _, d := range e.Details {
		all += d.Field + d.Message + d.Value
	}
	assert.NotContains(t, all, token)
	assert.Contains(t, all, "[redacted]")
	assert.NotContains(t, fmt.Sprintf("%v %+v", err, e), token)
}

func TestARefusalThatCameAsTextAloneIsRead(t *testing.T) {
	_, err := do(t, script(t, "refusal_text_only"), "read", map[string]any{"path": "nope.go"})
	e := requireCode(t, err, "not_found.file", false)
	assert.Equal(t, "nope.go does not exist. Now: the root holds src. Next: call list.", e.Reason)
	assert.Equal(t, "call list", detail(e, "next"))
}

func TestARefusalWithACodeNoHostHasIsAFault(t *testing.T) {
	_, err := do(t, script(t, "unwellformed_code"), "read", map[string]any{"path": "a"})
	requireCode(t, err, remote.CodeHostFault, false)
}

// A call that changes something carries the actor's call id, so a call sent
// again after a lost reply is answered from the host's memory; a call that
// only reads carries none, and a call with no id carries none.
func TestTheActorsCallIdRidesOnTheCallsThatChange(t *testing.T) {
	cases := map[string]struct {
		op      string
		args    any
		fixture string
		id      bool
	}{
		"write":  {"write", map[string]any{"path": "a", "content": "x"}, "write_created", true},
		"edit":   {"edit", map[string]any{"path": "a", "old_string": "x", "new_string": "y"}, "edit_ok", true},
		"patch":  {"patch", map[string]any{"patch": "p"}, "patch_ok", true},
		"shell":  {"shell", map[string]any{"command": "ls"}, "shell_exited", true},
		"kill":   {"process", map[string]any{"action": "kill", "id": "p1"}, "kill_ok", true},
		"commit": {"commit", map[string]any{"message": "m"}, "commit_ok", true},
		"push":   {"push", nil, "push_ok", true},
		"read":   {"read", map[string]any{"path": "a"}, "read_ok", false},
		"grep":   {"grep", map[string]any{"pattern": "a"}, "grep_count", false},
		"list":   {"process", map[string]any{"action": "list"}, "process_list_empty", false},
	}
	for name, c := range cases {
		d := script(t, c.fixture)
		_, err := do(t, d, c.op, c.args)
		require.NoError(t, err, name)
		if c.id {
			assert.JSONEq(t, `"call-1"`, string(d.Calls[0].Meta[remote.MetaCall]), name)
		} else {
			assert.NotContains(t, d.Calls[0].Meta, remote.MetaCall, name)
		}
	}
}

// A call that changes something and has no call id is not sent: a repeat of
// it could not be told. An id past the daemon's 128 characters is sent as a
// hash of it that is the same each time.
func TestAChangingCallWithoutAnIdIsNotSentAndALongIdIsHashed(t *testing.T) {
	for _, req := range []remote.Request{
		{Op: "write", Args: asJSON(map[string]any{"path": "a", "content": "x"})},
		{Op: "shell", Args: asJSON(map[string]any{"command": "ls"})},
		{Op: "push"},
		{Op: "process", Args: asJSON(map[string]any{"action": "kill", "id": "p1"})},
	} {
		d := script(t)
		_, err := doWith(t, d, req)
		requireCode(t, err, remote.CodeNoCallID, false)
		assert.Empty(t, d.Calls, req.Op, "nothing is sent")
	}
	// a read needs none
	_, err := doWith(t, script(t, "read_ok"), remote.Request{Op: "read", Args: asJSON(map[string]any{"path": "a"})})
	require.NoError(t, err)

	long := strings.Repeat("x", 300)
	var ids []string
	for i := 0; i < 2; i++ {
		d := script(t, "write_created")
		_, err = doWith(t, d, remote.Request{Call: engine.Call{ID: long}, Op: "write", Args: asJSON(map[string]any{"path": "a", "content": "x"})})
		require.NoError(t, err)
		var id string
		require.NoError(t, json.Unmarshal(d.Calls[0].Meta[remote.MetaCall], &id))
		ids = append(ids, id)
	}
	assert.Equal(t, ids[0], ids[1])
	assert.Len(t, ids[0], len("sha256-")+64)
	assert.True(t, strings.HasPrefix(ids[0], "sha256-"))
	// the limit itself is sent as it is
	d := script(t, "write_created")
	exact := strings.Repeat("y", remote.MaxCallID)
	_, err = doWith(t, d, remote.Request{Call: engine.Call{ID: exact}, Op: "write", Args: asJSON(map[string]any{"path": "a", "content": "x"})})
	require.NoError(t, err)
	assert.JSONEq(t, `"`+exact+`"`, string(d.Calls[0].Meta[remote.MetaCall]))
}

// Sizes, offsets and counts are integers from the arguments to the reply.
func TestBigNumbersSurviveUntouched(t *testing.T) {
	const big = "9007199254740993" // 2^53 + 1: a float64 cannot hold it
	d := (&fake{t: t}).then(step{tool: "read", res: remote.Result{Text: "path: big.bin\nversion: 0123456789ab\nlines: 1-1\ntotal_lines: " + big + "\ncut: false\n---\n1: x\n"}})
	r, err := do(t, d, "read", fmt.Sprintf(`{"path":"big.bin","offset":%s}`, big))
	require.NoError(t, err)
	assert.Contains(t, string(d.Calls[0].Args), `"offset":`+big)
	assert.Contains(t, string(r.Result), `"lines":`+big)

	d = (&fake{t: t}).then(step{tool: "write", res: remote.Result{Structured: json.RawMessage(
		`{"path":"a","version":"aaaaaaaaaaaa","bytes":` + big + `,"lines":1,"executable":false,"files":[{"path":"a","before":"absent","after":"aaaaaaaaaaaa"}]}`)}})
	r, err = do(t, d, "write", map[string]any{"path": "a", "content": "x"})
	require.NoError(t, err)
	assert.Contains(t, string(r.Result), `"bytes":`+big)
	assert.Contains(t, string(r.Fact.Body), `"bytes":`+big)

	d = (&fake{t: t}).then(step{tool: "shell", res: remote.Result{Text: "process: p1\nstate: exited\nexit: 0\noutput_bytes: " + big + "\ncut: false\n---\nok\n"}})
	r, err = do(t, d, "shell", map[string]any{"command": "ls"})
	require.NoError(t, err)
	assert.Contains(t, string(r.Result), `"chars":`+big)
}

var _ = domain.New
