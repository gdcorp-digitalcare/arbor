package tsgen

import (
	"embed"
	"io/fs"
	"path"
	"strings"
)

// sdkdts holds the SDK's .d.ts files, emitted by `make sdk-types`
// (sdk/tsconfig.types.json). README.md is committed so the pattern always
// matches; the declarations appear when the SDK types are built.
//
//go:embed sdkdts
var sdkdts embed.FS

// SDKDeclarations returns the embedded SDK declaration files keyed by their
// path relative to the package root (index.d.ts, modules/host.d.ts, ...).
// Empty when the binary was built without `make sdk-types`.
func SDKDeclarations() map[string]string {
	out := map[string]string{}
	_ = fs.WalkDir(sdkdts, "sdkdts", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".d.ts") {
			return nil
		}
		data, err := sdkdts.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, _ := strings.CutPrefix(p, "sdkdts/")
		out[path.Clean(rel)] = string(data)
		return nil
	})
	return out
}
