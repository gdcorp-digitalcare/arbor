package build

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The remedy fits how the node was installed, and the skipped check's
// message carries it.
func TestTheSkippedMessageCarriesTheRemedyOfTheInstall(t *testing.T) {
	const app = "import { agent, bundle } from '@arbor/sdk';\nconst front = agent('front', { instructions: 'hi' });\nexport default bundle({ app: 'demo', roots: [front], session: { exposed: [front] } });\n"
	for _, tc := range []struct {
		install Install
		want    string
	}{
		{InstallHomebrew, "brew install typescript"},
		{InstallCheckout, "pnpm -C sdk install"},
		{InstallOther, "npm install -g typescript"},
	} {
		t.Run(string(tc.install), func(t *testing.T) {
			assert.Equal(t, tc.want, tc.install.TSCRemedy())
			dir := t.TempDir()
			write(t, dir, "app.ts", app)
			sdk, bins := sdkWithoutTSC(t), t.TempDir()
			res, err := Build(context.Background(), newLoader(t), Options{Dir: dir, SDK: sdk, Typecheck: true, Install: tc.install,
				BinDirs: func() []string { return []string{bins} }})
			require.NoError(t, err)
			skipped := skippedOf(res.Diagnostics)
			require.Len(t, skipped, 1, "%+v", res.Diagnostics)
			assert.Contains(t, skipped[0].Message, "run "+tc.want)
			for _, other := range []Install{InstallHomebrew, InstallCheckout, InstallOther} {
				if other != tc.install {
					assert.NotContains(t, skipped[0].Message, other.TSCRemedy(), "only its own remedy")
				}
			}
		})
	}
}

// A tsc whose major differs from the SDK's pin is named; the same major, or
// a version that is not read, is not.
func TestTheSDKPinMismatchIsAMajorDifference(t *testing.T) {
	assert.Empty(t, SDKTypeScriptMismatch("Version "+SDKTypeScript), "the pin itself")
	assert.Empty(t, SDKTypeScriptMismatch("Version 7.9.0"), "the same major")
	assert.Empty(t, SDKTypeScriptMismatch("7.0.2"), "a bare version")
	assert.Empty(t, SDKTypeScriptMismatch(""), "not known yet")
	assert.Empty(t, SDKTypeScriptMismatch("tsc, whatever"), "not a version")
	m := SDKTypeScriptMismatch("Version 5.9.3")
	assert.Contains(t, m, "5.9.3")
	assert.Contains(t, m, SDKTypeScript)
	assert.Contains(t, m, "type errors may differ")
}

// The pin is one constant, and it is the typescript dependency of the SDK's package.json.
func TestTheSDKPinIsThePackagesTypescriptDependency(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(sdkPath(t), "package.json"))
	require.NoError(t, err)
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	require.NoError(t, json.Unmarshal(raw, &pkg))
	assert.Equal(t, pkg.Dependencies["typescript"], SDKTypeScript, "update build.SDKTypeScript with sdk/package.json")
}
