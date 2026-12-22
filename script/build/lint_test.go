package build

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

type lintHit struct {
	Rule     string
	Severity string
	File     string
	Line     int
}

func lintHits(ds []Diagnostic) []lintHit {
	var out []lintHit
	for _, d := range ds {
		if d.Rule != "" {
			out = append(out, lintHit{d.Rule, d.Severity, d.File, d.Line})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rule != out[j].Rule {
			return out[i].Rule < out[j].Rule
		}
		return out[i].Line < out[j].Line
	})
	return out
}

// Every rule is listed with a name, a severity, a stage and a doc string,
// and the names are unique: the docs and the UI show the list.
func TestLintRulesListed(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range LintRules() {
		assert.Regexp(t, `^[a-z]+/[a-z-]+$`, r.Name)
		assert.Contains(t, []string{SeverityError, SeverityWarning}, r.Severity, r.Name)
		assert.Contains(t, []string{LintStageSource, LintStageDeclared, LintStageManifest}, r.Stage, r.Name)
		assert.NotEmpty(t, r.Doc, r.Name)
		assert.NotNil(t, r.check, r.Name)
		assert.False(t, seen[r.Name], "duplicate rule %s", r.Name)
		seen[r.Name] = true
	}
	// that docs/scripting.md lists every rule is tests/shipped's
	// (TestTheScriptingGuideListsEveryLintRule)
}

// lintCase is a small app tripping one rule (or none).
type lintCase struct {
	name  string
	files map[string]string
	want  []lintHit
	fails bool // an error-severity rule blocks the build
}

