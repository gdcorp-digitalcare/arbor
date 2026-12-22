package build

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/tooltest"
)

// A tool handler returns JsonResult, not Json: an object's value may be
// undefined, so a handler with two differently shaped returns (a coding
// agent's first tool) type-checks, where TypeScript's union of the two
// literals fills each with the other's keys as `?: undefined`. Json itself
// stays strict. The host drops an undefined key when it encodes the result
// (script.TestAHandlerResultDropsUndefinedKeys).

func handlerApp(handler string) string {
	return `import { agent, bundle } from '@arbor/sdk';
const desk = agent('desk', { instructions: 'help' }).tool({
  name: 'refund', description: 'Refunds an order.', params: { type: 'object' },
  handler: ` + handler + `,
});
export default bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } });
`
}

func typecheckApp(t *testing.T, handler string) (Result, error) {
	t.Helper()
	dir := t.TempDir()
	sdk := sdkPath(t)
	tooltest.At(t, tooltest.TSC, FindTSC(dir, sdk, DefaultBinDirs()).Path)
	write(t, dir, "app.ts", handlerApp(handler))
	return Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdk, Typecheck: true})
}

func TestAHandlerMayReturnDifferentlyShapedResults(t *testing.T) {
	for name, handler := range map[string]string{
		"two shapes": `(args, ctx) => {
    if (args['amount'] === 0) return { error: 'too big' };
    return { refunded: true, amount: 250 };
  }`,
		"async, three shapes": `async () => {
    if (Math.random() > 0.5) return { error: 'x' };
    if (Math.random() > 0.5) return { refunded: true, note: 'n' };
    return { refunded: false, nested: { a: 1 } };
  }`,
		"nested":          `() => (Math.random() > 0.5 ? { a: { b: 1 } } : { a: { c: 2 } })`,
		"undefined value": `() => ({ a: 1, b: undefined })`,
	} {
		t.Run(name, func(t *testing.T) {
			res, err := typecheckApp(t, handler)
			require.NoError(t, err, "%+v", errorsOf(res.Diagnostics))
		})
	}
}

// A value Arbor hands the author stays Json: reading it never meets an
// undefined value, so what an author writes into a Json is held to Json.
func TestJsonStillRefusesUndefined(t *testing.T) {
	src := "import type { Json } from '@arbor/sdk';\n" + handlerApp(`() => { const j: Json = { a: undefined }; return j; }`)
	res, err := typecheckSource(t, src)
	require.Error(t, err)
	errs := errorsOf(res.Diagnostics)
	require.NotEmpty(t, errs)
	assert.Equal(t, "TS2322", errs[0].Code, errs[0].Message)
}
