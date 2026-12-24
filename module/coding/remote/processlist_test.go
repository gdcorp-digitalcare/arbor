package remote_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/remote"
)

// endless is a host whose process list never ends.
type endless struct{ pages int }

func (e *endless) Call(_ context.Context, tool string, _ json.RawMessage, _ map[string]json.RawMessage) (remote.Result, error) {
	e.pages++
	body := `{"processes":[{"process":"p1","command":"sleep","state":"exited","exit":0}],"ended":1,"cut":true,"next_cursor":"more"}`
	return remote.Result{Structured: json.RawMessage(body), Text: body}, nil
}

// A table longer than the pages one read takes is cut, and the reply says so
// (a reader that judges by the table must not take what it did not read as gone).
func TestAProcessListThatIsCutSaysSo(t *testing.T) {
	d := &endless{}
	r, err := do(t, d, "process", map[string]any{"action": "list"})
	require.NoError(t, err)
	var res struct {
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	require.NoError(t, json.Unmarshal(r.Result, &res))
	assert.True(t, res.Truncated)
	assert.Contains(t, res.Text, "the list stops at the first 20 pages")
	assert.Equal(t, 20, d.pages)
}