// lintCases is a table of small apps, each tripping one rule (or none).
func lintCases() []lintCase {
	const head = "import { agent, bundle } from '@arbor/sdk';\n"
	const skillsHead = `import { fromPrompt, skill } from '@arbor/sdk';
const attack = { name: 'attack', description: 'Attack.', params: { type: 'object' as const }, handler: () => null };
const combat = skill('combat', { description: 'Fights', prompt: fromPrompt('combat-rules'), tools: [attack] });
`
	return []lintCase{
		{
			name: "clean",
			files: map[string]string{"app.ts": head + `import { sha256 } from 'arbor:crypto';
import { greet } from './lib';
const a = agent('front', { instructions: greet(sha256('x')) }).hooks({
  beforeTurn: (ctx) => { ctx.setState({ seen: ctx.session.inputs.customer_id ?? '' }); },
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, inputs: { customer_id: 'string' } });
`, "lib.ts": "export const greet = (s: string): string => 'hi ' + s; // Promise.all(x.setState(1))\n"},
		},
		{
			name: "an actor's recorded calls in parallel",
			files: map[string]string{"app.ts": `import { actor, bundle } from '@arbor/sdk';
const a = actor('tally', {
  async receive(ctx) {
    const [x, y] = await Promise.all([ctx.call('roll', () => 1), ctx.call('roll', () => 2)]);
    const z = await ctx.call('sum', () => x + y);
    ctx.emit('sum', { z });
  },
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want: []lintHit{{"actors/call-in-parallel", SeverityWarning, "app.ts", 4}, {"actors/call-in-parallel", SeverityWarning, "app.ts", 4}},
		},
		{
			name: "a module used but not declared, and a grant of an undeclared module's action",
			files: map[string]string{"app.ts": `import { actor, bundle } from '@arbor/sdk';
const a = actor('tally', {
  async receive(ctx) {
    await ctx.use('counter').call('add', { by: 1 });
    await ctx.use('memory').call('read', {});
  },
});
export default bundle({ app: 'demo', roots: [a], uses: { counter: { start: 0 } },
  session: { exposed: [a], roles: { gm: { max: 1, principal: true, may: ['counter.*', 'memory.read', 'ledger.read'] } } } });
`},
			want:  []lintHit{{"modules/undeclared", SeverityError, "app.ts", 5}, {"modules/unknown-action", SeverityWarning, "app.ts", 9}},
			fails: true,
		},
		{
			name: "a plain actor lints clean",
			files: map[string]string{"app.ts": `import { actor, bundle } from '@arbor/sdk';
const counter = actor('counter', {
  state: { n: 0 },
  receive(ctx, batch) {
    ctx.state.n += batch.length;
    ctx.emit('count', { n: ctx.state.n });
  },
}).wake({ on: ['wiretap'] });
export default bundle({ app: 'demo', roots: [counter], session: { exposed: [counter] } });
`},
		},
		{
			name: "unknown host module",
			files: map[string]string{"app.ts": head + `import { fetch } from 'arbor:net';
const a = agent('front', { instructions: String(fetch) });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"imports/unknown-host-module", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "bare package",
			files: map[string]string{
				"app.ts": head + `import { pad } from 'leftpad';
const a = agent('front', { instructions: pad('x') });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`,
				"node_modules/leftpad/package.json": `{"name":"leftpad","main":"index.js"}`,
				"node_modules/leftpad/index.js":     "export function pad(s) { return ' ' + s; }\n",
			},
			want: []lintHit{{"imports/bare-package", SeverityWarning, "app.ts", 2}},
		},
		{
			name: "state in parallel",
			files: map[string]string{"app.ts": head + `const a = agent('front').hooks({
  beforeTurn: async (ctx) => {
    await Promise.all([1, 2].map(async (n) => {
      ctx.setState({ n });
    }));
    ctx.setState({ done: true });
  },
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want: []lintHit{{"hooks/state-in-parallel", SeverityWarning, "app.ts", 5}},
		},
		{
			name: "a connection named by literal but not declared",
			files: map[string]string{"app.ts": `import { actor, bundle } from '@arbor/sdk';
const a = actor('tally', {
  async receive(ctx) {
    await ctx.needConnection('github');
    await ctx.needConnection('jira');
    const s = await ctx.connections.status("drive");
    // ctx.needConnection('commented')
    const word = "ctx.needConnection('quoted')";
    await ctx.needConnection(String(word));
    await ctx.needConnection(` + "`${word}`" + `);
  },
});
export default bundle({ app: 'demo', roots: [a], uses: { connections: { jira: { provider: 'atlassian' } } }, session: { exposed: [a] } });
`},
			want:  []lintHit{{"connections/undeclared", SeverityError, "app.ts", 4}, {"connections/undeclared", SeverityError, "app.ts", 6}},
			fails: true,
		},
		{
			name: "undeclared var and input",
			files: map[string]string{"app.ts": head + `const a = agent('front').hooks({
  boot: (ctx) => {
    ctx.log('info', String(ctx.session.vars.TONE));
    ctx.log('info', String(ctx.session.inputs['customer']));
    ctx.log('info', String(ctx.session.vars.KNOWN));
  },
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, vars: { KNOWN: 'string' } });
`},
			want: []lintHit{
				{"inputs/undeclared", SeverityError, "app.ts", 5},
				{"vars/undeclared", SeverityError, "app.ts", 4},
			},
			fails: true,
		},
		{
			name: "duplicate tool and missing description",
			files: map[string]string{"app.ts": head + `const kit = { name: 'kit', tools: [
  { name: 'note', description: '', params: { type: 'object' }, handler: () => null },
] };
const a = agent('front')
  .tool({ name: 'note', description: 'Keep a note.', params: { type: 'object' }, handler: () => null })
  .tool({ name: 'get_time', description: 'Mine.', params: { type: 'object' }, handler: () => null });
export default bundle({ app: 'demo', roots: [a.use(kit)], session: { exposed: [a] } });
`},
			want: []lintHit{
				{"tools/duplicate-name", SeverityError, "app.ts", 6},
				{"tools/duplicate-name", SeverityError, "app.ts", 7},
				{"tools/missing-description", SeverityWarning, "app.ts", 3},
			},
			fails: true,
		},
		{
			name: "observer with instructions",
			files: map[string]string{"app.ts": head + `const front = agent('front', { instructions: 'help' });
const watcher = agent('watcher', { instructions: 'watch' }).wiretap(front).wake({ on: ['wiretap'] });
const quiet = agent('quiet').wiretap(front).wake({ on: ['wiretap'] });
export default bundle({ app: 'demo', roots: [front, watcher, quiet, supervisor()], session: { exposed: [front] } });
import { supervisor } from '@arbor/sdk';
`},
			// The supervisor wakes only on taps and is meant to think: its marker exempts it.
			want: []lintHit{{"wake/observer-with-instructions", SeverityWarning, "app.ts", 3}},
		},
		{
			name: "settings module in bundle",
			files: map[string]string{"app.ts": head + `const a = agent('front').use({ name: 'lifetime', config: { idle: '1h' } });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want: []lintHit{{"lifetime/in-bundle", SeverityWarning, "app.ts", 2}},
		},
		{
			// Only a hand-rolled module (not the SDK's .tool(), which holds
			// names to [A-Za-z0-9_-]) can carry a dotted name, so a wire
			// collision needs one.
			name: "tool names collide on the wire",
			files: map[string]string{"app.ts": head + `const kit = { name: 'kit', tools: [
  { name: 'x.count', description: 'Count x.', params: { type: 'object' }, handler: () => null },
  { name: 'x__count', description: 'Count x, underscored.', params: { type: 'object' }, handler: () => null },
] };
const a = agent('front').use(kit);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want: []lintHit{{"tools/wire-name-collision", SeverityWarning, "app.ts", 4}},
		},
		{
			name: "label and log keys that look sensitive",
			files: map[string]string{"app.ts": head + `const a = agent('front').labels({ email: 'string', channel: 'string' }).hooks({
  beforeTurn: (ctx) => { ctx.log('info', 'got one', { email: String(ctx.agent.id) }); },
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want: []lintHit{
				{"labels/looks-sensitive", SeverityWarning, "app.ts", 2},
				{"log/looks-sensitive", SeverityWarning, "app.ts", 3},
			},
		},
		{
			name: "prompts used and shipped",
			files: map[string]string{"app.ts": head + `import { fromPrompt, fromPromptFile } from '@arbor/sdk';
import { loadPrompt } from 'arbor:prompt';
const a = agent('front', { instructions: fromPromptFile('rules') }).prompts('store:closing').hooks({
  beforeTurn: (ctx) => { ctx.log('info', loadPrompt('greeting', { source: 'file' }) + loadPrompt('closing', { source: 'store' })); },
});
const b = agent('back', { instructions: fromPrompt('dm_intro') }).hooks({
  beforeTurn: (ctx) => { ctx.log('info', loadPrompt('dm_intro') + loadPrompt('farewell')); },
});
export default bundle({ app: 'demo', roots: [a, b], session: { exposed: [a] } });
`, "prompts/rules.md": "The rules.\n", "prompts/greeting.md": "Hello.\n", "prompts/dm_intro.md": "You are the DM.\n", "prompts/farewell.md": "Bye.\n"},
		},
		{
			name: "fromPrompt ships a default: its file is required",
			files: map[string]string{"app.ts": head + `import { fromPrompt } from '@arbor/sdk';
const a = agent('front', { instructions: fromPrompt('style') });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"prompts/missing-file", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "a store version named in the bundle",
			files: map[string]string{"app.ts": head + `import { fromPrompt } from '@arbor/sdk';
const a = agent('front', { instructions: fromPrompt('style', { ref: 'stable' }) });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"prompts/ref-in-bundle", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "loadPrompt by id of a prompt nobody declared",
			files: map[string]string{"app.ts": head + `import { loadPrompt } from 'arbor:prompt';
const a = agent('front').hooks({
  beforeTurn: (ctx) => { ctx.log('info', loadPrompt('closing')); },
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"prompts/load-undeclared", SeverityError, "app.ts", 4}},
			fails: true,
		},
		{
			name: "a var default its own spec refuses",
			files: map[string]string{"app.ts": head + `import { fromVar } from '@arbor/sdk';
const a = agent('front', { instructions: fromVar('TONE') });
export default bundle({
  app: 'demo', roots: [a], session: { exposed: [a] },
  vars: {
    TONE: { type: 'string', enum: ['calm', 'brisk'], default: 'loud' },
  },
});
`},
			want:  []lintHit{{"vars/default-type", SeverityError, "app.ts", 7}},
			fails: true,
		},
		{
			name: "a declared var nothing reads",
			files: map[string]string{"app.ts": head + `import { fromVar } from '@arbor/sdk';
const a = agent('front', { instructions: fromVar('TONE') }).hooks({ boot: (ctx) => ctx.log('info', String(ctx.session.vars['LIMIT'])) });
export default bundle({
  app: 'demo', roots: [a], session: { exposed: [a] },
  vars: {
    TONE: { type: 'string', default: 'calm' },
    LIMIT: 'integer',
    SPARE: { type: 'string', default: 'x' },
  },
});
`},
			want: []lintHit{{"vars/unread", SeverityWarning, "app.ts", 9}},
		},
		{
			name: "a vendor model in the bundle's defaults",
			files: map[string]string{"app.ts": head + `const a = agent('front', { model: 'fast' });
const b = agent('back', { defaults: { model: 'qwen3.8:27b', temperature: 0.2 } });
export default bundle({ app: 'demo', roots: [a, b], session: { exposed: [a] }, models: { fast: { description: 'quick' } } });
`},
			want: []lintHit{{"models/endpoint-in-bundle", SeverityWarning, "app.ts", 3}},
		},
		{
			name: "file prompt without its file",
			files: map[string]string{"app.ts": head + `import { fromPromptFile } from '@arbor/sdk';
const a = agent('front', { instructions: fromPromptFile('rules') });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"prompts/missing-file", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "literal store reference nobody declared",
			files: map[string]string{"app.ts": head + `const a = agent('front', { instructions: 'prompt:store:dm_intro' });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want: []lintHit{{"prompts/undeclared-ref", SeverityWarning, "app.ts", 2}},
		},
		{
			name:  "shipped prompt nobody uses",
			files: map[string]string{"app.ts": head + "const front = agent('front'); export default bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });\n", "prompts/extra.md": "Unused.\n"},
			want:  []lintHit{{"prompts/file-unused", SeverityWarning, "prompts/extra.md", 0}},
		},
		{
			name: "loadPrompt of an undeclared prompt",
			files: map[string]string{"app.ts": head + `import { loadPrompt } from 'arbor:prompt';
const a = agent('front').hooks({
  beforeTurn: (ctx) => { ctx.log('info', loadPrompt('closing', { source: 'store' })); },
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"prompts/load-undeclared", SeverityError, "app.ts", 4}},
			fails: true,
		},
		{
			name: "two participant roles, both admitted",
			files: map[string]string{"app.ts": head + `const a = agent('front').participants(['customer', 'staff']);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a], roles: { customer: { max: 1, principal: true }, staff: { max: 2, join: 'invite' } } } });
`},
		},
		{
			name: "a root admits an undeclared role",
			files: map[string]string{"app.ts": head + `const a = agent('front')
  .participants(['customer', 'gide']);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a], roles: { customer: { max: 1, principal: true } } } });
`},
			want:  []lintHit{{"participants/undeclared-role", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "a relay's kind is for an undeclared role",
			files: map[string]string{"app.ts": `import { bundle, relay } from '@arbor/sdk';
const lobby = relay('lobby', { roles: ['customer'], messages: { text: {},
  note: { for: { role: 'staf' } } } });
export default bundle({ app: 'demo', roots: [lobby], session: { exposed: [lobby], roles: { customer: { max: 2, principal: true } } } });
`},
			want:  []lintHit{{"relay/undeclared-role", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "a relay's kind is for a role the bundle declares and the relay does not take",
			files: map[string]string{"app.ts": `import { bundle, relay } from '@arbor/sdk';
const lobby = relay('lobby', { roles: ['customer'], messages: { text: {},
  aside: { for: [{ role: 'employee' }] } } });
export default bundle({ app: 'demo', roots: [lobby], session: { exposed: [lobby], roles: { customer: { max: 2, principal: true }, employee: { max: 3 } } } });
`},
			want:  []lintHit{{"relay/undeclared-role", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "a relay's kind is for a list naming an undeclared role",
			files: map[string]string{"app.ts": `import { bundle, relay } from '@arbor/sdk';
const lobby = relay('lobby', { messages: { text: {},
  aside: { for: [{ participant: 'to' }, { role: 'customer' }, { role: 'staf' }] } } });
export default bundle({ app: 'demo', roots: [lobby], session: { exposed: [lobby], roles: { customer: { max: 2, principal: true } } } });
`},
			want:  []lintHit{{"relay/undeclared-role", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "a relay's kinds for declared roles",
			files: map[string]string{"app.ts": `import { bundle, relay } from '@arbor/sdk';
const lobby = relay('lobby', { roles: ['customer', 'employee'], messages: { text: {}, note: { for: { role: 'employee' } }, whisper: { for: { participant: 'to' } } } });
export default bundle({ app: 'demo', roots: [lobby], session: { exposed: [lobby], roles: { customer: { max: 2, principal: true }, employee: { max: 3 } } } });
`},
		},
		{
			name: "a root admits a role of an app that declares none",
			files: map[string]string{"app.ts": head + `const a = agent('front').participants(['staff']);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"participants/undeclared-role", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "no root admits the principal role",
			files: map[string]string{"app.ts": head + `const a = agent('front').participants(['staff']);
export default bundle({
  app: 'demo', roots: [a],
  session: { exposed: [a], roles: { customer: { max: 1, principal: true }, staff: { max: 2 } } },
});
`},
			want:  []lintHit{{"participants/no-principal", SeverityError, "app.ts", 5}},
			fails: true,
		},
		{
			name: "a schedule naming no root",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({
  app: 'demo', roots: [a], session: { exposed: [a] },
  // @ts-expect-error a schedule names its root; a plain JS bundle may not, and the linter says so
  schedules: { morning: { text: 'brief me' } },
});
`},
			want:  []lintHit{{"schedules/no-root", SeverityError, "app.ts", 6}},
			fails: true,
		},
		{
			name: "a schedule to a root the bundle does not have",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({
  app: 'demo', roots: [a], session: { exposed: [a] },
  schedules: { morning: { text: 'brief me', root: 'sms' } },
});
`},
			want:  []lintHit{{"schedules/unknown-root", SeverityError, "app.ts", 5}},
			fails: true,
		},
		{
			name: "roots and nothing exposed: nothing is the way in",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({
  app: 'demo',
  roots: [a],
});
`},
			want:  []lintHit{{"session/none-exposed", SeverityError, "app.ts", 5}},
			fails: true,
		},
		{
			name: "an exposed actor that is not a root",
			files: map[string]string{"app.ts": head + `const a = agent('front');
const b = agent('helper');
export default bundle({
  app: 'demo',
  roots: [a],
  session: {
    exposed: [a, b],
  },
});
`},
			want:  []lintHit{{"session/not-a-root", SeverityError, "app.ts", 8}},
			fails: true,
		},
		{
			name: "a root exposed twice",
			files: map[string]string{"app.ts": head + `const a = agent('front');
const b = agent('desk');
export default bundle({
  app: 'demo',
  roots: [a, b],
  session: {
    exposed: [a, { root: 'front', events: { retract: false } }],
  },
});
`},
			want:  []lintHit{{"session/duplicate", SeverityError, "app.ts", 8}},
			fails: true,
		},
		{
			name: "a declared role nobody admits",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({
  app: 'demo', roots: [a], session: { exposed: [a],
  roles: {
    customer: { max: 1, principal: true },
    staff: { max: 2 },
  } },
});
`},
			want: []lintHit{{"participants/role-unused", SeverityWarning, "app.ts", 7}},
		},
		{
			name: "a non-root instanced root",
			files: map[string]string{"app.ts": head + `const child = agent('child').instance('participant');
const root = agent('root').subagents(child);
export default bundle({ app: 'demo', roots: [root], session: { exposed: [root] } });
`},
			want:  []lintHit{{"instance/not-a-root", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "a non-root acting for its opener",
			files: map[string]string{"app.ts": head + `const child = agent('child').principal('opener');
const root = agent('root').subagents(child);
export default bundle({ app: 'demo', roots: [root], session: { exposed: [root] } });
`},
			want:  []lintHit{{"principal/not-a-root", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "a role-instanced root acting for its opener",
			files: map[string]string{"app.ts": head + `const a = agent('front').instance('role').principal('opener');
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"principal/shared-instance", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "a seat acting for its player",
			files: map[string]string{"app.ts": head + `const a = agent('front').instance('participant').principal('opener');
const b = agent('desk').principal('opener');
export default bundle({ app: 'demo', roots: [a, b], session: { exposed: [a, b] } });
`},
		},
		{
			name: "an instanced root keyed on an undeclared label",
			files: map[string]string{"app.ts": head + `const a = agent('front').instance('label:chapter');
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"instance/unknown-label", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "a partition naming an undeclared input",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({ app: 'demo', roots: [a],
  session: { exposed: [a], partition: 'campaign' } });
`},
			want:  []lintHit{{"partition/unknown-input", SeverityError, "app.ts", 4}},
			fails: true,
		},
		{
			name: "a partition naming a non-string input",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({ app: 'demo', roots: [a], inputs: { level: 'integer' },
  session: { exposed: [a], partition: 'level' } });
`},
			want:  []lintHit{{"partition/not-string", SeverityError, "app.ts", 4}},
			fails: true,
		},
		{
			name: "a partition on a declared string input",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a], partition: 'campaign' }, inputs: { campaign: 'string' } });
`},
		},
		{
			name: "a partition note in a bundle without a partition",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] },
  uses: { memory: { notes: { world: { across: 'partition' } } } } });
`},
			want:  []lintHit{{"memory/partition-undeclared", SeverityError, "app.ts", 4}},
			fails: true,
		},
		{
			name: "ctx.memory in a bundle that does not declare the module",
			files: map[string]string{"app.ts": `import { actor, bundle } from '@arbor/sdk';
const a = actor('front', { state: {} }).receive(async (ctx) => {
  await ctx.memory.write('mood', 'calm');
});
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"memory/undeclared", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "a client tool addressed by an argument it does not declare",
			files: map[string]string{"app.ts": `import { agent, bundle, clientTool } from '@arbor/sdk';
const ask = clientTool({ name: 'player_roll', description: 'Ask a player to roll.',
  params: { type: 'object', properties: { expr: { type: 'string' } } }, to: { arg: 'for' } });
const ok = clientTool({ name: 'pick', description: 'Pick one.',
  params: { type: 'object', properties: { who: { type: 'string' } } }, to: { arg: 'who' } });
const a = agent('front').tool(ask).tool(ok);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"clienttool/unknown-arg", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "an approval addressed to a role the bundle does not declare, on a tool",
			files: map[string]string{"app.ts": `import { agent, bundle } from '@arbor/sdk';
const a = agent('front')
  .tool({ name: 'refund', description: 'Refunds.', params: { type: 'object' }, needsApproval: { to: { role: 'manager' } }, handler: () => ({}) })
  .tool({ name: 'note', description: 'Notes.', params: { type: 'object' }, needsApproval: { to: { role: 'user' } }, handler: () => ({}) });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"approvals/undeclared-role", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "an approval addressed to a role the bundle does not declare, asked from a handler",
			files: map[string]string{"app.ts": `import { agent, bundle } from '@arbor/sdk';
const a = agent('front').tool({ name: 'refund', description: 'Refunds.', params: { type: 'object' },
  handler: (_args, ctx) => ctx.approved ? ({}) : ctx.needsApproval('over $100 (a big one)', { to: { role: 'manager' } }) })
  .tool({ name: 'note', description: 'Notes.', params: { type: 'object' },
  handler: (_args, ctx) => ctx.needsApproval('a note', { to: { role: 'user' } }) });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"approvals/undeclared-role", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "a tool output schema keyword not enforced",
			files: map[string]string{"app.ts": `import { agent, bundle } from '@arbor/sdk';
const a = agent('front').tool({ name: 'lookup', description: 'Looks up.', params: { type: 'object' },
  output: { type: 'object', oneOf: [] }, handler: () => ({}) });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"tools/bad-output", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "a reply schema keyword not enforced",
			files: map[string]string{"app.ts": `import { agent, bundle } from '@arbor/sdk';
const a = agent('front', { instructions: 'x' })
  .reply({ type: 'object', oneOf: [] });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"agents/bad-reply", SeverityError, "app.ts", 3}},
			fails: true,
		},
		{
			name: "artifact kinds: a schema keyword not enforced",
			files: map[string]string{"app.ts": head + `const a = agent('front').artifacts(['secret', 'sheet']);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, uses: { artifacts: { kinds: {
  secret: { agents: [a] },
  sheet: { schema: { type: 'object', oneOf: [] } } } } } });
`},
			want:  []lintHit{{"artifacts/bad-schema", SeverityError, "app.ts", 5}},
			fails: true,
		},
		{
			// what the SDK refuses itself, in a manifest made some other way
			name: "artifact kinds: an unknown definition, an unlisted kind",
			files: map[string]string{"app.ts": head + `const a = agent('front').artifacts(['sheet']);
const b = bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, uses: { artifacts: { kinds: { sheet: {} } } } });
const m = b.manifest() as any;
m.uses.artifacts.kinds.secret = { agents: ['cabal'] };
m.agents.front.modules.artifacts.kinds.push('map');
export default { ...b, manifest: () => m };
`},
			want: []lintHit{
				{"artifacts/unknown-agent", SeverityError, "app.ts", 0}, // the entry: no declaration to point at
				{"artifacts/unknown-kind", SeverityError, "app.ts", 2},
			},
			fails: true,
		},
		{
			name: "artifact kinds: across a partition the bundle lacks, and hybrid search",
			files: map[string]string{"app.ts": head + `const a = agent('front').artifacts(['sheet', 'lore']);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, uses: { artifacts: { kinds: {
  sheet: { across: 'partition' },
  lore: { across: 'app', search: 'hybrid' } } } } });
`},
			want: []lintHit{
				{"artifacts/hybrid-is-lexical", SeverityWarning, "app.ts", 5},
				{"artifacts/partition-undeclared", SeverityError, "app.ts", 4},
			},
			fails: true,
		},
		{
			name: "reference search without the artifacts module",
			files: map[string]string{"app.ts": head + `const a = agent('front').docs({ search: true });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`, "docs/rules.md": "# Rules\n"},
			want:  []lintHit{{"artifacts/docs-undeclared", SeverityError, "app.ts", 2}},
			fails: true,
		},
		{
			name: "artifact kinds cleanly declared",
			files: map[string]string{"app.ts": head + `const a = agent('front').participants(['gm', 'player']).artifacts(['sheet', 'handout'], { write: ['sheet'] });
export default bundle({ app: 'demo', roots: [a], inputs: { campaign: 'string' },
  session: { exposed: [a], partition: 'campaign', roles: { gm: { max: 1, principal: true, may: ['artifacts.*'] }, player: { max: 4, may: ['artifacts.read:handout', 'artifacts.create:sheet'] } } },
  uses: { artifacts: { kinds: {
    sheet: { schema: { type: 'object', properties: { hp: { type: 'integer', minimum: 0 } }, required: ['hp'] }, across: 'partition' },
    handout: { across: 'partition', search: 'lexical', agents: ['front'] } } } } });
`},
		},
		{
			name: "partition and group notes cleanly declared",
			files: map[string]string{"app.ts": head + `const a = agent('front');
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a], partition: 'campaign' }, inputs: { campaign: 'string' },
  uses: { memory: { groups: { narrator: [a] }, notes: { world: { across: 'partition' }, secrets: { across: 'partition', among: 'narrator' } } } } });
`},
		},
		{
			name: "skills and reference files cleanly declared",
			files: map[string]string{"app.ts": head + skillsHead + `const a = agent('front').skills([combat]).docs({ search: true, paths: ['docs/rules/**'] });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, uses: { artifacts: {} } });
`, "prompts/combat-rules.md": "Fight fair.\n", "docs/rules/combat.md": "# Combat\n\nRoll.\n"},
		},
		{
			name: "a skill whose rules are not shipped",
			files: map[string]string{"app.ts": head + skillsHead + `const a = agent('front').skills([combat]);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });
`},
			want:  []lintHit{{"skills/missing-prompt", SeverityError, "app.ts", 4}},
			fails: true,
		},
		{
			name: "a skill no agent lists, and a skill tool in the base list",
			files: map[string]string{"app.ts": head + skillsHead + `const spare = skill('spare', { description: 'Unused', prompt: fromPrompt('combat-rules') });
const a = agent('front').tool(attack).skills([combat]);
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, skills: [spare] });
`, "prompts/combat-rules.md": "Fight fair.\n"},
			want: []lintHit{
				{"skills/tool-in-base", SeverityWarning, "app.ts", 4},
				{"skills/unused", SeverityWarning, "app.ts", 5},
			},
		},
		{
			name: "a skill naming a tool nobody defines",
			files: map[string]string{"app.ts": head + `const front = agent('front'); const b = bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });
