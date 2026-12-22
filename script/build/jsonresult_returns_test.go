package build

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/tooltest"
)

// The rule: a value the author hands Arbor to encode is JsonResult, a value
// Arbor hands the author is Json. Besides a handler's return (see
// handler_json_test.go), three more returns are encoded: a tool's `after`,
// an actor's `receive` and a relay's `summary` (the other positions are in
// jsonresult_inputs_test.go). Each takes differently
// shaped object literals, where TypeScript's union of them fills each branch
// with the other's keys as `?: undefined`, which Json refuses.

const twoShapes = `Math.random() > 0.5 ? { error: 'x' } : { refunded: true, amount: 250 }`

func typecheckSource(t *testing.T, src string) (Result, error) {
	t.Helper()
	dir := t.TempDir()
	sdk := sdkPath(t)
	tooltest.At(t, tooltest.TSC, FindTSC(dir, sdk, DefaultBinDirs()).Path)
	write(t, dir, "app.ts", src)
	return Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdk, Typecheck: true})
}

func afterApp(body string) string {
	return `import { agent, bundle } from '@arbor/sdk';
const desk = agent('desk', { instructions: 'help' }).tool({
  name: 'refund', description: 'Refunds an order.', params: { type: 'object' },
  handler: () => ({}),
  after: ` + body + `,
});
export default bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } });
`
}

func receiveApp(body string) string {
	return `import { actor, bundle } from '@arbor/sdk';
const shower = actor('shower', { receive: ` + body + ` });
export default bundle({ app: 'shower', roots: [shower], session: { exposed: [shower] } });
`
}

func summaryApp(body string) string {
	return `import { bundle, relay } from '@arbor/sdk';
const room = relay('room', { roles: ['customer'], messages: { text: {} } }).hooks({ summary: ` + body + ` });
export default bundle({ app: 'room', roots: [room], session: { roles: { customer: { max: 1, principal: true } }, exposed: [room] } });
`
}

func TestAfterReceiveAndSummaryMayReturnDifferentlyShapedResults(t *testing.T) {
	for name, src := range map[string]string{
		"after":            afterApp(`(result) => (result ? { error: 'x' } : { refunded: true, amount: 250 })`),
		"after, async":     afterApp(`async () => (` + twoShapes + `)`),
		"receive":          receiveApp(`(_ctx, batch) => (batch.length > 1 ? { error: 'x' } : { shown: true, n: 1 })`),
		"receive, async":   receiveApp(`async () => (` + twoShapes + `)`),
		"receive, nested":  receiveApp(`() => (Math.random() > 0.5 ? { a: { b: 1 } } : { a: { c: 2 } })`),
		"receive, nothing": receiveApp(`(_ctx, batch) => { if (batch.length > 1) return { a: 1, b: undefined }; }`),
		"summary":          summaryApp(`(ctx) => (ctx.state['n'] ? { error: 'x' } : { said: 1, note: 'n' })`),
		"summary, async":   summaryApp(`async () => (` + twoShapes + `)`),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := typecheckSource(t, src)
			require.NoError(t, err, "%+v", errorsOf(res.Diagnostics))
		})
	}
}

// A value Arbor hands the author stays Json: an actor's state is read back as
// it was written, so a state key refuses undefined.
func TestAnActorsStateStillRefusesUndefined(t *testing.T) {
	res, err := typecheckSource(t, receiveApp(`(ctx) => { ctx.state['n'] = undefined; }`))
	require.Error(t, err)
	errs := errorsOf(res.Diagnostics)
	require.NotEmpty(t, errs)
	assert.Equal(t, "TS2322", errs[0].Code, errs[0].Message)
}
