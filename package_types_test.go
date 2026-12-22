package arbor_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/tsgen"
)

// The generated package's types hold (docs/2026-10-10-design-application.md §9): a
// sample app written against the generated package, beside the built
// @arbor/client, typechecks with the workspace's tsc when it uses the
// contract as declared and fails to when it does not (a client tool's
// params of the wrong type, a tool or a root the app does not have, a
// required input left out).

const typedPackageManifest = `{
  "app": "rpg-game", "session": {"roles": {"dm": {"max": 1, "principal": true}, "player": {"max": 4}}, "exposed": ["table", "dice"]}, "roots": ["table", "dice", "keeper"],
  "agents": {
    "table": {"instructions": "You run the table.", "modules": {"clientEvents": {"subtypes": ["check_out"]}}, "participants": ["dm", "player"]},
    "dice": {"instructions": "You roll.", "modules": {}, "participants": ["player"],
      "client_tools": [{"name": "roll", "description": "Roll a die", "params": {"type": "object", "properties": {"sides": {"type": "number"}}, "required": ["sides"]}}]},
    "keeper": {"instructions": "You keep the score.", "modules": {}}
  },
  "inputs": {"campaign": {"type": "string", "required": true}, "mode": {"type": "string", "enum": ["solo", "party"]}},
  "uses": {"artifacts": {"kinds": {"sheet": {"schema": {"type": "object", "properties": {"name": {"type": "string"}}, "required": ["name"]}}}}}
}`

const typedPackageGood = `import { rpgGame, contract, type Kinds } from '@arbor/rpg-game';

const game = rpgGame.connect({ url: 'http://127.0.0.1:8787', token: 't' });
const session = await game.sessions.open({ root: 'table', inputs: { campaign: 'c1', mode: 'party' } });
session.tools.on('roll', async ({ sides }) => ({ total: Math.ceil(sides / 2) }));
await session.events.emit('check_out', { at: 'now' });
await session.send('I open the door', { root: 'dice' });
const sheet = await game.artifacts.get('sheet', 'hero');
const name: string | undefined = sheet.content?.name;
const k: keyof Kinds = 'sheet';
const h: string = contract.hash;
console.log(name, k, h);
`

func TestTheGeneratedPackageTypechecks(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(typedPackageManifest))
	require.NoError(t, err)
	files, err := tsgen.Package(tsgen.PackageInput{Manifest: m, Name: "@arbor/rpg-game", Version: "1.0.0", ClientRange: "^0.1.0"})
	require.NoError(t, err)

	dir := t.TempDir()
	clientDir := filepath.Join(dir, "node_modules", "@arbor", "client")
	buildClient(t, filepath.Join(clientDir, "dist"))
	clientPkg, err := os.ReadFile(filepath.Join("client", "package.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(clientDir, "package.json"), clientPkg, 0o644))
	pkgDir := filepath.Join(dir, "node_modules", "@arbor", "rpg-game")
	require.NoError(t, os.MkdirAll(pkgDir, 0o755))
	for name, b := range files {
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, name), b, 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name": "sample", "private": true, "type": "module"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tsconfig.json"), []byte(`{
  "compilerOptions": {
    "target": "ES2022", "module": "ESNext", "moduleResolution": "bundler", "lib": ["ES2022", "DOM"],
    "strict": true, "noEmit": true, "skipLibCheck": false, "types": []
  },
  "files": ["main.ts"]
}`), 0o644))

	typecheck := func(src string) (bool, string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "main.ts"), []byte(src), 0o644))
		out, err := exec.Command(workspaceTSC(t), "-p", filepath.Join(dir, "tsconfig.json")).CombinedOutput()
		return err == nil, string(out)
	}

	ok, out := typecheck(typedPackageGood)
	require.True(t, ok, "the sample written to the contract compiles:\n%s", out)
	ok, out = typecheck(`import { rpgGame } from '@arbor/rpg-game';
await rpgGame.connect({ url: 'u' }).sessions.open({ inputs: { campaign: 'c' } });
`)
	require.True(t, ok, "an open naming no root (the first exposed) compiles:\n%s", out)

	for name, src := range map[string]string{
		"a client tool's params of the wrong type": `import { rpgGame } from '@arbor/rpg-game';
const s = await rpgGame.connect({ url: 'u' }).sessions.open({ root: 'table', inputs: { campaign: 'c' } });
s.tools.on('roll', (p: { sides: string }) => p.sides);
`,
		"a param used as the wrong type": `import { rpgGame } from '@arbor/rpg-game';
const s = await rpgGame.connect({ url: 'u' }).sessions.open({ root: 'table', inputs: { campaign: 'c' } });
s.tools.on('roll', ({ sides }) => sides.toUpperCase());
`,
		"a tool the app does not have": `import { rpgGame } from '@arbor/rpg-game';
const s = await rpgGame.connect({ url: 'u' }).sessions.open({ root: 'table', inputs: { campaign: 'c' } });
s.tools.on('teleport', () => 1);
`,
		"a root the app does not have": `import { rpgGame } from '@arbor/rpg-game';
const s = await rpgGame.connect({ url: 'u' }).sessions.open({ root: 'table', inputs: { campaign: 'c' } });
await s.send('hi', { root: 'kitchen' });
`,
		"a required input left out": `import { rpgGame } from '@arbor/rpg-game';
await rpgGame.connect({ url: 'u' }).sessions.open({ root: 'table', inputs: { mode: 'solo' } });
`,
		"an input outside its enum": `import { rpgGame } from '@arbor/rpg-game';
await rpgGame.connect({ url: 'u' }).sessions.open({ root: 'table', inputs: { campaign: 'c', mode: 'raid' } });
`,
		"a root the app does not expose": `import { rpgGame } from '@arbor/rpg-game';
await rpgGame.connect({ url: 'u' }).sessions.open({ root: 'keeper', inputs: { campaign: 'c' } });
`,
		"a gateway": `import { rpgGame } from '@arbor/rpg-game';
await rpgGame.connect({ url: 'u' }).sessions.open({ gateway: 'table', inputs: { campaign: 'c' } });
`,
		"an event the app does not take": `import { rpgGame } from '@arbor/rpg-game';
const s = await rpgGame.connect({ url: 'u' }).sessions.open({ root: 'table', inputs: { campaign: 'c' } });
await s.events.emit('check_in', {});
`,
	} {
		ok, out := typecheck(src)
		t.Logf("%s:\n%s", name, out)
		assert.False(t, ok, "%s must not compile", name)
		assert.Contains(t, out, "main.ts", name)
	}
}

// workspaceTSC is the workspace's tsc (node_modules/.bin/tsc under client/
// or sdk/, from pnpm install), as buildClient finds it.
func workspaceTSC(t *testing.T) string {
	t.Helper()
	for _, p := range []string{filepath.Join("client", "node_modules", ".bin", "tsc"), filepath.Join("sdk", "node_modules", ".bin", "tsc")} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			abs, err := filepath.Abs(p)
			require.NoError(t, err)
			return abs
		}
	}
	require.FailNow(t, "tsc not found under client/ or sdk/ node_modules: run pnpm install at the repo root")
	return ""
}