export default { ...b, manifest: () => {
  const m = b.manifest();
  return { ...m, skills: { ghost: { description: 'd', prompt: 'prompt:file:ghost-rules', tools: ['nope'] } },
    agents: { front: { ...m.agents['front']!, skills: [{ name: 'ghost' }] } } };
} };
`, "prompts/ghost-rules.md": "Boo.\n"},
			want:  []lintHit{{"skills/unknown-tool", SeverityError, "app.ts", 0}},
			fails: true,
		},
		{
			name: "reference search with no files",
			files: map[string]string{"app.ts": head + `const a = agent('front').docs({ search: true });
export default bundle({ app: 'demo', roots: [a], session: { exposed: [a] }, uses: { artifacts: {} } });
`},
			want: []lintHit{{"docs/no-files", SeverityWarning, "app.ts", 2}},
		},
		{
			name: "reference files over the cap",
			files: map[string]string{"app.ts": head + `const front = agent('front'); export default bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });
`, "docs/a.md": strings.Repeat("x", domain.MaxDocFilesBytes/2+1), "docs/b.txt": strings.Repeat("y", domain.MaxDocFilesBytes/2+1)},
			want:  []lintHit{{"docs/too-large", SeverityError, "docs", 0}},
			fails: true,
		},
	}
}

// buildCase builds a lint case's app with the SDK resolved through the SDK
// option.
func buildCase(t *testing.T, tc lintCase) (Result, error) {
	t.Helper()
	dir := t.TempDir()
	for name, src := range tc.files {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		write(t, dir, name, src)
	}
	return Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
}

// A table of small apps, each tripping one rule (or none), built with the
// SDK resolved through the SDK option.
func TestLintRules(t *testing.T) {
	for _, tc := range lintCases() {
		t.Run(tc.name, func(t *testing.T) {
			res, err := buildCase(t, tc)
			assert.Equal(t, tc.want, lintHits(res.Diagnostics), "%+v", res.Diagnostics)
			if tc.fails {
				require.Error(t, err)
				assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
				assert.Contains(t, err.Error(), "lint failed")
				return
			}
			require.NoError(t, err, "%+v", res.Diagnostics)
			for _, h := range tc.want {
				assert.Contains(t, strings.Join(res.Warnings, "\n"), h.Rule, "lint warnings reach the CLI's warning lines")
			}
		})
	}
}

// Lint diagnostics carry the rule as their message prefix and a 1-based
// position of what they found.
func TestLintDiagnosticShape(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.ts", "import { agent, bundle } from '@arbor/sdk';\nimport { x } from \"arbor:nope\";\nconst front = agent(String(x)); export default bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });\n")
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.Error(t, err)
	errs := errorsOf(res.Diagnostics)
	require.Len(t, errs, 1, "the bundle is not evaluated after a source-stage error")
	assert.Equal(t, Diagnostic{File: "app.ts", Line: 2, Col: 19, Severity: SeverityError, Rule: "imports/unknown-host-module", Code: "imports/unknown-host-module",
		Message: "imports/unknown-host-module: arbor:nope is not a host module on this node: import from one that is (arbor:crypto, arbor:prompt) or remove the import"}, errs[0])
}

// The care example lints clean.
func TestLintCareExampleClean(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "examples", "care-ts", "app.ts"))
	require.NoError(t, err)
	dir := t.TempDir()
	write(t, dir, "app.ts", string(src))
	res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdkPath(t)})
	require.NoError(t, err, "%+v", res.Diagnostics)
	assert.Empty(t, lintHits(res.Diagnostics))
}

// The comment and string blanking keeps offsets and leaves template code.
func TestSourceFileBlanking(t *testing.T) {
	s := newSourceFile("a('x(') // b(\nc(`t${d('e')}f`) /* g( */ h")
	assert.Equal(t, len(s.raw), len(s.code))
	assert.Equal(t, len(s.raw), len(s.skeleton))
	assert.Equal(t, "a('x(')      \nc(`t${d('e')}f`)          h", s.code)
	assert.Equal(t, "a('  ')      \nc(` ${d(' ')} `)          h", s.skeleton)
}

// tools/duplicate-name covers the reserved platform tools (model.md §6): a
// module tool named like one (only a bundle that bypassed the SDK's
// definition-time refusal can carry it) is an error.
func TestLintDuplicateToolCoversReservedPlatformTools(t *testing.T) {
	f := &lintFacts{agents: map[string][]script.ModuleInfo{
		"front": {{Name: "kit", Tools: []script.ToolInfo{{Name: "spawn"}, {Name: "supervisor.inspect"}, {Name: "lookup"}}}},
	}}
	got := lintDuplicateTool(f)
	require.Len(t, got, 2)
	assert.Contains(t, got[0].Message, `"spawn"`)
	assert.Contains(t, got[0].Message, "a platform tool")
	assert.Contains(t, got[1].Message, `"supervisor.inspect"`)
}

// tools/wire-name-collision catches two different Arbor names of one agent
// that encode to the same wire name (model.md §6): a provider cannot tell
// the resulting calls apart (model.WireNamed already refuses the request).
func TestLintWireNameCollision(t *testing.T) {
	f := &lintFacts{agents: map[string][]script.ModuleInfo{
		"front": {{Name: "kit", Tools: []script.ToolInfo{{Name: "x.count"}, {Name: "x__count"}, {Name: "lookup"}}}},
	}}
	got := lintWireNameCollision(f)
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Message, `"x__count"`)
	assert.Contains(t, got[0].Message, `"x.count"`)
	assert.Contains(t, got[0].Message, `"x__count"`, "the shared wire name")
}

// labels/looks-sensitive (§9 "Linter follow-ups from the data rules"):
// labels are stored and queried in the clear, so a key that looks like PII
// is worth a warning even though the spec itself is harmless.
func TestLintLabelsLooksSensitive(t *testing.T) {
	f := &lintFacts{
		files:   []string{"app.ts"},
		sources: map[string]*sourceFile{"app.ts": newSourceFile("const a = agent('front').labels({ email: 'string', channel: 'string' });\n")},
		manifest: &domain.Manifest{Agents: map[string]domain.AgentDef{
			"front": {Modules: map[string]json.RawMessage{"labels": json.RawMessage(`{"keys":{"email":{"type":"string"},"channel":{"type":"string"}}}`)}},
		}},
	}
	got := lintLabelsLooksSensitive(f)
	require.Len(t, got, 1, "only email, not channel")
	assert.Contains(t, got[0].Message, `"email"`)
	assert.Contains(t, got[0].Message, "stored and queried in the clear")
}

// log/looks-sensitive is the same list, over a ctx.log(...) call's attrs.
func TestLintLogLooksSensitive(t *testing.T) {
	f := &lintFacts{files: []string{"app.ts"}, sources: map[string]*sourceFile{
		"app.ts": newSourceFile("ctx.log('info', 'got one', { email: x, channel: y });\n"),
	}}
	got := lintLogLooksSensitive(f)
	require.Len(t, got, 1, "only email, not channel")
	assert.Contains(t, got[0].Message, `"email"`)
	assert.Contains(t, got[0].Message, "telemetry")
}

// The SDK's reservedToolNames (sdk/src/agent.ts) mirrors
// domain.ReservedToolNames: one list, refused at definition time by the
// SDK and at activation by the loop.
func TestTheSDKReservesThePlatformsToolNames(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "sdk", "src", "agent.ts"))
	require.NoError(t, err)
	_, rest, ok := strings.Cut(string(src), "export const reservedToolNames: readonly string[] = Object.freeze([")
	require.True(t, ok, "sdk/src/agent.ts declares reservedToolNames")
	list, _, ok := strings.Cut(rest, "]);")
	require.True(t, ok)
	var names []string
	for _, part := range strings.Split(list, ",") {
		if n := strings.Trim(strings.TrimSpace(part), "'"); n != "" {
			names = append(names, n)
		}
	}
	assert.ElementsMatch(t, domain.ReservedToolNames(), names)
}

// whatToChange is a clause telling the reader what to change: an imperative
// verb opening the message or one of its clauses.
var whatToChange = regexp.MustCompile(`(?:^|[;:]\s+|\.\s+|,?\s+or\s+)(?:add|declare|drop|remove|rename|delete|write|ship|list|move|give|set|use|replace|change|name|keep|make|import|reference|put|shrink|define|split|turn)\b`)

// The diagnostics audit (docs/2026-10-07-design-drafter.md §7.3): a lint diagnostic
// reaches a model, and an operator in the editor, as {file, line, col, code,
// message, fix?}, and the message says what to change, not only which rule
// it broke. Every rule is tripped by a case of the table, and each hit
// names its file, carries its rule as its code, and says what to change.
func TestEveryLintSaysWhatToChange(t *testing.T) {
	hit := map[string]bool{}
	for _, tc := range lintCases() {
		res, _ := buildCase(t, tc)
		for _, d := range res.Diagnostics {
			if d.Rule == "" {
				continue
			}
			hit[d.Rule] = true
			msg, ok := strings.CutPrefix(d.Message, d.Rule+": ")
			assert.True(t, ok, "%s: the message keeps the rule as its prefix for the CLI: %q", d.Rule, d.Message)
			assert.Equal(t, d.Rule, d.Code, "%s: the code is the rule", d.Rule)
			assert.NotEmpty(t, d.File, "%s: names its file", d.Rule)
			assert.Regexp(t, whatToChange, msg, "%s (%s): says what to change", d.Rule, tc.name)
		}
	}
	for _, r := range LintRules() {
		assert.True(t, hit[r.Name], "no case of the table trips %s", r.Name)
	}
}

// The prompt lints say how a prompt is given since the service source went
// (docs/2026-10-23-design-overlay.md §3.3, §6): declare it with fromPrompt(id) and give
// its value in the configuration, prompt.<id>; no rule or message names
// fromPromptService or the old prompts: { … } settings form.
func TestThePromptLintsNameTheConfigurationsKey(t *testing.T) {
	for _, r := range LintRules() {
		assert.NotContains(t, r.Doc, "fromPromptService", r.Name)
		assert.NotContains(t, r.Doc, "prompt:service", r.Name)
		assert.NotContains(t, r.Doc, "prompts: {", r.Name)
		if r.Name == "prompts/ref-in-bundle" || r.Name == "prompts/undeclared-ref" {
			assert.Contains(t, r.Doc, "declare the prompt with fromPrompt(id) and give its value in the configuration (prompt.<id>: a store or file pointer, or {text})", r.Name)
		}
	}
	for name, src := range map[string]string{
		"prompts/ref-in-bundle":  "import { agent, bundle, fromPrompt } from '@arbor/sdk';\nconst a = agent('front', { instructions: fromPrompt('style', { ref: 'stable' }) });\nexport default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });\n",
		"prompts/undeclared-ref": "import { agent, bundle } from '@arbor/sdk';\nconst a = agent('front', { instructions: 'prompt:store:style' });\nexport default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });\n",
	} {
		res, _ := buildCase(t, lintCase{files: map[string]string{"app.ts": src, "prompts/style.md": "Be brief.\n"}})
		var got []Diagnostic
		for _, d := range res.Diagnostics {
			if d.Rule == name {
				got = append(got, d)
			}
		}
		require.Len(t, got, 1, "%s: %+v", name, res.Diagnostics)
		assert.Contains(t, got[0].Message, "declare the prompt with fromPrompt('style') and give its value in the configuration (prompt.style: a store or file pointer, or {text})", name)
		assert.NotContains(t, got[0].Message, "prompts: {", name)
	}
}

// A rule that knows the mechanical fix carries it: a store prompt pinned by
// the bundle is fromPrompt('<id>') instead.
func TestALintCarriesItsFix(t *testing.T) {
	res, err := buildCase(t, lintCase{files: map[string]string{
		"app.ts":           "import { agent, bundle, fromPrompt } from '@arbor/sdk';\nconst a = agent('front', { instructions: fromPrompt('style', { ref: 'stable' }) });\nexport default bundle({ app: 'demo', roots: [a], session: { exposed: [a] } });\n",
		"prompts/style.md": "Be brief.\n",
	}})
	require.Error(t, err)
	var got []Diagnostic
	for _, d := range res.Diagnostics {
		if d.Rule == "prompts/ref-in-bundle" {
			got = append(got, d)
		}
	}
	require.Len(t, got, 1, "%+v", res.Diagnostics)
	assert.Equal(t, "fromPrompt('style')", got[0].Fix)
}

// A role granted an action of the operator's module (evals: always on,
// never declared, its actions held only by operators and the service
// audience) is warned that the module is the operator's and the grant does
// nothing, never told to declare a module the node refuses to have declared.
func TestLintAGrantOfTheOperatorsModuleSaysItIsTheOperators(t *testing.T) {
	res, err := buildCase(t, lintCase{files: map[string]string{"app.ts": `import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'x' }).participants(['gm']);
