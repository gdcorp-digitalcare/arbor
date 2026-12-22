package loop_test

import (
	"strings"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// What marshalling an item costs, which the memo spares the exchange record: a
// short text, a tool call and a long tool result.
func benchItems() map[string]domain.Item {
	return map[string]domain.Item{
		"short text": domain.UserText("what is the status of order 4412?"),
		"tool call":  domain.FunctionCall("call_1", "crm_lookup", `{"customer":"c-1042","fields":["name","plan","balance"]}`),
		"long result": {Type: domain.ItemFunctionCallResult, CallID: "call_1", Name: "crm_lookup",
			Output: []byte(`"` + strings.Repeat("row of a result, ", 600) + `"`)},
	}
}

func BenchmarkItemMarshal(b *testing.B) {
	for name, it := range benchItems() {
		b.Run(name, func(b *testing.B) {
			var w loop.ItemWire
			items := []domain.Item{it}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				w = loop.ItemWire{}
				w.Marshal(items)
			}
		})
	}
}
