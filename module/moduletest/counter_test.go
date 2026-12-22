package moduletest_test

import (
	"encoding/json"
	"testing"

	"github.com/loaapp/arbor/module/moduletest"
)

// The counter passes the harness every module's tests call.
func TestCounterPassesTheHarness(t *testing.T) {
	c := moduletest.NewCounter()
	moduletest.Run(t, c, moduletest.Spec{
		Declaration: json.RawMessage(`{"start":2}`),
		Write:       "add", WriteArgs: json.RawMessage(`{"by":3}`),
		OtherWriteArgs: json.RawMessage(`{"by":5}`),
		Read:           "get",
		Now:            c.Now, Advance: c.Advance,
	})
}