export default bundle({ app: 'demo', roots: [front],
  session: { exposed: [front], roles: { gm: { max: 1, principal: true, may: ['quality.read', 'quality.*'] } } } });
`}})
	require.NoError(t, err, "%+v", res.Diagnostics)
	var got []Diagnostic
	for _, d := range res.Diagnostics {
		if d.Rule == "modules/unknown-action" {
			got = append(got, d)
		}
	}
	require.Len(t, got, 2, "%+v", res.Diagnostics)
	for _, d := range got {
		assert.Equal(t, SeverityWarning, d.Severity)
		assert.Contains(t, d.Message, `module "quality" is the operator's`)
		assert.Contains(t, d.Message, "the grant does nothing")
		assert.Contains(t, d.Message, "remove the grant")
		assert.NotContains(t, d.Message, "declare the module")
		assert.NotContains(t, d.Message, "uses:")
	}
	assert.Contains(t, got[0].Message, `"quality.read"`)
	assert.Contains(t, got[1].Message, `"quality.*"`)
}

// connections/undeclared sees a literal name only: a declared one, a name
// built at run time, a comment and a string holding the call are not hits.
func TestLintConnectionUndeclared(t *testing.T) {
	facts := func(src string, uses string) *lintFacts {
		m := &domain.Manifest{Uses: map[string]json.RawMessage{}}
		if uses != "" {
			m.Uses["connections"] = json.RawMessage(uses)
		}
		return &lintFacts{files: []string{"app.ts"}, sources: map[string]*sourceFile{"app.ts": newSourceFile(src)}, manifest: m}
	}
	const jira = `{"jira":{"provider":"atlassian"}}`
	assert.Empty(t, lintConnectionUndeclared(facts("await ctx.needConnection('jira');\nawait ctx.connections.status('jira');\n", jira)), "declared")
	assert.Empty(t, lintConnectionUndeclared(facts("await ctx.needConnection(name);\nawait ctx.connections.status(`${n}`);\n", jira)), "not a literal")
	assert.Empty(t, lintConnectionUndeclared(facts("// ctx.needConnection('x')\nconst s = \"ctx.connections.status('x')\";\n", jira)), "comment and string")
	got := lintConnectionUndeclared(facts("await ctx.needConnection('github');\n", ""))
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Message, `"github"`)
	assert.Contains(t, got[0].Message, "declared: none")
	got = lintConnectionUndeclared(facts("await ctx?.connections?.status('github');\n", jira))
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Message, "declared: jira")
}

// The SDK's model unions are the node's lists: api is domain.BuiltinModelAPIs
// and reasoning is domain.ModelReasoningEfforts, in both ModelDefaults and its
// wire form (no rule lives only in the SDK's types).
func TestTheSDKsModelUnionsAreTheNodesLists(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "sdk", "src", "agent.ts"))
	require.NoError(t, err)
	union := func(field string) [][]string {
		var out [][]string
		for _, m := range regexp.MustCompile(`\b`+field+`\?: ((?:'[a-z]+'(?: \| )?)+);`).FindAllStringSubmatch(string(src), -1) {
			var vals []string
			for _, v := range strings.Split(m[1], "|") {
				vals = append(vals, strings.Trim(strings.TrimSpace(v), "'"))
			}
			out = append(out, vals)
		}
		return out
	}
	for field, want := range map[string][]string{"api": domain.BuiltinModelAPIs(), "reasoning": domain.ModelReasoningEfforts()} {
		got := union(field)
		require.Len(t, got, 2, "%s: ModelDefaults and ManifestModelDefaults each carry the union", field)
		for _, g := range got {
			assert.ElementsMatch(t, want, g, field)
		}
	}
}
