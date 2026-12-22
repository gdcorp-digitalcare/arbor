package build

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The rule: a value the author hands Arbor to encode is JsonResult. Besides
// the returns (jsonresult_returns_test.go), these positions are encoded: the
// payloads of ctx.emit, ctx.send and ctx.event, ctx.answer's value, a
// recorded call's return, a tool's `before`, a module call's arguments,
// ctx.setState's patch, a spawn's args and a wake's payload and a relay's presented body. Each takes differently
// shaped object literals, and a literal with an undefined value, where
// TypeScript's union fills each branch with the other's keys as
// `?: undefined`, which Json refuses. The host drops an undefined key when it
// encodes (script.TestAnAgentsEmitSendAndEventDropUndefinedKeys and its
// siblings).

func agentHookApp(body string) string {
	return `import { agent, bundle } from '@arbor/sdk';
const desk = agent('desk', { instructions: 'help' }).hooks({ beforeTurn: (ctx) => { ` + body + ` } });
export default bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } });
`
}

func beforeApp(body string) string {
	return `import { agent, bundle } from '@arbor/sdk';
const desk = agent('desk', { instructions: 'help' }).tool({
  name: 'refund', description: 'Refunds an order.', params: { type: 'object' },
  before: ` + body + `,
  handler: () => ({}),
});
export default bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } });
`
}

func moduleApp(body string) string {
	return `import { actor, bundle } from '@arbor/sdk';
const shower = actor('shower', { receive: ` + body + ` });
export default bundle({ app: 'shower', roots: [shower], session: { exposed: [shower] }, uses: { probe: {} } });
`
}

func presentApp(body string) string {
	return `import { bundle, relay } from '@arbor/sdk';
const room = relay('room', { roles: ['customer'], messages: { text: {} } }).hooks({ present: ` + body + ` });
export default bundle({ app: 'room', roots: [room], session: { roles: { customer: { max: 1, principal: true } }, exposed: [room] } });
`
}

func TestEveryPayloadAnAuthorHandsArborMayCarryUndefinedKeys(t *testing.T) {
	const two = `const v = Math.random() > 0.5 ? { error: 'x' } : { refunded: true, amount: 250 };`
	for name, src := range map[string]string{
		"agent emit":  agentHookApp(two + ` ctx.emit('shown', v); ctx.emit('shown', { a: 1, b: undefined, n: { x: undefined } });`),
		"agent send":  agentHookApp(two + ` ctx.send('parent', 'note', v); ctx.send('parent', 'note', { a: undefined });`),
		"agent event": agentHookApp(two + ` ctx.event('ext.shown', v); ctx.event('ext.shown', { a: 1, b: undefined });`),
		"agent spawn": agentHookApp(two + ` ctx.spawn('desk', v); ctx.spawn('desk', { a: 1, b: undefined, n: { x: undefined } });`),
		"agent wake":  agentHookApp(two + ` ctx.wake({ in: '5m', payload: v }); ctx.wake({ in: '5m', payload: { a: undefined } });`),
		"actor spawn": receiveApp(`(ctx) => {
    const v = Math.random() > 0.5 ? { error: 'x' } : { refunded: true, amount: 250 };
    ctx.spawn('shower', v); ctx.spawn('shower', { a: 1, b: undefined });
  }`),
		"agent answer":            agentHookApp(two + ` return ctx.answer(v);`),
		"agent answer, undefined": agentHookApp(`return ctx.answer({ a: 1, b: undefined });`),
		"setState, two shapes":    agentHookApp(two + ` ctx.setState(v);`),
		"setState, undefined":     agentHookApp(`ctx.setState({ a: undefined, n: { x: undefined } });`),
		"setState, function":      agentHookApp(`ctx.setState((s) => ({ ...s, a: undefined }));`),
		"before, two shapes":      beforeApp(`(args) => (args['x'] ? { id: 'o', note: 'n' } : { id: 'o', extra: 1 })`),
		"before, undefined":       beforeApp(`(args) => ({ ...args, gone: undefined, nested: { x: undefined } })`),
		"before, async":           beforeApp(`async (args) => ({ ...args, gone: undefined })`),
		"actor emit and send": receiveApp(`(ctx) => {
    const v = Math.random() > 0.5 ? { error: 'x' } : { refunded: true, amount: 250 };
    ctx.emit('shown', v); ctx.emit('shown', { a: undefined });
    ctx.send(ctx.self, 'tick', v); ctx.send(ctx.self, 'tick', { a: 1, b: undefined });
  }`),
		"actor call": receiveApp(`async (ctx) => {
    const r = await ctx.call('op', () => (Math.random() > 0.5 ? { error: 'x' } : { refunded: true, amount: 250 }));
    const u = await ctx.call('other', async () => ({ a: 1, b: undefined }));
    ctx.emit('called', { r: r ?? null, u: u ?? null });
  }`),
		"module call args": moduleApp(`async (ctx) => {
    const v = Math.random() > 0.5 ? { error: 'x' } : { refunded: true, amount: 250 };
    await ctx.use('probe').call('run', v);
    await ctx.use('probe').call('run', { a: 1, b: undefined, n: { x: undefined } });
  }`),
		"present, two shapes": presentApp(`(_ctx, m) => (m.kind === 'text' ? { ...m, body: { text: 'x' } } : { ...m, body: { text: 'y', note: 1 } })`),
		"present, undefined":  presentApp(`(_ctx, m) => ({ ...m, body: { ...m.body, secret: undefined, n: { x: undefined } } })`),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := typecheckSource(t, src)
			require.NoError(t, err, "%+v", errorsOf(res.Diagnostics))
		})
	}
}
